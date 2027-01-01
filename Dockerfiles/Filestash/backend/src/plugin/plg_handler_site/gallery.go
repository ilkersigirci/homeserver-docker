package plg_handler_site

import (
	_ "embed"
	"html/template"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/mickael-kerjean/filestash/server/pkg/core"
	"github.com/mickael-kerjean/filestash/server/pkg/kernel"
	"github.com/mickael-kerjean/filestash/server/pkg/utils"
	"golang.org/x/net/html"
)

//go:embed gallery.html
var galleryHTML string

var gallery = template.Must(template.New("gallery").Parse(galleryHTML))
var slug = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

type card struct{ Slug, Title string }

func serveGallery(app *core.App, w http.ResponseWriter) {
	root := utils.EnforceDirectory(app.Session["path"])
	hooks := kernel.Hooks.Get.AuthorisationMiddleware()
	for _, auth := range hooks {
		if err := auth.Ls(app, root); err != nil {
			w.WriteHeader(http.StatusForbidden)
			return
		}
	}
	entries, err := app.Backend.Ls(root)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	var cards []card
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || !slug.MatchString(name) {
			continue
		}
		path := root + name + "/index.html"
		if slices.ContainsFunc(hooks, func(auth core.IAuthorisation) bool { return auth.Cat(app, path) != nil }) {
			continue
		}
		page, err := app.Backend.Cat(path)
		if err != nil {
			continue
		}
		title := pageTitle(page)
		page.Close()
		if title == "" {
			title = name
		}
		cards = append(cards, card{name, title})
	}
	slices.SortFunc(cards, func(a, b card) int { return strings.Compare(a.Slug, b.Slug) })
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "private, no-cache")
	if err := gallery.Execute(w, cards); err != nil {
		utils.Log.Warning("plg_handler_site::gallery %s", err)
	}
}

// Reports can contain large embedded datasets. Only inspect the document head.
func pageTitle(page io.Reader) string {
	tok := html.NewTokenizer(io.LimitReader(page, 16<<10))
	for {
		switch tok.Next() {
		case html.ErrorToken:
			return ""
		case html.StartTagToken:
			name, _ := tok.TagName()
			if string(name) == "body" {
				return ""
			}
			if string(name) == "title" && tok.Next() == html.TextToken {
				return strings.TrimSpace(string(tok.Text()))
			}
		}
	}
}
