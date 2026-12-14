package handlers

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/maximhq/bifrost/framework/configstore"
	"github.com/maximhq/bifrost/framework/configstore/tables"
	"github.com/maximhq/bifrost/framework/encrypt"
	"github.com/maximhq/bifrost/plugins/governance"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/valyala/fasthttp"
)

const (
	testOIDCAudience = "https://llm.example.test"
	testOIDCScope    = "llm:invoke"
	testOIDCClientID = "bifrost-dashboard"
	testOIDCRedirect = "https://bifrost.example.test" + oidcCallbackPath
)

// fakeOIDCProvider is an OpenID Connect provider: discovery, JWKS, UserInfo, and
// a token endpoint that enforces PKCE and returns the ID token the test prepared.
type fakeOIDCProvider struct {
	*httptest.Server
	// key signs the provider's tokens and is the only key its JWKS publishes, as kid.
	key crypto.Signer
	kid string
	// down makes every endpoint fail, as an unreachable provider does.
	down bool
	// challenge is the PKCE challenge of the login in progress; idClaims go in its ID token.
	challenge string
	idClaims  map[string]any
	// userInfo is the UserInfo answer for every access token.
	userInfo map[string]any
}

func newFakeOIDCProvider(t *testing.T) *fakeOIDCProvider {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	p := &fakeOIDCProvider{key: key, kid: "k1"}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                                p.URL,
			"authorization_endpoint":                p.URL + "/authorize",
			"token_endpoint":                        p.URL + "/token",
			"jwks_uri":                              p.URL + "/jwks",
			"userinfo_endpoint":                     p.URL + "/userinfo",
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: p.key.Public(), KeyID: p.kid, Use: "sig"}}})
	})
	mux.HandleFunc("/userinfo", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(p.userInfo)
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		verifier := sha256.Sum256([]byte(r.FormValue("code_verifier")))
		if r.FormValue("code") != "good-code" || base64.RawURLEncoding.EncodeToString(verifier[:]) != p.challenge {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "opaque", "token_type": "Bearer", "id_token": p.sign(t, p.key, "JWT", p.idClaims)})
	})
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if p.down {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(p.Close)
	return p
}

// rotate replaces the signing key with an ES256 one under a new key ID. The
// discovery document keeps naming RS256, as one read before the rotation does.
func (p *fakeOIDCProvider) rotate(t *testing.T) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	p.key, p.kid = key, "k2"
}

// sign returns a JWT with the given typ header ("" leaves it out) signed by key
// under the provider's current key ID.
func (p *fakeOIDCProvider) sign(t *testing.T, key any, typ string, claims map[string]any) string {
	t.Helper()
	algorithm := jose.RS256
	switch key.(type) {
	case *ecdsa.PrivateKey:
		algorithm = jose.ES256
	case []byte:
		algorithm = jose.HS256
	}
	options := (&jose.SignerOptions{}).WithHeader("kid", p.kid)
	if typ != "" {
		options = options.WithType(jose.ContentType(typ))
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: algorithm, Key: key}, options)
	require.NoError(t, err)
	payload, err := json.Marshal(claims)
	require.NoError(t, err)
	signed, err := signer.Sign(payload)
	require.NoError(t, err)
	token, err := signed.CompactSerialize()
	require.NoError(t, err)
	return token
}

// accessClaims are the claims of a valid access token, with overrides applied; a nil value drops the claim.
func (p *fakeOIDCProvider) accessClaims(overrides map[string]any) map[string]any {
	claims := map[string]any{
		"iss":   p.URL,
		"aud":   testOIDCAudience,
		"sub":   "user-1",
		"exp":   time.Now().Add(time.Hour).Unix(),
		"scope": "openid " + testOIDCScope,
		"email": "user@example.test",
	}
	for name, value := range overrides {
		if value == nil {
			delete(claims, name)
		} else {
			claims[name] = value
		}
	}
	return claims
}

// oidcTestKeys stands in for the governance store's by-ID index and the server's
// ReloadVirtualKey: reload installs the stored key in memory.
type oidcTestKeys struct {
	store configstore.ConfigStore
	mu    sync.Mutex
	byID  map[string]*tables.TableVirtualKey
}

func (k *oidcTestKeys) GetVirtualKeyByID(_ context.Context, id string) (*tables.TableVirtualKey, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	vk, ok := k.byID[id]
	return vk, ok
}

func (k *oidcTestKeys) reload(ctx context.Context, id string) (*tables.TableVirtualKey, error) {
	vk, err := k.store.GetVirtualKey(ctx, id)
	if err != nil {
		return nil, err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	k.byID[id] = vk
	return vk, nil
}

// newTestOIDCHandler builds a handler for provider on a real sqlite store, with
// access tokens and the dashboard login both on.
func newTestOIDCHandler(t *testing.T, provider *fakeOIDCProvider) (*OIDCHandler, *oidcTestKeys) {
	t.Helper()
	SetLogger(&mockLogger{})
	t.Setenv(envOIDCIssuer, provider.URL)
	t.Setenv(envOIDCAudience, testOIDCAudience)
	t.Setenv(envOIDCScope, testOIDCScope)
	t.Setenv(envOIDCClientID, testOIDCClientID)
	t.Setenv(envOIDCClientSecret, "secret")
	t.Setenv(envOIDCRedirectURL, testOIDCRedirect)
	t.Setenv(envOIDCAdminGroup, "admin")
	keys := &oidcTestKeys{store: newTestConfigStore(t), byID: map[string]*tables.TableVirtualKey{}}
	h, err := NewOIDCHandler(keys.store, keys, keys.reload)
	require.NoError(t, err)
	require.NotNil(t, h)
	return h, keys
}

// serveBearer runs the access token middleware for a request carrying bearer
// and reports whether it reached the next handler.
func serveBearer(h *OIDCHandler, bearer string, headers ...string) (ctx *fasthttp.RequestCtx, reached bool) {
	var req fasthttp.Request
	req.Header.Set("Authorization", "Bearer "+bearer)
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	ctx = initCtx(&req)
	h.AccessTokenMiddleware(func(*fasthttp.RequestCtx) { reached = true })(ctx)
	return ctx, reached
}

func TestOIDCAccessTokenBecomesTheUsersVirtualKey(t *testing.T) {
	provider := newFakeOIDCProvider(t)
	h, keys := newTestOIDCHandler(t, provider)
	token := provider.sign(t, provider.key, "at+jwt", provider.accessClaims(nil))

	ctx, reached := serveBearer(h, token, "x-api-key", "sk-bf-someone-elses")
	require.True(t, reached, string(ctx.Response.Body()))

	// The request now carries the user's key and nothing else.
	presented := string(ctx.Request.Header.Peek(string(schemas.BifrostContextKeyVirtualKey)))
	assert.True(t, strings.HasPrefix(presented, governance.VirtualKeyPrefix), presented)
	assert.Empty(t, ctx.Request.Header.Peek("Authorization"))
	assert.Empty(t, ctx.Request.Header.Peek("x-api-key"))

	// The key was created for the subject, with no access until an administrator grants it.
	stored, err := keys.store.GetVirtualKeys(context.Background())
	require.NoError(t, err)
	require.Len(t, stored, 1)
	vk := stored[0]
	assert.Equal(t, presented, vk.Value.GetValue())
	assert.Equal(t, "user@example.test (user-1)", vk.Name)
	assert.Equal(t, map[string]string{oidcSubjectMetadataKey: "user-1"}, vk.Metadata)
	assert.True(t, vk.IsActiveValue())
	assert.False(t, vk.AllowAllProviders)
	assert.Empty(t, vk.ProviderConfigs)

	// A later token of the same user, and a renamed key, resolve to the same key.
	vk.Name = "renamed by an administrator"
	require.NoError(t, keys.store.UpdateVirtualKey(context.Background(), &vk))
	later := provider.sign(t, provider.key, "application/at+jwt", provider.accessClaims(map[string]any{"email": "new@example.test"}))
	ctx, reached = serveBearer(h, later)
	require.True(t, reached, string(ctx.Response.Body()))
	assert.Equal(t, presented, string(ctx.Request.Header.Peek(string(schemas.BifrostContextKeyVirtualKey))))

	// Another user gets another key. Their token names nobody, so UserInfo does;
	// its answer for a different subject is not theirs to be named by.
	names := map[string]string{}
	for subject, userInfo := range map[string]map[string]any{
		"user-2": {"sub": "user-2", "email": "second@example.test"},
		"user-3": {"sub": "user-3", "name": "Third User"},
		"user-4": {"sub": "someone-else", "email": "other@example.test"},
	} {
		provider.userInfo = userInfo
		ctx, reached = serveBearer(h, provider.sign(t, provider.key, "at+jwt", provider.accessClaims(map[string]any{"sub": subject, "email": nil})))
		require.True(t, reached, string(ctx.Response.Body()))
		assert.NotEqual(t, presented, string(ctx.Request.Header.Peek(string(schemas.BifrostContextKeyVirtualKey))))
	}
	stored, err = keys.store.GetVirtualKeys(context.Background())
	require.NoError(t, err)
	for _, vk := range stored {
		names[vk.Metadata[oidcSubjectMetadataKey]] = vk.Name
	}
	assert.Equal(t, map[string]string{
		"user-1": "renamed by an administrator",
		"user-2": "second@example.test (user-2)",
		"user-3": "Third User (user-3)",
		"user-4": "user-4",
	}, names)
}

func TestOIDCAccessTokenRefusals(t *testing.T) {
	provider := newFakeOIDCProvider(t)
	h, keys := newTestOIDCHandler(t, provider)
	otherKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	tests := []struct {
		name      string
		typ       string // "" is a valid at+jwt; "-" leaves the header out
		key       any
		overrides map[string]any
		status    int
		challenge string
	}{
		{name: "an ID token", typ: "JWT", status: fasthttp.StatusUnauthorized, challenge: "invalid_token"},
		{name: "an untyped token", typ: "-", status: fasthttp.StatusUnauthorized, challenge: "invalid_token"},
		{name: "another audience", overrides: map[string]any{"aud": "https://other.example.test"}, status: fasthttp.StatusUnauthorized, challenge: "invalid_token"},
		{name: "expired", overrides: map[string]any{"exp": time.Now().Add(-time.Minute).Unix()}, status: fasthttp.StatusUnauthorized, challenge: "invalid_token"},
		{name: "no expiry", overrides: map[string]any{"exp": nil}, status: fasthttp.StatusUnauthorized, challenge: "invalid_token"},
		{name: "no subject", overrides: map[string]any{"sub": " "}, status: fasthttp.StatusUnauthorized, challenge: "invalid_token"},
		{name: "another key's signature", key: otherKey, status: fasthttp.StatusUnauthorized, challenge: "invalid_token"},
		{name: "no scope", overrides: map[string]any{"scope": nil}, status: fasthttp.StatusForbidden, challenge: "insufficient_scope"},
		{name: "another scope", overrides: map[string]any{"scope": "openid llm:invoke:extra"}, status: fasthttp.StatusForbidden, challenge: "insufficient_scope"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			typ, key := tt.typ, any(provider.key)
			switch typ {
			case "":
				typ = "at+jwt"
			case "-":
				typ = ""
			}
			if tt.key != nil {
				key = tt.key
			}
			ctx, reached := serveBearer(h, provider.sign(t, key, typ, provider.accessClaims(tt.overrides)))
			assert.False(t, reached)
			assert.Equal(t, tt.status, ctx.Response.StatusCode(), string(ctx.Response.Body()))
			assert.Equal(t, `Bearer error="`+tt.challenge+`"`, string(ctx.Response.Header.Peek("WWW-Authenticate")))
		})
	}
	stored, err := keys.store.GetVirtualKeys(context.Background())
	require.NoError(t, err)
	assert.Empty(t, stored, "a refused token must not provision a key")
}

// Credentials that are not this provider's access tokens keep their native handling.
func TestOIDCAccessTokenLeavesOtherCredentialsAlone(t *testing.T) {
	provider := newFakeOIDCProvider(t)
	h, _ := newTestOIDCHandler(t, provider)

	for name, bearer := range map[string]string{
		"a virtual key":             "sk-bf-0000",
		"a session token":           "9b2f7a5e-7c1c-4f0e-9d53-0c1f6f1c2a11",
		"another issuer's JWT":      provider.sign(t, provider.key, "at+jwt", provider.accessClaims(map[string]any{"iss": "https://bifrost.example.test"})),
		"a symmetric signature":     provider.sign(t, []byte("0123456789abcdef0123456789abcdef"), "at+jwt", provider.accessClaims(nil)),
		"something shaped like JWT": "eyJhbGciOiJSUzI1NiJ9.e30",
	} {
		t.Run(name, func(t *testing.T) {
			ctx, reached := serveBearer(h, bearer)
			assert.True(t, reached)
			assert.Equal(t, "Bearer "+bearer, string(ctx.Request.Header.Peek("Authorization")))
			assert.Empty(t, ctx.Request.Header.Peek(string(schemas.BifrostContextKeyVirtualKey)))
		})
	}
}

func TestOIDCAccessTokenWaitsForTheProvider(t *testing.T) {
	provider := newFakeOIDCProvider(t)
	h, _ := newTestOIDCHandler(t, provider)
	token := provider.sign(t, provider.key, "at+jwt", provider.accessClaims(nil))

	provider.down = true
	ctx, reached := serveBearer(h, token)
	assert.False(t, reached)
	assert.Equal(t, fasthttp.StatusServiceUnavailable, ctx.Response.StatusCode())

	provider.down = false
	_, reached = serveBearer(h, token)
	assert.True(t, reached, "discovery is retried once the provider is back")

	// Verified against the cached keys while the provider is down again.
	provider.down = true
	_, reached = serveBearer(h, token)
	assert.True(t, reached)
}

// A provider may replace its signing key, and the algorithm, while Bifrost runs.
func TestOIDCFollowsSigningKeyRotation(t *testing.T) {
	provider := newFakeOIDCProvider(t)
	h, _ := newTestOIDCHandler(t, provider)
	retired := provider.sign(t, provider.key, "at+jwt", provider.accessClaims(nil))
	_, reached := serveBearer(h, retired)
	require.True(t, reached)

	provider.rotate(t)
	_, reached = serveBearer(h, provider.sign(t, provider.key, "at+jwt", provider.accessClaims(nil)))
	assert.True(t, reached, "an access token signed with the new key")
	ctx, reached := serveBearer(h, retired)
	assert.False(t, reached, "an access token signed with the retired key")
	assert.Equal(t, fasthttp.StatusUnauthorized, ctx.Response.StatusCode())

	authorize, flowCookie := startTestLogin(t, h, provider)
	provider.idClaims = map[string]any{
		"iss": provider.URL, "aud": testOIDCClientID, "sub": "admin-1", "exp": time.Now().Add(time.Hour).Unix(),
		"nonce": authorize.Get("nonce"), "groups": []string{"admin"},
	}
	ctx = finishTestLogin(h, flowCookie, "code=good-code&state="+authorize.Get("state"))
	assert.NotContains(t, string(ctx.Response.Header.Peek("Location")), "sso_error", "an ID token signed with the new key")
}

func TestOIDCHandlerConfiguration(t *testing.T) {
	SetLogger(&mockLogger{})
	store := newTestConfigStore(t)
	all := map[string]string{
		envOIDCIssuer: "https://idp.example.test", envOIDCAudience: testOIDCAudience, envOIDCScope: testOIDCScope,
		envOIDCClientID: testOIDCClientID, envOIDCClientSecret: "secret", envOIDCRedirectURL: testOIDCRedirect, envOIDCAdminGroup: "admin",
	}
	build := func(t *testing.T, unset ...string) (*OIDCHandler, error) {
		for name, value := range all {
			t.Setenv(name, value)
		}
		for _, name := range unset {
			t.Setenv(name, "")
		}
		return NewOIDCHandler(store, nil, nil)
	}

	t.Run("off without an issuer", func(t *testing.T) {
		h, err := build(t, envOIDCIssuer)
		require.NoError(t, err)
		assert.Nil(t, h)
	})
	t.Run("access tokens only", func(t *testing.T) {
		h, err := build(t, envOIDCClientID, envOIDCClientSecret, envOIDCRedirectURL, envOIDCAdminGroup)
		require.NoError(t, err)
		assert.Nil(t, h.login)
		assert.False(t, oidcLoginEnabled.Load())
	})
	t.Run("dashboard login only", func(t *testing.T) {
		h, err := build(t, envOIDCAudience)
		require.NoError(t, err)
		assert.NotNil(t, h.login)
		assert.True(t, oidcLoginEnabled.Load())
	})
	t.Run("a login without its admin group is refused", func(t *testing.T) {
		_, err := build(t, envOIDCAdminGroup)
		assert.ErrorContains(t, err, envOIDCAdminGroup)
	})
	t.Run("the login switches are off by default", func(t *testing.T) {
		_, err := build(t)
		require.NoError(t, err)
		assert.False(t, oidcSSOOnly.Load())
		assert.False(t, oidcAutoRedirect.Load())
	})
	t.Run("the login switches", func(t *testing.T) {
		t.Setenv(envOIDCSSOOnly, "true")
		t.Setenv(envOIDCAutoRedirect, "true")
		_, err := build(t)
		require.NoError(t, err)
		assert.True(t, oidcSSOOnly.Load())
		assert.True(t, oidcAutoRedirect.Load())
	})
	for _, name := range []string{envOIDCSSOOnly, envOIDCAutoRedirect} {
		t.Run(name+" without the dashboard login is refused", func(t *testing.T) {
			t.Setenv(name, "true")
			_, err := build(t, envOIDCClientID, envOIDCClientSecret, envOIDCRedirectURL, envOIDCAdminGroup)
			assert.ErrorContains(t, err, name)
		})
		t.Run(name+" must be a boolean", func(t *testing.T) {
			t.Setenv(name, "yes please")
			_, err := build(t)
			assert.ErrorContains(t, err, name)
		})
	}
	t.Run("an issuer with nothing to do is refused", func(t *testing.T) {
		_, err := build(t, envOIDCAudience, envOIDCClientID, envOIDCClientSecret, envOIDCRedirectURL, envOIDCAdminGroup)
		assert.Error(t, err)
	})
	assert.True(t, isAPIRouteWhitelistedAmong(oidcLoginPath, nil))
	assert.True(t, isAPIRouteWhitelistedAmong(oidcCallbackPath, nil))
}

// responseCookie returns the named Set-Cookie of ctx's response.
func responseCookie(t *testing.T, ctx *fasthttp.RequestCtx, name string) *fasthttp.Cookie {
	t.Helper()
	cookie := &fasthttp.Cookie{}
	cookie.SetKey(name)
	require.True(t, ctx.Response.Header.Cookie(cookie), "no %s cookie", name)
	return cookie
}

// startTestLogin runs the login redirect and returns the provider URL it sent
// the browser to and the flow cookie it set.
func startTestLogin(t *testing.T, h *OIDCHandler, provider *fakeOIDCProvider) (url.Values, string) {
	t.Helper()
	var req fasthttp.Request
	req.SetRequestURI(oidcLoginPath + "?goto=%2Fworkspace%2Flogs")
	req.Header.Set("X-Forwarded-Proto", "https")
	ctx := initCtx(&req)
	h.startLogin(ctx)
	require.Equal(t, fasthttp.StatusFound, ctx.Response.StatusCode())
	location, err := url.Parse(string(ctx.Response.Header.Peek("Location")))
	require.NoError(t, err)
	require.Equal(t, provider.URL+"/authorize", location.Scheme+"://"+location.Host+location.Path)
	cookie := responseCookie(t, ctx, oidcFlowCookie)
	assert.True(t, cookie.HTTPOnly())
	assert.True(t, cookie.Secure())
	assert.Equal(t, fasthttp.CookieSameSiteLaxMode, cookie.SameSite())
	provider.challenge = location.Query().Get("code_challenge")
	return location.Query(), string(cookie.Value())
}

// finishTestLogin runs the callback as the provider's redirect back would.
func finishTestLogin(h *OIDCHandler, flowCookie, query string) *fasthttp.RequestCtx {
	var req fasthttp.Request
	req.SetRequestURI(oidcCallbackPath + "?" + query)
	if flowCookie != "" {
		req.Header.SetCookie(oidcFlowCookie, flowCookie)
	}
	ctx := initCtx(&req)
	h.finishLogin(ctx)
	return ctx
}

func TestOIDCDashboardLogin(t *testing.T) {
	provider := newFakeOIDCProvider(t)
	h, keys := newTestOIDCHandler(t, provider)

	authorize, flowCookie := startTestLogin(t, h, provider)
	assert.Equal(t, testOIDCClientID, authorize.Get("client_id"))
	assert.Equal(t, testOIDCRedirect, authorize.Get("redirect_uri"))
	assert.Equal(t, "code", authorize.Get("response_type"))
	assert.Equal(t, "openid email groups", authorize.Get("scope"))
	assert.Equal(t, "S256", authorize.Get("code_challenge_method"))
	assert.NotEmpty(t, authorize.Get("state"))
	provider.idClaims = map[string]any{
		"iss": provider.URL, "aud": testOIDCClientID, "sub": "admin-1", "exp": time.Now().Add(time.Hour).Unix(),
		"nonce": authorize.Get("nonce"), "email": "admin@example.test", "groups": []string{"users", "admin"},
	}

	ctx := finishTestLogin(h, flowCookie, "code=good-code&state="+authorize.Get("state"))
	require.Equal(t, fasthttp.StatusFound, ctx.Response.StatusCode())
	assert.Equal(t, "/login?auto_redirect=false&goto=%2Fworkspace%2Flogs", string(ctx.Response.Header.Peek("Location")))
	assert.Empty(t, responseCookie(t, ctx, oidcFlowCookie).Value(), "the attempt cookie is spent")

	// The cookie is a native session: the auth middleware accepts it.
	sessionCookie := responseCookie(t, ctx, "token")
	assert.True(t, sessionCookie.HTTPOnly())
	session, err := keys.store.GetSession(context.Background(), string(sessionCookie.Value()))
	require.NoError(t, err)
	assert.WithinDuration(t, time.Now().Add(oidcSessionTTL), session.ExpiresAt, time.Minute)
	assert.True(t, validateSession(nil, keys.store, session.Token))
}

func TestOIDCDashboardLoginRefusals(t *testing.T) {
	provider := newFakeOIDCProvider(t)
	h, _ := newTestOIDCHandler(t, provider)

	tests := []struct {
		name string
		// claims edits the ID token of an otherwise valid login; query and cookie edit its callback.
		claims func(claims map[string]any)
		query  func(state string) string
		cookie func(flowCookie string) string
	}{
		{name: "not in the admin group", claims: func(c map[string]any) { c["groups"] = []string{"users"} }},
		{name: "no groups claim", claims: func(c map[string]any) { delete(c, "groups") }},
		{name: "another login's nonce", claims: func(c map[string]any) { c["nonce"] = "stale" }},
		{name: "an ID token for another client", claims: func(c map[string]any) { c["aud"] = "other-client" }},
		{name: "another state", query: func(string) string { return "code=good-code&state=forged" }},
		{name: "no login in this browser", cookie: func(string) string { return "" }},
		{name: "a code the provider refuses", query: func(state string) string { return "code=bad-code&state=" + state }},
		{name: "the provider's own error", query: func(state string) string { return "error=access_denied&state=" + state }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			authorize, flowCookie := startTestLogin(t, h, provider)
			provider.idClaims = map[string]any{
				"iss": provider.URL, "aud": testOIDCClientID, "sub": "admin-1", "exp": time.Now().Add(time.Hour).Unix(),
				"nonce": authorize.Get("nonce"), "groups": []string{"admin"},
			}
			query := "code=good-code&state=" + authorize.Get("state")
			if tt.claims != nil {
				tt.claims(provider.idClaims)
			}
			if tt.query != nil {
				query = tt.query(authorize.Get("state"))
			}
			if tt.cookie != nil {
				flowCookie = tt.cookie(flowCookie)
			}

			ctx := finishTestLogin(h, flowCookie, query)
			require.Equal(t, fasthttp.StatusFound, ctx.Response.StatusCode())
			assert.True(t, strings.HasPrefix(string(ctx.Response.Header.Peek("Location")), "/login?sso_error=1"), string(ctx.Response.Header.Peek("Location")))
			session := &fasthttp.Cookie{}
			session.SetKey("token")
			assert.False(t, ctx.Response.Header.Cookie(session), "a refused login must not start a session")
		})
	}
}

// TestOIDCLoginSwitches covers the session handler's side of the two switches:
// it reports both to the login page, and SSO only closes its password login.
func TestOIDCLoginSwitches(t *testing.T) {
	SetLogger(&mockLogger{})
	store := newTestConfigStore(t)
	hash, err := encrypt.Hash("password")
	require.NoError(t, err)
	require.NoError(t, store.UpdateAuthConfig(context.Background(), &configstore.AuthConfig{
		AdminUserName: schemas.NewSecretVar("admin"), AdminPassword: schemas.NewSecretVar(hash), IsEnabled: true,
	}))
	sessions := &SessionHandler{configStore: store}
	t.Cleanup(func() {
		oidcSSOOnly.Store(false)
		oidcAutoRedirect.Store(false)
	})
	passwordLogin := func() *fasthttp.RequestCtx {
		var req fasthttp.Request
		req.Header.SetMethod(fasthttp.MethodPost)
		req.SetRequestURI("/api/session/login")
		req.SetBodyString(`{"username":"admin","password":"password"}`)
		ctx := &fasthttp.RequestCtx{}
		ctx.Init(&req, nil, nil)
		sessions.login(ctx)
		return ctx
	}
	reported := func() map[string]any {
		ctx := &fasthttp.RequestCtx{}
		ctx.Init(&fasthttp.Request{}, nil, nil)
		sessions.isAuthEnabled(ctx)
		var body map[string]any
		require.NoError(t, json.Unmarshal(ctx.Response.Body(), &body), string(ctx.Response.Body()))
		return body
	}

	oidcSSOOnly.Store(false)
	oidcAutoRedirect.Store(false)
	ctx := passwordLogin()
	require.Equal(t, fasthttp.StatusOK, ctx.Response.StatusCode(), string(ctx.Response.Body()))
	assert.NotEmpty(t, responseCookie(t, ctx, "token").Value())
	assert.Equal(t, false, reported()["sso_only"])
	assert.Equal(t, false, reported()["sso_auto_redirect"])

	oidcSSOOnly.Store(true)
	oidcAutoRedirect.Store(true)
	ctx = passwordLogin()
	assert.Equal(t, fasthttp.StatusForbidden, ctx.Response.StatusCode())
	assert.Empty(t, ctx.Response.Header.PeekCookie("token"), "the correct password starts no session")
	assert.Equal(t, true, reported()["sso_only"])
	assert.Equal(t, true, reported()["sso_auto_redirect"])
}
