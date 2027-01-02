package plg_backend_gdrive

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/mickael-kerjean/filestash/server/pkg/utils"
)

func TestWorkspacePDF(t *testing.T) {
	for kind, label := range map[string]string{
		"document": "Docs", "spreadsheet": "Sheets", "presentation": "Slides", "drawing": "Drawings",
	} {
		t.Run(kind, func(t *testing.T) {
			g := testDrive(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method != http.MethodGet || strings.Contains(r.URL.Query().Get("fields"), "webViewLink"):
					t.Error("unexpected write or original link lookup")
				case strings.HasSuffix(r.URL.Path, "/files"):
					fmt.Fprintf(w, `{"files":[{"name":"plan.v2","id":"doc","mimeType":"application/vnd.google-apps.%s"}]}`, kind)
				case strings.HasSuffix(r.URL.Path, "/files/doc/export") && r.URL.Query().Get("mimeType") == "application/pdf":
					fmt.Fprint(w, "%PDF-")
				default:
					t.Error("wrong export request")
				}
			})
			files, err := g.Ls("/")
			if err != nil || len(files) != 1 || files[0].Size() != -1 || files[0].Name() != "plan.v2.pdf" {
				t.Fatalf("wrong preview name: %v (%v)", files, err)
			}
			if files[0].(utils.File).Metadata != (workspaceMetadata{Google: label}) {
				t.Fatal("wrong Workspace label or owner permission")
			}
			p := "/" + files[0].Name()
			body, err := g.Cat(p)
			if err != nil {
				t.Fatal(err)
			}
			defer body.Close()
			if data, err := io.ReadAll(body); err != nil || string(data) != "%PDF-" {
				t.Fatalf("missing PDF (%v)", err)
			}
			if g.Save(p, strings.NewReader("replaced")) != utils.ErrNotAllowed {
				t.Error("allowed overwriting a Workspace document")
			}
		})
	}
}

func TestDuplicatePaths(t *testing.T) {
	g := testDrive(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Method != http.MethodGet || !strings.Contains(q.Get("fields"), "id,name") {
			t.Error("unexpected write or missing ID")
		}
		first, second := "blue", "green"
		const scope = "'root' in parents and trashed = false"
		switch query := q.Get("q"); {
		case query == scope:
		case query == scope+" and name = 'budget'", strings.HasPrefix(query, scope+" and (name = 'budget.pdf' or name = 'budget'"):
			first, second = second, first // Lookups can return the same items in any order.
		default:
			t.Errorf("unexpected query %q", q.Get("q"))
		}
		if q.Get("pageToken") == "" {
			fmt.Fprintf(w, `{"files":[{"name":"budget","id":%q,"mimeType":"application/vnd.google-apps.spreadsheet"}],"nextPageToken":"more"}`, first)
		} else {
			fmt.Fprintf(w, `{"files":[{"name":"budget","id":%q,"mimeType":"application/vnd.google-apps.spreadsheet"}]}`, second)
		}
	})
	files, err := g.Ls("/")
	if err != nil || len(files) != 2 || files[0].Name() == files[1].Name() {
		t.Fatalf("duplicate names were not disambiguated: %v (%v)", files, err)
	}
	for i, want := range []string{"blue", "green"} {
		name := files[i].Name()
		item, err := g.infoPath("/" + name)
		if err != nil || item.id != want || !strings.HasSuffix(name, "].pdf") {
			t.Errorf("wrong item for %q, expected %s (%v)", name, want, err)
		}
	}
	for _, name := range []string{"budget", "budget.pdf", "budget [g-XXXXXXXXXX].pdf"} {
		if g.Rm(name) == nil || g.Save(name, strings.NewReader("")) == nil {
			t.Errorf("ambiguous or stale path %q must not write", name)
		}
	}
}

func TestMoveKeepsDriveName(t *testing.T) {
	for _, name := range []string{"book.xlsx", ".env", "my.folder", "title [Docs].pdf"} {
		item := driveItem{id: "id"}
		if got := item.moveTarget("/folder/" + tagged(name, item.id)); got != "/folder/"+name {
			t.Errorf("moving %q would change its name to %q", name, got)
		}
	}
	item := driveItem{id: "doc", mType: "application/vnd.google-apps.presentation"}
	if got := item.moveTarget("/folder/" + tagged("plan.v2.pdf", item.id)); got != "/folder/plan.v2" {
		t.Errorf("stored a preview suffix in the title: %s", got)
	}
}

func TestDriveOfficeFile(t *testing.T) {
	g := testDrive(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/files"):
			fmt.Fprint(w, `{"files":[{"id":"office","name":"book.xlsx"}]}`)
		case strings.HasSuffix(r.URL.Path, "/files/office") && r.URL.Query().Get("alt") == "media":
			fmt.Fprint(w, "PK")
		default:
			t.Error("expected original Office file")
		}
	})
	files, err := g.Ls("/")
	if err != nil || len(files) != 1 || files[0].Name() != "book.xlsx" {
		t.Fatalf("changed Office file name: %v (%v)", files, err)
	}
	body, err := g.Cat("/book.xlsx")
	if err != nil {
		t.Fatal(err)
	}
	body.Close()
}

func TestLiteralPreviewCollision(t *testing.T) {
	g := testDrive(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"files":[{"name":"Title","id":"doc","mimeType":"application/vnd.google-apps.document"},
			{"name":"Title.pdf","id":"pdf","mimeType":"application/pdf"}]}`)
	})
	files, err := g.Ls("/")
	if err != nil || len(files) != 2 {
		t.Fatalf("missing file (%v)", err)
	}
	for i, id := range []string{"doc", "pdf"} {
		item, err := g.infoPath(files[i].Name())
		if err != nil || item.id != id {
			t.Errorf("expected %s for %s (%v)", id, files[i].Name(), err)
		}
	}
	if _, err := g.infoPath("Title.pdf"); err == nil {
		t.Fatal("an ambiguous path could be redirected to an unrelated document")
	}
}

func TestWorkspaceBareTitle(t *testing.T) {
	g := testDrive(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected %s for an unlisted path", r.Method)
		}
		fmt.Fprint(w, `{"files":[{"id":"doc","name":"one.pdf","mimeType":"application/vnd.google-apps.document"}]}`)
	})
	if file, err := g.infoPath("/one.pdf.pdf"); err != nil || file.id != "doc" {
		t.Fatalf("expected the listed path to resolve (%v)", err)
	}
	if g.Rm("/one.pdf") == nil || g.Mv("/one.pdf", "/new.pdf") == nil || g.Save("/one.pdf", strings.NewReader("new")) == nil {
		t.Error("unlisted raw title must not allow mutations")
	}
}
