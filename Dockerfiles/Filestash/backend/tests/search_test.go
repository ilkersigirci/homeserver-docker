package plg_search_local

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	. "github.com/mickael-kerjean/filestash/server/common"
	"golang.org/x/sys/unix"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func fixture(t *testing.T) *volume {
	t.Helper()
	v := &volume{name: "jet/media", root: t.TempDir()}
	var st unix.Statx_t
	check(t, unix.Statx(unix.AT_FDCWD, v.root, 0, unix.STATX_MNT_ID, &st))
	v.mountID = st.Mnt_id
	check(t, v.open(t.TempDir()))
	t.Cleanup(func() { v.db.Close() })
	return v
}

func expect(t *testing.T, v *volume, scope, query string, names ...string) {
	t.Helper()
	rows, next, err := page(t.Context(), []*volume{v}, v.root+"/"+scope, query, "", false)
	check(t, err)
	var got []string
	for _, row := range rows {
		got = append(got, row.Name())
	}
	if next != "" || !reflect.DeepEqual(got, names) {
		t.Fatalf("scope=%q query=%q names=%q want=%q", scope, query, got, names)
	}
}

func TestMounts(t *testing.T) {
	mounts := `7 3 0:1 / /mnt/jet/media rw - zfs jet/media rw
8 3 0:2 / /mnt/tank/media rw - zfs tank/media rw
9 3 0:3 / /mnt/tank/services rw - zfs tank/services rw
10 3 0:4 /folder /mnt/tank/sub rw - zfs tank/sub rw
11 3 0:5 / /mnt/tank/other rw - zfs tank/other@snapshot rw`
	got := datasets(mounts, "jet/media,tank/media,../oops", "tank/media,tank/services,tank/sub,tank/other")
	if len(got) != 4 || got[0].mountID != 8 || !got[0].deferred || got[1].mountID != 0 || got[2].mountID != 0 || got[3].mountID != 7 || got[3].deferred {
		t.Fatal(got)
	}
	if datasets(mounts, ".", "")[0].mountID != 0 {
		t.Fatal("accepted nested fixture mounts")
	}
}

func TestSearch(t *testing.T) {
	v := fixture(t)
	b, err := v.begin(t.Context(), true)
	check(t, err)
	for _, rel := range []string{"other/my-report.pdf", "a/Reports", "a/REPORT", "a/.report", "a/İstanbul #1 & Ü.txt", "ab/report.txt", `a/bad" OR *.jpg`, "a/東京駅.png", "a/zoo", "a/z🚀", "a/film.2025.1080p.mkv"} {
		check(t, b.save(rel, rel == "a/Reports", 17, 123))
	}
	_, err = b.finish()
	check(t, err)
	expect(t, v, "", "report", "REPORT", "report.txt", "Reports", "my-report.pdf", ".report")
	expect(t, v, "a/", "re", "REPORT", "Reports")
	expect(t, v, "a/", "type:folder rep", "Reports")
	expect(t, v, "a/", "ext:txt", "İstanbul #1 & Ü.txt")
	expect(t, v, "", "istanbul #1 & u\u0308.txt", "İstanbul #1 & Ü.txt")
	expect(t, v, "", `ad" OR *`, `bad" OR *.jpg`)
	expect(t, v, "", "東京駅", "東京駅.png")
	expect(t, v, "", "z", "zoo", "z🚀")
	expect(t, v, "", "1080p film type:file", "film.2025.1080p.mkv")
	expect(t, v, "", "*")
	expect(t, v, "", "")
	expect(t, v, "a/", "report ext:pdf")
	b, err = v.begin(t.Context(), true)
	check(t, err)
	check(t, b.save("a/new", false, 5, 6))
	expect(t, v, "a/", "new")
	check(t, b.tx.Rollback())
	expect(t, v, "", "my-re", "my-report.pdf")
}

func TestHiddenComponents(t *testing.T) {
	v := fixture(t)
	b, err := v.begin(t.Context(), true)
	check(t, err)
	for _, name := range []string{"a/notes", "a/.notes", ".old/notes", "a/.old/notes"} {
		check(t, b.save(name, false, 1, 1))
	}
	_, err = b.finish()
	check(t, err)
	for scope, want := range map[string]string{"": "a/notes", "a/": "a/notes", "a/.old/": "a/.old/notes"} {
		rows, _, err := page(t.Context(), []*volume{v}, v.root+"/"+scope, "otes", "", true)
		check(t, err)
		if len(rows) != 1 || rows[0].Path() != v.root+"/"+want {
			t.Fatalf("unexpected visible results in %q: %v", scope, rows)
		}
	}
}

func TestFilteredPages(t *testing.T) {
	v := fixture(t)
	b, err := v.begin(t.Context(), true)
	check(t, err)
	for i := 0; i < 60; i++ {
		for _, name := range []string{"keep/photo.pdf", "skip/photo.pdf", "keep/photo.jpg", "keep/photos"} {
			dir, file, _ := strings.Cut(name, "/")
			check(t, b.save(fmt.Sprintf("%s/%d/%s", dir, i, file), file == "photos", 1, 1))
		}
	}
	_, err = b.finish()
	check(t, err)
	for _, q := range []string{"hot ext:pdf", "pho type:folder", "hot type:folder"} {
		seen := map[string]bool{}
		cursor := ""
		for _, size := range []int{50, 10} {
			files, next, err := page(t.Context(), []*volume{v}, v.root+"/keep/", q, cursor, false)
			check(t, err)
			if len(files) != size || (next == "") != (size == 10) {
				t.Fatalf("query %q: got %d rows, next=%q", q, len(files), next)
			}
			for _, f := range files {
				if !strings.HasPrefix(f.Path(), v.root+"/keep/") || seen[f.Path()] || f.IsDir() != strings.Contains(q, "type:folder") {
					t.Fatalf("query %q: unexpected result %q", q, f.Path())
				}
				seen[f.Path()] = true
			}
			cursor = next
		}
	}
}

func TestPagesAndAuthorization(t *testing.T) {
	e := &engine{volumes: []*volume{fixture(t), fixture(t)}}
	for i, v := range e.volumes {
		v.root = fmt.Sprintf("/mnt/jet/d%d", i)
		b, err := v.begin(t.Context(), true)
		check(t, err)
		for j := 0; j < 61; j++ {
			for _, name := range []string{"jpg", "jpg100", "image.jpg"} {
				check(t, b.save(fmt.Sprintf("%d/%s", j, name), false, 99, 100))
			}
		}
		_, err = b.finish()
		check(t, err)
	}
	app := App{Session: map[string]string{"type": "local", "path": localRoot}}
	seen := map[string]bool{}
	cursor := ""
	for {
		req := httptest.NewRequest("GET", "/?cursor="+cursor, nil)
		res := httptest.NewRecorder()
		rows, err := e.QueryPage(app, localRoot, "jpg", req, res)
		check(t, err)
		if len(rows) > pageSize {
			t.Fatal("unbounded")
		}
		for _, row := range rows {
			if seen[row.Path()] {
				t.Fatal(row.Path())
			}
			seen[row.Path()] = true
		}
		cursor = res.Header().Get("X-Search-Next")
		if cursor == "" {
			break
		}
	}
	if len(seen) != 366 {
		t.Fatal(len(seen))
	}
	for _, base := range []string{"/mnt/jet/services/", "/mnt/jet/d0/0x/"} {
		rows, err := e.Query(app, base, "jpg")
		check(t, err)
		if len(rows) != 0 {
			t.Fatal("out of scope")
		}
	}
	if _, err := e.QueryPage(app, localRoot, "jpg", httptest.NewRequest("GET", "/?cursor=bad", nil), httptest.NewRecorder()); err == nil {
		t.Fatal("invalid cursor")
	}
	res := httptest.NewRecorder()
	_, err := e.QueryPage(app, "/mnt/tank/services/", "x", httptest.NewRequest("GET", "/", nil), res)
	check(t, err)
	if !strings.Contains(res.Header().Get("X-Search-Index"), "excluded") {
		t.Fatal("scope without an index")
	}
	app.Share.Id = "link"
	if _, err := e.Query(app, localRoot, "jpg"); err != ErrPermissionDenied {
		t.Fatal(err)
	}
	app.Share.Id = ""
	app.Session["path"] = "/mnt/jet/"
	if _, err := e.Query(app, localRoot, "jpg"); err != ErrPermissionDenied {
		t.Fatal(err)
	}
}

func TestScanAndEvents(t *testing.T) {
	v := fixture(t)
	at := func(s string) string { return filepath.Join(v.root, s) }
	for _, dir := range []string{".zfs", ".cache", "node_modules", "old"} {
		check(t, os.Mkdir(at(dir), 0700))
		check(t, os.WriteFile(at(dir+"/needle.txt"), []byte("documents"), 0600))
	}
	check(t, os.Symlink(at("old"), at("needle-link")))
	check(t, unix.Mkfifo(at("needle-fifo"), 0600))
	fd, err := unix.InotifyInit1(unix.IN_NONBLOCK | unix.IN_CLOEXEC)
	check(t, err)
	defer unix.Close(fd)
	w := &watcher{fd: fd, dirs: map[int]string{}}
	refresh := func() {
		changes, err := w.changes(make([]byte, 65536))
		check(t, err)
		if len(changes) == 0 {
			t.Fatal("no event")
		}
		check(t, v.update(t.Context(), w, changes))
	}
	check(t, v.update(t.Context(), w, nil))
	expect(t, v, "", "needle", "needle.txt")
	expect(t, v, "", "documents")
	check(t, os.Rename(at("old"), at("moved")))
	refresh()
	expect(t, v, "old/", "needle")
	expect(t, v, "moved/", "needle", "needle.txt")
	check(t, os.Remove(at("moved/needle.txt")))
	check(t, os.WriteFile(at("moved/notes.md"), nil, 0600))
	refresh()
	expect(t, v, "", "eed")
	expect(t, v, "", "otes", "notes.md")
	check(t, os.RemoveAll(at("moved")))
	check(t, v.update(t.Context(), w, nil))
	expect(t, v, "", "otes")
	v.mountID++
	if err := v.update(context.Background(), w, nil); err == nil {
		t.Fatal("unexpected mount accepted")
	}
}

func startWorker(t *testing.T, v *volume) {
	v.passes = make(chan chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	finished := make(chan struct{})
	go func() { defer close(finished); v.run(ctx) }()
	t.Cleanup(func() { cancel(); <-finished })
}

func TestRemovedDuringRead(t *testing.T) {
	v := fixture(t)
	dir := filepath.Join(v.root, "removed")
	check(t, os.Mkdir(dir, 0700))
	fd, err := openDirectory(unix.AT_FDCWD, dir)
	check(t, err)
	defer unix.Close(fd)
	check(t, os.Remove(dir))
	b, err := v.begin(t.Context(), true)
	check(t, err)
	defer b.tx.Rollback()
	check(t, b.save("unrelated", false, 1, 1))
	check(t, b.save("removed", true, 1, 1))
	check(t, b.save("removed/file", false, 1, 1))
	s := scan{b, &watcher{fd: -1, failure: unix.ENOSPC}}
	check(t, s.walk(fd, "removed"))
	if err := s.walk(fd, ""); !errors.Is(err, unix.ENOENT) {
		t.Fatalf("expected a missing root to abort, got %v", err)
	}
	_, err = b.finish()
	check(t, err)
	expect(t, v, "", "unrelated", "unrelated")
	expect(t, v, "", "removed")
	expect(t, v, "", "file")
}

// An absent deferred source remains searchable across automatic passes.
// Only an explicit current request may attempt to open it.
func TestDeferredIndex(t *testing.T) {
	v := fixture(t)
	v.deferred = true
	b, err := v.begin(t.Context(), true)
	check(t, err)
	check(t, b.save("saved.jpg", false, 42, 1))
	scanned, err := b.finish()
	check(t, err)
	v.mark("cached", scanned)
	check(t, os.Remove(v.root))
	startWorker(t, v)
	e := engine{volumes: []*volume{v}}
	e.reconcile(t.Context(), time.Time{})
	if v.status.Load().State != "cached" {
		t.Fatal("unsolicited deferred scan")
	}
	requested := time.Now().Add(-time.Hour)
	e.reconcile(t.Context(), requested)
	if v.status.Load().State != "cached" {
		t.Fatal("expired duplicate request hid a newer scan")
	}
	v.mark("cached", requested.Unix()-1)
	e.reconcile(t.Context(), requested)
	if v.status.Load().State != "missed" {
		t.Fatal("expired request")
	}
	expect(t, v, "", "aved", "saved.jpg")
	e.reconcile(t.Context(), time.Now())
	if v.status.Load().State != "stale" {
		t.Fatal("missing source overwrote the saved index")
	}
	expect(t, v, "", "aved", "saved.jpg")
}

func TestRefreshGroup(t *testing.T) {
	first, second, ssd := fixture(t), fixture(t), fixture(t)
	first.deferred, second.deferred = true, true
	e := engine{volumes: []*volume{first, second, ssd}}
	for _, v := range e.volumes {
		check(t, os.WriteFile(filepath.Join(v.root, "sample"), nil, 0600))
		startWorker(t, v)
	}
	e.reconcile(t.Context(), time.Time{})
	expect(t, first, "", "sample")
	expect(t, second, "", "sample")
	expect(t, ssd, "", "sample", "sample")
	ssd.mark("stale", time.Now().Unix())
	e.reconcile(t.Context(), time.Time{})
	if ssd.status.Load().State != "watching" {
		t.Fatal("automatic recovery failed")
	}
	e.reconcile(t.Context(), time.Now())
	for _, v := range e.volumes {
		expect(t, v, "", "sample", "sample")
		if v.status.Load().State != "watching" {
			t.Fatal("incomplete group")
		}
	}
}

func TestWatchFailureKeepsSnapshot(t *testing.T) {
	v := fixture(t)
	check(t, os.WriteFile(filepath.Join(v.root, "sample"), nil, 0600))
	for _, failure := range []error{unix.ENOSPC, nil} {
		// Also exercise an actual failed InotifyAddWatch with a bad descriptor.
		w := &watcher{fd: -1, failure: failure}
		check(t, v.update(t.Context(), w, nil))
		if v.status.Load().State != "unwatched" || w.failure == nil {
			t.Fatal("watch failure hidden")
		}
		expect(t, v, "", "sample", "sample")
	}
}

func TestDirectoryEvents(t *testing.T) {
	v := fixture(t)
	dir := filepath.Join(v.root, "album")
	check(t, os.Mkdir(dir, 0700))
	fd, err := unix.InotifyInit1(unix.IN_NONBLOCK | unix.IN_CLOEXEC)
	check(t, err)
	defer unix.Close(fd)
	w := &watcher{fd: fd, dirs: map[int]string{}}
	check(t, v.update(t.Context(), w, nil))
	check(t, os.Chmod(dir, 0750))
	dirty, err := w.changes(make([]byte, 65536))
	check(t, err)
	if !reflect.DeepEqual(dirty, map[string]bool{"album": false}) {
		t.Fatal(dirty)
	}
	check(t, v.update(t.Context(), w, dirty))
	if w.count != 2 {
		t.Fatal("chmod re-walked the directory")
	}
	check(t, os.WriteFile(filepath.Join(dir, "photo.jpg"), nil, 0600))
	check(t, os.Rename(dir, dir+"2"))
	dirty, err = w.changes(make([]byte, 65536))
	check(t, err)
	if !reflect.DeepEqual(dirty, map[string]bool{"album": true, "album2": true}) {
		t.Fatal(dirty)
	}
	check(t, v.update(t.Context(), w, dirty))
	expect(t, v, "album2/", "photo", "photo.jpg")
}

func TestNewlyReadableDirectory(t *testing.T) {
	v := fixture(t)
	fd, err := unix.InotifyInit1(unix.IN_NONBLOCK | unix.IN_CLOEXEC)
	check(t, err)
	defer unix.Close(fd)
	w := &watcher{fd: fd, dirs: map[int]string{}}
	dir := filepath.Join(v.root, "album")
	check(t, os.Mkdir(dir, 0700))
	check(t, os.WriteFile(filepath.Join(dir, "photo.jpg"), nil, 0600))
	// Model a skipped subtree without depending on the test runner's UID.
	check(t, v.update(t.Context(), w, map[string]bool{"album": false}))
	expect(t, v, "", "photo", "photo.jpg")
	check(t, os.WriteFile(filepath.Join(dir, "new.jpg"), nil, 0600))
	dirty, err := w.changes(make([]byte, 65536))
	check(t, err)
	if _, ok := dirty["album/new.jpg"]; !ok {
		t.Fatal("newly readable directory has no watch")
	}
}

// Run explicitly with -bench BenchmarkNames -benchtime 100x. This models
// 40 TB of 20 MB files, without allocating payloads or mounting the NAS.
func BenchmarkNames(b *testing.B) {
	v := &volume{name: "tank/media", root: "/mnt/tank/media"}
	if err := v.open(b.TempDir()); err != nil {
		b.Fatal(err)
	}
	defer v.db.Close()
	start := time.Now()
	write, err := v.begin(b.Context(), true)
	if err != nil {
		b.Fatal(err)
	}
	for i := 0; i < 2_000_000; i++ {
		ext := "jpg"
		if i%10 == 0 {
			ext = "pdf"
		}
		name := fmt.Sprintf("album-%04d/IMG_%08d.%s", i/1000, i, ext)
		if err := write.save(name, false, 20_000_000, 1); err != nil {
			b.Fatal(err)
		}
	}
	if _, err := write.finish(); err != nil {
		b.Fatal(err)
	}
	var bytes int64
	if err := v.db.QueryRow("SELECT page_count*page_size FROM pragma_page_count, pragma_page_size").Scan(&bytes); err != nil {
		b.Fatal(err)
	}
	b.Logf("metadata import %v, database %d bytes", time.Since(start), bytes)
	for _, tc := range []struct {
		scope, term string
		want        int
	}{
		{"", "IMG_01234567.jpg", 1},
		{"", "jpg", 50},
		{"album-1999/", "pdf", 50},
		{"", "missing", 0},
	} {
		b.Run(tc.term, func(b *testing.B) {
			for b.Loop() {
				files, _, err := page(b.Context(), []*volume{v}, v.root+"/"+tc.scope, tc.term, "", false)
				if err != nil || len(files) != tc.want {
					b.Fatalf("got %d hits, err=%v", len(files), err)
				}
			}
		})
	}
}
