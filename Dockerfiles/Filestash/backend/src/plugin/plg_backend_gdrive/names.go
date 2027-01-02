package plg_backend_gdrive

import (
	"path"
	"regexp"
	"strings"

	. "github.com/mickael-kerjean/filestash/server/common"
)

// The extension selects both the Filestash viewer and the response MIME type.
var googleTypes = map[string]string{
	"application/vnd.google-apps.document":     "Docs",
	"application/vnd.google-apps.spreadsheet":  "Sheets",
	"application/vnd.google-apps.presentation": "Slides",
	"application/vnd.google-apps.drawing":      "Drawings",
}

func exportsPDF(mime string) bool { return googleTypes[mime] != "" }

// Keep the extension intact. A tag selects among siblings, never by global ID.
var duplicateTag = regexp.MustCompile(` \[g-([a-zA-Z0-9]{10})\](\.[^.]*)?$`)

func splitTag(name string) (string, string) {
	if strings.Contains(name, " [g-") {
		if m := duplicateTag.FindStringSubmatch(name); m != nil {
			return strings.TrimSuffix(name, m[0]) + m[2], m[1]
		}
	}
	return name, ""
}

func tagged(name, id string) string {
	ext := path.Ext(name)
	if ext == name {
		ext = ""
	}
	return strings.TrimSuffix(name, ext) + " [g-" + Hash(id, 10) + "]" + ext
}

// Moves and renames can carry the displayed filename into the destination.
func (item *driveItem) moveTarget(to string) string {
	dir, name := path.Split(strings.TrimRight(to, "/"))
	if base, tag := splitTag(name); tag != "" && tag == Hash(item.id, 10) {
		name = base
	}
	if exportsPDF(item.mType) && name != ".pdf" {
		name = strings.TrimSuffix(name, ".pdf")
	}
	return dir + name
}
