// Keep login metadata out of backend IDs and shared storage credentials.
// Retire with the session hooks when upstream exposes the verified identity.
package session

import "context"

type identityKey struct{}

type Identity struct {
	Username string // Display only, for traces.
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
func takeIdentity(s map[string]string) (string, Identity) {
	method := s["filestash_auth"]
	id := Identity{Username: s["filestash_user"], Account: s["filestash_account"]}
	delete(s, "filestash_auth")
	delete(s, "filestash_user")
	delete(s, "filestash_account")
	return method, id
}

// Use the same storage scope that Filestash returns to the file manager.
func BackendID(s map[string]string) string {
	return backendID(s)
}
