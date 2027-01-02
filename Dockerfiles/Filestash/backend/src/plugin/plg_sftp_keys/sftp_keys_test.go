package plg_sftp_keys

import (
	"crypto/ed25519"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	gateway "github.com/mickael-kerjean/filestash/filestash-enterprise/plugins/plg_gateway_sftp"
	local "github.com/mickael-kerjean/filestash/server/plugin/plg_backend_local"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

func TestSFTPDisconnect(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, dropped := range []bool{true, false} {
		w := gateway.NewStreamWriterAt(func(r io.Reader) error {
			return (local.Local{}).SaveAtomic(t.Context(), path, r, false)
		}, nil)
		if _, err := w.WriteAt([]byte("new"), 0); err != nil {
			t.Fatal(err)
		}
		want := "new"
		if dropped {
			// RequestServer.Serve calls TransferError before closing open handles.
			w.(sftp.TransferError).TransferError(io.ErrUnexpectedEOF)
			want = "original"
		}
		if err := w.(io.Closer).Close(); (err != nil) != dropped {
			t.Fatalf("disconnect=%v, close error %v", dropped, err)
		}
		if data, err := os.ReadFile(path); err != nil || string(data) != want {
			t.Fatalf("disconnect=%v, got %q (%v)", dropped, data, err)
		}
	}
}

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
