package files

import (
	"bytes"
	"crypto/sha256"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/balena-os/librsync-go"
	"github.com/mickael-kerjean/filestash/server/pkg/core"
	"github.com/mickael-kerjean/filestash/server/pkg/utils"
)

type deltaBackend struct {
	core.IBackend
	reject, failMove            bool
	saved, data, moved, removed string
}

func (b *deltaBackend) Init(map[string]string, *core.App) (core.IBackend, error) {
	return b, nil
}

func (b *deltaBackend) Cat(string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("before")), nil
}

func (b *deltaBackend) Save(p string, src io.Reader) error {
	if b.reject {
		return utils.ErrNotAllowed
	}
	data, err := io.ReadAll(src)
	if err == nil {
		b.saved, b.data = p, string(data)
	}
	return err
}

func (b *deltaBackend) Mv(from, to string) error {
	b.moved = from + " -> " + to
	if b.failMove {
		return utils.ErrPermissionDenied
	}
	return nil
}

func (b *deltaBackend) Rm(p string) error                { b.removed += p; return nil }
func (b *deltaBackend) Stat(string) (os.FileInfo, error) { return nil, utils.ErrNotImplemented }

func TestDeltaSave(t *testing.T) {
	sig, err := librsync.Signature(strings.NewReader("before"), io.Discard, 4096, 16, librsync.MD4_SIG_MAGIC)
	if err != nil {
		t.Fatal(err)
	}
	var delta bytes.Buffer
	if err := librsync.Delta(sig, strings.NewReader("after"), &delta); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		kind string
		code int
	}{
		{"gdrive", 200}, {"gdrive", 460}, {"gdrive", 403}, {"local", 200}, {"s3", 200}, {"samba", 200},
		{"local", 403}, {"s3", 403}, {"samba", 403},
	} {
		sum := sha256.Sum256([]byte("after"))
		if tc.code == 460 {
			sum[0] ^= 1
		}
		b := &deltaBackend{reject: tc.code == 403 && tc.kind == "gdrive", failMove: tc.code == 403 && tc.kind != "gdrive"}
		app := &core.App{Backend: b, Session: map[string]string{"type": tc.kind}, Context: t.Context()}
		req := httptest.NewRequest("POST", "/", io.MultiReader(bytes.NewReader(delta.Bytes()), bytes.NewReader(sum[:])))
		rec := httptest.NewRecorder()
		handlerRDIFF(app, rec, req, "/file", rec.Header())
		if rec.Code != tc.code || b.removed == "/file" {
			t.Fatalf("%s: expected %d, response %d, removed %q", tc.kind, tc.code, rec.Code, b.removed)
		}
		if b.failMove {
			if b.saved == "" || b.moved != b.saved+" -> /file" || b.removed != b.saved {
				t.Fatal("a failed move must remove only the staging file")
			}
		} else if tc.code != 200 {
			if b.saved != "" || b.removed != "" || b.moved != "" {
				t.Fatal("failed delta modified the original")
			}
		} else if b.data != "after" {
			t.Fatal("wrong content")
		} else if tc.kind == "gdrive" {
			if b.saved != "/file" || b.moved != "" || b.removed != "" {
				t.Fatal("Drive update must keep the file ID")
			}
		} else if b.saved == "/file" || b.moved != b.saved+" -> /file" {
			t.Fatal("other backends must still stage and rename")
		}
	}
}

func TestChunkedUploadEarlyFailure(t *testing.T) {
	b := &deltaBackend{reject: true}
	upload := createChunkedUploader(b.Save, "/refused", 1)
	done := make(chan error, 1)
	go func() { done <- upload.Next(io.NopCloser(strings.NewReader("x"))) }()
	select {
	case err := <-done:
		if err != utils.ErrNotAllowed {
			t.Errorf("unexpected upload error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Error("rejected upload blocked its writer")
	}
	upload.CloseWithError(nil)
}

func TestChunkedUploadCommit(t *testing.T) {
	for _, tc := range []struct {
		name, body, checksum string
		code                 int
	}{
		{"complete", "abc", "", 204},
		{"evicted", "a", "", 204},
		{"oversized", "abcd", "", 403},
		{"bad checksum", "abc", "sha1 0000000000000000000000000000000000000000", 460},
		{"interrupted", "a", "", 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := &deltaBackend{}
			app := &core.App{Backend: b, Session: map[string]string{"type": "gdrive"}, Context: t.Context(), Authorization: "owner"}
			run := func(app *core.App, req *http.Request, code int) {
				t.Helper()
				rec := httptest.NewRecorder()
				handlerTUS(app, rec, req, "/file", rec.Header())
				if rec.Code != code {
					t.Fatalf("%s: expected %d, got %d", req.Method, code, rec.Code)
				}
			}
			req := httptest.NewRequest("POST", "/", nil)
			req.Header.Set("Upload-Length", "3")
			run(app, req, 201)
			if tc.name == "evicted" {
				other := *app
				other.Authorization = "another login"
				run(&other, httptest.NewRequest("HEAD", "/", nil), 404)
				other = *app
				other.Share.Id = "link"
				run(&other, httptest.NewRequest("HEAD", "/", nil), 404)
			}
			var body io.Reader = strings.NewReader(tc.body)
			if tc.name == "interrupted" {
				body = io.MultiReader(body, iotest.ErrReader(io.ErrUnexpectedEOF))
			}
			req = httptest.NewRequest("PATCH", "/", body)
			req.Header.Set("Content-Type", "application/offset+octet-stream")
			req.Header.Set("Upload-Offset", "0")
			req.Header.Set("Upload-Checksum", tc.checksum)
			run(app, req, tc.code)
			if tc.name == "evicted" {
				run(app, httptest.NewRequest("HEAD", "/", nil), 204)
				// Starting over evicts the writer before checking the new length.
				run(app, httptest.NewRequest("POST", "/", nil), 405)
			}
			run(app, httptest.NewRequest("HEAD", "/", nil), 404)
			if tc.name == "complete" {
				if b.saved != "/file" || b.data != tc.body {
					t.Fatal("completed upload not saved")
				}
			} else if b.saved != "" {
				t.Fatal("aborted upload committed")
			}
		})
	}
}
