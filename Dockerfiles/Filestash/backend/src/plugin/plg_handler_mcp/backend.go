// MCP calls storage directly. Apply the same session root as Drive to both
// tools and completions. Retire when the gateway scopes its own backend.
package plg_handler_mcp

import (
	"io"
	"os"

	"github.com/mickael-kerjean/filestash/server/pkg/core"
	"github.com/mickael-kerjean/filestash/server/pkg/files"
	"github.com/mickael-kerjean/filestash/server/pkg/kernel"
	"github.com/mickael-kerjean/filestash/server/pkg/utils"
)

type driveBackend struct {
	// Never pass unhandled methods through to raw storage.
	kernel.Nothing
	app *core.App
}

func newDriveBackend(app *core.App) driveBackend {
	// PathBuilder distinguishes a directory root from a single-file share.
	// Keep this normalization local to MCP, even for an implicit root.
	root := utils.EnforceDirectory(app.Session["path"])
	return driveBackend{app: &core.App{
		Context: app.Context,
		Backend: app.Backend,
		Session: map[string]string{"path": root},
	}}
}

func (b driveBackend) Ls(p string) ([]os.FileInfo, error) {
	name, err := kernel.PathBuilder(b.app, p)
	if err != nil {
		return nil, err
	}
	return b.app.Backend.Ls(name)
}

func (b driveBackend) Cat(p string) (io.ReadCloser, error) {
	name, err := kernel.PathBuilder(b.app, p)
	if err != nil {
		return nil, err
	}
	return b.app.Backend.Cat(name)
}

func (b driveBackend) target(p string) (string, error) {
	name, err := kernel.PathBuilder(b.app, p)
	if err != nil || name == b.app.Session["path"] {
		return "", utils.ErrPermissionDenied
	}
	return name, nil
}

func (b driveBackend) Mv(from, to string) error {
	src, err := b.target(from)
	if err != nil {
		return err
	}
	dst, err := b.target(to)
	if err != nil {
		return err
	}
	return files.Move(b.app.Backend, src, dst)
}

func (b driveBackend) change(p string, fn func(string) error) error {
	name, err := b.target(p)
	if err != nil {
		return err
	}
	return fn(name)
}

func (b driveBackend) Mkdir(p string) error { return b.change(p, b.app.Backend.Mkdir) }
func (b driveBackend) Touch(p string) error { return b.change(p, b.app.Backend.Touch) }
func (b driveBackend) Rm(p string) error    { return b.change(p, b.app.Backend.Rm) }

func (b driveBackend) Save(p string, r io.Reader) error {
	return b.change(p, func(name string) error { return files.Save(b.app, name, r) })
}
