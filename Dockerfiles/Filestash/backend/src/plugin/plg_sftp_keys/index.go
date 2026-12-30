package plg_sftp_keys

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"

	gateway "github.com/mickael-kerjean/filestash/filestash-enterprise/plugins/plg_gateway_sftp"
	. "github.com/mickael-kerjean/filestash/server/common"
	"github.com/mickael-kerjean/filestash/server/pkg/sdk"
	"github.com/mickael-kerjean/filestash/server/pkg/tracer"
	"golang.org/x/crypto/ssh"
)

func init() {
	gateway.RegisterAuth(authenticate)
}

func authenticate(trace tracer.TraceContext, user string, verify func(string) bool) (sdk.Filestash, error) {
	var denied sdk.Filestash
	if user == "" || user != os.Getenv("FILESTASH_SFTP_USER") {
		return denied, ErrNotValid
	}
	// Read on login so an atomic replacement takes effect for new sessions.
	keys, err := os.ReadFile("/app/sftp/authorized_keys")
	if err != nil || !authorized(keys, verify) {
		return denied, ErrNotValid
	}
	target := gateway.PluginStorage()
	if target == "" || !slices.Contains(gateway.GetStorages(), target) {
		return denied, ErrNotValid
	}
	// NewToken requires an explicit root. Only accept a static local mapping.
	var mappings map[string]struct{ Type, Path string }
	if err := json.Unmarshal([]byte(Config.Get("middleware.attribute_mapping.params").String()), &mappings); err != nil {
		return denied, err
	}
	m := mappings[target]
	if m.Type != "local" || !filepath.IsAbs(m.Path) || filepath.Clean(m.Path) == "/" || strings.Contains(m.Path, "{{") {
		return denied, ErrNotValid
	}
	client := sdk.NewClient().WithTrace(trace)
	session := map[string]string{"user": user, "non_recursive": "true", "filestash_auth": "sftp"}
	if err := client.NewToken(target, m.Path, session); err != nil {
		return denied, err
	}
	// NewToken fills this map from the admin mapping. Keep gateway policy intact.
	if session["non_recursive"] != "true" || session["filestash_auth"] != "sftp" {
		return denied, ErrNotValid
	}
	return client, nil
}

func authorized(keys []byte, verify func(string) bool) bool {
	for line := range bytes.Lines(keys) {
		key, _, options, _, err := ssh.ParseAuthorizedKey(line)
		// Never silently drop OpenSSH restrictions we cannot enforce.
		if err != nil || len(options) != 0 {
			continue
		}
		if verify(strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))) {
			return true
		}
	}
	return false
}
