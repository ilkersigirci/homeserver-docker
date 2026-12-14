package handlers

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/go-jose/go-jose/v4"
	"github.com/google/uuid"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/maximhq/bifrost/framework/configstore"
	"github.com/maximhq/bifrost/framework/configstore/tables"
	"github.com/maximhq/bifrost/plugins/governance"
	"github.com/valyala/fasthttp"
	"golang.org/x/oauth2"
)

// Settings, read once at startup. BIFROST_OIDC_ISSUER turns the handler on.
const (
	envOIDCIssuer = "BIFROST_OIDC_ISSUER"
	// The audience (RFC 8707 resource) access tokens must carry, and optionally a
	// scope they must hold.
	envOIDCAudience = "BIFROST_OIDC_AUDIENCE"
	envOIDCScope    = "BIFROST_OIDC_SCOPE"
)

// oidcSubjectMetadataKey records the provider subject on a provisioned key.
const oidcSubjectMetadataKey = "oidc_sub"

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

// OIDCHandler accepts access tokens of one OpenID Connect provider.
//
// On inference routes an RFC 9068 access token from the provider acts as the
// caller's own virtual key, so governance applies that key's models, budgets
// and rate limits exactly as if the key had been presented. The key is created
// on the token's first use with no provider access, for an administrator to
// grant.
type OIDCHandler struct {
	issuer   string
	audience string
	scope    string // "" requires none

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
// returns nil when no issuer is set, and an error when the audience is missing,
// so a typo stops the boot instead of silently leaving tokens off.
func NewOIDCHandler(store configstore.ConfigStore, cache VirtualKeyCache, reload func(ctx context.Context, id string) (*tables.TableVirtualKey, error)) (*OIDCHandler, error) {
	issuer := os.Getenv(envOIDCIssuer)
	if issuer == "" {
		return nil, nil
	}
	if store == nil {
		return nil, fmt.Errorf("%s needs the config store", envOIDCIssuer)
	}
	audience := os.Getenv(envOIDCAudience)
	if audience == "" {
		return nil, fmt.Errorf("%s is set without %s", envOIDCIssuer, envOIDCAudience)
	}
	logger.Info("OIDC issuer %s: access tokens for %s", issuer, audience)
	return &OIDCHandler{
		issuer:   issuer,
		audience: audience,
		scope:    os.Getenv(envOIDCScope),
		store:    store,
		cache:    cache,
		reload:   reload,
		ctx:      oidc.ClientContext(context.Background(), &http.Client{Timeout: 10 * time.Second}),
	}, nil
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

// AccessTokenMiddleware swaps a valid access token for its user's virtual key.
// It runs before the auth middlewares, which then see only the key. A bearer
// that is not a JWT from this issuer is left for them untouched.
func (h *OIDCHandler) AccessTokenMiddleware(next fasthttp.RequestHandler) fasthttp.RequestHandler {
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
