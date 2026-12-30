package utils

import (
	"strings"

	"golang.org/x/sys/unix"
)

// RemoveOne uses the same symlink checks as SafeOsRemoveAll. The kernel
// checks the object type and directory emptiness at the time of removal.
func RemoveOne(path string) error {
	if safePath(path) != nil {
		return ErrFilesystemError
	}
	flags := 0
	if strings.HasSuffix(path, "/") {
		flags = unix.AT_REMOVEDIR
	}
	err := unix.Unlinkat(unix.AT_FDCWD, path, flags)
	if err == unix.ENOTEMPTY {
		return ErrConflict
	}
	return processError(err)
}
