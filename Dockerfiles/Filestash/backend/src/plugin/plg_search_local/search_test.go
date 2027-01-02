package plg_search_local

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	. "github.com/mickael-kerjean/filestash/server/common"
	"github.com/mickael-kerjean/filestash/server/middleware"
	"github.com/mickael-kerjean/filestash/server/pkg/files"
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
	return testVolume(t, "jet/media", t.TempDir(), t.TempDir())
}

func testVolume(t *testing.T, name, root, index string) *volume {
	t.Helper()
	v := &volume{name: name, root: root}
	var st unix.Statx_t
	check(t, unix.Statx(unix.AT_FDCWD, v.root, 0, unix.STATX_MNT_ID, &st))
	v.mountID = st.Mnt_id
	check(t, v.open(index))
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
	got := datasets("jet/media,tank/media,../oops", "tank/media,tank/services,tank/sub,tank/other")
	if len(got) != 4 || got[0].findMount(mounts) != 8 || !got[0].deferred || got[1].findMount(mounts) != 0 || got[2].findMount(mounts) != 0 || got[3].findMount(mounts) != 7 || got[3].deferred {
		t.Fatal(got)
	}
	if datasets(".", "")[0].findMount(mounts) != 0 {
		t.Fatal("accepted nested fixture mounts")
	}
	covered := mounts + "\n12 8 0:6 / /mnt/tank/media rw - zfs tank/services rw"
	if got[0].findMount(covered) != 0 {
		t.Fatal("accepted an overmounted dataset")
	}
	if got := datasets("tank/media,jet/services", ""); len(got) != 1 || got[0].name != "tank/media" || !got[0].deferred {
		t.Fatal("automatic list bypassed NAS safeguards")
	}
}

func TestLateMountAndIndex(t *testing.T) {
	e := engine{volumes: datasets("", "tank/media")}
	v := e.volumes[0]
	dir := t.TempDir()
	if v.openIndex("8 3 0:2 / /mnt/tank/media rw - zfs tank/services rw", dir) || v.db != nil {
		t.Fatal("published an index for the wrong mount")
	}
	const mount = "9 3 0:2 / /mnt/tank/media rw - zfs tank/media rw"
	file := filepath.Join(dir, "blocked")
	check(t, os.WriteFile(file, nil, 0600))
	if v.openIndex(mount, file) || v.status.Load().State != "unavailable" || v.retryAt.IsZero() {
		t.Fatal("missing retry for unavailable SSD index")
	}
	if !v.openIndex(mount, dir) {
		t.Fatal("did not recover after mount and index became available")
	}
	defer v.db.Close()
	if v.mountID != 9 || !v.retryAt.IsZero() || v.status.Load().State != "pending" {
		t.Fatal("late mount did not enter the normal deferred scan path")
	}
	const replacement = "10 3 0:2 / /mnt/tank/media rw - zfs tank/media rw"
	if !errors.Is(v.remount(replacement, 10, false), unix.ESTALE) || v.mountID != 9 {
		t.Fatal("carried watches across a remount")
	}
	if !errors.Is(v.remount(replacement, 11, true), unix.ESTALE) || v.mountID != 9 {
		t.Fatal("accepted an unverified mount ID")
	}
	check(t, v.remount(replacement, 10, true))
	if v.mountID != 10 {
		t.Fatal("full scan failed to adopt the verified remount")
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
	// A full page of exact hits needs no probes on later datasets.
	later := fixture(t)
	check(t, later.db.Close())
	rows, _, err := page(t.Context(), []*volume{v, later}, "/", "photo.pdf ext:pdf", "", false)
	check(t, err)
	if len(rows) != pageSize {
		t.Fatal("missing exact matches from the first dataset")
	}
}

func searchHTTP(t *testing.T, e *engine, query string, want int) ([]File, http.Header) {
	t.Helper()
	defer Hooks.Register.SearchEngine(Hooks.Get.SearchEngine())
	Hooks.Register.SearchEngine(e)
	req := httptest.NewRequest("GET", "/api/files/search?"+query, nil)
	res := httptest.NewRecorder()
	app := &App{Context: req.Context(), Session: map[string]string{"type": "local", "path": localRoot}}
	middleware.PluginInjector(files.FileSearch)(app, res, req)
	if res.Code != want {
		t.Fatalf("search %q: got %d, want %d", query, res.Code, want)
	}
	var response struct{ Results []File }
	check(t, json.Unmarshal(res.Body.Bytes(), &response))
	return response.Results, res.Header()
}

type remoteSearch struct{}

func (remoteSearch) Query(App, string, string) ([]IFile, error) { return nil, nil }

func TestRemoteSearch(t *testing.T) {
	e := &engine{remote: remoteSearch{}}
	app := App{Session: map[string]string{"type": "virtualfs"}}
	if _, err := e.Query(app, "/", "x"); err != ErrNotAllowed {
		t.Fatal("MCP preview fell back to a recursive walk")
	}
	app.Session["type"] = "s3"
	_, err := e.Query(app, "/", "x")
	check(t, err)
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
		rows, header := searchHTTP(t, e, "path=/&q=jpg&cursor="+cursor, 200)
		if len(rows) > pageSize {
			t.Fatal("unbounded")
		}
		for _, row := range rows {
			if !strings.HasPrefix(row.Path(), "/jet/") || seen[row.Path()] {
				t.Fatal(row.Path())
			}
			seen[row.Path()] = true
		}
		cursor = header.Get("X-Search-Next")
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
	searchHTTP(t, e, "path=/&q=jpg&cursor=bad", 400)
	searchHTTP(t, e, "path=/&q=jpg&share=test", ErrPermissionDenied.Status())
	_, header := searchHTTP(t, e, "path=/tank/services/&q=x", 200)
	if !strings.Contains(header.Get("X-Search-Index"), "excluded") {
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

func TestPageAcrossLateMount(t *testing.T) {
	late := datasets("", "tank/media")[0]
	ssd := fixture(t)
	ssd.root = "/mnt/jet/media"
	b, err := ssd.begin(t.Context(), true)
	check(t, err)
	for i := 0; i < pageSize+1; i++ {
		check(t, b.save(fmt.Sprintf("%d/movie.mkv", i), false, 1, 1))
	}
	_, err = b.finish()
	check(t, err)
	e := &engine{volumes: []*volume{late, ssd}}
	first, header := searchHTTP(t, e, "path=/&q=movie.mkv", 200)
	cursor := header.Get("X-Search-Next")
	if len(first) != pageSize || cursor == "" {
		t.Fatal("missing first page")
	}
	if !late.openIndex("9 3 0:2 / /mnt/tank/media rw - zfs tank/media rw", t.TempDir()) {
		t.Fatal("late mount failed")
	}
	defer late.db.Close()
	second, _ := searchHTTP(t, e, "path=/&q=movie.mkv&cursor="+cursor, 200)
	if len(second) != 1 || second[0].Path() != fmt.Sprintf("/jet/media/%d/movie.mkv", pageSize) {
		t.Fatalf("late mount shifted the search cursor, got %d results", len(second))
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
	check(t, os.WriteFile(at(".filestash-needle.part"), nil, 0600))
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
	check(t, os.WriteFile(at("moved/.filestash-needle.part"), nil, 0600))
	check(t, os.Rename(at("moved/.filestash-needle.part"), at("moved/notes.md")))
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
	f, err := openDirectory(unix.AT_FDCWD, dir)
	check(t, err)
	defer f.Close()
	check(t, os.Remove(dir))
	b, err := v.begin(t.Context(), true)
	check(t, err)
	defer b.tx.Rollback()
	check(t, b.save("unrelated", false, 1, 1))
	check(t, b.save("removed", true, 1, 1))
	check(t, b.save("removed/file", false, 1, 1))
	s := scan{b, &watcher{fd: -1, failure: unix.ENOSPC}}
	check(t, s.walk(f, "removed"))
	if err := s.walk(f, ""); !errors.Is(err, unix.ENOENT) {
		t.Fatalf("expected a missing root to abort, got %v", err)
	}
	_, err = b.finish()
	check(t, err)
	expect(t, v, "", "unrelated", "unrelated")
	expect(t, v, "", "removed")
	expect(t, v, "", "file")
}

func TestPoolActivity(t *testing.T) {
	const header = "txg birth state ndirty nread nwritten reads writes otime qtime wtime stime\n"
	const idle = "40 190000000000 C 0 0 0 0 0 5000 0 0 0\n41 195000000000 O 0 0 0 0 0 0 0 0 0\n"
	stats := func(created, now, arc, direct int) string {
		return fmt.Sprintf("159 1 0x01 26 7072 %d %d000000000\nname type data\n"+
			"arc_read_count 4 %d\narc_write_count 4 99\ndirect_read_count 4 %d\n", created, now, arc, direct)
	}
	noL2 := func() bool { return true }
	var pool poolActivity
	for _, tc := range []struct {
		name, io, txgs string
		want           bool
	}{
		{"initial counts", stats(1, 200, 10, 4), idle, false},
		{"unchanged", stats(1, 205, 10, 4), idle, false},
		{"cache miss", stats(1, 210, 11, 4), idle, true},
		{"retry window", stats(1, 270, 11, 4), idle, true},
		{"expired", stats(1, 340, 11, 4), idle, false},
		{"direct read", stats(1, 345, 11, 5), idle, true},
		{"counter reset", stats(1, 350, 0, 1), idle, false},
		{"pool reimport", stats(2, 355, 100, 99), idle, false},
		{"long sampling gap", stats(2, 620, 101, 99), idle, false},
		{"old write", stats(2, 625, 101, 99), "42 300000000000 C 0 0 4096 0 1 0 0 0 0\n", false},
		{"unsynced", stats(2, 630, 101, 99), "43 624000000000 S 0 0 4096 0 1 0 0 0 0\n", false},
		{"committed before restart", stats(3, 635, 0, 0), "43 624000000000 C 0 0 4096 0 1 0 0 0 0\n", true},
	} {
		got, err := pool.observe(tc.io, header+tc.txgs, noL2)
		if err != nil || got != tc.want {
			t.Fatalf("%s: active=%t error=%v", tc.name, got, err)
		}
	}
	for _, bad := range []struct{ io, txgs string }{
		{"", header + idle},
		{stats(1, 200, 0, 0), "missing history"},
		{strings.ReplaceAll(stats(1, 200, 0, 0), "arc_read_count", "unknown"), header + idle},
		{stats(1, 200, 0, 0), header + "40 190000000000 C 0 0 ?\n"},
	} {
		if active, err := pool.observe(bad.io, bad.txgs, noL2); active || err == nil {
			t.Fatal("accepted invalid pool statistics")
		}
	}
	// A memory cache miss alone is ambiguous if a secondary cache exists.
	var cached poolActivity
	for _, tc := range []struct {
		io   string
		want bool
	}{
		{stats(1, 200, 10, 4), false},
		{stats(1, 205, 11, 4), false},
		{stats(1, 210, 11, 5), true},
	} {
		active, err := cached.observe(tc.io, header+idle, func() bool { return false })
		if err != nil || active != tc.want {
			t.Fatalf("unexpected activity with L2ARC: %t, error=%v", active, err)
		}
	}
}

func TestDeferredRestart(t *testing.T) {
	root, index := t.TempDir(), t.TempDir()
	old := testVolume(t, "tank/media", root, index)
	b, err := old.begin(t.Context(), true)
	check(t, err)
	check(t, b.save("saved.jpg", false, 42, 1))
	_, err = b.finish()
	check(t, err)
	check(t, old.db.Close())

	v := testVolume(t, "tank/media", root, index)
	v.deferred = true
	check(t, os.Remove(root))
	startWorker(t, v)
	e := engine{volumes: []*volume{v}}
	awake := false
	poll := func() { e.reconcile(t.Context(), nil, func(string) bool { return awake }) }
	poll()
	if v.status.Load().State != "cached" {
		t.Fatal("probed idle dataset")
	}
	expect(t, v, "", "aved", "saved.jpg")
	awake = true
	poll()
	if v.status.Load().State != "stale" || !v.retryAt.After(time.Now()) {
		t.Fatal("missing source did not schedule recovery")
	}
	expect(t, v, "", "aved", "saved.jpg")
	check(t, os.Mkdir(root, 0700))
	check(t, os.WriteFile(filepath.Join(root, "movie.mkv"), nil, 0600))
	poll()
	if v.status.Load().State != "stale" {
		t.Fatal("repeated scan during backoff")
	}
	v.retryAt = time.Time{}
	awake = false
	poll()
	if v.status.Load().State != "stale" {
		t.Fatal("retry probed idle dataset")
	}
	awake = true
	poll()
	if v.status.Load().State != "watching" || v.backoff != 0 {
		t.Fatal("failed to restore watches")
	}
	expect(t, v, "", "aved")
	expect(t, v, "", "ovie", "movie.mkv")

	// A second external file must arrive via inotify alone.
	check(t, os.WriteFile(filepath.Join(root, "movie2.mkv"), nil, 0600))
	deadline := time.Now().Add(3 * time.Second)
	for {
		var count int
		check(t, v.db.QueryRow("SELECT count(*) FROM names WHERE path='movie2.mkv'").Scan(&count))
		if count == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("live watch did not index the second file")
		}
		time.Sleep(20 * time.Millisecond)
	}
	expect(t, v, "", "ovie", "movie.mkv", "movie2.mkv")
}

func TestAutomaticScans(t *testing.T) {
	first, second, other, ssd := fixture(t), fixture(t), fixture(t), fixture(t)
	first.name, second.name, other.name = "tank/media", "tank/dev", "archive/media"
	first.deferred, second.deferred, other.deferred = true, true, true
	e := engine{volumes: []*volume{first, second, other, ssd}}
	for _, v := range e.volumes {
		check(t, os.WriteFile(filepath.Join(v.root, "sample"), nil, 0600))
		startWorker(t, v)
	}
	awake, probes := false, 0
	poll := func() {
		e.reconcile(t.Context(), nil, func(pool string) bool {
			if ssd.status.Load().State != "watching" {
				t.Fatal("considered an HDD scan before restoring SSD watches")
			}
			if pool != "tank" {
				return false
			}
			probes++
			return awake
		})
	}
	poll()
	expect(t, first, "", "sample")
	expect(t, second, "", "sample")
	expect(t, ssd, "", "sample", "sample")
	ssd.mark("stale", time.Now().Unix())
	awake = true
	poll()
	for _, v := range []*volume{first, second, ssd} {
		expect(t, v, "", "sample", "sample")
		if v.status.Load().State != "watching" {
			t.Fatal("incomplete group")
		}
	}
	expect(t, other, "", "sample")
	poll()
	if probes != 2 {
		t.Fatalf("expected one probe per pending pool, got %d", probes)
	}
	first.mark("unwatched", time.Now().Unix())
	second.mark("watching", time.Now().Add(-7*time.Hour).Unix())
	awake = false
	poll()
	if first.status.Load().State != "unwatched" || time.Since(time.Unix(second.status.Load().Scanned, 0)) < 6*time.Hour {
		t.Fatal("maintenance touched idle pool")
	}
	awake = true
	poll()
	if first.status.Load().State != "watching" || time.Since(time.Unix(second.status.Load().Scanned, 0)) > time.Minute {
		t.Fatal("watch recovery or periodic scan failed")
	}
}

func TestActivityDuringLongScan(t *testing.T) {
	for _, stillActive := range []bool{false, true} {
		first, second := fixture(t), fixture(t)
		first.deferred, second.deferred = true, true
		e := engine{volumes: []*volume{first, second}}
		first.passes = make(chan chan struct{})
		startWorker(t, second)
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		tick := make(chan time.Time)
		go func() {
			select {
			case done := <-first.passes:
				// Hold the first pass open across a sampling interval.
				select {
				case tick <- time.Now():
				case <-ctx.Done():
				}
				close(done)
			case <-ctx.Done():
			}
		}()
		probes := 0
		e.reconcile(ctx, tick, func(string) bool {
			probes++
			return probes == 1 || stillActive
		})
		cancel()
		if probes != 2 || (second.status.Load().State == "watching") != stillActive {
			t.Fatal("next dataset ignored activity during a long scan")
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
