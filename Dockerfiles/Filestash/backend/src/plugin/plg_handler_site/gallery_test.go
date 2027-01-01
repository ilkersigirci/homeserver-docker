package plg_handler_site

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mickael-kerjean/filestash/server/pkg/core"
	local "github.com/mickael-kerjean/filestash/server/plugin/plg_backend_local"
)

func TestGallery(t *testing.T) {
	t.Setenv("FILESTASH_ARTIFACTS_SHARE_ID", "reader")
	dir := t.TempDir()
	const title = `<title>Report &amp; &lt;script&gt;</title>`
	for name, content := range map[string]string{"": "static root", "sample": title, "second": "no title", ".secret": "hidden", "bad slug": "invalid", "partial": ""} {
		sub := filepath.Join(dir, name)
		if err := os.MkdirAll(sub, 0700); err != nil {
			t.Fatal(err)
		}
		if content != "" {
			if err := os.WriteFile(filepath.Join(sub, "index.html"), []byte(content), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	app := &core.App{Context: t.Context(), Backend: &local.Local{}, Session: map[string]string{"path": dir + "/"}, Share: core.Share{Id: "reader", CanRead: true}}
	get := func(path string) string {
		t.Helper()
		w := httptest.NewRecorder()
		SiteHandler(app, w, httptest.NewRequest("GET", "/public/"+app.Share.Id+path, nil))
		if w.Code != 200 {
			t.Fatalf("site returned %d", w.Code)
		}
		return w.Body.String()
	}
	page := get("/")
	if !strings.Contains(page, `href="/sample/"`) || !strings.Contains(page, "Report &amp; &lt;script&gt;") ||
		!strings.Contains(page, "<b>second</b>") || strings.Count(page, `class="card"`) != 2 {
		t.Fatal("gallery isolation, title or escaping failure")
	}
	if get("/sample/") != title {
		t.Fatal("nested site was replaced")
	}
	app.Share.Id = "other"
	if get("/") != "static root" {
		t.Fatal("gallery escaped its reader share")
	}
}
