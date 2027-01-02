package plg_backend_local

import (
	"context"
	"crypto/rand"
	"io"
	"os"
	"path/filepath"

	. "github.com/mickael-kerjean/filestash/server/common"
)

// Stage in the destination directory so a failed read, cancellation or full
// disk leaves the original intact.
func (b Local) SaveAtomic(ctx context.Context, path string, src io.Reader, newOnly bool) (err error) {
	if IsDirectory(path) {
		return ErrNotValid
	}
	// Upload-only shares must still use RenameNoReplace if another writer
	// creates the file after FileSave's directory check.
	var old os.FileInfo
	if !newOnly {
		old, err = b.Stat(path)
		if err != nil && err != ErrNotFound {
			return err
		}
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
	if err = ctx.Err(); err != nil {
		return err
	}
	if old == nil {
		return b.Mv(tmp, path)
	}
	current, err := b.Stat(path)
	if err != nil || !os.SameFile(old, current) || !old.ModTime().Equal(current.ModTime()) ||
		old.Size() != current.Size() || old.Mode() != current.Mode() {
		return ErrConflict
	}
	return SafeOsRename(tmp, path)
}
