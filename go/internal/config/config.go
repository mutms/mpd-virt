// Package config is mpd-virt's own host-side settings, in
// ~/.mpd-virt/config.json — hand-written, optional, documented in AGENTS.md.
package config

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/mutms/mpd-virt/go/internal/paths"
)

// Config mirrors config.json. A missing file or key is the zero value, unset.
type Config struct {
	// OCIMirrorLocation is an OCI pull-through cache, host[:port], that VMs'
	// podman pulls docker.io and ghcr.io through.
	OCIMirrorLocation string `json:"oci_mirror_location"`
}

// Load reads config.json. A missing file is the zero Config; a malformed one
// is an error, so a typo never silently disables a setting.
func Load() (Config, error) {
	body, err := os.ReadFile(paths.Config())
	if err != nil {
		if os.IsNotExist(err) {
			return Config{}, nil
		}
		return Config{}, err
	}
	var c Config
	if err := json.Unmarshal(body, &c); err != nil {
		return Config{}, fmt.Errorf("%s is not valid JSON: %w", paths.Config(), err)
	}
	return c, nil
}
