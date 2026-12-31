package plg_handler_mcp

import (
	"os"
	"testing"

	"github.com/mickael-kerjean/filestash/server/pkg/core"
	"github.com/mickael-kerjean/filestash/server/pkg/kernel"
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
