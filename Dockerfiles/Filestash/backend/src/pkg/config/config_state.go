// Filestash supports replacing config_state.go at build time. Keep the
// tracked file read-only and let Filestash resolve its native ENV_ templates.
// Remove with config-readonly.patch when upstream supports this directly.
package config

import (
	"fmt"
	"os"

	"github.com/mickael-kerjean/filestash/server/pkg/env"
	"github.com/mickael-kerjean/filestash/server/pkg/utils"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
	"golang.org/x/crypto/bcrypt"
)

var errReadOnly = utils.NewError("Read-only configuration. Edit config.json and restart Filestash.", 403)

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
	admin := os.Getenv("ADMIN_PASSWORD")
	if _, err := bcrypt.Cost([]byte(admin)); err != nil || len(admin) != 60 {
		return nil, fmt.Errorf("ADMIN_PASSWORD must be a bcrypt hash")
	}

	// The two middleware forms store JSON as strings. Keep them as ordinary
	// objects in Git so changing a mapping doesn't require escaping JSON.
	for _, path := range []string{"middleware.identity_provider.params", "middleware.attribute_mapping.params"} {
		params := gjson.GetBytes(data, path)
		if !params.IsObject() {
			return nil, fmt.Errorf("%s must be an object in config.json", path)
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
