package pluginrecord

import (
	"fmt"
	"os"
	"testing"
)

// TestMain clears CLAUDE_CONFIG_DIR inside the test process. The registries
// sit in Claude Code's config directory, which follows that variable, so a
// value set where the tests run would point a test that passes its own
// t.TempDir home at the developer's real registries. Tests that want it set
// it with t.Setenv.
func TestMain(m *testing.M) {
	if err := os.Unsetenv("CLAUDE_CONFIG_DIR"); err != nil {
		fmt.Fprintf(os.Stderr, "unsetting CLAUDE_CONFIG_DIR: %v\n", err)
		os.Exit(1)
	}
	os.Exit(m.Run())
}
