// OpenID Connect for Filestash's native storage mappings and admin console.
package plg_authenticate_openid

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/coreos/go-oidc/v3/oidc"
	. "github.com/mickael-kerjean/filestash/server/common"
	"github.com/mickael-kerjean/filestash/server/pkg/env"
	"github.com/mickael-kerjean/filestash/server/pkg/token"
	"golang.org/x/oauth2"
)

func init() {
	Hooks.Register.AuthenticationMiddleware("openid", &OpenID{})
}

type OpenID struct {
	mu       sync.Mutex
	issuer   string
	provider *oidc.Provider
}

func (*OpenID) Setup() Form {
	return Form{Elmnts: []FormElement{
		{Name: "type", Type: "hidden", Value: "openid"},
		{Name: "OpenID Config URL", Type: "text"},
		{Name: "Client_ID", Type: "text"},
		{Name: "Client_Secret", Type: "password"},
		{Name: "Scope", Type: "text"},
	}}
}

// One provider shares discovery metadata and go-oidc's rotating key set.
// Retry a failed discovery on the next login, without blocking startup.
func (p *OpenID) discover(ctx context.Context, issuer string) (*oidc.Provider, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.provider == nil || p.issuer != issuer {
		provider, err := oidc.NewProvider(ctx, issuer)
		if err != nil {
			return nil, ErrNotReachable
		}
		var discovery struct {
			Keys string `json:"jwks_uri"`
		}
		endpoint := provider.Endpoint()
		if provider.Claims(&discovery) != nil || !httpsURL(discovery.Keys) ||
			!httpsURL(endpoint.AuthURL) || !httpsURL(endpoint.TokenURL) {
			return nil, ErrNotValid
		}
		p.issuer, p.provider = issuer, provider
	}
	return p.provider, nil
}

func httpsURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.Fragment == ""
}

func (p *OpenID) client(ctx context.Context, params map[string]string) (*oauth2.Config, *oidc.Provider, error) {
	issuer, ok := strings.CutSuffix(params["OpenID_Config_URL"], "/.well-known/openid-configuration")
	host := Config.Get("general.host").String()
	if !ok || !httpsURL(issuer) || host == "" || params["Client_ID"] == "" || params["Client_Secret"] == "" {
		return nil, nil, ErrNotValid
	}
	provider, err := p.discover(ctx, issuer)
	if err != nil {
		return nil, nil, err
	}
	return &oauth2.Config{
		ClientID: params["Client_ID"], ClientSecret: params["Client_Secret"],
		RedirectURL: "https://" + host + WithBase("/api/session/auth/"),
		Endpoint:    provider.Endpoint(), Scopes: strings.Fields(params["Scope"]),
	}, provider, nil
}

// Filestash's callback only receives maps. The session hook puts this
// encrypted cookie in the provider parameters, separate from user input.
type login struct {
	State, Nonce, Verifier    string
	Label, BackendState, Next string
	Expires                   int64
}

const loginLifetime = 10 * time.Minute

func loginCookie(value string, age int) *http.Cookie {
	return &http.Cookie{
		Name: "oidc_login", Path: WithBase("/api/session/auth/"), Value: value, MaxAge: age,
		Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode,
	}
}

func (p *OpenID) EntryPoint(params map[string]string, r *http.Request, w http.ResponseWriter) error {
	query := r.URL.Query()
	label := query.Get("label")
	mapped := strings.Split(Config.Get("middleware.attribute_mapping.related_backend").String(), ",")
	if label == "" || !slices.ContainsFunc(mapped, func(s string) bool { return strings.TrimSpace(s) == label }) {
		return ErrNotAllowed
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	client, _, err := p.client(ctx, params)
	if err != nil {
		return err
	}
	flow := login{
		State: rand.Text(), Nonce: rand.Text(), Verifier: oauth2.GenerateVerifier(),
		Label: label, BackendState: query.Get("state"),
		Expires: time.Now().Add(loginLifetime).Unix(),
	}
	if next := query.Get("next"); strings.HasPrefix(next, "/") && !strings.HasPrefix(next, "//") && !strings.Contains(next, "\\") {
		flow.Next = next
	}
	raw, _ := json.Marshal(flow)
	value, err := EncryptString(env.SECRET_KEY_DERIVATE_FOR_PROOF, string(raw))
	if err != nil {
		return ErrInternal
	}
	if len(value) > token.COOKIE_MAX_SIZE {
		return ErrNotValid
	}
	http.SetCookie(w, loginCookie(value, int(loginLifetime.Seconds())))
	http.Redirect(w, r, client.AuthCodeURL(flow.State, oidc.Nonce(flow.Nonce), oauth2.S256ChallengeOption(flow.Verifier)), http.StatusFound)
	return nil
}

func (p *OpenID) Callback(form, params map[string]string, w http.ResponseWriter) (map[string]string, error) {
	http.SetCookie(w, loginCookie("", -1))
	raw, err := DecryptString(env.SECRET_KEY_DERIVATE_FOR_PROOF, params["oidc_login"])
	var flow login
	if err != nil || json.Unmarshal([]byte(raw), &flow) != nil || time.Now().Unix() >= flow.Expires ||
		flow.State == "" || flow.State != form["state"] || flow.Label == "" || flow.Nonce == "" ||
		flow.Verifier == "" || form["code"] == "" || form["error"] != "" {
		return nil, ErrNotAllowed
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client, provider, err := p.client(ctx, params)
	if err != nil {
		return nil, err
	}
	token, err := client.Exchange(ctx, form["code"], oauth2.VerifierOption(flow.Verifier))
	if err != nil {
		return nil, ErrNotAllowed
	}
	idToken, _ := token.Extra("id_token").(string)
	verifier := provider.Verifier(&oidc.Config{ClientID: client.ClientID})
	identity, err := verifier.Verify(ctx, idToken)
	if err != nil || identity.Issuer == "" || identity.Subject == "" || identity.Nonce != flow.Nonce ||
		identity.IssuedAt.IsZero() || identity.IssuedAt.After(time.Now().Add(time.Minute)) {
		return nil, ErrNotAllowed
	}
	var claims map[string]any
	if identity.Claims(&claims) != nil {
		return nil, ErrNotAllowed
	}
	if party, ok := claims["azp"]; (ok && party != client.ClientID) || (!ok && len(identity.Audience) > 1) {
		return nil, ErrNotAllowed
	}

	// Check actual array elements before Filestash flattens lists for templates.
	group := os.Getenv("FILESTASH_OIDC_ADMIN_GROUP")
	groups, _ := claims["groups"].([]any)
	result := make(map[string]string, len(claims)+6)
	for k, v := range claims {
		result[k] = NewStringFromInterface(v)
	}
	// Keep the display name separate from storage credentials and template values.
	user, _ := claims["preferred_username"].(string)
	if len(user) > 128 || strings.IndexFunc(user, unicode.IsControl) >= 0 {
		user = ""
	}
	result["filestash_user"] = strings.TrimSpace(user)
	// Display names can change or collide across accounts sharing a backend.
	result["filestash_account"] = Hash(identity.Issuer+"\x00"+identity.Subject, 32)
	result["next"] = flow.Next
	result["filestash_label"] = flow.Label
	result["filestash_state"] = flow.BackendState
	result["filestash_admin"] = strconv.FormatBool(group != "" && slices.Contains(groups, any(group)))
	return result, nil
}
