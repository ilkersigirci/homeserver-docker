package plg_sftp_keys

import (
	"crypto/ed25519"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestAuthorized(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	line := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
	verify := func(k string) bool { return k == line }
	if !authorized([]byte("# devices\n\n"+line+" laptop\n"), verify) {
		t.Fatal("public key with a comment was rejected")
	}
	for _, invalid := range []string{"", "# " + line, "restrict " + line, "invalid"} {
		if authorized([]byte(invalid), verify) {
			t.Fatal("empty, commented, restricted or invalid key was accepted")
		}
	}
	if authorized([]byte(line), func(string) bool { return false }) {
		t.Fatal("unknown key was accepted")
	}
}
