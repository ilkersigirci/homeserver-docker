package plg_handler_mcp

import (
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	virtualfs "github.com/mickael-kerjean/filestash/filestash-enterprise/plugins/plg_backend_virtualfs"
	"github.com/mickael-kerjean/filestash/server/pkg/config"
	"github.com/mickael-kerjean/filestash/server/pkg/core"
	"github.com/mickael-kerjean/filestash/server/pkg/kernel"
	"github.com/mickael-kerjean/filestash/server/pkg/utils"
	_ "github.com/mickael-kerjean/filestash/server/plugin/plg_backend_local"
	"github.com/mickael-kerjean/filestash/server/plugin/plg_handler_mcp/types"
	"golang.org/x/crypto/bcrypt"
)

func TestMCPConsentRequiresVFS(t *testing.T) {
	for _, backend := range []string{"local", "s3", "samba", "gdrive", ""} {
		params := map[string]string{"type": backend}
		app := &core.App{Session: params, Authorization: "existing session"}
		w := httptest.NewRecorder()
		new(Server).CallbackHandler(app, w, httptest.NewRequest("GET", "/api/mcp", nil))
		if w.Code != 403 || isMCPStorage(params) {
			t.Fatalf("unexpected MCP access for %q", backend)
		}
	}
}

func TestMCPVirtualFolders(t *testing.T) {
	// Exercise Filestash's actual local driver and VFS with temporary files.
	hash, err := bcrypt.GenerateFromPassword([]byte("fixture"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	old := config.Config.Get("auth.admin").String()
	config.Config.Get("auth.admin").Set(string(hash))
	t.Cleanup(func() { config.Config.Get("auth.admin").Set(old) })
	root := t.TempDir()
	var specs strings.Builder
	for _, name := range []string{"one", "two"} {
		dir := filepath.Join(root, name)
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "file"), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&specs, "/%s/docs/ {\"type\":\"local\",\"path\":%q,\"password\":\"fixture\",\"writable\":\"true\"}\n", name, dir+"/")
	}
	if err := os.WriteFile(filepath.Join(root, "private"), []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	b, err := kernel.Backend.Get("virtualfs").Init(map[string]string{"specs": specs.String()}, &core.App{Context: t.Context()})
	if err != nil {
		t.Fatal(err)
	}
	if entries, err := b.Ls("/"); err != nil || len(entries) != 2 {
		t.Fatalf("unexpected root: %v, %v", entries, err)
	}
	for _, name := range []string{"one", "two"} {
		r, err := b.Cat("/" + name + "/docs/file")
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(r)
		r.Close()
		if err != nil || string(data) != name {
			t.Fatalf("wrong file for %s", name)
		}
	}
	for _, path := range []string{"/private", "/one/docs/../private", "/one/docs-other/file"} {
		if r, err := b.Cat(path); err == nil {
			r.Close()
			t.Fatalf("read outside mount: %s", path)
		}
	}
	const file = "/one/docs/file"
	if b.Mkdir("/one/docs/sub/") == nil || b.Touch(file) == nil || b.Mv(file, "/two/docs/x") == nil ||
		b.Save(file, strings.NewReader("modified")) == nil || b.Rm(file) == nil {
		t.Fatal("a virtual backend without a write grant must refuse mutations")
	}
	app := &core.App{Context: virtualfs.WithWriteAccess(t.Context(), true)}
	writer, err := kernel.Backend.Get("virtualfs").Init(map[string]string{"specs": specs.String()}, app)
	if err != nil {
		t.Fatal(err)
	}
	if writer.Touch(file) == nil || writer.Mv(file, "/one/docs/moved") == nil || writer.Rm(file) == nil {
		t.Fatal("write access must only enable mkdir and save")
	}
}

func TestToolErrorPrivacy(t *testing.T) {
	tool := &types.Tool{Name: "cat", Run: func(map[string]any, *types.UserSession) (*types.ToolResponse, error) {
		return nil, fmt.Errorf("private provider details: %w", utils.ErrNotFound)
	}}
	if _, err := runTool(&core.App{Context: t.Context()}, tool, nil, nil); err != utils.ErrFilesystemError {
		t.Fatalf("exposed provider error: %v", err)
	}
}
