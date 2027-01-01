package plg_handler_mcp

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/mickael-kerjean/filestash/server/pkg/core"
	"github.com/mickael-kerjean/filestash/server/pkg/kernel"
	"github.com/mickael-kerjean/filestash/server/pkg/utils"
	local "github.com/mickael-kerjean/filestash/server/plugin/plg_backend_local"
)

// Record paths without performing any operations on the host.
type recordingBackend struct {
	kernel.Nothing
	from, to string
}

func (b *recordingBackend) Ls(p string) ([]os.FileInfo, error) {
	b.from = p
	return nil, nil
}

func (b *recordingBackend) Mv(from, to string) error {
	b.from, b.to = from, to
	return nil
}

func TestDriveBackend(t *testing.T) {
	for _, tc := range []struct{ path, root string }{
		{"/mapped/", "/mapped/"}, {"/mapped", "/mapped/"}, {"", "/"},
	} {
		raw := &recordingBackend{}
		app := &core.App{Backend: raw, Session: map[string]string{"path": tc.path}}
		b := newDriveBackend(app)
		if _, err := b.Ls("/"); err != nil || raw.from != tc.root || app.Session["path"] != tc.path {
			t.Fatalf("incorrect storage root for %q", tc.path)
		}
		if err := b.Mv("folder/a", "/b"); err != nil || raw.from != tc.root+"folder/a" || raw.to != tc.root+"b" {
			t.Fatal("both move paths must be relative to the storage mapping")
		}
		for _, p := range []string{"/", "/folder/../"} {
			if b.Mv(p, "/b") == nil || b.Mv("/b", p) == nil {
				t.Fatal("must reject moves of the root")
			}
		}
		if tc.root != "/" && (b.Mv("/../other", "/b") == nil || b.Mv("/b", "/../other") == nil) {
			t.Fatal("must reject moves outside the mapping")
		}
	}
}

func TestMovePreservesDestination(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"a", "b"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	b := newDriveBackend(&core.App{Backend: &local.Local{}, Session: map[string]string{"path": dir}})
	if err := b.Mv("/a", "/b"); err != utils.ErrConflict {
		t.Fatalf("expected conflict, got %v", err)
	}
}

func TestInterruptedSave(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file")
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	b := newDriveBackend(&core.App{Context: t.Context(), Backend: &local.Local{}, Session: map[string]string{"path": dir}})
	input := io.MultiReader(strings.NewReader("partial"), iotest.ErrReader(io.ErrUnexpectedEOF))
	if err := b.Save("/file", input); err != io.ErrUnexpectedEOF {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(dir)
	if content, err := os.ReadFile(path); err != nil || string(content) != "original" || len(entries) != 1 {
		t.Fatal("interrupted MCP save damaged the original or left a partial file")
	}
}
