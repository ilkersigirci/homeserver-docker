// Package plg_search_local serves the NAS's single, uniformly readable local
// namespace. The index contains names and stat metadata only.
package plg_search_local

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/signal"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	. "github.com/mickael-kerjean/filestash/server/common"
)

const localRoot = "/mnt/"

type engine struct {
	remote  ISearch
	volumes []*volume
}

type volume struct {
	name, root string
	mountID    uint64
	deferred   bool
	db         *sql.DB
	status     atomic.Pointer[freshness]
	passes     chan chan struct{} // a full scan request carries its completion channel
}

type freshness struct {
	Dataset string `json:"dataset"`
	State   string `json:"state"`
	Scanned int64  `json:"scanned,omitempty"`
}

func (v *volume) mark(state string, scanned int64) {
	v.status.Store(&freshness{v.name, state, scanned})
}

func init() {
	Hooks.Register.Onload(func() {
		// Keep Filestash's stateless engine for other backend types. Never
		// fall back to walking local storage, even during initial setup.
		e := &engine{remote: Hooks.Get.SearchEngine()}
		Hooks.Register.SearchEngine(e)
		mounts, err := os.ReadFile("/proc/self/mountinfo")
		if err != nil {
			Log.Error("search: mount information unavailable")
			return
		}
		e.volumes = datasets(string(mounts), Config.Get("features.search.datasets").String(),
			Config.Get("features.search.deferred_datasets").String())
		ctx, cancel := context.WithCancel(context.Background())
		Hooks.Register.OnQuit(cancel)
		refresh := make(chan os.Signal, 1)
		signal.Notify(refresh, syscall.SIGUSR1)
		Hooks.Register.OnQuit(func() { signal.Stop(refresh) })
		for _, v := range e.volumes {
			v.mark("unavailable", 0)
			if v.mountID == 0 || v.open(GetAbsolutePath(FTS_PATH, "names")) != nil {
				Log.Error("search: dataset or index unavailable: %s", v.name)
				continue
			}
			v.passes = make(chan chan struct{})
			go v.run(ctx)
		}
		requests := make(chan time.Time, 1)
		go e.schedule(ctx, requests)
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case <-refresh:
					select {
					case requests <- time.Now():
					default: // a refresh is already queued
					}
				}
			}
		}()
	})
}

// Keep one full traversal active across all mounts. Other datasets can
// drain live notifications and serve queries during a long pass.
func (e *engine) schedule(ctx context.Context, requests <-chan time.Time) {
	retry := time.NewTicker(5 * time.Minute)
	defer retry.Stop()
	var requested time.Time
	for {
		e.reconcile(ctx, requested)
		select {
		case <-ctx.Done():
			return
		case requested = <-requests:
		case <-retry.C:
			requested = time.Time{}
		}
	}
}

func (e *engine) reconcile(ctx context.Context, requested time.Time) {
	// Check the age once before starting the whole HDD group. A long
	// traversal of one dataset must not silently starve its siblings.
	manual := !requested.IsZero()
	if manual && time.Since(requested) > 10*time.Minute {
		Log.Warning("search: queued refresh expired before starting")
		for _, v := range e.volumes {
			if v.deferred && v.passes != nil {
				// A pass already in progress may have covered this request.
				if scanned := v.status.Load().Scanned; scanned < requested.Unix() {
					v.mark("missed", scanned)
				}
			}
		}
		return
	}
	for _, v := range e.volumes {
		if v.passes == nil || (!manual && v.deferred) {
			continue
		}
		s := v.status.Load()
		if !manual && s.State != "stale" && s.State != "cached" && time.Since(time.Unix(s.Scanned, 0)) < 6*time.Hour {
			continue
		}
		done := make(chan struct{})
		select {
		case <-ctx.Done():
			return
		case v.passes <- done:
		}
		select {
		case <-ctx.Done():
			return
		case <-done:
		}
	}
}

var datasetName = regexp.MustCompile(`^[a-zA-Z0-9_-][a-zA-Z0-9._-]*/[a-zA-Z0-9_-][a-zA-Z0-9._-]*$`)

// Match a whole ZFS dataset at its expected path, never a parent directory,
// snapshot, service dataset or bind of a subdirectory. The disposable frontend
// fixture opts into a single /mnt bind with "." and no nested mounts.
func datasets(mounts, automatic, deferred string) []*volume {
	var out []*volume
	seen := map[string]bool{}
	for i, list := range []string{deferred, automatic} {
		for _, raw := range strings.Split(list, ",") {
			name := strings.TrimSpace(raw)
			pool, child, _ := strings.Cut(name, "/")
			single := name == "." && strings.TrimSpace(automatic+deferred) == "."
			if seen[name] || (!single && (child == "services" || !datasetName.MatchString(name))) {
				continue
			}
			seen[name] = true
			v := &volume{name: name, root: path.Join(localRoot, name), deferred: i == 0 || pool == "tank"}
			for _, line := range strings.Split(mounts, "\n") {
				head, tail, _ := strings.Cut(line, " - ")
				a, b := strings.Fields(head), strings.Fields(tail)
				if len(a) < 5 || len(b) < 2 {
					continue
				}
				if single && strings.HasPrefix(a[4], localRoot) {
					v.mountID = 0
					break
				}
				if a[4] == v.root && (single || a[3] == "/" && b[0] == "zfs" && b[1] == name) {
					v.mountID, _ = strconv.ParseUint(a[0], 10, 64)
				}
			}
			out = append(out, v)
		}
	}
	return out
}

func (e *engine) Query(app App, base, term string) ([]IFile, error) {
	return e.QueryPage(app, base, term, nil, nil)
}

func (e *engine) QueryPage(app App, base, term string, req *http.Request, res http.ResponseWriter) ([]IFile, error) {
	if app.Session["type"] != "local" {
		if e.remote == nil {
			return nil, ErrNotAllowed
		}
		return e.remote.Query(app, base, term)
	}
	// Shared links and differently rooted accounts must never see names
	// from the owner's index. File operations retain their own auth checks.
	if app.Share.Id != "" || app.Session["path"] != localRoot || !strings.HasPrefix(base, localRoot) ||
		(req != nil && req.URL.Query().Has("share")) {
		return nil, ErrPermissionDenied
	}
	base = path.Clean(base) + "/"
	if !strings.HasPrefix(base, localRoot) {
		return nil, ErrPermissionDenied
	}
	ctx, cursor, hide := app.Context, "", false
	if req != nil {
		ctx, cursor, hide = req.Context(), req.URL.Query().Get("cursor"), req.URL.Query().Get("hidden") == "0"
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var active []*volume
	status := make([]freshness, 0, len(e.volumes))
	for _, v := range e.volumes {
		root := v.root + "/"
		if !strings.HasPrefix(base, root) && !strings.HasPrefix(root, base) {
			continue
		}
		status = append(status, *v.status.Load())
		if v.db != nil {
			active = append(active, v)
		}
	}
	if len(status) == 0 {
		status = append(status, freshness{State: "excluded"})
	}
	files, next, err := page(ctx, active, base, term, cursor, hide)
	if err != nil {
		if errors.Is(err, ErrNotValid) {
			return nil, NewError("Invalid search or page cursor", http.StatusBadRequest)
		}
		return nil, NewError("Filename index unavailable or search timed out", http.StatusServiceUnavailable)
	}
	if res != nil {
		res.Header().Set("Cache-Control", "private, no-store")
		data, _ := json.Marshal(status)
		res.Header().Set("X-Search-Index", string(data))
		if next != "" {
			res.Header().Set("X-Search-Next", next)
		}
	}
	return files, nil
}
