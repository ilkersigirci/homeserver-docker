// Package plg_search_local serves the NAS's single, uniformly readable local
// namespace. The index contains names and stat metadata only.
package plg_search_local

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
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
	retryAt    time.Time          // owned by the scheduler
	backoff    time.Duration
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
	Hooks.Register.Middleware(withPaging)
	Hooks.Register.Onload(func() {
		// Keep Filestash's stateless engine for other backend types. Never
		// fall back to walking local storage, even during initial setup.
		e := &engine{remote: Hooks.Get.SearchEngine()}
		e.volumes = datasets(Config.Get("features.search.datasets").String(),
			Config.Get("features.search.deferred_datasets").String())
		ctx, cancel := context.WithCancel(context.Background())
		Hooks.Register.OnQuit(cancel)
		dir := GetAbsolutePath(FTS_PATH, "names")
		e.openIndexes(ctx, dir)
		Hooks.Register.SearchEngine(e)
		go e.schedule(ctx, dir)
	})
}

// The LXC can start before a mount or the index directory is ready. Validate
// the source before publishing a database, including on every startup retry.
func (e *engine) openIndexes(ctx context.Context, dir string) {
	var mounts string
	for _, v := range e.volumes {
		if v.passes != nil || time.Now().Before(v.retryAt) {
			continue
		}
		if mounts == "" {
			data, err := os.ReadFile("/proc/self/mountinfo")
			if err != nil {
				Log.Error("search: mount information unavailable: %s", err)
				return
			}
			mounts = string(data)
		}
		if !v.openIndex(mounts, dir) {
			continue
		}
		v.passes = make(chan chan struct{})
		go v.run(ctx)
	}
}

func (v *volume) openIndex(mounts, dir string) bool {
	v.mountID = v.findMount(mounts)
	if v.mountID == 0 || v.open(dir) != nil {
		if v.backoff == 0 {
			Log.Error("search: dataset or index unavailable, will retry: %s", v.name)
		}
		v.retry()
		return false
	}
	v.backoff = 0
	v.retryAt = time.Time{}
	return true
}

// Bound retries if a mount stays unavailable or the watch quota is exhausted.
func (v *volume) retry() {
	v.backoff = min(max(time.Minute, 2*v.backoff), time.Hour)
	v.retryAt = time.Now().Add(v.backoff)
}

// Keep one full traversal active across all mounts. Other datasets can
// drain live notifications and serve queries during a long pass.
func (e *engine) schedule(ctx context.Context, dir string) {
	pools := make(map[string]*poolActivity)
	active := func(pool string) bool {
		if pools[pool] == nil {
			pools[pool] = new(poolActivity)
		}
		return pools[pool].active(pool)
	}
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		e.reconcile(ctx, tick.C, active)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			e.openIndexes(ctx, dir)
		}
	}
}

// Restore SSD watches before a long HDD traversal. Keep the dataset order
// used by search results and existing page cursors unchanged.
func (e *engine) scanOrder(yield func(*volume) bool) {
	for _, deferred := range []bool{false, true} {
		for _, v := range e.volumes {
			if v.deferred == deferred && !yield(v) {
				return
			}
		}
	}
}

func (e *engine) reconcile(ctx context.Context, tick <-chan time.Time, active func(string) bool) {
	// One check per pool and tick, shared by all its datasets.
	ready := make(map[string]bool)
	for v := range e.scanOrder {
		if v.passes == nil || time.Now().Before(v.retryAt) {
			continue
		}
		s := v.status.Load()
		if (s.State == "watching" || s.State == "partial") && time.Since(time.Unix(s.Scanned, 0)) < 6*time.Hour {
			continue
		}
		if v.deferred {
			pool, _, _ := strings.Cut(v.name, "/")
			if _, ok := ready[pool]; !ok {
				ready[pool] = active(pool)
			}
			if !ready[pool] {
				continue
			}
		}
		done := make(chan struct{})
		select {
		case <-ctx.Done():
			return
		case v.passes <- done:
		}
		for done != nil {
			select {
			case <-ctx.Done():
				return
			case <-done:
				done = nil
			case <-tick:
				// A large walk may outlast the activity window. Keep
				// sampling so the next sibling gets a current decision.
				for pool := range ready {
					ready[pool] = active(pool)
				}
			}
		}
		if state := v.status.Load().State; state == "stale" || state == "unwatched" {
			v.retry()
		} else {
			v.backoff = 0
			v.retryAt = time.Time{}
		}
	}
}

var datasetName = regexp.MustCompile(`^[a-zA-Z0-9_-][a-zA-Z0-9._-]*/[a-zA-Z0-9_-][a-zA-Z0-9._-]*$`)

// A misplaced allowlist entry must never index service state or wake tank.
// Process the deferred list first so it also wins on duplicate entries.
func datasets(automatic, deferred string) []*volume {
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
			v.mark("unavailable", 0)
			out = append(out, v)
		}
	}
	return out
}

// Match a whole ZFS dataset at its expected path, never a parent directory,
// snapshot, service dataset or bind of a subdirectory. The disposable frontend
// fixture opts into a single /mnt bind with "." and no nested mounts.
func (v *volume) findMount(mounts string) uint64 {
	single := v.name == "."
	var id uint64
	for line := range strings.Lines(mounts) {
		head, tail, _ := strings.Cut(line, " - ")
		a, b := strings.Fields(head), strings.Fields(tail)
		if len(a) < 5 || len(b) < 2 {
			continue
		}
		if single && strings.HasPrefix(a[4], localRoot) {
			return 0
		}
		if a[4] != v.root {
			continue
		}
		// A second mount at the same path can hide a valid dataset.
		if id != 0 || !single && (a[3] != "/" || b[0] != "zfs" || b[1] != v.name) {
			return 0
		}
		id, _ = strconv.ParseUint(a[0], 10, 64)
	}
	return id
}

// Pass paging parameters and response headers through Filestash's request
// context. FileSearch still handles permissions, path building and chroot.
type pagingKey struct{}
type paging struct {
	query  url.Values
	header http.Header
}

func withPaging(next HandlerFunc) HandlerFunc {
	return func(app *App, w http.ResponseWriter, r *http.Request) {
		if TrimBase(r.URL.Path) == "/api/files/search" && app.Session["type"] == "local" {
			app.Context = context.WithValue(app.Context, pagingKey{}, paging{r.URL.Query(), w.Header()})
		}
		next(app, w, r)
	}
}

func (e *engine) Query(app App, base, term string) ([]IFile, error) {
	if backend := app.Session["type"]; backend != "local" {
		// The MCP preview mounts local folders. A stateless walk would
		// wake sleeping disks, and the owner index exceeds the VFS scope.
		if backend == "virtualfs" || e.remote == nil {
			return nil, ErrNotAllowed
		}
		return e.remote.Query(app, base, term)
	}
	if app.Context == nil {
		app.Context = context.Background()
	}
	p, _ := app.Context.Value(pagingKey{}).(paging)
	// Shared links and differently rooted accounts must never see names
	// from the owner's index. File operations retain their own auth checks.
	if app.Share.Id != "" || p.query.Has("share") || app.Session["path"] != localRoot || !strings.HasPrefix(base, localRoot) {
		return nil, ErrPermissionDenied
	}
	base = path.Clean(base) + "/"
	if !strings.HasPrefix(base, localRoot) {
		return nil, ErrPermissionDenied
	}
	ctx, cancel := context.WithTimeout(app.Context, 2*time.Second)
	defer cancel()
	var scoped []*volume
	status := make([]freshness, 0, len(e.volumes))
	for _, v := range e.volumes {
		root := v.root + "/"
		if !strings.HasPrefix(base, root) && !strings.HasPrefix(root, base) {
			continue
		}
		s := v.status.Load()
		status = append(status, *s)
		// Preserve cursor positions while a late mount opens. The atomic
		// status update publishes the database once it is ready to query.
		if s.State == "unavailable" {
			v = nil
		}
		scoped = append(scoped, v)
	}
	if len(status) == 0 {
		status = append(status, freshness{State: "excluded"})
	}
	files, next, err := page(ctx, scoped, base, term, p.query.Get("cursor"), p.query.Get("hidden") == "0")
	if err != nil {
		if errors.Is(err, ErrNotValid) {
			return nil, NewError("Invalid search or page cursor", http.StatusBadRequest)
		}
		return nil, NewError("Filename index unavailable or search timed out", http.StatusServiceUnavailable)
	}
	if p.header != nil {
		p.header.Set("Cache-Control", "private, no-store")
		data, _ := json.Marshal(status)
		p.header.Set("X-Search-Index", string(data))
		if next != "" {
			p.header.Set("X-Search-Next", next)
		}
	}
	return files, nil
}
