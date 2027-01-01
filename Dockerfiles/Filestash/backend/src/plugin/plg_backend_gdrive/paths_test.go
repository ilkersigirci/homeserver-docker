package plg_backend_gdrive

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mickael-kerjean/filestash/server/pkg/utils"
	"google.golang.org/api/drive/v3"
	"google.golang.org/api/option"
)

func testDrive(t *testing.T, handler http.HandlerFunc) GDrive {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		handler(w, r)
	}))
	t.Cleanup(server.Close)
	client, err := drive.NewService(t.Context(), option.WithEndpoint(server.URL+"/"), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}
	return GDrive{ctx: t.Context(), Client: client}
}

func TestListingPages(t *testing.T) {
	g := testDrive(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("q") != "'root' in parents and trashed = false" || !strings.Contains(q.Get("fields"), "nextPageToken") {
			t.Error("wrong folder or missing pagination field")
		}
		switch q.Get("pageToken") {
		case "":
			fmt.Fprint(w, `{"files":[{"name":"a","modifiedTime":"2026-01-02T03:04:05.000Z"}],"nextPageToken":"skip"}`)
		case "skip":
			fmt.Fprint(w, `{"files":[],"nextPageToken":"unsafe"}`)
		case "unsafe":
			fmt.Fprint(w, `{"files":[{"name":"a/b"},{"name":"."},{"name":".."},{"name":""}],"nextPageToken":"more"}`)
		case "more":
			fmt.Fprint(w, `{"files":[{"name":"b","mimeType":"application/vnd.google-apps.folder"}]}`)
		default:
			t.Error("unexpected page")
			w.WriteHeader(400)
		}
	})
	files, err := g.Ls("/")
	if err != nil || len(files) != 2 || files[0].Name() != "a" || !files[1].IsDir() ||
		files[0].ModTime().UTC().Format(time.RFC3339) != "2026-01-02T03:04:05Z" {
		t.Fatalf("incomplete listing or incorrect timestamp (%v)", err)
	}
}

func TestScopedPath(t *testing.T) {
	g := testDrive(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("q") {
		case `'root' in parents and trashed = false and name = 'folder'`:
			fmt.Fprint(w, `{"files":[{"id":"dir","name":"folder","mimeType":"application/vnd.google-apps.folder"}]}`)
		case `'dir' in parents and trashed = false and name = 'Alice\'s \\ report'`:
			fmt.Fprint(w, `{"files":[{"id":"report","name":"Alice's \\ report"}]}`)
		case `'dir' in parents and trashed = false and name = 'photo'`:
			fmt.Fprint(w, `{"files":[]}`)
		default:
			t.Error("unscoped lookup")
			fmt.Fprint(w, `{"files":[{"id":"wrong","parents":["other"]}]}`)
		}
	})
	item, err := g.infoPath(`/folder/Alice's \ report`)
	if err != nil || item.id != "report" || item.parent != "dir" {
		t.Fatalf("wrong item (%v)", err)
	}
	if _, err := g.infoPath("/folder/photo"); err != utils.ErrNotFound {
		t.Fatal("selected a file outside the requested folder")
	}
}

func TestUnsafeWrites(t *testing.T) {
	g := testDrive(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected write %s", r.Method)
			w.WriteHeader(400)
			return
		}
		q := r.URL.Query()
		switch {
		case strings.Contains(q.Get("q"), "'denied'"):
			w.WriteHeader(http.StatusForbidden)
		case q.Get("pageToken") == "second":
			fmt.Fprint(w, `{"files":[{"id":"other","name":"duplicate"}]}`)
		default:
			fmt.Fprint(w, `{"files":[{"id":"first","name":"duplicate"}],"nextPageToken":"second"}`)
		}
	})
	for _, name := range []string{"/duplicate", "/denied", "/"} {
		if g.Rm(name) == nil || g.Save(name, strings.NewReader("test")) == nil || g.Touch(name) == nil {
			t.Errorf("unsafe operation on %q succeeded", name)
		}
	}
}

func TestDriveTrash(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusForbidden} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			g := testDrive(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					fmt.Fprint(w, `{"files":[{"id":"folder","name":"photos","mimeType":"application/vnd.google-apps.folder"}]}`)
					return
				}
				var body map[string]any
				if r.Method != http.MethodPatch || !strings.HasSuffix(r.URL.Path, "/files/folder") ||
					json.NewDecoder(r.Body).Decode(&body) != nil || len(body) != 1 || body["trashed"] != true {
					t.Error("delete must only set trashed on the selected item")
				}
				w.WriteHeader(status)
				fmt.Fprint(w, `{}`)
			})
			if err := g.Rm("/photos/"); (err == nil) != (status == http.StatusOK) {
				t.Fatalf("incorrect result for HTTP %d (%v)", status, err)
			}
		})
	}
}

func TestDriveWrites(t *testing.T) {
	g := testDrive(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Method == http.MethodGet {
			switch q.Get("q") {
			case "'root' in parents and trashed = false and name = 'folder'":
				fmt.Fprint(w, `{"files":[{"id":"dir","name":"folder","mimeType":"application/vnd.google-apps.folder"}]}`)
			case "'root' in parents and trashed = false and name = 'old'":
				fmt.Fprint(w, `{"files":[{"id":"existing","name":"old","mimeType":"text/plain"}]}`)
			case "'dir' in parents and trashed = false and name = 'new'":
				fmt.Fprint(w, `{"files":[]}`)
			default:
				t.Errorf("unexpected lookup %q", q.Get("q"))
				w.WriteHeader(400)
			}
			return
		}
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/files"):
			if q.Get("uploadType") == "" {
				var f drive.File
				if json.NewDecoder(r.Body).Decode(&f) != nil || f.Name != "new" || len(f.Parents) != 1 || f.Parents[0] != "dir" {
					t.Error("created in the wrong folder")
				}
			}
		case r.Method == http.MethodPatch && strings.HasSuffix(r.URL.Path, "/files/existing"):
			if q.Get("uploadType") == "" && (q.Get("addParents") != "dir" || q.Get("removeParents") != "root") {
				t.Error("move must change parents")
			}
		default:
			t.Errorf("unexpected write %s %s", r.Method, r.URL.Path)
		}
		fmt.Fprint(w, `{}`)
	})
	for _, err := range []error{
		g.Mkdir("/folder/new/"), g.Touch("/folder/new"), g.Save("/folder/new", strings.NewReader("new")),
		g.Save("/old", strings.NewReader("update")), g.Mv("/old", "/folder/new"),
	} {
		if err != nil {
			t.Error(err)
		}
	}
	if err := g.Touch("/old"); err != utils.ErrConflict {
		t.Error("creating a duplicate name must fail")
	}
}

func TestExactName(t *testing.T) {
	g := testDrive(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Query().Get("fields"), "id,name,mimeType") {
			t.Error("lookup must request the stored name")
		}
		if r.URL.Query().Get("pageToken") == "" {
			fmt.Fprint(w, `{"files":[{"name":"Report.txt","id":"upper"}],"nextPageToken":"next"}`)
		} else {
			fmt.Fprint(w, `{"files":[{"name":"report.txt","id":"lower"}]}`)
		}
	})
	for name, id := range map[string]string{"Report.txt": "upper", "report.txt": "lower"} {
		f, err := g.infoPath(name)
		if err != nil || f.id != id {
			t.Fatalf("wrong file for %q (%v)", name, err)
		}
	}
	if _, err := g.infoPath("REPORT.txt"); err != utils.ErrNotFound {
		t.Fatal("accepted an inexact match")
	}
}

func TestWorkspaceOverwrite(t *testing.T) {
	for _, kind := range []string{"document", "spreadsheet", "presentation", "shortcut"} {
		g := testDrive(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				t.Error("Workspace content must never be replaced by an export")
			}
			fmt.Fprintf(w, `{"files":[{"id":"doc","name":"work","mimeType":"application/vnd.google-apps.%s"}]}`, kind)
		})
		if err := g.Save("/work", strings.NewReader("export")); err != utils.ErrNotAllowed {
			t.Errorf("expected refused %s overwrite, got %v", kind, err)
		}
	}
}

func TestConcurrentDestination(t *testing.T) {
	started, finish := make(chan struct{}), make(chan struct{})
	g := testDrive(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			fmt.Fprint(w, `{"files":[]}`)
			return
		}
		close(started)
		<-finish
		fmt.Fprint(w, `{}`)
	})
	done := make(chan error, 1)
	go func() { done <- g.Touch("/new") }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		close(finish)
		t.Fatal("create never started")
	}
	err := g.Mkdir("/new/")
	close(finish)
	if err != utils.ErrConflict || <-done != nil {
		t.Fatal("concurrent writes to the same destination were not isolated")
	}
}

func TestIncompleteListing(t *testing.T) {
	g := testDrive(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("pageToken") == "" {
			fmt.Fprint(w, `{"files":[{"name":"a"}],"nextPageToken":"more"}`)
		} else {
			w.WriteHeader(http.StatusForbidden)
		}
	})
	if files, err := g.Ls("/"); err == nil || len(files) != 0 {
		t.Fatal("failed page returned a partial directory")
	}
}
