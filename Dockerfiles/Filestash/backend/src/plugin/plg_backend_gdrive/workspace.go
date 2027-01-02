package plg_backend_gdrive

import (
	"net/http"
	"net/url"
	"os"

	"github.com/gorilla/mux"
	. "github.com/mickael-kerjean/filestash/server/common"
	"github.com/mickael-kerjean/filestash/server/middleware"
	"github.com/mickael-kerjean/filestash/server/pkg/permissions"
	"github.com/mickael-kerjean/filestash/server/pkg/session"
	"github.com/mickael-kerjean/filestash/server/pkg/token"
)

type workspaceMetadata struct {
	Google       string `json:"google"`
	OpenOriginal bool   `json:"openOriginal,omitempty"`
}

// The storage mapping already requires admin membership. Only the named
// Pocket ID user on that connection can open originals from Filestash.
func driveOwner(app *App) bool {
	id := session.IdentityFromContext(app.Context)
	return app.Share.Id == "" && app.Session["type"] == "gdrive" &&
		id.Method == "openid" && id.Account != "" && id.Username != "" &&
		id.Username == os.Getenv("FILESTASH_GDRIVE_OWNER")
}

func init() {
	Hooks.Register.HttpEndpoint(func(r *mux.Router) error {
		r.HandleFunc(WithBase("/api/gdrive/open"), middleware.NewMiddlewareChain(openOriginal, []Middleware{
			middleware.SecureHeaders, middleware.SessionStart, middleware.LoggedInOnly,
		})).Methods("GET")
		return nil
	})
}

func openOriginal(ctx *App, res http.ResponseWriter, req *http.Request) {
	res.Header().Set("Cache-Control", "no-store")
	res.Header().Set("Referrer-Policy", "no-referrer")
	// A normal browser navigation has no X-Requested-With header.
	g, ok := ctx.Backend.(GDrive)
	site := req.Header.Get("Sec-Fetch-Site")
	if !ok || !g.owner || req.URL.Query().Has("share") || token.FromCookies(req.Cookies()) == "" ||
		(site != "" && site != "same-origin" && site != "none") || !permissions.CanRead(ctx) {
		SendErrorResult(res, ErrPermissionDenied)
		return
	}
	p, err := PathBuilder(ctx, req.URL.Query().Get("path"))
	if err != nil {
		SendErrorResult(res, err)
		return
	}
	for _, auth := range Hooks.Get.AuthorisationMiddleware() {
		if auth.Cat(ctx, p) != nil {
			SendErrorResult(res, ErrPermissionDenied)
			return
		}
	}

	// Request the link during normal parent-scoped resolution, never in listings.
	g.withLink = true
	item, err := g.infoPath(p)
	if err != nil || !exportsPDF(item.mType) {
		SendErrorResult(res, ErrNotFound)
		return
	}
	u, err := url.Parse(item.link)
	if err != nil || u.Scheme != "https" || u.Host != "docs.google.com" || u.User != nil {
		SendErrorResult(res, ErrNotFound)
		return
	}
	res.Header().Set("Location", u.String())
	res.WriteHeader(http.StatusFound)
}
