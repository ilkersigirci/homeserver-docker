package crawler

import (
	"os"
	"path/filepath"
	"testing"

	. "github.com/mickael-kerjean/filestash/server/common"
	"github.com/mickael-kerjean/filestash/server/pkg/env"
)

// Like the local backend, a live instance cannot sign in again.
type signedIn struct {
	IBackend
	live bool
}

func (this signedIn) Init(map[string]string, *App) (IBackend, error) {
	if this.live {
		return nil, ErrAuthenticationFailed
	}
	return signedIn{live: true}, nil
}

func TestSearch(t *testing.T) {
	oldConfig, oldIndex := env.CONFIG_PATH, FTS_PATH
	t.Cleanup(func() { env.CONFIG_PATH, FTS_PATH = oldConfig, oldIndex })
	env.CONFIG_PATH, FTS_PATH = t.TempDir(), t.TempDir()
	t.Setenv("FILESTASH_SECRET_KEY", "abcdefghijklmnop")
	t.Setenv("FILESTASH_SSO_ONLY", "true")
	const settings = `{
		"connections":[{"type":"search-test","label":"test"}],
		"middleware":{"identity_provider":{"type":"openid","params":{}},"attribute_mapping":{"params":{}}}
	}`
	if err := os.WriteFile(filepath.Join(env.CONFIG_PATH, "config.json"), []byte(settings), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Config.Load(); err != nil {
		t.Fatal(err)
	}
	Backend.Register("search-test", signedIn{})

	app := &App{Session: map[string]string{"type": "search-test"}}
	var err error
	if app.Backend, err = NewBackend(app, app.Session); err != nil {
		t.Fatal(err)
	}
	daemon := NewDaemon(true)
	daemon.HintLs(app, "/")
	crawler, err := daemon.GetCrawler(app, false)
	if err != nil {
		t.Fatal("no crawler for a backend whose live instance cannot sign in again")
	}
	defer crawler.Close()

	tx, err := crawler.State.Change()
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.FileCreate(File{FName: "Quarterly-Report.pdf", FType: "file"}, "/", false); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	for term, want := range map[string]int{"Qu": 0, "Qua": 1, "Quarterly": 1, "Quarterly-Rep": 1, "Report.pdf": 1, "Quart*": 1, "Other": 0} {
		if files, err := crawler.State.Search("/", term); err != nil || len(files) != want {
			t.Fatalf("%q found %d files, want %d (%v)", term, len(files), want, err)
		}
	}
}
