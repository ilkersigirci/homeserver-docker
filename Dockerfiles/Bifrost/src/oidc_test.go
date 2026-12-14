package handlers

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/maximhq/bifrost/framework/configstore"
	"github.com/maximhq/bifrost/framework/configstore/tables"
	"github.com/maximhq/bifrost/plugins/governance"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/valyala/fasthttp"
)

const (
	testOIDCAudience = "https://llm.example.test"
	testOIDCScope    = "llm:invoke"
)

// fakeOIDCProvider is an OpenID Connect provider: discovery, JWKS and UserInfo.
type fakeOIDCProvider struct {
	*httptest.Server
	// key signs the provider's tokens and is the only key its JWKS publishes, as kid.
	key crypto.Signer
	kid string
	// down makes every endpoint fail, as an unreachable provider does.
	down bool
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

// newTestOIDCHandler builds a handler for provider on a real sqlite store.
func newTestOIDCHandler(t *testing.T, provider *fakeOIDCProvider) (*OIDCHandler, *oidcTestKeys) {
	t.Helper()
	SetLogger(&mockLogger{})
	t.Setenv(envOIDCIssuer, provider.URL)
	t.Setenv(envOIDCAudience, testOIDCAudience)
	t.Setenv(envOIDCScope, testOIDCScope)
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
}

func TestOIDCHandlerConfiguration(t *testing.T) {
	SetLogger(&mockLogger{})
	store := newTestConfigStore(t)
	build := func(t *testing.T, issuer, audience string) (*OIDCHandler, error) {
		t.Setenv(envOIDCIssuer, issuer)
		t.Setenv(envOIDCAudience, audience)
		t.Setenv(envOIDCScope, "")
		return NewOIDCHandler(store, nil, nil)
	}

	t.Run("off without an issuer", func(t *testing.T) {
		h, err := build(t, "", testOIDCAudience)
		require.NoError(t, err)
		assert.Nil(t, h)
	})
	t.Run("on with an issuer and an audience; the scope is optional", func(t *testing.T) {
		h, err := build(t, "https://idp.example.test", testOIDCAudience)
		require.NoError(t, err)
		require.NotNil(t, h)
		assert.Empty(t, h.scope)
	})
	t.Run("an issuer without an audience is refused", func(t *testing.T) {
		_, err := build(t, "https://idp.example.test", "")
		assert.ErrorContains(t, err, envOIDCAudience)
	})
}
