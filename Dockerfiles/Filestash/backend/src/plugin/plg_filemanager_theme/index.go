package plg_filemanager_theme

import (
	"os"
	"path/filepath"

	. "github.com/mickael-kerjean/filestash/server/common"
)

func init() {
	name := os.Getenv("FILESTASH_THEME")
	if name == "" || name == "Filestash" || filepath.Base(name) != name {
		return
	}
	css, err := os.ReadFile(filepath.Join("/app/themes", name+".css"))
	if err != nil {
		Log.Warning("Cannot load file manager theme: %s", err)
		return
	}
	Hooks.Register.CSS(string(css))
}
