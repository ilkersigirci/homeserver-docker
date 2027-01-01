package plg_handler_mcp

import (
	"crypto/rand"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/mickael-kerjean/filestash/server/pkg/core"
	"github.com/mickael-kerjean/filestash/server/pkg/env"
	"github.com/mickael-kerjean/filestash/server/pkg/utils"
	"golang.org/x/oauth2"
)

// Use Filestash's expiring cache so a redirect never carries storage credentials.
var codes = utils.NewAppCache(5, 1)
var challengePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
var verifierPattern = regexp.MustCompile(`^[A-Za-z0-9._~-]{43,128}$`)

type grant struct {
	token, client, redirect, challenge, resource string
	write                                        bool
}

func transportPath(r *http.Request) string {
	switch r.URL.Path {
	case env.WithBase("/sse"), env.WithBase("/messages"), env.WithBase("/.well-known/oauth-protected-resource/sse"):
		return "/sse"
	}
	return "/mcp"
}

func (s *Server) resource(r *http.Request) string {
	return s.baseURL(r) + env.WithBase(transportPath(r))
}

// Only legacy SSE clients may omit the resource indicator. validResource
// rejects any other audience before issuing or redeeming a code.
func (s *Server) grantResource(r *http.Request, q url.Values) string {
	base := s.baseURL(r)
	if endpoint := base + env.WithBase("/mcp"); q.Get("resource") == endpoint {
		return endpoint
	}
	return base + env.WithBase("/sse")
}

func (s *Server) checkOrigin(next core.HandlerFunc) core.HandlerFunc {
	return func(app *core.App, w http.ResponseWriter, r *http.Request) {
		if origins := r.Header.Values("Origin"); len(origins) > 1 || len(origins) == 1 && origins[0] != s.baseURL(r) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		next(app, w, r)
	}
}

// The version is a revocation switch, not a secret. Only /mcp can issue
// or accept a write grant. The read key stays compatible with SSE clients.
func (s *Server) canGrantWrite(r *http.Request, resource string) bool {
	return resource == s.baseURL(r)+env.WithBase("/mcp") && os.Getenv("FILESTASH_MCP_WRITE_VERSION") != ""
}

func writeAccessKey(resource string) string {
	return accessKey(resource + "#write:" + os.Getenv("FILESTASH_MCP_WRITE_VERSION"))
}

type access struct {
	app      *core.App
	writable bool
}

func (s *Server) open(r *http.Request) (*access, error) {
	token := ExtractToken(r)
	if len(r.Header.Values("Authorization")) != 1 || token == "" {
		return nil, utils.ErrNotAuthorized
	}
	resource := s.resource(r)
	if s.canGrantWrite(r, resource) {
		if storage, err := utils.DecryptString(writeAccessKey(resource), token); err == nil {
			app, err := restoreSession(r, storage)
			return &access{app, true}, err
		}
	}
	storage, err := utils.DecryptString(accessKey(resource), token)
	if err != nil {
		return nil, err
	}
	app, err := restoreSession(r, storage)
	return &access{app, false}, err
}

func (s *Server) unauthorized(w http.ResponseWriter, r *http.Request) {
	metadata := s.baseURL(r) + "/.well-known/oauth-protected-resource" + env.WithBase(transportPath(r))
	w.Header().Set("WWW-Authenticate", "Bearer resource_metadata=\""+metadata+"\"")
	w.Header().Set("Access-Control-Expose-Headers", "WWW-Authenticate")
	w.WriteHeader(http.StatusUnauthorized)
}

func oauthError(w http.ResponseWriter, code string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusBadRequest)
	json.NewEncoder(w).Encode(map[string]string{"error": code})
}

// Follow Filestash's key separation for admin, user and proof tokens.
// A public client ID, a browser cookie and an MCP bearer are never interchangeable.
func clientKey() string {
	return utils.Hash("MCP_CLIENT_"+env.SECRET_KEY, len(env.SECRET_KEY))
}

func accessKey(resource string) string {
	return utils.Hash("MCP_ACCESS_"+resource+"_"+env.SECRET_KEY, len(env.SECRET_KEY))
}

func loopback(host string) bool {
	return host == "localhost" || net.ParseIP(host).IsLoopback()
}

// Native clients can pick a new loopback listener port (RFC 8252 §7.3).
// Preserve every other byte of the registered URI.
func redirectKey(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || strings.Contains(raw, "#") {
		return "", utils.ErrNotValid
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil || q.Has("code") || q.Has("error") || q.Has("iss") || q.Has("state") {
		return "", utils.ErrNotValid
	}
	if u.Scheme == "https" {
		return raw, nil
	}
	if u.Scheme != "http" || !loopback(u.Hostname()) {
		return "", utils.ErrNotValid
	}
	host := strings.TrimSuffix(u.Host, ":"+u.Port())
	return strings.Replace(raw, "//"+u.Host, "//"+host, 1), nil
}

// The public client ID seals the registered callbacks. It survives a restart
// without retaining a row for every anonymous registration.
func register(redirects []any) (string, error) {
	if len(redirects) == 0 {
		return "", utils.ErrNotValid
	}
	keys := make([]string, len(redirects))
	for i, value := range redirects {
		raw, _ := value.(string)
		key, err := redirectKey(raw)
		if err != nil {
			return "", err
		}
		keys[i] = key
	}
	data, _ := json.Marshal(keys)
	return utils.EncryptString(clientKey(), string(data))
}

func validResource(q url.Values, resource string) bool {
	return len(q["resource"]) <= 1 && (q.Get("resource") == "" || q.Get("resource") == resource)
}

// The browser returns through OpenID, so check both legs.
func callbackURL(q url.Values, resource string) (*url.URL, error) {
	if !validResource(q, resource) || q.Get("code_challenge_method") != "S256" || !challengePattern.MatchString(q.Get("code_challenge")) {
		return nil, utils.ErrNotValid
	}
	key, err := redirectKey(q.Get("redirect_uri"))
	if err != nil {
		return nil, err
	}
	var keys []string
	data, err := utils.DecryptString(clientKey(), q.Get("client_id"))
	if err != nil || json.Unmarshal([]byte(data), &keys) != nil || !slices.Contains(keys, key) {
		return nil, utils.ErrNotValid
	}
	return url.Parse(q.Get("redirect_uri"))
}

func issueCode(token string, q url.Values, resource string, write bool) string {
	code := rand.Text()
	codes.SetKey(code, grant{token, q.Get("client_id"), q.Get("redirect_uri"), q.Get("code_challenge"), resource, write})
	return code
}

func redeem(form url.Values, resource string) (grant, bool) {
	code := form.Get("code")
	verifier := form.Get("code_verifier")
	if !validResource(form, resource) || !verifierPattern.MatchString(verifier) {
		return grant{}, false
	}
	challenge := oauth2.S256ChallengeFromVerifier(verifier)
	// Get and delete together so only one exchange can succeed.
	codes.Lock()
	defer codes.Unlock()
	value, _ := codes.Cache.Get(code)
	g, ok := value.(grant)
	if !ok || g.resource != resource || g.client != form.Get("client_id") || g.redirect != form.Get("redirect_uri") || g.challenge != challenge {
		return grant{}, false
	}
	codes.Cache.Delete(code)
	return g, true
}

// The native VFS mount table is the entire MCP namespace. Refuse other
// Drive sessions, including bearers minted before VFS was enabled.
func isMCPStorage(params map[string]string) bool {
	return params["type"] == "virtualfs" && (params["path"] == "" || params["path"] == "/")
}
