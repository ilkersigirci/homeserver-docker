package plg_backend_local

import (
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/mickael-kerjean/filestash/server/pkg/core"
	"github.com/mickael-kerjean/filestash/server/pkg/files"
)

func TestLocalMove(t *testing.T) {
	dir := t.TempDir()
	from, to := filepath.Join(dir, "source"), filepath.Join(dir, "target")
	write := func(path, value string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(path, want string) {
		t.Helper()
		if got, err := os.ReadFile(path); err != nil || string(got) != want {
			t.Fatalf("expected %q, got %q (%v)", want, got, err)
		}
	}
	app := &core.App{Backend: &Local{}, Session: map[string]string{"path": dir + "/"}}
	move := func(want int) {
		t.Helper()
		res := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/api/files/mv?from=/source&to=/target", nil)
		files.FileMv(app, res, req)
		if res.Code != want {
			t.Fatalf("expected HTTP %d, got %d (%s)", want, res.Code, res.Body)
		}
	}

	write(from, "source")
	write(to, "existing")
	move(409)
	check(from, "source")
	check(to, "existing")

	// A differential save still needs to replace the previous revision.
	if err := app.Backend.Mv(from, to); err != nil {
		t.Fatal(err)
	}
	check(to, "source")
	if err := os.Rename(to, from); err != nil {
		t.Fatal(err)
	}
	move(200)
	check(to, "source")
	move(404)
	check(to, "source")
}

func TestInterruptedSave(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file")
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	app := &core.App{Context: t.Context(), Backend: &Local{}}
	input := io.MultiReader(strings.NewReader("partial"), iotest.ErrReader(io.ErrUnexpectedEOF))
	if err := files.Save(app, path, input); err != io.ErrUnexpectedEOF {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(dir)
	if content, err := os.ReadFile(path); err != nil || string(content) != "original" || len(entries) != 1 {
		t.Fatal("interrupted local save damaged the original or left a partial file")
	}
}
