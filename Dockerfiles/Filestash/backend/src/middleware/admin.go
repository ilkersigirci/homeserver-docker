package middleware

import (
	"net/http"

	"github.com/gorilla/mux"
	. "github.com/mickael-kerjean/filestash/server/common"
)

// AdminCollection keeps link and transfer IDs in the DELETE body, out of access logs.
func AdminCollection(r *mux.Router, path string, list, remove HandlerFunc) error {
	chain := []Middleware{ApiHeaders, AdminOnly, SecureOrigin, configuredAdmin, PluginInjector}
	r.HandleFunc(WithBase(path), NewMiddlewareChain(list, chain)).Methods("GET")
	del := NewMiddlewareChain(remove, append(chain, BodyParser))
	r.Handle(WithBase(path), http.MaxBytesHandler(del, 16<<10)).Methods("DELETE")
	return nil
}

func configuredAdmin(next HandlerFunc) HandlerFunc {
	return func(app *App, w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		// AdminOnly allows setup requests before an administrator exists.
		if Config.Get("auth.admin").String() == "" {
			SendErrorResult(w, ErrPermissionDenied)
			return
		}
		next(app, w, r)
	}
}
