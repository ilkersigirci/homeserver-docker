package plg_search_local

import (
	"errors"
	"io"
	"os"
	"path"
	"strings"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

func excluded(name string) bool {
	// SaveAtomic publishes a separate event for the completed destination.
	if strings.HasPrefix(name, ".filestash-") && strings.HasSuffix(name, ".part") {
		return true
	}
	switch name {
	case ".zfs", ".git", ".npm", ".cache", "node_modules", "bower_components":
		return true
	}
	return !utf8.ValidString(name)
}

// Non-owners without CAP_FOWNER must rely on the dataset mount's noatime.
func openDirectory(parent int, name string) (int, error) {
	how := unix.OpenHow{Flags: unix.O_DIRECTORY | unix.O_RDONLY | unix.O_CLOEXEC | unix.O_NOATIME, Resolve: unix.RESOLVE_NO_SYMLINKS}
	fd, err := unix.Openat2(parent, name, &how)
	if err == unix.EPERM {
		how.Flags &^= unix.O_NOATIME
		return unix.Openat2(parent, name, &how)
	}
	return fd, err
}

func (v *volume) openRoot(full bool) (int, error) {
	fd, err := openDirectory(unix.AT_FDCWD, v.root)
	if err != nil {
		return -1, err
	}
	var st unix.Statx_t
	err = unix.Statx(fd, "", unix.AT_EMPTY_PATH, unix.STATX_MNT_ID, &st)
	if err == nil && st.Mnt_id != v.mountID {
		var mounts []byte
		if mounts, err = os.ReadFile("/proc/self/mountinfo"); err == nil {
			err = v.remount(string(mounts), st.Mnt_id, full)
		}
	}
	if err != nil {
		unix.Close(fd)
		return -1, err
	}
	return fd, nil
}

// A watch follows the old inode. Only a full scan can switch to a
// remounted dataset and install a complete new set of watches.
func (v *volume) remount(mounts string, id uint64, full bool) error {
	if !full || id == 0 || v.findMount(mounts) != id {
		return unix.ESTALE
	}
	v.mountID = id
	return nil
}

type scan struct {
	*batch
	w *watcher
}

func (s scan) walk(fd int, rel string) error {
	s.w.add(fd, rel)
	// Readdirnames streams large directories and never follows an entry.
	// The caller owns fd, so the os.File takes a separate descriptor.
	dup, err := unix.FcntlInt(uintptr(fd), unix.F_DUPFD_CLOEXEC, 0)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(dup), rel)
	defer f.Close()
	for {
		names, err := f.Readdirnames(256)
		if err == io.EOF {
			return nil
		}
		// Linux returns ENOENT if rmdir wins between open and getdents.
		// Drop just that subtree. Losing the mount root must still abort.
		if rel != "" && errors.Is(err, unix.ENOENT) {
			return s.erase(rel, true)
		}
		if err != nil {
			return err
		}
		for _, name := range names {
			if excluded(name) {
				continue
			}
			if err := s.visit(fd, name, path.Join(rel, name), true); err != nil {
				return err
			}
		}
	}
}

const resolve = unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_XDEV

// O_PATH also handles FIFOs and devices without opening them for I/O. Reopen
// directories through the pinned descriptor so a rename cannot swap in a link.
func (s scan) visit(parent int, name, rel string, recurse bool) error {
	fd, err := unix.Openat2(parent, name, &unix.OpenHow{Flags: unix.O_PATH | unix.O_CLOEXEC, Resolve: resolve})
	if err != nil {
		return s.skip(err, rel)
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if err = unix.Fstat(fd, &st); err != nil {
		return err
	}
	dir := st.Mode&unix.S_IFMT == unix.S_IFDIR
	if dir {
		child, err := openDirectory(fd, ".")
		if err != nil {
			return s.skip(err, rel)
		}
		defer unix.Close(child)
		if !recurse {
			// A chmod can make a previously skipped directory readable.
			// Only that case needs a walk and new watches.
			err = s.tx.QueryRow("SELECT NOT EXISTS(SELECT 1 FROM names WHERE path=? AND dir=1)", rel).Scan(&recurse)
			if err != nil {
				return err
			}
		}
		if err = s.save(rel, true, st.Size, int64(st.Mtim.Sec)); err != nil || !recurse {
			return err
		}
		return s.walk(child, rel)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		return s.skip(unix.EXDEV, rel)
	}
	return s.save(rel, false, st.Size, int64(st.Mtim.Sec))
}

func (s scan) skip(err error, rel string) error {
	switch {
	case errors.Is(err, unix.EACCES), errors.Is(err, unix.EPERM):
		s.skipped++
	case errors.Is(err, unix.ELOOP), errors.Is(err, unix.EXDEV), errors.Is(err, unix.ENOENT), errors.Is(err, unix.ENOTDIR):
	default:
		return err
	}
	if s.retain == nil {
		return s.erase(rel, true)
	}
	return nil
}
