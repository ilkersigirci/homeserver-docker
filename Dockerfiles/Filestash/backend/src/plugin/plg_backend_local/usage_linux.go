package plg_backend_local

import (
	"net/http"
	"os"
	"path"
	"sort"
	"strings"
	"syscall"

	"github.com/gorilla/mux"
	. "github.com/mickael-kerjean/filestash/server/common"
	"github.com/mickael-kerjean/filestash/server/middleware"
)

type volume struct {
	Name  string `json:"name"`
	Used  uint64 `json:"used"`
	Total uint64 `json:"total"`
}

func init() {
	Hooks.Register.HttpEndpoint(func(r *mux.Router) error {
		r.HandleFunc(WithBase("/api/storage"), middleware.NewMiddlewareChain(usage, []Middleware{
			middleware.ApiHeaders, middleware.SecureHeaders, middleware.SecureOrigin,
			middleware.SessionStart, middleware.LoggedInOnly,
		})).Methods("GET")
		return nil
	})
}

// A share exposes one folder, so its visitors learn nothing about the pools.
func usage(ctx *App, res http.ResponseWriter, req *http.Request) {
	volumes := []volume{}
	root, err := PathBuilder(ctx, "/")
	if err == nil && !req.URL.Query().Has("share") && ctx.Share.Id == "" && ctx.Session["type"] == "local" {
		mounts, _ := os.ReadFile("/proc/self/mountinfo")
		volumes = measure(root, string(mounts), syscall.Statfs)
	}
	SendSuccessResults(res, volumes)
}

var unescapeMount = strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)

// measure reports each ZFS pool with datasets mounted in root, or else the
// filesystem holding root. It asks each filesystem once and never walks files.
func measure(root, mountinfo string, statfs func(string, *syscall.Statfs_t) error) []volume {
	root = path.Clean(root)
	pools, seen, free := map[string]*volume{}, map[string]bool{}, map[string]uint64{}
	add := func(name, device, at string) {
		var fs syscall.Statfs_t
		if seen[device] {
			return
		}
		seen[device] = true
		if statfs(at, &fs) != nil {
			return
		}
		size := uint64(fs.Frsize)
		if size == 0 {
			size = uint64(fs.Bsize)
		}
		if pools[name] == nil {
			pools[name] = &volume{Name: name}
		}
		pools[name].Used += (fs.Blocks - fs.Bfree) * size
		// Datasets of one pool share its free space.
		free[name] = max(free[name], fs.Bavail*size)
	}
	prefix := EnforceDirectory(root)
	for line := range strings.Lines(mountinfo) {
		// id parent device root mountpoint options [tags] - type source options
		head, tail, _ := strings.Cut(line, " - ")
		a, b := strings.Fields(head), strings.Fields(tail)
		// A bound subfolder would report its whole dataset. Skip it and snapshots.
		if len(a) < 5 || len(b) < 2 || b[0] != "zfs" || a[3] != "/" || strings.Contains(b[1], "@") {
			continue
		}
		at := unescapeMount.Replace(a[4])
		if at == root || strings.HasPrefix(at, prefix) {
			name, _, _ := strings.Cut(b[1], "/")
			add(name, a[2], at)
		}
	}
	if len(seen) == 0 {
		add("", "", root)
	}
	volumes := []volume{}
	for name, pool := range pools {
		if pool.Total = pool.Used + free[name]; pool.Total > 0 {
			volumes = append(volumes, *pool)
		}
	}
	sort.Slice(volumes, func(i, j int) bool { return volumes[i].Name < volumes[j].Name })
	return volumes
}
