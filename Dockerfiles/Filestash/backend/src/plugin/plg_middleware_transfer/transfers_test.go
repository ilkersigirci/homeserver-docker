package plg_middleware_transfer

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	. "github.com/mickael-kerjean/filestash/server/common"
	"github.com/mickael-kerjean/filestash/server/middleware"
	"github.com/mickael-kerjean/filestash/server/pkg/config"
	"github.com/mickael-kerjean/filestash/server/pkg/env"
	"github.com/mickael-kerjean/filestash/server/pkg/files"
	local "github.com/mickael-kerjean/filestash/server/plugin/plg_backend_local"
)

func localBackend(t *testing.T, app *App) IBackend {
	t.Helper()
	backend, err := new(local.Local).Init(app.Session, app)
	if err != nil {
		t.Errorf("local backend: %v", err)
	}
	return backend
}

func TestAdminTransfers(t *testing.T) {
	m := &monitor{active: make(map[string]*transfer)}
	router := mux.NewRouter()
	if err := m.routes(router); err != nil {
		t.Fatal(err)
	}
	admin := func(method, id, token string, want int) string {
		t.Helper()
		r := httptest.NewRequest(method, "/admin/api/transfers", strings.NewReader(fmt.Sprintf(`{"id":%q}`, id)))
		r.Header.Set("X-Requested-With", "XmlHttpRequest")
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s: expected status %d, got %d", method, want, w.Code)
		}
		if method == "GET" && want == 200 && !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
			t.Fatal("cacheable admin data")
		}
		return w.Body.String()
	}
	Config.Get("auth.admin").Set("")
	admin("GET", "", "", 403)
	admin("DELETE", "x", "", 403)
	Config.Get("auth.admin").Set("fixture")
	config.InitSecretDerivate("0123456789abcdef")
	b, _ := json.Marshal(NewAdminToken())
	token, err := EncryptString(env.SECRET_KEY_DERIVATE_FOR_ADMIN, string(b))
	if err != nil {
		t.Fatal(err)
	}
	admin("DELETE", "", token, 404)

	dir := t.TempDir()
	path := filepath.Join(dir, "file")
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	session := map[string]string{"type": "local", "path": dir + "/", "password": "private-credential"}
	t.Setenv("LOCAL_BACKEND_SECRET", session["password"])
	done := make(chan struct{}, 1)
	// Leave an upload idle in Read. Cancelling it must unblock the handler
	// even if the client never sends another byte.
	server := httptest.NewServer(middleware.NewMiddlewareChain(func(app *App, w http.ResponseWriter, r *http.Request) {
		defer func() { done <- struct{}{} }()
		app.Session = session
		app.Backend = localBackend(t, app)
		m.track(files.FileSave)(app, w, r)
	}, nil))
	defer server.Close()
	conn, err := net.DialTimeout("tcp", server.Listener.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprint(conn, "POST /api/files/save?path=/file&share=private-link HTTP/1.1\r\nHost: test\r\nContent-Length: 1000\r\n\r\npart")
	var id string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		raw := admin("GET", "", token, 200)
		if strings.Contains(raw, "private-") {
			t.Fatal("leaked session or query")
		}
		var view struct {
			Results []struct {
				ID, Path     string
				Bytes, Total int64
			}
		}
		if err := json.Unmarshal([]byte(raw), &view); err != nil {
			t.Fatal(err)
		}
		if rows := view.Results; len(rows) == 1 && rows[0].Bytes == 4 && rows[0].Total == 1000 && rows[0].Path == "/file" {
			id = rows[0].ID
			break
		}
		time.Sleep(time.Millisecond * 5)
	}
	if id == "" {
		t.Fatal("no progress reported for stalled upload")
	}
	admin("GET", "", "", 403)
	admin("DELETE", id, "", 403)
	admin("DELETE", "unknown", token, 404)
	// A second request for the same destination must be unaffected.
	m.mu.Lock()
	m.active["other"] = &transfer{path: "/file", stop: func() { t.Error("cancelled the wrong stream") }}
	m.mu.Unlock()
	admin("DELETE", id, token, 200)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("stalled read was not cancelled")
	}
	admin("DELETE", id, token, 404)
	if len(m.active) != 1 || m.active["other"] == nil {
		t.Fatal("cancellation was not isolated to the selected ID")
	}
	delete(m.active, "other")
	check := func(want string) {
		t.Helper()
		entries, _ := os.ReadDir(dir)
		data, _ := os.ReadFile(path)
		st, err := os.Stat(path)
		if len(entries) != 1 || string(data) != want || err != nil || st.Mode().Perm() != 0600 {
			t.Fatal("lost file, permissions or temporary file cleanup")
		}
	}
	check("original")
	app := &App{Context: t.Context(), Session: session}
	app.Backend = localBackend(t, app)
	req := httptest.NewRequest("POST", "/api/files/save?path=/file", strings.NewReader("replacement"))
	w := httptest.NewRecorder()
	m.track(files.FileSave)(app, w, req)
	if w.Code != 200 || len(m.active) != 0 {
		t.Fatal("replacement failed")
	}
	check("replacement")
	app = &App{Context: t.Context(), Backend: &local.Local{}, Session: session}
	req = httptest.NewRequest("GET", "/api/files/cat?path=/file", nil)
	req.Header.Set("Range", "bytes=0-3")
	w = httptest.NewRecorder()
	m.track(files.FileCat)(app, w, req)
	if w.Code != 206 || w.Body.String() != "repl" || len(m.active) != 0 {
		t.Fatal("incorrect range response")
	}
}

// Simulate another writer committing after the upload-only directory check.
type concurrentUpload struct{ IBackend }

func (b concurrentUpload) Ls(dir string) ([]os.FileInfo, error) {
	entries, err := b.IBackend.Ls(dir)
	if err != nil {
		return nil, err
	}
	return entries, os.WriteFile(filepath.Join(dir, "file"), []byte("first"), 0600)
}

func TestUploadOnlyShare(t *testing.T) {
	m := &monitor{active: make(map[string]*transfer)}
	t.Setenv("LOCAL_BACKEND_SECRET", "fixture")
	for _, content := range []string{"", "upload"} {
		dir := t.TempDir()
		path := filepath.Join(dir, "file")
		app := &App{Context: t.Context(), Session: map[string]string{"path": dir + "/", "password": "fixture"}}
		app.Share.Id = "drop"
		app.Share.CanUpload = true
		app.Backend = concurrentUpload{localBackend(t, app)}
		req := httptest.NewRequest("POST", "/api/files/save?path=/file", strings.NewReader(content))
		w := httptest.NewRecorder()
		m.track(files.FileSave)(app, w, req)
		if w.Code != http.StatusConflict {
			t.Fatalf("expected a conflict, got %d", w.Code)
		}
		entries, _ := os.ReadDir(dir)
		data, err := os.ReadFile(path)
		if err != nil || string(data) != "first" || len(entries) != 1 {
			t.Fatal("upload replaced another writer's file or left a partial upload")
		}
	}
}

func TestTransferScope(t *testing.T) {
	m := &monitor{active: make(map[string]*transfer)}
	handler := m.track(func(_ *App, w http.ResponseWriter, _ *http.Request) {
		if len(m.active) != 0 {
			t.Fatal("counted a non-transfer")
		}
	})
	for _, url := range []string{"/api/files/ls?path=/", "/api/files/cat?path=/file&thumbnail=true", "/admin/api/transfers"} {
		handler(&App{Backend: &local.Local{}}, httptest.NewRecorder(), httptest.NewRequest("GET", url, nil))
	}
}

type archiveInput struct {
	IBackend
	opened, closed int
}

func (in *archiveInput) Cat(string) (io.ReadCloser, error) {
	in.opened++
	return in, nil
}

func (in *archiveInput) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }
func (in *archiveInput) Close() error             { in.closed++; return nil }

func TestArchiveCleanup(t *testing.T) {
	in := &archiveInput{}
	app := &App{Backend: in, Session: map[string]string{"type": "local", "path": "/"}}
	req := httptest.NewRequest("GET", "/api/files/zip?path=/a&path=/b", nil)
	files.FileDownloader(app, httptest.NewRecorder(), req)
	if in.opened != 2 || in.closed != in.opened {
		t.Fatal("archive input leaked on copy error")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	files.FileDownloader(app, httptest.NewRecorder(), req.WithContext(ctx))
	if in.opened != 2 {
		t.Fatal("opened more inputs after cancellation")
	}
}

type archiveTree struct{ IBackend }

func (archiveTree) Cat(path string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader(path)), nil
}

func (archiveTree) Ls(string) ([]os.FileInfo, error) {
	return []os.FileInfo{File{FName: "x", FType: "file"}}, nil
}

func TestArchiveNames(t *testing.T) {
	app := &App{Backend: archiveTree{}, Session: map[string]string{"type": "local", "path": "/"}}
	query := "path=/a/n.txt&path=/b/n.txt&path=/a/d/&path=/b/d/&path=/c/n+(2).txt&path=/c/.env&path=/d/.env&path=/&path=/"
	w := httptest.NewRecorder()
	files.FileDownloader(app, w, httptest.NewRequest("GET", "/api/files/zip?"+query, nil))
	archive, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, entry := range archive.File {
		names = append(names, entry.Name)
	}
	want := "n.txt|n (2).txt|d/x|d (2)/x|n (2) (2).txt|.env|.env (2)|x|x"
	if got := strings.Join(names, "|"); got != want {
		t.Fatalf("archive entries %q, want %q", got, want)
	}
}
