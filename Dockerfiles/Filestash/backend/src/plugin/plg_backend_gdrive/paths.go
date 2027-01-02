package plg_backend_gdrive

import (
	"path"
	"strings"
	"sync"

	. "github.com/mickael-kerjean/filestash/server/common"
	"google.golang.org/api/drive/v3"
)

type driveItem struct {
	id, parent, mType, link string
}

var escapeName = strings.NewReplacer(`\`, `\\`, `'`, `\'`)

// Filestash joins names into paths. A literal slash or dot segment in a
// Drive name would address a different item when the browser sends it back.
func validName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.Contains(name, "/")
}

func (g GDrive) child(parent, name string) (*driveItem, error) {
	base, tag := splitTag(name)
	if !validName(base) {
		return nil, ErrNotAllowed
	}
	filter := "name = '" + escapeName.Replace(base) + "'"
	title, pdf := strings.CutSuffix(base, ".pdf")
	if pdf && validName(title) {
		filter += " or name = '" + escapeName.Replace(title) + "'"
	}
	if tag != "" {
		filter += " or name = '" + escapeName.Replace(name) + "'"
	}
	if pdf || tag != "" {
		filter = "(" + filter + ")"
	}
	query := "'" + parent + "' in parents and trashed = false and " + filter
	list := g.Client.Files.List().Q(query).Fields("nextPageToken,files(id,name,mimeType)").PageSize(100)
	if g.withLink && pdf {
		list.Fields("nextPageToken,files(id,name,mimeType,webViewLink)")
	}
	var item *driveItem
	err := list.Pages(g.ctx, func(page *drive.FileList) error {
		for _, f := range page.Files {
			if tag != "" && f.Name == name {
				return ErrConflict
			}
			// Drive's name filter also matches case variants.
			if f.Name != base && !(exportsPDF(f.MimeType) && f.Name+".pdf" == base) {
				continue
			}
			if tag != "" && tag != Hash(f.Id, 10) {
				continue
			}
			// The raw title reserves the name for writes but must never alias
			// another path. A Doc titled "one.pdf" is listed as "one.pdf.pdf".
			if f.Name == base && exportsPDF(f.MimeType) {
				return ErrNotAllowed
			}
			if item != nil {
				return NewError("Multiple Google Drive items have this name in the same folder", 409)
			}
			item = &driveItem{id: f.Id, parent: parent, mType: f.MimeType, link: f.WebViewLink}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if item == nil {
		return nil, ErrNotFound
	}
	return item, nil
}

func (g GDrive) infoPath(p string) (*driveItem, error) {
	item := &driveItem{id: "root", mType: gdriveFolderMarker}
	for name := range strings.SplitSeq(p, "/") {
		if name == "" {
			continue
		}
		if item.mType != gdriveFolderMarker {
			return nil, ErrNotFound
		}
		child, err := g.child(item.id, name)
		if err != nil {
			return nil, err
		}
		item = child
	}
	return item, nil
}

// Drive allows duplicates. Reserve a destination until the write finishes
// so concurrent Filestash requests cannot both observe an empty slot.
var writing sync.Map

func (g GDrive) write(p string, overwrite bool, apply func(*drive.File) error) error {
	p = strings.TrimRight(p, "/")
	if p == "" {
		return ErrNotAllowed
	}
	key := path.Clean("/" + p)
	if _, busy := writing.LoadOrStore(key, struct{}{}); busy {
		return ErrConflict
	}
	defer writing.Delete(key)

	dir, name := path.Split(p)
	parent, err := g.infoPath(dir)
	if err != nil {
		return err
	}
	if parent.mType != gdriveFolderMarker {
		return ErrNotFound
	}
	item, err := g.child(parent.id, name)
	if err == ErrNotFound {
		// A stale duplicate path must never create a new file.
		if _, tag := splitTag(name); tag != "" {
			return ErrNotFound
		}
		return apply(&drive.File{Name: name, Parents: []string{parent.id}})
	}
	if err != nil {
		return err
	}
	if !overwrite || item.mType == gdriveFolderMarker {
		return ErrConflict
	}
	// An export cannot round-trip a Workspace document.
	if strings.HasPrefix(item.mType, "application/vnd.google-apps.") {
		return ErrNotAllowed
	}
	return apply(&drive.File{Id: item.id})
}
