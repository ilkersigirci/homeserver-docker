package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/mickael-kerjean/filestash/server/pkg/env"
	"github.com/tidwall/gjson"
	"golang.org/x/crypto/bcrypt"
)

func TestReadOnlyConfig(t *testing.T) {
	oldPath := env.CONFIG_PATH
	t.Cleanup(func() { env.CONFIG_PATH = oldPath })
	env.CONFIG_PATH = t.TempDir()
	path := filepath.Join(env.CONFIG_PATH, "config.json")
	write := func(s string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	hash, err := bcrypt.GenerateFromPassword([]byte("fixture"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("ADMIN_PASSWORD", string(hash))
	t.Setenv("FILESTASH_SECRET_KEY", "abcdefghijklmnop")
	if _, err := LoadConfig(); err == nil {
		t.Fatal("accepted a missing file")
	}
	for _, invalid := range []string{"{", "{}", `{"middleware":{"identity_provider":{"params":"invalid"}}}`} {
		write(invalid)
		if _, err := LoadConfig(); err == nil {
			t.Fatal("accepted invalid configuration")
		}
	}

	const valid = `{"middleware":{
		"identity_provider":{"params":{"Client_Secret":"{{ .ENV_CLIENT_SECRET }}"}},
		"attribute_mapping":{"params":{"local":{"path":"/mnt/"}}}
	}}`
	write(valid)
	cfg := NewConfiguration()
	if err := cfg.Load(); err != nil {
		t.Fatal(err)
	}
	if cfg.Get("general.secret_key").String() != "abcdefghijklmnop" ||
		gjson.Get(cfg.Get("middleware.identity_provider.params").String(), "Client_Secret").String() != "{{ .ENV_CLIENT_SECRET }}" ||
		gjson.Get(cfg.Get("middleware.attribute_mapping.params").String(), "local.path").String() != "/mnt/" {
		t.Fatal("lost key or middleware settings")
	}
	if err := SaveConfig([]byte("{}")); err != errReadOnly {
		t.Fatalf("expected read-only configuration, got %v", err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != valid {
		t.Fatal("configuration file changed")
	}
	for _, key := range []string{"ADMIN_PASSWORD", "FILESTASH_SECRET_KEY"} {
		t.Run(key, func(t *testing.T) {
			t.Setenv(key, "")
			if _, err := LoadConfig(); err == nil {
				t.Fatalf("accepted missing %s", key)
			}
		})
	}
}
