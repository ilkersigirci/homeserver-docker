package plg_backend_gdrive

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mickael-kerjean/filestash/server/pkg/config"
	"github.com/mickael-kerjean/filestash/server/pkg/core"
	"github.com/mickael-kerjean/filestash/server/pkg/env"
	"github.com/mickael-kerjean/filestash/server/pkg/session"
	"github.com/mickael-kerjean/filestash/server/pkg/utils"
)

func TestOpenWorkspaceOriginal(t *testing.T) {
	t.Setenv("FILESTASH_SSO_ONLY", "true")
	t.Setenv("FILESTASH_GDRIVE_OWNER", "owner")
	config.InitSecretDerivate("0123456789abcdef")
	config.Config.Get("general.cookie_timeout").Set(30)

	const target = "https://docs.google.com/document/d/doc/edit?resourcekey=key"
	for _, tc := range []struct {
		name, user, link string
		want             int
	}{
		{"owner", "owner", target, 302},
		{"other admin", "other", target, 403},
		{"no name", "", target, 403},
		{"share", "owner", target, 403},
		{"no cookie", "owner", target, 403},
		{"cross-site", "owner", target, 403},
		{"wrong origin", "owner", "https://docs.google.com.example.org/", 404},
		{"insecure", "owner", "http://docs.google.com/", 404},
		{"ordinary file", "owner", target, 404},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload, _ := json.Marshal(map[string]string{
				"type": "gdrive", "path": "/", "timestamp": time.Now().Format(time.RFC3339),
				"filestash_auth": "openid", "filestash_user": tc.user, "filestash_account": "test",
			})
			cookie, err := utils.EncryptString(env.SECRET_KEY_DERIVATE_FOR_USER, string(payload))
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest("GET", "/api/gdrive/open?path=/plan.pdf", nil)
			app := &core.App{Context: req.Context(), Authorization: cookie}
			if tc.name == "share" {
				app.Share = core.Share{Id: "link", Auth: cookie, Path: "/", CanRead: true}
			}
			if tc.name != "no cookie" {
				req.AddCookie(&http.Cookie{Name: "auth", Value: cookie})
			}
			if tc.name == "cross-site" {
				req.Header.Set("Sec-Fetch-Site", "cross-site")
			}
			app.Session, err = session.FromRequest(req, app)
			if err != nil {
				t.Fatal(err)
			}
			g := testDrive(t, func(w http.ResponseWriter, r *http.Request) {
				if tc.want == 403 || !strings.Contains(r.URL.Query().Get("fields"), "webViewLink") {
					t.Error("unexpected Drive lookup")
				}
				if tc.name == "ordinary file" {
					fmt.Fprintf(w, `{"files":[{"name":"plan.pdf","mimeType":"application/pdf","webViewLink":%q}]}`, tc.link)
					return
				}
				fmt.Fprintf(w, `{"files":[{"id":"doc","name":"plan","mimeType":"application/vnd.google-apps.document","webViewLink":%q}]}`, tc.link)
			})
			g.owner = driveOwner(app)
			app.Backend = g
			res := httptest.NewRecorder()
			openOriginal(app, res, req)
			redirect := res.Header().Get("Location")
			if res.Code != tc.want || tc.want != 302 && redirect != "" {
				t.Fatalf("unexpected status %d or redirect %q", res.Code, redirect)
			}
			if tc.want == 302 && (redirect != target || res.Header().Get("Cache-Control") != "no-store" || res.Header().Get("Referrer-Policy") != "no-referrer") {
				t.Fatal("unexpected redirect target or headers")
			}
		})
	}
}
