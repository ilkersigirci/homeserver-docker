// Local admin plugin for the native Filestash share store.
package plg_application_shares

import (
	"net/http"
	"os"
	"slices"
	"strings"

	. "github.com/mickael-kerjean/filestash/server/common"
	"github.com/mickael-kerjean/filestash/server/middleware"

	"github.com/gorilla/mux"
)

func init() {
	Hooks.Register.HttpEndpoint(routes)
}

func routes(r *mux.Router) error {
	path := WithBase("/admin/api/shares")
	chain := []Middleware{middleware.ApiHeaders, middleware.AdminOnly, middleware.SecureOrigin, middleware.PluginInjector}
	r.HandleFunc(path, middleware.NewMiddlewareChain(list, chain)).Methods("GET")
	// Keep the link ID out of request URLs and access logs.
	r.HandleFunc(path, middleware.NewMiddlewareChain(revoke, append(chain, middleware.BodyParser))).Methods("DELETE")
	return nil
}

// Share also contains credentials. Only send fields needed by the console.
type link struct {
	ID          string  `json:"id"`
	Path        string  `json:"path"`
	Users       *string `json:"users,omitempty"`
	Expire      *int64  `json:"expire,omitempty"`
	CanRead     bool    `json:"can_read"`
	CanWrite    bool    `json:"can_write"`
	CanUpload   bool    `json:"can_upload"`
	HasPassword bool    `json:"has_password"`
	Managed     bool    `json:"managed"`
}

func managed(id string) bool {
	return slices.Contains(strings.Fields(os.Getenv("FILESTASH_PROTECTED_SHARES")), id)
}

func list(_ *App, w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	// AdminOnly allows setup requests before an administrator exists.
	if Config.Get("auth.admin").String() == "" {
		SendErrorResult(w, ErrPermissionDenied)
		return
	}
	shares, err := ShareAll()
	if err != nil {
		SendErrorResult(w, ErrInternal)
		return
	}
	links := make([]link, len(shares))
	for i, s := range shares {
		links[i] = link{
			ID: s.Id, Path: s.Path, Users: s.Users, Expire: s.Expire,
			CanRead: s.CanRead, CanWrite: s.CanWrite, CanUpload: s.CanUpload,
			HasPassword: s.Password != nil, Managed: managed(s.Id),
		}
	}
	SendSuccessResults(w, links)
}

func revoke(ctx *App, w http.ResponseWriter, _ *http.Request) {
	id, _ := ctx.Body["id"].(string)
	if id == "" {
		SendErrorResult(w, ErrNotValid)
		return
	}
	if Config.Get("auth.admin").String() == "" || managed(id) {
		SendErrorResult(w, ErrPermissionDenied)
		return
	}
	if err := ShareDelete(id); err != nil {
		SendErrorResult(w, ErrInternal)
		return
	}
	SendSuccessResult(w, nil)
}
