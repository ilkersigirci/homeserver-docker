package plg_search_local

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"path"
	"strconv"
	"time"

	. "github.com/mickael-kerjean/filestash/server/common"
	"golang.org/x/sys/unix"
)

type watcher struct {
	fd      int
	dirs    map[int]string
	failure error
	count   int
}

func (w *watcher) add(fd int, rel string) {
	w.count++
	if w.failure != nil {
		return
	}
	// Watch before listing, including changes from SFTP and SMB.
	const mask = unix.IN_CREATE | unix.IN_CLOSE_WRITE | unix.IN_DELETE | unix.IN_ATTRIB |
		unix.IN_MOVED_FROM | unix.IN_MOVED_TO | unix.IN_MOVE_SELF | unix.IN_DELETE_SELF | unix.IN_ONLYDIR
	id, err := unix.InotifyAddWatch(w.fd, "/proc/self/fd/"+strconv.Itoa(fd), mask)
	if err != nil {
		// Even an exhausted host watch quota must leave a usable snapshot.
		w.failure = err
		return
	}
	w.dirs[id] = rel
}

// A watch follows its inode on rename, even outside the dataset. Discard
// old mappings before installing any watches on incoming directory trees.
func (w *watcher) forget(changes map[string]bool) {
	for _, dir := range changes {
		if !dir {
			continue
		}
		// One pass even for a burst of thousands of directory moves.
		for id, rel := range w.dirs {
			for rel != "" && rel != "." {
				if changes[rel] {
					unix.InotifyRmWatch(w.fd, uint32(id))
					delete(w.dirs, id)
					break
				}
				rel = path.Dir(rel)
			}
		}
		break
	}
}

func (w *watcher) changes(buf []byte) (map[string]bool, error) {
	dirty := make(map[string]bool)
	for len(dirty) < 2048 {
		n, err := unix.Read(w.fd, buf)
		if err == unix.EAGAIN {
			break
		}
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return nil, err
		}
		for data := buf[:n]; len(data) >= unix.SizeofInotifyEvent; {
			id := int(binary.NativeEndian.Uint32(data))
			mask := binary.NativeEndian.Uint32(data[4:])
			end := unix.SizeofInotifyEvent + int(binary.NativeEndian.Uint32(data[12:]))
			name := string(bytes.TrimRight(data[unix.SizeofInotifyEvent:end], "\x00"))
			data = data[end:]
			if mask&(unix.IN_Q_OVERFLOW|unix.IN_UNMOUNT) != 0 {
				return nil, unix.EOVERFLOW
			}
			parent, ok := w.dirs[id]
			if !ok {
				continue
			}
			if mask&unix.IN_IGNORED != 0 {
				delete(w.dirs, id)
			}
			if name == "" {
				if parent == "" && mask&(unix.IN_MOVE_SELF|unix.IN_DELETE_SELF|unix.IN_IGNORED) != 0 {
					return nil, unix.ESTALE
				}
				continue
			}
			if excluded(name) {
				continue
			}
			rel := path.Join(parent, name)
			const structure = unix.IN_CREATE | unix.IN_DELETE | unix.IN_MOVED_FROM | unix.IN_MOVED_TO
			dirty[rel] = dirty[rel] || (mask&unix.IN_ISDIR != 0 && mask&structure != 0)
		}
	}
	// A moved or newly created directory covers its descendants.
	for rel := range dirty {
		for parent := path.Dir(rel); parent != "."; parent = path.Dir(parent) {
			if dirty[parent] {
				delete(dirty, rel)
				break
			}
		}
	}
	return dirty, nil
}

// nil changes requests an authoritative pass. An empty event queue never
// opens a dataset. No filesystem access is performed by a search request.
func (v *volume) update(ctx context.Context, w *watcher, changes map[string]bool) error {
	start := time.Now()
	root, err := v.openRoot(changes == nil)
	if err != nil {
		return err
	}
	defer root.Close()
	b, err := v.begin(ctx, changes == nil)
	if err != nil {
		return err
	}
	defer b.tx.Rollback()
	s := scan{b, w}
	if changes == nil {
		if err = s.walk(root, ""); err != nil {
			return err
		}
	} else {
		w.forget(changes)
		for rel, dir := range changes {
			if dir {
				if err = b.erase(rel); err != nil {
					return err
				}
			}
		}
		for rel, tree := range changes {
			if err = s.visit(int(root.Fd()), rel, rel, tree); err != nil {
				return err
			}
		}
	}
	scanned, err := b.finish()
	if err != nil {
		return err
	}
	if scanned != 0 {
		// The initial import can leave a journal as large as the entire index.
		var busy, logPages, done int
		if err := v.db.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &logPages, &done); err != nil || busy != 0 {
			Log.Warning("search: checkpoint deferred dataset=%s", v.name)
		}
		v.mark("watching", scanned)
		Log.Info("search: dataset=%s entries=%d skipped=%d elapsed=%s", v.name, b.count, b.skipped, time.Since(start))
	}
	if b.skipped > 0 {
		v.mark("partial", v.status.Load().Scanned)
	}
	if w.failure != nil {
		v.mark("unwatched", v.status.Load().Scanned)
		Log.Warning("search: dataset=%s directories=%d watch failed: %s", v.name, w.count, w.failure)
	}
	return nil
}

func (v *volume) run(ctx context.Context) {
	defer v.db.Close()
	var w *watcher
	var events <-chan time.Time
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	buf := make([]byte, 65536)
	disarm := func() {
		if w != nil && w.fd >= 0 {
			unix.Close(w.fd)
		}
		w = nil
		events = nil
	}
	defer disarm()
	for {
		var done chan struct{}
		var err error
		select {
		case <-ctx.Done():
			return
		case done = <-v.passes:
			disarm()
			v.mark("scanning", v.status.Load().Scanned)
			fd, failure := unix.InotifyInit1(unix.IN_NONBLOCK | unix.IN_CLOEXEC)
			w = &watcher{fd: fd, failure: failure, dirs: map[int]string{}}
			err = v.update(ctx, w, nil)
			events = tick.C
		case <-events:
			var changes map[string]bool
			changes, err = w.changes(buf)
			if err == nil && len(changes) > 0 {
				err = v.update(ctx, w, changes)
			}
		}
		if err != nil || w.failure != nil {
			disarm()
		}
		if err != nil && !errors.Is(err, context.Canceled) {
			v.mark("stale", v.status.Load().Scanned)
			Log.Warning("search: will retry dataset=%s error=%s", v.name, err)
		}
		if done != nil {
			close(done)
		}
	}
}
