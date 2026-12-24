package removalpass

import (
	"os"
	"path/filepath"
)

// GlobalConfigPathUnder is where the global config lives for home: under
// XDG_CONFIG_HOME when that is set, as config.GlobalConfigPath reads it, and
// under home's .config otherwise.
func GlobalConfigPathUnder(home string) string {
	if x := os.Getenv("XDG_CONFIG_HOME"); x != "" {
		return filepath.Join(x, "niwa", "config.toml")
	}
	return filepath.Join(home, ".config", "niwa", "config.toml")
}
