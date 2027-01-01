package files

import (
	"context"
	"io"

	. "github.com/mickael-kerjean/filestash/server/pkg/core"
	"github.com/mickael-kerjean/filestash/server/pkg/permissions"
)

// User moves must not replace a local file. A save still uses Backend.Mv.
func Move(backend IBackend, from, to string) error {
	if b, ok := backend.(interface{ MvNoReplace(string, string) error }); ok {
		return b.MvNoReplace(from, to)
	}
	return backend.Mv(from, to)
}

// Let local storage commit a completed upload after FileSave checks access.
// Remote backends keep their native streaming implementation.
func Save(app *App, path string, src io.Reader) error {
	if b, ok := app.Backend.(interface {
		SaveAtomic(context.Context, string, io.Reader, bool) error
	}); ok {
		return b.SaveAtomic(app.Context, path, src, !permissions.CanEdit(app))
	}
	return app.Backend.Save(path, src)
}
