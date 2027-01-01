package utils

import "golang.org/x/sys/unix"

func RenameNoReplace(from, to string) error {
	// Use the same symlink checks as SafeOsRename.
	if safePath(from) != nil || safePath(to) != nil {
		return ErrFilesystemError
	}
	err := unix.Renameat2(unix.AT_FDCWD, from, unix.AT_FDCWD, to, unix.RENAME_NOREPLACE)
	switch err {
	case unix.EXDEV:
		return NewError("Move requires both folders to be on the same filesystem", 409)
	case unix.EEXIST:
		return ErrConflict
	case unix.ENOENT:
		return ErrNotFound
	case unix.EACCES, unix.EPERM:
		return ErrPermissionDenied
	default:
		return err
	}
}
