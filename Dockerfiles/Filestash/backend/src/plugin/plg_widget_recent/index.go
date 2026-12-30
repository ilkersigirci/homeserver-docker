// Replace the upstream Recent middleware with a browser-only endpoint. The
// virtual folder wraps every backend and stats thumbnails and range reads.
// Remove this overlay and recent.patch when upstream supports per-account
// stars and viewer history without intercepting storage operations.
package plg_widget_recent

import (
	"net/http"
	"path"
	"strings"

	"github.com/gorilla/mux"
	. "github.com/mickael-kerjean/filestash/server/common"
	"github.com/mickael-kerjean/filestash/server/middleware"
	"github.com/mickael-kerjean/filestash/server/pkg/session"
	_ "github.com/mickael-kerjean/filestash/server/pkg/sqlite"
	"github.com/mickael-kerjean/filestash/server/pkg/token"
)

func init() {
	Hooks.Register.HttpEndpoint(routes)
}

func routes(r *mux.Router) error {
	chain := []Middleware{middleware.ApiHeaders, middleware.SecureHeaders, middleware.SecureOrigin, browserSession}
	url := WithBase("/api/shortcuts/{list:starred|recent}")
	r.HandleFunc(url, middleware.NewMiddlewareChain(list, chain)).Methods("GET")
	r.HandleFunc(url, middleware.NewMiddlewareChain(update, append(chain, middleware.BodyParser))).Methods("PUT", "DELETE")
	return nil
}

// Use the native cookie and expiry checks without connecting to storage.
// Shares and gateway tokens never identify a browser user.
func browserSession(next HandlerFunc) HandlerFunc {
	return func(ctx *App, res http.ResponseWriter, req *http.Request) {
		res.Header().Set("Cache-Control", "no-store")
		ctx.Authorization = token.FromCookies(req.Cookies())
		if ctx.Authorization == "" || req.URL.Query().Has("share") {
			SendErrorResult(res, ErrNotAuthorized)
			return
		}
		credentials, err := session.FromRequest(req, ctx)
		account, _ := ctx.Context.Value(session.OpenIDAccountKey{}).(string)
		// Direct logins have a storage identity only. Never fall back to
		// that shared identity for a session issued before the SSO upgrade.
		needsAccount := Config.Get("middleware.identity_provider.type").String() != ""
		if err != nil || len(credentials) == 0 || (needsAccount && account == "") {
			SendErrorResult(res, ErrNotAuthorized)
			return
		}
		req.Body = http.MaxBytesReader(res, req.Body, 16<<10)
		ctx.Session = credentials
		next(ctx, res, req)
	}
}

func scope(ctx *App, req *http.Request) (string, string) {
	account, _ := ctx.Context.Value(session.OpenIDAccountKey{}).(string)
	backend := Hash(GenerateID(ctx.Session)+ctx.Session["path"], 20)
	return backend, mux.Vars(req)["list"] + ":" + account
}

func list(ctx *App, res http.ResponseWriter, req *http.Request) {
	files, err := GetRecent(scope(ctx, req))
	if err != nil {
		SendErrorResult(res, ErrInternal)
		return
	}
	SendSuccessResults(res, files)
}

func update(ctx *App, res http.ResponseWriter, req *http.Request) {
	p, _ := ctx.Body["path"].(string)
	recent := mux.Vars(req)["list"] == "recent"
	if !strings.HasPrefix(p, "/") || p == "/" || strings.ContainsRune(p, 0) ||
		path.Clean(p) != strings.TrimSuffix(p, "/") || recent && strings.HasSuffix(p, "/") {
		SendErrorResult(res, ErrNotValid)
		return
	}
	backend, user := scope(ctx, req)
	var err error
	if req.Method == http.MethodDelete {
		err = RemoveRecent(backend, user, p)
	} else {
		err = StoreRecent(backend, user, p, -1)
		if err == nil && recent {
			_, err = db.Exec(`DELETE FROM recent WHERE rowid IN (
				SELECT rowid FROM recent WHERE backend = ? AND user = ?
				ORDER BY last_accessed DESC LIMIT -1 OFFSET 100)`, backend, user)
		}
	}
	if err != nil {
		SendErrorResult(res, ErrInternal)
		return
	}
	SendSuccessResult(res, nil)
}
