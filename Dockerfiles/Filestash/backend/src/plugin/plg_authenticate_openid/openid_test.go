package plg_authenticate_openid

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/golang-jwt/jwt/v5"
	"github.com/mickael-kerjean/filestash/server/pkg/admin"
	"github.com/mickael-kerjean/filestash/server/pkg/config"
	"github.com/mickael-kerjean/filestash/server/pkg/core"
	"github.com/mickael-kerjean/filestash/server/pkg/env"
	"github.com/mickael-kerjean/filestash/server/pkg/session"
	"github.com/mickael-kerjean/filestash/server/pkg/utils"
	"golang.org/x/oauth2"
)

func TestSSOOnlyAdmin(t *testing.T) {
	t.Setenv("FILESTASH_SSO_ONLY", "false")
	previous := admin.NewAdminToken()
	t.Setenv("FILESTASH_SSO_ONLY", "true")
	config.InitSecretDerivate("0123456789abcdef")
	config.Config.Get("general.cookie_timeout").Set(125)
	before := time.Now()
	current := admin.NewAdminToken()
	if previous.IsAdmin() || !current.IsAdmin() {
		t.Fatal("enabling SSO must require a fresh admin session")
	}
	const lifetime = 125 * time.Minute
	if current.Expire.Before(before.Add(lifetime)) || current.Expire.After(time.Now().Add(lifetime)) {
		t.Fatal("admin token must expire with the storage session")
	}
	login := httptest.NewRecorder()
	if _, err := admin.SetSession(login, true); err != nil {
		t.Fatal(err)
	}
	if cookies := login.Result().Cookies(); len(cookies) != 1 || cookies[0].MaxAge != int(lifetime/time.Second) {
		t.Fatal("admin cookie must expire with the storage session")
	}
	w := httptest.NewRecorder()
	admin.AdminSessionAuthenticate(nil, w, httptest.NewRequest("POST", "/admin/api/session", nil))
	if w.Code != http.StatusForbidden || len(w.Result().Cookies()) != 0 {
		t.Fatal("admin password login must be disabled")
	}
}

func TestSSOOnlySession(t *testing.T) {
	t.Setenv("FILESTASH_SSO_ONLY", "true")
	config.InitSecretDerivate("0123456789abcdef")
	config.Config.Get("general.cookie_timeout").Set(30)
	for _, tc := range []struct {
		method, peer string
		age          time.Duration
		allowed      bool
	}{
		{"", "192.0.2.1:80", 0, false},
		{"openid", "192.0.2.1:80", time.Minute, true},
		{"openid", "192.0.2.1:80", time.Hour, false},
		{"sftp", "192.0.2.1:80", 0, false},
		{"sftp", "127.0.0.1:80", 0, true},
	} {
		payload, _ := json.Marshal(map[string]string{
			"timestamp": time.Now().Add(-tc.age).Format(time.RFC3339), "filestash_auth": tc.method,
			"filestash_user": "alice", "filestash_account": "stable-id",
		})
		token, err := utils.EncryptString(env.SECRET_KEY_DERIVATE_FOR_USER, string(payload))
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("GET", "/api/session", nil)
		req.RemoteAddr = tc.peer
		req.Header.Set("Authorization", "Bearer "+token)
		app := &core.App{Context: req.Context(), Authorization: token}
		got, err := session.FromRequest(req, app)
		if (err == nil) != tc.allowed || got["filestash_auth"] != "" ||
			got["filestash_user"] != "" || got["filestash_account"] != "" {
			t.Fatalf("unexpected session result for %+v", tc)
		}
		want := session.Identity{}
		if tc.allowed && tc.method == "openid" {
			want = session.Identity{Method: "openid", Username: "alice", Account: "stable-id"}
		} else if tc.allowed && tc.method == "sftp" {
			want = session.Identity{Method: "sftp"}
		}
		if session.IdentityFromContext(app.Context) != want {
			t.Fatalf("unexpected request identity for %+v", tc)
		}
	}
}

func TestShareKeepsItsOwnScope(t *testing.T) {
	t.Setenv("FILESTASH_SSO_ONLY", "true")
	config.InitSecretDerivate("0123456789abcdef")
	// A share can outlive the owner's login without inheriting their identity.
	token, err := utils.EncryptString(env.SECRET_KEY_DERIVATE_FOR_USER, `{
		"type":"local","path":"/","timestamp":"2020-01-01T00:00:00Z",
		"filestash_auth":"openid","filestash_user":"alice","filestash_account":"stable-id"
	}`)
	if err != nil {
		t.Fatal(err)
	}
	app := &core.App{Context: t.Context(), Share: core.Share{Id: "link", Auth: token, Path: "/shared/"}}
	got, err := session.FromRequest(httptest.NewRequest("GET", "/api/files/ls", nil), app)
	if err != nil || len(got) != 3 || got["type"] != "local" || got["path"] != "/shared/" ||
		session.IdentityFromContext(app.Context) != (session.Identity{}) {
		t.Fatal("share must restore only its scoped storage credentials")
	}
}

// Exercise the plugin against a TLS issuer that enforces S256 even when
// code_challenge_methods_supported is omitted from its discovery document.
func TestOpenID(t *testing.T) {
	config.InitSecretDerivate("0123456789abcdef")
	config.Config.Get("general.host").Set("drive.test")
	config.Config.Get("middleware.attribute_mapping.related_backend").Set("local, S3")
	t.Setenv("FILESTASH_OIDC_ADMIN_GROUP", "admin")
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	var issuer, challenge, raw string
	var discoveries, exchanges, keys int
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			discoveries++
			json.NewEncoder(w).Encode(map[string]string{
				"issuer": issuer, "jwks_uri": issuer + "/keys",
				"authorization_endpoint": issuer + "/authorize", "token_endpoint": issuer + "/token",
			})
		case "/keys":
			keys++
			json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey, Use: "sig"}}})
		case "/token":
			exchanges++
			verifier := r.FormValue("code_verifier")
			if verifier == "" || oauth2.S256ChallengeFromVerifier(verifier) != challenge ||
				r.FormValue("code") != "test-code" || r.FormValue("redirect_uri") != "https://drive.test/api/session/auth/" {
				http.Error(w, "bad exchange", 400)
				return
			}
			json.NewEncoder(w).Encode(map[string]string{"access_token": "test-access", "id_token": raw})
		default:
			t.Errorf("unexpected request to %q", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	issuer = server.URL
	old := http.DefaultClient
	http.DefaultClient = server.Client()
	t.Cleanup(func() { http.DefaultClient = old })
	p := &OpenID{}
	params := map[string]string{"OpenID_Config_URL": issuer + "/.well-known/openid-configuration", "Client_ID": "drive",
		"Client_Secret": "test", "Scope": "openid groups"}
	unmapped := httptest.NewRequest("GET", "/api/session/auth/?label=SFTP", nil)
	if p.EntryPoint(params, unmapped, httptest.NewRecorder()) == nil {
		t.Fatal("accepted unmapped storage")
	}
	for _, tc := range []struct {
		name  string
		field string
		value any
		want  string // empty means the entire login must fail
	}{
		{"member", "groups", []string{"users", "admin"}, "true"},
		{"nonmember", "groups", []string{"administrators", "other,admin"}, "false"},
		{"not an array", "groups", "admin", "false"},
		{"no groups", "groups", nil, "false"},
		{"wrong client", "aud", "other", ""},
		{"ambiguous client", "aud", []string{"drive", "other"}, ""},
		{"wrong party", "azp", "other", ""},
		{"expired", "exp", 1, ""},
		{"missing issue time", "iat", nil, ""},
		{"future issue time", "iat", time.Now().Add(time.Hour).Unix(), ""},
		{"missing subject", "sub", "", ""},
		{"missing issuer", "iss", "", ""},
		{"different browser", "nonce", "other", ""},
		{"wrong issuer", "iss", "https://other.invalid", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "https://drive.test/api/session/auth/?label=local&next=/admin/shares", nil)
			res := httptest.NewRecorder()
			if err := p.EntryPoint(params, req, res); err != nil {
				t.Fatal(err)
			}
			location, err := url.Parse(res.Header().Get("Location"))
			if err != nil {
				t.Fatal(err)
			}
			q := location.Query()
			if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" ||
				q.Get("code_challenge") == challenge || q.Get("nonce") == "" || q.Get("state") == "" {
				t.Fatal("expected fresh PKCE, state and nonce")
			}
			challenge = q.Get("code_challenge")
			cookie := res.Result().Cookies()[0]
			if !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteLaxMode {
				t.Fatal("expected a protected login cookie")
			}
			params["oidc_login"] = cookie.Value
			claims := jwt.MapClaims{
				"iss": issuer, "aud": "drive", "sub": "user", "nonce": q.Get("nonce"),
				"iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix(), "groups": []string{"admin"},
				"filestash_admin": "true", "filestash_account": "untrusted", "next": "https://other.invalid",
			}
			claims[tc.field] = tc.value
			raw, err = jwt.NewWithClaims(jwt.SigningMethodRS256, claims).SignedString(key)
			if err != nil {
				t.Fatal(err)
			}
			form := map[string]string{"code": "test-code", "state": "wrong-state", "label": "S3"}
			before := exchanges
			if _, err := p.Callback(form, params, httptest.NewRecorder()); err == nil || before != exchanges {
				t.Fatal("state mismatch must fail before code exchange")
			}
			form["state"] = q.Get("state")
			delete(params, "oidc_login")
			form["oidc_login"] = cookie.Value
			if _, err := p.Callback(form, params, httptest.NewRecorder()); err == nil || before != exchanges {
				t.Fatal("form input must not substitute for the browser cookie")
			}
			params["oidc_login"] = cookie.Value
			got, err := p.Callback(form, params, httptest.NewRecorder())
			if tc.want == "" {
				if err == nil {
					t.Fatal("accepted an invalid token")
				}
				return
			}
			if err != nil || got["filestash_label"] != "local" || got["filestash_admin"] != tc.want ||
				got["next"] != "/admin/shares" || got["sub"] != "user" || got["iss"] != issuer ||
				got["filestash_account"] != utils.Hash(issuer+"\x00user", 32) {
				t.Fatalf("unexpected login result (%v)", err)
			}
		})
	}
	if discoveries != 1 || keys != 1 {
		t.Fatalf("expected shared discovery and signing keys, got %d and %d requests", discoveries, keys)
	}
}
