package cli

import (
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
)

// seedGlobalConfig writes cfg as the whole user config at its default path,
// replacing what is there, so a test can set up the registry it starts from.
func seedGlobalConfig(t *testing.T, cfg *config.GlobalConfig) {
	t.Helper()
	path, err := config.GlobalConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := config.SaveGlobalConfigTo(path, cfg); err != nil {
		t.Fatal(err)
	}
}
