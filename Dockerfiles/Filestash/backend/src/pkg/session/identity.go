// Keep login metadata out of backend IDs and shared storage credentials.
// Retire with the session hooks when upstream exposes the verified identity.
package session

import "context"

type identityKey struct{}

type Identity struct {
	Method   string // Verified session origin for transfer and trace attribution.
	Username string // Verified OpenID preferred_username.
	Account  string // Stable across renames, for personal shortcuts.
}

func IdentityFromContext(ctx context.Context) Identity {
	if ctx == nil {
		return Identity{}
	}
	id, _ := ctx.Value(identityKey{}).(Identity)
	return id
}

// Only FromRequest may restore these fields from a verified session.
// Direct logins and shares discard them.
func takeIdentity(s map[string]string) Identity {
	id := Identity{Method: s["filestash_auth"]}
	if id.Method == "openid" {
		id.Username, id.Account = s["filestash_user"], s["filestash_account"]
	}
	delete(s, "filestash_auth")
	delete(s, "filestash_user")
	delete(s, "filestash_account")
	return id
}

// Keep storage keys stable when the browser cache is scoped to an account.
func BackendID(s map[string]string) string {
	return backendID(s)
}
