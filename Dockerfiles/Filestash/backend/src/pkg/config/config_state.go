// Filestash supports replacing config_state.go at build time. Keep the
// tracked file read-only and let Filestash resolve its native ENV_ templates.
// Remove with config-readonly.patch when upstream supports this directly.
package config

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/mickael-kerjean/filestash/server/pkg/env"
	"github.com/mickael-kerjean/filestash/server/pkg/utils"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
	"golang.org/x/crypto/bcrypt"
)

var errReadOnly = utils.NewError("Read-only configuration. Edit config.json and restart Filestash.", 403)

// Validate the direct ENV_ references used in the tracked mappings.
// Filestash fills empty template fields from the browser's login state.
var envReference = regexp.MustCompile(`{{\s*\.ENV_(\w+)\s*}}`)

func SSOOnly() bool {
	return os.Getenv("FILESTASH_SSO_ONLY") == "true"
}

func SessionTimeout() time.Duration {
	return time.Duration(Config.Get("general.cookie_timeout").Int()) * time.Minute
}

func LoadConfig() ([]byte, error) {
	data, err := os.ReadFile(utils.GetAbsolutePath(env.CONFIG_PATH, "config.json"))
	if err != nil {
		return nil, err
	}
	if !gjson.ValidBytes(data) {
		return nil, fmt.Errorf("invalid JSON in config.json")
	}

	// Prevent first-run setup or a new session key on a misconfigured restart.
	key := os.Getenv("FILESTASH_SECRET_KEY")
	if len(key) != 16 {
		return nil, fmt.Errorf("FILESTASH_SECRET_KEY must be 16 bytes")
	}
	// Filestash stores its cookie timeout as a whole number of minutes.
	timeout := 24 * time.Hour
	if value := os.Getenv("FILESTASH_SESSION_TIMEOUT"); value != "" {
		timeout, err = time.ParseDuration(value)
		if err != nil || timeout <= 0 || timeout%time.Minute != 0 {
			return nil, fmt.Errorf("FILESTASH_SESSION_TIMEOUT must be a positive whole-minute duration, e.g. 8h or 90m")
		}
	}
	data, err = sjson.SetBytes(data, "general.cookie_timeout", int(timeout/time.Minute))
	if err != nil {
		return nil, err
	}
	switch os.Getenv("FILESTASH_SSO_ONLY") {
	case "true":
		if gjson.GetBytes(data, "middleware.identity_provider.type").String() != "openid" {
			return nil, fmt.Errorf("FILESTASH_SSO_ONLY requires the OpenID provider")
		}
		data, err = sjson.SetBytes(data, "features.protection.auth_lock", true)
		if err != nil {
			return nil, err
		}
		// Empty enables first-run setup. Filestash checks for 60 bytes at
		// startup. This locked value cannot match a bcrypt password.
		data, err = sjson.SetBytes(data, "auth.admin", strings.Repeat("!", 60))
		if err != nil {
			return nil, err
		}
	case "", "false":
		admin := os.Getenv("ADMIN_PASSWORD")
		if _, err := bcrypt.Cost([]byte(admin)); err != nil || len(admin) != 60 {
			return nil, fmt.Errorf("ADMIN_PASSWORD must be a bcrypt hash")
		}
	default:
		return nil, fmt.Errorf("FILESTASH_SSO_ONLY must be true or false")
	}

	// The two middleware forms store JSON as strings. Keep them as ordinary
	// objects in Git so changing a mapping doesn't require escaping JSON.
	for _, path := range []string{"middleware.identity_provider.params", "middleware.attribute_mapping.params"} {
		params := gjson.GetBytes(data, path)
		if !params.IsObject() {
			return nil, fmt.Errorf("%s must be an object in config.json", path)
		}
		for _, ref := range envReference.FindAllStringSubmatch(params.Raw, -1) {
			if os.Getenv(ref[1]) == "" {
				return nil, fmt.Errorf("%s requires %s", path, ref[1])
			}
		}
		data, err = sjson.SetBytes(data, path, params.Raw)
		if err != nil {
			return nil, err
		}
	}
	return sjson.SetBytes(data, "general.secret_key", key)
}

func SaveConfig([]byte) error {
	return errReadOnly
}
