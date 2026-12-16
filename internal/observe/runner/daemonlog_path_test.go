package runner

import (
	"os"
	"path/filepath"
	"testing"
)

// The daemon log sits in Claude Code's config directory: under
// CLAUDE_CONFIG_DIR when it is an absolute path, and under home's .claude
// when it is unset or relative.
func TestDaemonLogFollowsClaudeConfigDir(t *testing.T) {
	home := t.TempDir()
	config := t.TempDir()

	t.Setenv("CLAUDE_CONFIG_DIR", "")
	if got, want := DaemonLog(home, os.Getenv), filepath.Join(home, ".claude", "daemon.log"); got != want {
		t.Errorf("unset: DaemonLog = %q, want %q", got, want)
	}

	t.Setenv("CLAUDE_CONFIG_DIR", config)
	if got, want := DaemonLog(home, os.Getenv), filepath.Join(config, "daemon.log"); got != want {
		t.Errorf("set: DaemonLog = %q, want %q", got, want)
	}
	if got, want := DaemonLog("", os.Getenv), filepath.Join(config, "daemon.log"); got != want {
		t.Errorf("set with no home: DaemonLog = %q, want %q", got, want)
	}

	t.Setenv("CLAUDE_CONFIG_DIR", "relative/config")
	if got, want := DaemonLog(home, os.Getenv), filepath.Join(home, ".claude", "daemon.log"); got != want {
		t.Errorf("relative: DaemonLog = %q, want %q", got, want)
	}
	if got := DaemonLog("", os.Getenv); got != "" {
		t.Errorf("relative with no home: DaemonLog = %q, want empty", got)
	}
}
