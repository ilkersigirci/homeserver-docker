package files

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/mickael-kerjean/filestash/server/pkg/core"
	"github.com/mickael-kerjean/filestash/server/pkg/utils"
)

type listingBackend struct {
	core.IBackend
	entries []os.FileInfo
}

func (b *listingBackend) Ls(string) ([]os.FileInfo, error) {
	return b.entries, nil
}

func listing(t *testing.T, app *core.App, query, tag string, status int) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("GET", "/api/files/ls?path=/"+query, nil)
	if tag != "" {
		req.Header.Set("If-None-Match", tag)
	}
	res := httptest.NewRecorder()
	FileLs(app, res, req)
	if res.Code != status {
		t.Fatalf("got HTTP %d, want %d (%s)", res.Code, status, res.Body)
	}
	return res
}

func TestCompactList(t *testing.T) {
	stat, err := os.Stat(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// Drive and NFS use File, S3 uses *File and SMB returns native entries.
	file := utils.File{FName: "a & b", FType: "file", FTime: 100, Metadata: map[string]string{"owner": "alice"}, Offline: true}
	b := &listingBackend{entries: []os.FileInfo{stat, file, &file}}
	for _, backend := range []string{"local", "s3", "samba", "gdrive", "unknown"} {
		t.Run(backend, func(t *testing.T) {
			app := &core.App{Context: context.Background(), Backend: b, Session: map[string]string{"type": backend, "path": "/"}}
			full := listing(t, app, "", "", 200)
			small := listing(t, app, "&compact=true", "", 200)
			if strings.Contains(small.Body.String(), "\n") || full.Body.String() == small.Body.String() {
				t.Fatal("compact listing should omit indentation")
			}
			var want, got map[string]any
			if json.Unmarshal(full.Body.Bytes(), &want) != nil || json.Unmarshal(small.Body.Bytes(), &got) != nil {
				t.Fatal("invalid listing JSON")
			}
			if backend == "local" {
				row := want["results"].([]any)[0].(map[string]any)
				if row["metadata"] == nil {
					t.Fatal("default API lost stat metadata")
				}
				delete(row, "metadata")
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("unexpected listing changes: %v vs %v", got, want)
			}
			listing(t, app, "&compact=false", full.Header().Get("ETag"), 304)
			listing(t, app, "&compact=true", full.Header().Get("ETag"), 200)
		})
	}
}

func TestCompactListRevalidation(t *testing.T) {
	file := utils.File{FName: "sample", FType: "file", FTime: 100}
	b := &listingBackend{entries: []os.FileInfo{file}}
	app := &core.App{Context: context.Background(), Backend: b, Session: map[string]string{"path": "/"}}
	const query = "&compact=true"
	res := listing(t, app, query, "", 200)
	tag := res.Header().Get("ETag")
	if !strings.HasPrefix(tag, `W/"`) || res.Header().Get("Cache-Control") != "private, no-cache" {
		t.Fatal(res.Header())
	}
	for _, match := range []string{tag, `"old", ` + strings.TrimPrefix(tag, "W/"), "*"} {
		cached := listing(t, app, query, match, 304)
		if cached.Body.Len() != 0 || cached.Header().Get("ETag") != tag {
			t.Fatal("invalid revalidation response")
		}
	}
	// Every change below leaves the name and mtime untouched.
	for _, change := range []func(*utils.File){
		func(f *utils.File) { f.FSize++ },
		func(f *utils.File) { f.FType = "directory" },
		func(f *utils.File) { f.Offline = true },
		func(f *utils.File) { f.Metadata = "updated" },
	} {
		next := file
		change(&next)
		b.entries[0] = next
		listing(t, app, query, tag, 200)
	}
	b.entries[0] = file
	app.Share = core.Share{Id: "read-only", CanRead: true}
	listing(t, app, query, tag, 200)
	app.Share.CanRead = false
	listing(t, app, query, "*", 403)
}
