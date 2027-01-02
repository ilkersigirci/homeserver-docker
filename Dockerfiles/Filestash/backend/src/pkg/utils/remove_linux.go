package utils

import "golang.org/x/sys/unix"

// RemoveOne uses the same symlink checks as SafeOsRemoveAll. The kernel
// checks the object type and directory emptiness at the time of removal.
func RemoveOne(path string) error {
	if safePath(path) != nil {
		return ErrFilesystemError
	}
	flags := 0
	if IsDirectory(path) {
		flags = unix.AT_REMOVEDIR
	}
	err := unix.Unlinkat(unix.AT_FDCWD, path, flags)
	if err == unix.ENOTEMPTY {
		return ErrConflict
	}
	return err
}
