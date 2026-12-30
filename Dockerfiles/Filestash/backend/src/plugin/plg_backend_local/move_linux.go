package plg_backend_local

import "github.com/mickael-kerjean/filestash/server/pkg/utils"

func (Local) MvNoReplace(from, to string) error {
	return utils.RenameNoReplace(osPath(from), osPath(to))
}
