package plg_filemanager_theme

import (
	_ "embed"
	"net/http"
	"os"
	"path/filepath"

	. "github.com/mickael-kerjean/filestash/server/common"

	"github.com/gorilla/mux"
)

//go:embed admin.css
var adminCSS []byte

func init() {
	var adminTheme []byte
	if theme := loadTheme(); len(theme) > 0 {
		Hooks.Register.CSS(string(theme))
		adminTheme = append(theme, adminCSS...)
	}
	// /custom.css also contains unrelated plugins and general.custom_css.
	// Keep those out of the admin console, including its sign-in page.
	Hooks.Register.HttpEndpoint(func(r *mux.Router) error {
		r.HandleFunc(WithBase("/admin/theme.css"), func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/css")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Cache-Control", "no-cache")
			w.Write(adminTheme)
		}).Methods("GET", "HEAD")
		return nil
	})
}

func loadTheme() []byte {
	name := os.Getenv("FILESTASH_THEME")
	if name == "" || name == "Filestash" || filepath.Base(name) != name {
		return nil
	}
	css, err := os.ReadFile(filepath.Join("/app/themes", name+".css"))
	if err != nil {
		Log.Warning("Cannot load theme: %s", err)
		return nil
	}
	return css
}
