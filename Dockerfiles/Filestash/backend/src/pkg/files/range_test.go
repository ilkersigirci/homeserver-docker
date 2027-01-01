package files_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mickael-kerjean/filestash/server/pkg/core"
	"github.com/mickael-kerjean/filestash/server/pkg/files"
	"github.com/mickael-kerjean/filestash/server/pkg/kernel"
	"github.com/mickael-kerjean/filestash/server/pkg/utils"
	s3 "github.com/mickael-kerjean/filestash/server/plugin/plg_backend_s3"
)

func TestS3Range(t *testing.T) {
	const content = "0123456789"
	store := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/bucket/ignored" {
			r.Header.Del("Range")
		}
		if r.Method != "GET" || (r.URL.Path == "/bucket/movie") != (r.Header.Get("Range") != "") {
			t.Errorf("unexpected storage request %s %s range=%q", r.Method, r.URL.Path, r.Header.Get("Range"))
		}
		http.ServeContent(w, r, "object", time.Unix(1, 0), strings.NewReader(content))
	}))
	defer store.Close()
	app := &core.App{Context: t.Context(), Session: map[string]string{
		"type": "s3", "path": "/", "region": "us-east-1", "endpoint": store.URL,
		"access_key_id": "fixture", "secret_access_key": "fixture",
	}}
	var err error
	app.Backend, err = s3.S3Backend{}.Init(app.Session, app)
	if err != nil {
		t.Fatal(err)
	}

	// A content filter must see the full original and can still reject it.
	kernel.Hooks.Register.ProcessFileContentBeforeSend(func(r io.ReadCloser, ctx *core.App, _ *http.ResponseWriter, req *http.Request) (io.ReadCloser, bool, error) {
		path := req.URL.Query().Get("path")
		if ctx != app || (path != "/bucket/filtered" && path != "/bucket/blocked") {
			return r, false, nil
		}
		defer r.Close()
		body, err := io.ReadAll(r)
		if err != nil || string(body) != content {
			return nil, false, utils.ErrInternal
		}
		if path == "/bucket/blocked" {
			return nil, false, utils.ErrPermissionDenied
		}
		return io.NopCloser(strings.NewReader("safe")), true, nil
	})
	for _, tc := range []struct {
		file, interval     string
		status             int
		body, contentRange string
	}{
		{"movie", "bytes=2-4", 206, "234", "bytes 2-4/10"},
		{"movie", "bytes=8-", 206, "89", "bytes 8-9/10"},
		{"movie", "bytes=-3", 206, "789", "bytes 7-9/10"},
		{"movie", "bytes=20-22", 416, "", ""},
		{"ignored", "bytes=2-4", 200, content, ""},
		{"blocked", "bytes=0-2", 403, "", ""},
		{"filtered", "bytes=0-2", 200, "safe", ""},
	} {
		req := httptest.NewRequest("GET", "/api/files/cat?path=/bucket/"+tc.file, nil)
		req.Header.Set("Range", tc.interval)
		w := httptest.NewRecorder()
		files.FileCat(app, w, req)
		if w.Code != tc.status || w.Header().Get("Content-Range") != tc.contentRange || tc.status < 300 && w.Body.String() != tc.body {
			t.Errorf("%s %s: got %d %q", tc.file, tc.interval, w.Code, w.Body.String())
		}
	}
}
