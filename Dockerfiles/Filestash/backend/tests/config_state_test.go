package config

import (
	"bytes"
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
	t.Setenv("FILESTASH_SSO_ONLY", "false")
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
		"attribute_mapping":{"params":{"local":{"path":"/mnt/","password":"{{ .ENV_STORAGE_SECRET }}"}}}
	}}`
	write(valid)
	t.Setenv("CLIENT_SECRET", "fixture-secret")
	t.Setenv("STORAGE_SECRET", "storage-secret")
	cfg := NewConfiguration()
	if err := cfg.Load(); err != nil {
		t.Fatal(err)
	}
	if cfg.Get("general.secret_key").String() != "abcdefghijklmnop" ||
		gjson.Get(cfg.Get("middleware.identity_provider.params").String(), "Client_Secret").String() != "{{ .ENV_CLIENT_SECRET }}" ||
		gjson.Get(cfg.Get("middleware.attribute_mapping.params").String(), "local.path").String() != "/mnt/" {
		t.Fatal("lost key or middleware settings")
	}
	cfg.Initialise()
	view, err := cfg.MarshalJSON()
	if err != nil || bytes.Contains(view, []byte("abcdefghijklmnop")) || bytes.Contains(view, hash) {
		t.Fatal("admin console must not disclose secrets")
	}
	if err := SaveConfig([]byte("{}")); err != errReadOnly {
		t.Fatalf("expected read-only configuration, got %v", err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != valid {
		t.Fatal("configuration file changed")
	}
	for _, key := range []string{"ADMIN_PASSWORD", "FILESTASH_SECRET_KEY", "CLIENT_SECRET", "STORAGE_SECRET"} {
		t.Run(key, func(t *testing.T) {
			t.Setenv(key, "")
			if _, err := LoadConfig(); err == nil {
				t.Fatalf("accepted missing %s", key)
			}
		})
	}
}

func TestSSOOnly(t *testing.T) {
	oldPath := env.CONFIG_PATH
	t.Cleanup(func() { env.CONFIG_PATH = oldPath })
	env.CONFIG_PATH = t.TempDir()
	t.Setenv("FILESTASH_SECRET_KEY", "abcdefghijklmnop")
	t.Setenv("FILESTASH_SSO_ONLY", "true")
	t.Setenv("FILESTASH_SESSION_TIMEOUT", "")
	t.Setenv("ADMIN_PASSWORD", "")
	const settings = `{
		"middleware":{
			"identity_provider":{"type":"openid","params":{}},
			"attribute_mapping":{"related_backend":"local, S3","params":{}}
		}
	}`
	if err := os.WriteFile(filepath.Join(env.CONFIG_PATH, "config.json"), []byte(settings), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := NewConfiguration()
	if err := cfg.Load(); err != nil {
		t.Fatal(err)
	}
	// A stale password on the host must never reactivate password login.
	hash, err := bcrypt.GenerateFromPassword([]byte("fixture"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("ADMIN_PASSWORD", string(hash))
	cfg.Initialise()
	admin := cfg.Get("auth.admin").String()
	if len(admin) != 60 || bcrypt.CompareHashAndPassword([]byte(admin), []byte("fixture")) == nil {
		t.Fatal("admin must be configured and locked")
	}
	if !cfg.Get("features.protection.auth_lock").Bool() {
		t.Fatal("authlock disabled")
	}
	if cfg.Get("general.cookie_timeout").Int() != 24*60 {
		t.Fatal("expected a one-day session by default")
	}
	t.Setenv("FILESTASH_SESSION_TIMEOUT", "1h30m")
	if data, err := LoadConfig(); err != nil || gjson.GetBytes(data, "general.cookie_timeout").Int() != 90 {
		t.Fatal("session duration must be converted to minutes")
	}
	for _, value := range []string{"0", "-1m", "90s", "24"} {
		t.Setenv("FILESTASH_SESSION_TIMEOUT", value)
		if _, err := LoadConfig(); err == nil {
			t.Fatalf("accepted invalid session timeout %q", value)
		}
	}
	t.Setenv("FILESTASH_SESSION_TIMEOUT", "")
	t.Setenv("FILESTASH_SSO_ONLY", "typo")
	if _, err := LoadConfig(); err == nil {
		t.Fatal("invalid SSO mode must fail closed")
	}
}
