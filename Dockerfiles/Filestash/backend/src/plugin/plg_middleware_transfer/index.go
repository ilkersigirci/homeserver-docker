// Monitor file streams through Filestash's middleware hook, including the SFTP gateway.
package plg_middleware_transfer

import (
	"context"
	"crypto/rand"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/mux"
	. "github.com/mickael-kerjean/filestash/server/common"
	"github.com/mickael-kerjean/filestash/server/middleware"
	httpmw "github.com/mickael-kerjean/filestash/server/pkg/middleware"
	"github.com/mickael-kerjean/filestash/server/pkg/utils"
	local "github.com/mickael-kerjean/filestash/server/plugin/plg_backend_local"
)

func init() {
	m := &monitor{active: make(map[string]*transfer)}
	Hooks.Register.Middleware(m.track)
	Hooks.Register.HttpEndpoint(m.routes)
}

type transfer struct {
	path, direction, source, backend string
	start                            time.Time
	bytes, total                     atomic.Int64
	stop                             func()
}

type monitor struct {
	mu     sync.Mutex
	active map[string]*transfer
}

func (m *monitor) routes(router *mux.Router) error {
	path := WithBase("/admin/api/transfers")
	chain := []Middleware{middleware.ApiHeaders, middleware.AdminOnly, middleware.SecureOrigin, middleware.PluginInjector}
	router.HandleFunc(path, middleware.NewMiddlewareChain(m.admin, chain)).Methods("GET")
	router.HandleFunc(path, middleware.NewMiddlewareChain(m.admin, append(chain, middleware.BodyParser))).Methods("DELETE")
	return nil
}

func (m *monitor) admin(app *App, w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	// AdminOnly allows setup requests before an administrator exists.
	if Config.Get("auth.admin").String() == "" {
		SendErrorResult(w, ErrPermissionDenied)
		return
	}
	m.mu.Lock()
	if r.Method == "DELETE" {
		id, _ := app.Body["id"].(string)
		t := m.active[id]
		if t == nil || t.stop == nil {
			m.mu.Unlock()
			SendErrorResult(w, ErrNotFound)
			return
		}
		// Serialize with finish and keep a stalled request visible until it exits.
		t.stop()
		t.stop = nil
		m.mu.Unlock()
		SendSuccessResult(w, true)
		return
	}
	rows := make([]map[string]any, 0, len(m.active))
	for id, t := range m.active {
		rows = append(rows, map[string]any{
			"id": id, "path": t.path, "direction": t.direction, "source": t.source, "backend": t.backend,
			"bytes": t.bytes.Load(), "total": t.total.Load(), "elapsed_ms": time.Since(t.start).Milliseconds(),
			"cancelling": t.stop == nil,
		})
	}
	m.mu.Unlock()
	SendSuccessResults(w, rows)
}

func (m *monitor) track(next HandlerFunc) HandlerFunc {
	return func(app *App, w http.ResponseWriter, r *http.Request) {
		route := TrimBase(r.URL.Path)
		upload := (r.Method == "POST" || r.Method == "PATCH") && (route == "/api/files/save" || route == "/api/files/cat")
		download := r.Method == "GET" && (route == "/api/files/cat" || route == "/api/files/zip")
		if !upload && !download || app.Backend == nil {
			next(app, w, r)
			return
		}
		q := r.URL.Query()
		path := q.Get("path")
		thumbnail := download && route == "/api/files/cat" && q.Get("thumbnail") == "true"
		if path == "" || thumbnail || (upload && r.ContentLength == 0) {
			next(app, w, r)
			return
		}

		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		app.Context = ctx
		r = r.WithContext(ctx)
		t := &transfer{path: path, direction: "download", source: "Web", backend: app.Session["type"], start: time.Now()}
		if app.Share.Id != "" {
			t.source = "Shared link"
		} else if r.Header.Get("X-Forwarded-Proto") == "sftp" && r.Header.Get("X-Requested-With") == "SdkHttpRequest" {
			t.source = "SFTP"
		}
		// Interrupt stalled sockets even when Read or Write cannot check the context.
		raw := w
		if outer, ok := w.(*httpmw.ResponseWriter); ok {
			raw = outer.ResponseWriter
		}
		ctrl := http.NewResponseController(raw)
		t.stop = func() {
			cancel()
			if upload {
				ctrl.SetReadDeadline(time.Now())
			} else {
				ctrl.SetWriteDeadline(time.Now())
			}
		}
		id := rand.Text()
		finish := func() {
			m.mu.Lock()
			delete(m.active, id)
			m.mu.Unlock()
		}
		if upload {
			t.direction = "upload"
			t.total.Store(r.ContentLength)
			r.Body = &body{r.Body, ctx, t, finish}
			_, isLocal := app.Backend.(*local.Local)
			if isLocal && r.Method == "POST" && r.Header.Get("Tus-Resumable") == "" &&
				!strings.HasPrefix(r.Header.Get("Content-Type"), "application/vnd.filestash.delta.rdiff") {
				app.Backend = localUpload{app.Backend, ctx}
			}
		} else {
			if route == "/api/files/zip" {
				t.direction = "zip"
				if n := len(q["path"]); n > 1 {
					t.path = strconv.Itoa(n) + " items"
				}
			}
			w = &response{w, ctx, t}
		}
		m.mu.Lock()
		m.active[id] = t
		m.mu.Unlock()
		defer finish()
		next(app, w, r)
		if download && ctx.Err() != nil {
			// A truncated ZIP must not end with a successful HTTP EOF.
			panic(http.ErrAbortHandler)
		}
	}
}

type body struct {
	io.ReadCloser
	ctx    context.Context
	t      *transfer
	finish func()
}

func (b *body) Read(p []byte) (int, error) {
	if err := b.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := b.ReadCloser.Read(p)
	size := b.t.bytes.Add(int64(n))
	if err == io.EOF || size == b.t.total.Load() {
		// Once the backend has all input, it may already be committing.
		b.finish()
	}
	if e := b.ctx.Err(); e != nil {
		return n, e
	}
	return n, err
}

type response struct {
	http.ResponseWriter
	ctx context.Context
	t   *transfer
}

// Preserve the native file activity journal's status check.
func (w *response) Status() int {
	if s, ok := w.ResponseWriter.(interface{ Status() int }); ok {
		return s.Status()
	}
	return 0
}

func (w *response) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	if w.t.bytes.Load() == 0 {
		n, _ := strconv.ParseInt(w.Header().Get("Content-Length"), 10, 64)
		w.t.total.Store(n)
	}
	n, err := w.ResponseWriter.Write(p)
	w.t.bytes.Add(int64(n))
	return n, err
}

// Local.Save truncates the destination before reading the request body.
// Stage ordinary uploads beside it, after FileSave has checked permissions.
// Differential saves already stage their own output.
type localUpload struct {
	IBackend
	ctx context.Context
}

func (u localUpload) Save(path string, src io.Reader) (err error) {
	if strings.HasSuffix(path, "/") {
		return ErrNotValid
	}
	old, err := u.Stat(path)
	if err != nil && err != ErrNotFound {
		return err
	}
	if old != nil {
		if !old.Mode().IsRegular() {
			return ErrNotValid
		}
		// Directory write access alone must not authorize overwriting a file.
		f, err := SafeOsOpenFile(path, os.O_WRONLY, 0)
		if err != nil {
			return err
		}
		f.Close()
	}
	tmp := filepath.Join(filepath.Dir(path), ".filestash-"+rand.Text()+".part")
	mode := os.FileMode(0664)
	if old != nil {
		mode = 0600
	}
	f, err := SafeOsOpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			SafeOsRemove(tmp)
		}
	}()
	_, err = io.Copy(f, src)
	if err == nil && old != nil {
		err = f.Chmod(old.Mode().Perm())
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = u.ctx.Err(); err != nil {
		return err
	}
	if old == nil {
		return utils.RenameNoReplace(tmp, path)
	}
	current, err := u.Stat(path)
	if err != nil || !os.SameFile(old, current) || !old.ModTime().Equal(current.ModTime()) ||
		old.Size() != current.Size() || old.Mode() != current.Mode() {
		return ErrConflict
	}
	return u.Mv(tmp, path)
}
