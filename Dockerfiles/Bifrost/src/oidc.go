package handlers

import (
	"cmp"
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/fasthttp/router"
	"github.com/go-jose/go-jose/v4"
	"github.com/google/uuid"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/maximhq/bifrost/framework/configstore"
	"github.com/maximhq/bifrost/framework/configstore/tables"
	"github.com/maximhq/bifrost/plugins/governance"
	"github.com/maximhq/bifrost/transports/v2/bifrost-http/lib"
	"github.com/valyala/fasthttp"
	"golang.org/x/oauth2"
)

// Settings, read once at startup. BIFROST_OIDC_ISSUER turns the handler on; each
// feature below then needs its own variables.
const (
	envOIDCIssuer = "BIFROST_OIDC_ISSUER"
	// Inference: the audience (RFC 8707 resource) access tokens must carry, and
	// optionally a scope they must hold.
	envOIDCAudience = "BIFROST_OIDC_AUDIENCE"
	envOIDCScope    = "BIFROST_OIDC_SCOPE"
	// Dashboard login: the OAuth client, its registered callback URL, and the
	// provider group whose members may sign in.
	envOIDCClientID     = "BIFROST_OIDC_CLIENT_ID"
	envOIDCClientSecret = "BIFROST_OIDC_CLIENT_SECRET"
	envOIDCRedirectURL  = "BIFROST_OIDC_REDIRECT_URL"
	envOIDCAdminGroup   = "BIFROST_OIDC_ADMIN_GROUP"
	// Optional switches of that login, true or false. SSO only refuses the
	// password login; auto redirect sends the login page straight to the provider.
	envOIDCSSOOnly      = "BIFROST_OIDC_SSO_ONLY"
	envOIDCAutoRedirect = "BIFROST_OIDC_AUTO_REDIRECT"
)

const (
	oidcLoginPath    = "/api/session/oidc/login"
	oidcCallbackPath = "/api/session/oidc/callback"
	// oidcFlowCookie carries one login attempt's state, nonce and PKCE verifier
	// from the login redirect to the callback.
	oidcFlowCookie = "bifrost_oidc_flow"
	oidcFlowTTL    = 10 * time.Minute
	// oidcSessionTTL is shorter than a password session (see SessionHandler.login):
	// a login reads the admin group once, so this bounds how long leaving the
	// group goes unnoticed, and signing in again is one click.
	oidcSessionTTL = 24 * time.Hour
	oidcMaxGotoLen = 512
	// oidcNoAutoRedirect is the login page query that turns the auto redirect
	// off for one visit; an operator can also type it to reach the password form.
	oidcNoAutoRedirect = "auto_redirect=false"
	// oidcSubjectMetadataKey records the provider subject on a provisioned key.
	oidcSubjectMetadataKey = "oidc_sub"
)

// oidcSigningAlgorithms are the signatures a token may carry. Asymmetric only:
// the provider's published keys verify them. The list is fixed here because a
// discovery document names the ID token algorithms only, and is read once.
var oidcSigningAlgorithms = []jose.SignatureAlgorithm{
	jose.RS256, jose.RS384, jose.RS512,
	jose.ES256, jose.ES384, jose.ES512,
	jose.PS256, jose.PS384, jose.PS512,
	jose.EdDSA,
}

// oidcVirtualKeyNamespace is the UUIDv5 namespace of provisioned virtual key IDs.
var oidcVirtualKeyNamespace = uuid.NewSHA1(uuid.NameSpaceURL, []byte("bifrost:oidc:virtual-key"))

// What the session handler tells the login page: whether to offer the dashboard
// login, and that login's two switches. oidcSSOOnly also makes the session
// handler refuse a password login.
var oidcLoginEnabled, oidcSSOOnly, oidcAutoRedirect atomic.Bool

// The login routes are public by protocol: they are how a browser gets a session.
func init() {
	apiSystemWhitelistedRoutes = append(apiSystemWhitelistedRoutes, oidcLoginPath, oidcCallbackPath)
}

// OIDCHandler signs callers in through one OpenID Connect provider.
//
// On inference routes an RFC 9068 access token from the provider acts as the
// caller's own virtual key, so governance applies that key's models, budgets
// and rate limits exactly as if the key had been presented. The key is created
// on the token's first use with no provider access, for an administrator to
// grant.
//
// On the dashboard a member of the admin group signs in with the authorization
// code flow and gets the same session a password login creates.
type OIDCHandler struct {
	issuer     string
	audience   string         // "" turns access tokens off
	scope      string         // "" requires none
	login      *oauth2.Config // nil turns the dashboard login off; Endpoint is filled in per request
	adminGroup string

	store configstore.ConfigStore
	cache VirtualKeyCache
	// reload installs a stored virtual key in the governance store and returns it.
	reload func(ctx context.Context, id string) (*tables.TableVirtualKey, error)

	// ctx carries the HTTP client every provider call uses. It is never a
	// request context: go-oidc keeps it for later key fetches.
	ctx      context.Context
	mu       sync.Mutex
	provider *oidc.Provider
}

// NewOIDCHandler builds the handler from the BIFROST_OIDC_* environment. It
// returns nil when no issuer is set, and an error when a feature is half
// configured, so a typo stops the boot instead of silently leaving it off.
func NewOIDCHandler(store configstore.ConfigStore, cache VirtualKeyCache, reload func(ctx context.Context, id string) (*tables.TableVirtualKey, error)) (*OIDCHandler, error) {
	issuer := os.Getenv(envOIDCIssuer)
	if issuer == "" {
		return nil, nil
	}
	if store == nil {
		return nil, fmt.Errorf("%s needs the config store", envOIDCIssuer)
	}
	h := &OIDCHandler{
		issuer:   issuer,
		audience: os.Getenv(envOIDCAudience),
		scope:    os.Getenv(envOIDCScope),
		store:    store,
		cache:    cache,
		reload:   reload,
		ctx:      oidc.ClientContext(context.Background(), &http.Client{Timeout: 10 * time.Second}),
	}
	login := map[string]string{
		envOIDCClientID:     os.Getenv(envOIDCClientID),
		envOIDCClientSecret: os.Getenv(envOIDCClientSecret),
		envOIDCRedirectURL:  os.Getenv(envOIDCRedirectURL),
		envOIDCAdminGroup:   os.Getenv(envOIDCAdminGroup),
	}
	var missing []string
	for name, value := range login {
		if value == "" {
			missing = append(missing, name)
		}
	}
	switch len(missing) {
	case len(login): // dashboard login is not configured
	case 0:
		h.login = &oauth2.Config{
			ClientID:     login[envOIDCClientID],
			ClientSecret: login[envOIDCClientSecret],
			RedirectURL:  login[envOIDCRedirectURL],
			// groups carries the admin group; email names the user in the log.
			Scopes: []string{oidc.ScopeOpenID, "email", "groups"},
		}
		h.adminGroup = login[envOIDCAdminGroup]
	default:
		slices.Sort(missing)
		return nil, fmt.Errorf("OIDC dashboard login is missing %s", strings.Join(missing, ", "))
	}
	if h.audience == "" && h.login == nil {
		return nil, fmt.Errorf("%s is set, but neither %s nor the dashboard login is configured", envOIDCIssuer, envOIDCAudience)
	}
	ssoOnly, err := oidcLoginSwitch(envOIDCSSOOnly, h.login != nil)
	if err != nil {
		return nil, err
	}
	autoRedirect, err := oidcLoginSwitch(envOIDCAutoRedirect, h.login != nil)
	if err != nil {
		return nil, err
	}
	oidcLoginEnabled.Store(h.login != nil)
	oidcSSOOnly.Store(ssoOnly)
	oidcAutoRedirect.Store(autoRedirect)
	logger.Info("OIDC issuer %s: access tokens %t, dashboard login %t (SSO only %t, auto redirect %t)",
		issuer, h.audience != "", h.login != nil, ssoOnly, autoRedirect)
	return h, nil
}

// oidcLoginSwitch reads an optional boolean setting of the dashboard login. A
// switch that is on without that login is an error: SSO only would otherwise
// leave the password login as the way in.
func oidcLoginSwitch(name string, loginConfigured bool) (bool, error) {
	value := os.Getenv(name)
	if value == "" {
		return false, nil
	}
	on, err := strconv.ParseBool(value)
	if err != nil {
		return false, fmt.Errorf("%s must be true or false", name)
	}
	if on && !loginConfigured {
		return false, fmt.Errorf("%s needs the OIDC dashboard login", name)
	}
	return on, nil
}

// RegisterRoutes registers the dashboard login routes.
func (h *OIDCHandler) RegisterRoutes(r *router.Router, middlewares ...schemas.BifrostHTTPMiddleware) {
	if h.login == nil {
		return
	}
	r.GET(oidcLoginPath, lib.ChainMiddlewares(h.startLogin, middlewares...))
	r.GET(oidcCallbackPath, lib.ChainMiddlewares(h.finishLogin, middlewares...))
}

// discover returns the provider, reading its discovery document on first use.
// A failure is retried by the next request, so Bifrost boots and keeps serving
// virtual keys while the provider is down. The signing keys are then cached, and
// replaced by the provider's current ones when a token names an unknown key ID.
func (h *OIDCHandler) discover() (*oidc.Provider, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.provider == nil {
		provider, err := oidc.NewProvider(h.ctx, h.issuer)
		if err != nil {
			return nil, err
		}
		h.provider = provider
	}
	return h.provider, nil
}

// oidcVerifier checks a token's signature, issuer, audience and expiry; a token
// without exp is expired.
func oidcVerifier(provider *oidc.Provider, audience string) *oidc.IDTokenVerifier {
	algorithms := make([]string, len(oidcSigningAlgorithms))
	for i, algorithm := range oidcSigningAlgorithms {
		algorithms[i] = string(algorithm)
	}
	return provider.Verifier(&oidc.Config{ClientID: audience, SupportedSigningAlgs: algorithms})
}

// --- Inference: access tokens ---

// AccessTokenMiddleware swaps a valid access token for its user's virtual key.
// It runs before the auth middlewares, which then see only the key. A bearer
// that is not a JWT from this issuer is left for them untouched.
func (h *OIDCHandler) AccessTokenMiddleware(next fasthttp.RequestHandler) fasthttp.RequestHandler {
	if h.audience == "" {
		return next
	}
	return func(ctx *fasthttp.RequestCtx) {
		raw := extractBearerJWT(ctx)
		if raw == "" {
			next(ctx)
			return
		}
		jws, err := jose.ParseSignedCompact(raw, oidcSigningAlgorithms)
		if err != nil {
			next(ctx)
			return
		}
		var unverified struct {
			Issuer string `json:"iss"`
		}
		if json.Unmarshal(jws.UnsafePayloadWithoutVerification(), &unverified) != nil || unverified.Issuer != h.issuer {
			next(ctx)
			return
		}
		// From here the token claims to be this provider's: it is accepted or refused, never passed on.
		// RFC 9068 section 4: only typed access tokens, so an ID token is never accepted as one.
		typ, _ := jws.Signatures[0].Header.ExtraHeaders[jose.HeaderType].(string)
		if !strings.EqualFold(typ, "at+jwt") && !strings.EqualFold(typ, "application/at+jwt") {
			refuseAccessToken(ctx, fasthttp.StatusUnauthorized, "invalid_token", "not an access token (typ must be at+jwt)")
			return
		}
		provider, err := h.discover()
		if err != nil {
			logger.Error("oidc: discovery failed: %v", err)
			SendError(ctx, fasthttp.StatusServiceUnavailable, "the identity provider is unavailable")
			return
		}
		token, err := oidcVerifier(provider, h.audience).Verify(h.ctx, raw)
		if err != nil {
			refuseAccessToken(ctx, fasthttp.StatusUnauthorized, "invalid_token", err.Error())
			return
		}
		var claims struct {
			Scope string `json:"scope"`
			Email string `json:"email"`
			Name  string `json:"name"`
		}
		if err := token.Claims(&claims); err != nil {
			refuseAccessToken(ctx, fasthttp.StatusUnauthorized, "invalid_token", "malformed claims")
			return
		}
		if strings.TrimSpace(token.Subject) == "" {
			refuseAccessToken(ctx, fasthttp.StatusUnauthorized, "invalid_token", "access token has no subject")
			return
		}
		if h.scope != "" && !slices.Contains(strings.Fields(claims.Scope), h.scope) {
			refuseAccessToken(ctx, fasthttp.StatusForbidden, "insufficient_scope", "access token lacks the "+h.scope+" scope")
			return
		}
		vk, err := h.virtualKey(ctx, token.Subject, func() string {
			return cmp.Or(claims.Email, claims.Name, h.userInfoLabel(provider, raw, token.Subject))
		})
		if err != nil {
			logger.Error("oidc: no virtual key for subject %s: %v", token.Subject, err)
			SendError(ctx, fasthttp.StatusServiceUnavailable, "failed to resolve this user's virtual key")
			return
		}
		// As a client gateway's vk-mode token: governance decides whether the key is active, and what it may reach.
		stripGatewayCredentials(ctx)
		ctx.Request.Header.Set(string(schemas.BifrostContextKeyVirtualKey), vk.Value.GetValue())
		next(ctx)
	}
}

// refuseAccessToken answers a token this provider issued with an RFC 6750 challenge.
func refuseAccessToken(ctx *fasthttp.RequestCtx, status int, code, reason string) {
	ctx.Response.Header.Set("WWW-Authenticate", fmt.Sprintf("Bearer error=%q", code))
	SendError(ctx, status, reason)
}

// userInfoLabel asks the provider's UserInfo endpoint who the token's user is,
// for providers that keep profile claims out of access tokens. It returns ""
// when the provider has no answer for this subject.
func (h *OIDCHandler) userInfoLabel(provider *oidc.Provider, raw, subject string) string {
	info, err := provider.UserInfo(h.ctx, oauth2.StaticTokenSource(&oauth2.Token{AccessToken: raw}))
	if err != nil || info.Subject != subject {
		return ""
	}
	var profile struct {
		Name string `json:"name"`
	}
	_ = info.Claims(&profile)
	return cmp.Or(info.Email, profile.Name)
}

// virtualKey returns the subject's virtual key, creating it on first use. Its
// ID derives from the issuer and subject, so the governance store serves the
// lookup from memory and renaming the key keeps it attached to its user.
//
// A new key allows no provider (deny by default): its user lists no models and
// reaches none until an administrator grants access on the key. label names the
// user for that administrator and is only asked for when the key is created.
func (h *OIDCHandler) virtualKey(ctx context.Context, subject string, label func() string) (*tables.TableVirtualKey, error) {
	id := uuid.NewSHA1(oidcVirtualKeyNamespace, []byte(h.issuer+"\n"+subject)).String()
	if h.cache != nil {
		if vk, ok := h.cache.GetVirtualKeyByID(ctx, id); ok && vk != nil {
			return vk, nil
		}
	}
	// The subject makes the unique name collision-free; the label makes it readable.
	name := subject
	if label := label(); label != "" {
		name = fmt.Sprintf("%.200s (%s)", label, subject)
	}
	vk := &tables.TableVirtualKey{
		ID:          id,
		Name:        name,
		Description: "Created on the first OIDC access token of this user. Grant provider access to enable it.",
		Value:       *schemas.NewSecretVar(governance.GenerateVirtualKey()),
		IsActive:    new(true),
		Metadata:    map[string]string{oidcSubjectMetadataKey: subject},
	}
	if err := tables.ValidateVirtualKeyMetadata(vk.Metadata); err != nil {
		return nil, err
	}
	if err := h.store.CreateVirtualKey(ctx, vk); err != nil {
		// Usually a concurrent first request that created it; reload settles which.
		logger.Debug("oidc: creating virtual key %s: %v", id, err)
	} else {
		logger.Info("oidc: created virtual key %s for subject %s", id, subject)
	}
	return h.reload(ctx, id)
}

// --- Dashboard login ---

// oidcFlow is one login attempt, kept in the browser between the two requests.
type oidcFlow struct {
	State    string `json:"state"`
	Nonce    string `json:"nonce"`
	Verifier string `json:"verifier"`
	Goto     string `json:"goto,omitempty"`
}

// startLogin handles GET /api/session/oidc/login: it redirects the browser to
// the provider with a fresh state, nonce and PKCE challenge.
func (h *OIDCHandler) startLogin(ctx *fasthttp.RequestCtx) {
	flow := oidcFlow{
		// GenerateVerifier returns 32 random bytes, base64url encoded.
		State:    oauth2.GenerateVerifier(),
		Nonce:    oauth2.GenerateVerifier(),
		Verifier: oauth2.GenerateVerifier(),
	}
	if next := string(ctx.QueryArgs().Peek("goto")); len(next) <= oidcMaxGotoLen {
		flow.Goto = next
	}
	provider, err := h.discover()
	if err != nil {
		h.refuseLogin(ctx, flow.Goto, "discovery failed: %v", err)
		return
	}
	value, _ := json.Marshal(flow)
	setOIDCFlowCookie(ctx, base64.RawURLEncoding.EncodeToString(value), time.Now().Add(oidcFlowTTL))
	config := *h.login
	config.Endpoint = provider.Endpoint()
	ctx.Response.Header.Set(fasthttp.HeaderLocation, config.AuthCodeURL(flow.State, oidc.Nonce(flow.Nonce), oauth2.S256ChallengeOption(flow.Verifier)))
	ctx.SetStatusCode(fasthttp.StatusFound)
	markLocationExternal(ctx)
}

// finishLogin handles GET /api/session/oidc/callback: it exchanges the code,
// verifies the ID token, and starts a dashboard session for an admin.
func (h *OIDCHandler) finishLogin(ctx *fasthttp.RequestCtx) {
	var flow oidcFlow
	if value, err := base64.RawURLEncoding.DecodeString(string(ctx.Request.Header.Cookie(oidcFlowCookie))); err == nil {
		_ = json.Unmarshal(value, &flow)
	}
	// One attempt per cookie.
	setOIDCFlowCookie(ctx, "", time.Now().Add(-time.Hour))
	query := ctx.QueryArgs()
	if flow.State == "" || subtle.ConstantTimeCompare([]byte(flow.State), query.Peek("state")) != 1 {
		h.refuseLogin(ctx, "", "the callback does not match a login started in this browser")
		return
	}
	if providerError := query.Peek("error"); len(providerError) > 0 {
		h.refuseLogin(ctx, flow.Goto, "the provider answered %q: %q", providerError, query.Peek("error_description"))
		return
	}
	provider, err := h.discover()
	if err != nil {
		h.refuseLogin(ctx, flow.Goto, "discovery failed: %v", err)
		return
	}
	config := *h.login
	config.Endpoint = provider.Endpoint()
	token, err := config.Exchange(h.ctx, string(query.Peek("code")), oauth2.VerifierOption(flow.Verifier))
	if err != nil {
		h.refuseLogin(ctx, flow.Goto, "code exchange failed: %v", err)
		return
	}
	rawIDToken, _ := token.Extra("id_token").(string)
	idToken, err := oidcVerifier(provider, config.ClientID).Verify(h.ctx, rawIDToken)
	if err != nil {
		h.refuseLogin(ctx, flow.Goto, "ID token rejected: %v", err)
		return
	}
	if subtle.ConstantTimeCompare([]byte(idToken.Nonce), []byte(flow.Nonce)) != 1 {
		h.refuseLogin(ctx, flow.Goto, "ID token nonce does not match")
		return
	}
	var claims struct {
		Email  string   `json:"email"`
		Groups []string `json:"groups"`
	}
	if err := idToken.Claims(&claims); err != nil {
		h.refuseLogin(ctx, flow.Goto, "malformed ID token claims: %v", err)
		return
	}
	if !slices.Contains(claims.Groups, h.adminGroup) {
		h.refuseLogin(ctx, flow.Goto, "%s (%s) is not in the %q group", idToken.Subject, claims.Email, h.adminGroup)
		return
	}
	// The session a password login creates (SessionHandler.login), for oidcSessionTTL.
	now := time.Now()
	session := &tables.SessionsTable{Token: uuid.New().String(), ExpiresAt: now.Add(oidcSessionTTL), CreatedAt: now, UpdatedAt: now}
	if err := h.store.CreateSession(ctx, session); err != nil {
		h.refuseLogin(ctx, flow.Goto, "failed to create session: %v", err)
		return
	}
	setSessionTokenCookie(ctx, session.Token, session.ExpiresAt)
	logger.Info("oidc: dashboard login by %s (%s)", idToken.Subject, claims.Email)
	// The login page validates goto and forwards a signed-in browser to it. A
	// browser that dropped the session cookie stays there instead of looping.
	redirectToLogin(ctx, oidcNoAutoRedirect+"&goto="+url.QueryEscape(flow.Goto))
}

// refuseLogin logs why a login failed and returns the browser to the login
// page, which shows a generic failure: the reason is for the operator.
func (h *OIDCHandler) refuseLogin(ctx *fasthttp.RequestCtx, next, format string, args ...any) {
	logger.Warn("oidc: dashboard login refused: "+format, args...)
	redirectToLogin(ctx, "sso_error=1&goto="+url.QueryEscape(next))
}

// redirectToLogin sends the browser to the dashboard's login page. The Location
// is root-relative: behind a TLS-terminating proxy this server cannot tell the
// scheme the browser used, and ctx.Redirect would write its own.
func redirectToLogin(ctx *fasthttp.RequestCtx, query string) {
	ctx.Response.Header.Set(fasthttp.HeaderLocation, lib.WithBasePath("/login?"+query))
	ctx.SetStatusCode(fasthttp.StatusFound)
}

// setOIDCFlowCookie writes (or, with an empty value in the past, expires) the
// login attempt cookie. SameSite=Lax so it rides the provider's redirect back.
func setOIDCFlowCookie(ctx *fasthttp.RequestCtx, value string, expires time.Time) {
	cookie := fasthttp.AcquireCookie()
	defer fasthttp.ReleaseCookie(cookie)
	cookie.SetKey(oidcFlowCookie)
	cookie.SetValue(value)
	cookie.SetExpire(expires)
	cookie.SetPath("/")
	cookie.SetHTTPOnly(true)
	cookie.SetSameSite(fasthttp.CookieSameSiteLaxMode)
	if lib.RequestIsHTTPS(ctx) {
		cookie.SetSecure(true)
	}
	ctx.Response.Header.SetCookie(cookie)
}
