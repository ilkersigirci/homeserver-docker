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
	"github.com/mickael-kerjean/filestash/server/pkg/config"
	"golang.org/x/oauth2"
)

// Exercise the plugin against a TLS issuer that enforces S256 even when
// code_challenge_methods_supported is omitted from its discovery document.
func TestOpenID(t *testing.T) {
	config.InitSecretDerivate("0123456789abcdef")
	config.Config.Get("general.host").Set("drive.test")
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
		{"missing subject", "sub", "", ""},
		{"different browser", "nonce", "other", ""},
		{"wrong issuer", "iss", "https://other.invalid", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "https://drive.test/api/session/auth/?next=/admin/shares", nil)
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
				"exp": time.Now().Add(time.Hour).Unix(), "groups": []string{"admin"},
				"filestash_admin": "true", "next": "https://other.invalid",
			}
			claims[tc.field] = tc.value
			raw, err = jwt.NewWithClaims(jwt.SigningMethodRS256, claims).SignedString(key)
			if err != nil {
				t.Fatal(err)
			}
			form := map[string]string{"code": "test-code", "state": "wrong-state"}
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
			if err != nil || got["filestash_admin"] != tc.want || got["next"] != "/admin/shares" || got["sub"] != "user" {
				t.Fatalf("unexpected login result (%v)", err)
			}
		})
	}
	if discoveries != 1 || keys != 1 {
		t.Fatalf("expected shared discovery and signing keys, got %d and %d requests", discoveries, keys)
	}
}
