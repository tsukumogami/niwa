package worktree

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// noClaudeConfigDir clears CLAUDE_CONFIG_DIR for the test, so the claude dir
// discovery reads is the fixture home's .claude.
func noClaudeConfigDir(t *testing.T) {
	t.Helper()
	t.Setenv("CLAUDE_CONFIG_DIR", "")
}

// writeSessionFile writes the session file Claude Code keeps for this test
// process's parent under claudeDir/sessions, the first level of the walk.
func writeSessionFile(t *testing.T, claudeDir string, sf claudeSessionFile) {
	t.Helper()
	sessionsDir := filepath.Join(claudeDir, "sessions")
	if err := os.MkdirAll(sessionsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(sf)
	path := filepath.Join(sessionsDir, fmt.Sprintf("%d.json", os.Getppid()))
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// writeTranscript writes a transcript named sessionID in the project
// directory Claude Code keeps cwd's sessions in under claudeDir.
func writeTranscript(t *testing.T, claudeDir, projectDirName, sessionID string) {
	t.Helper()
	projectDir := filepath.Join(claudeDir, "projects", projectDirName)
	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectDir, sessionID+".jsonl"), []byte(`{"event":"test"}`), 0o644); err != nil {
		t.Fatal(err)
	}
}

// dashEncoded is Claude Code's project directory name for cwd, spelled out
// here rather than through the encoder so the test pins the rule. It works
// per character, as Claude Code does: a multi-byte character becomes one
// '-', not one per byte.
func dashEncoded(cwd string) string {
	var b strings.Builder
	for _, r := range cwd {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	return b.String()
}

func TestDiscoverClaudeSessionID_Tier1_EnvVar(t *testing.T) {
	noClaudeConfigDir(t)
	t.Setenv("CLAUDE_SESSION_ID", "valid-session-id-abc1")

	got := DiscoverClaudeSessionID(t.TempDir(), t.TempDir())
	if got != "valid-session-id-abc1" {
		t.Errorf("got %q, want %q", got, "valid-session-id-abc1")
	}
}

func TestDiscoverClaudeSessionID_Tier1_InvalidEnvVar_FallsThrough(t *testing.T) {
	noClaudeConfigDir(t)
	t.Setenv("CLAUDE_SESSION_ID", "bad!")

	// Should fall through all tiers and return "" since no fixtures exist.
	got := DiscoverClaudeSessionID(t.TempDir(), t.TempDir())
	if got != "" {
		t.Errorf("expected empty, got %q", got)
	}
}

func TestDiscoverClaudeSessionID_Tier2_PPIDWalk(t *testing.T) {
	t.Setenv("CLAUDE_SESSION_ID", "")
	t.Run("CLAUDE_CONFIG_DIR unset", func(t *testing.T) {
		noClaudeConfigDir(t)
		homeDir, cwd := t.TempDir(), t.TempDir()
		writeSessionFile(t, filepath.Join(homeDir, ".claude"), claudeSessionFile{SessionID: "tier2-session-id-abcdef", CWD: cwd})

		if got := DiscoverClaudeSessionID(homeDir, cwd); got != "tier2-session-id-abcdef" {
			t.Errorf("got %q, want %q", got, "tier2-session-id-abcdef")
		}
	})
	t.Run("CLAUDE_CONFIG_DIR set", func(t *testing.T) {
		homeDir, cwd, config := t.TempDir(), t.TempDir(), t.TempDir()
		t.Setenv("CLAUDE_CONFIG_DIR", config)
		writeSessionFile(t, config, claudeSessionFile{SessionID: "tier2-config-dir-abcdef", CWD: cwd})
		// A session file under home's .claude is not the one Claude Code
		// keeps while CLAUDE_CONFIG_DIR is set.
		writeSessionFile(t, filepath.Join(homeDir, ".claude"), claudeSessionFile{SessionID: "tier2-home-dir-abcdef", CWD: cwd})

		if got := DiscoverClaudeSessionID(homeDir, cwd); got != "tier2-config-dir-abcdef" {
			t.Errorf("got %q, want %q", got, "tier2-config-dir-abcdef")
		}
	})
	t.Run("CLAUDE_CONFIG_DIR relative reads as unset", func(t *testing.T) {
		homeDir, cwd := t.TempDir(), t.TempDir()
		t.Setenv("CLAUDE_CONFIG_DIR", "relative/config")
		writeSessionFile(t, filepath.Join(homeDir, ".claude"), claudeSessionFile{SessionID: "tier2-relative-abcdef", CWD: cwd})

		if got := DiscoverClaudeSessionID(homeDir, cwd); got != "tier2-relative-abcdef" {
			t.Errorf("got %q, want %q", got, "tier2-relative-abcdef")
		}
	})
}

func TestDiscoverClaudeSessionID_Tier2_CwdMismatch_FallsThrough(t *testing.T) {
	noClaudeConfigDir(t)
	t.Setenv("CLAUDE_SESSION_ID", "")
	homeDir := t.TempDir()
	cwd := t.TempDir()

	// Write file with wrong cwd.
	writeSessionFile(t, filepath.Join(homeDir, ".claude"), claudeSessionFile{SessionID: "tier2-session-id-abcdef", CWD: "/wrong/path"})

	// No tier 3 fixtures, so should return "".
	got := DiscoverClaudeSessionID(homeDir, cwd)
	if got != "" {
		t.Errorf("expected empty (cwd mismatch), got %q", got)
	}
}

func TestDiscoverClaudeSessionID_Tier3_ProjectScan(t *testing.T) {
	t.Setenv("CLAUDE_SESSION_ID", "")
	const sessionID = "tier3sessionidabcdef"
	t.Run("CLAUDE_CONFIG_DIR unset", func(t *testing.T) {
		noClaudeConfigDir(t)
		homeDir, cwd := t.TempDir(), t.TempDir()
		writeTranscript(t, filepath.Join(homeDir, ".claude"), dashEncoded(cwd), sessionID)

		if got := DiscoverClaudeSessionID(homeDir, cwd); got != sessionID {
			t.Errorf("got %q, want %q", got, sessionID)
		}
	})
	t.Run("CLAUDE_CONFIG_DIR set", func(t *testing.T) {
		homeDir, cwd, config := t.TempDir(), t.TempDir(), t.TempDir()
		t.Setenv("CLAUDE_CONFIG_DIR", config)
		writeTranscript(t, config, dashEncoded(cwd), sessionID)

		if got := DiscoverClaudeSessionID(homeDir, cwd); got != sessionID {
			t.Errorf("got %q, want %q", got, sessionID)
		}
	})
	t.Run("CLAUDE_CONFIG_DIR set ignores home", func(t *testing.T) {
		homeDir, cwd, config := t.TempDir(), t.TempDir(), t.TempDir()
		t.Setenv("CLAUDE_CONFIG_DIR", config)
		writeTranscript(t, filepath.Join(homeDir, ".claude"), dashEncoded(cwd), sessionID)

		if got := DiscoverClaudeSessionID(homeDir, cwd); got != "" {
			t.Errorf("got %q from home's .claude, want empty", got)
		}
	})
	t.Run("CLAUDE_CONFIG_DIR relative reads as unset", func(t *testing.T) {
		homeDir, cwd := t.TempDir(), t.TempDir()
		t.Setenv("CLAUDE_CONFIG_DIR", "relative/config")
		writeTranscript(t, filepath.Join(homeDir, ".claude"), dashEncoded(cwd), sessionID)

		if got := DiscoverClaudeSessionID(homeDir, cwd); got != sessionID {
			t.Errorf("got %q, want %q", got, sessionID)
		}
	})
}

// The scan reads the project directory Claude Code names with its dash
// encoding (the one transcript paths use), not a base64 encoding of the cwd.
func TestDiscoverClaudeSessionID_Tier3_ProjectDirEncoding(t *testing.T) {
	noClaudeConfigDir(t)
	t.Setenv("CLAUDE_SESSION_ID", "")
	homeDir := t.TempDir()
	// A dot, an underscore and a two-byte character, each one '-'.
	cwd := filepath.Join(t.TempDir(), "my.repo_dir-été")
	const sessionID = "tier3encodingabcdef"
	writeTranscript(t, filepath.Join(homeDir, ".claude"), dashEncoded(cwd), sessionID)

	if got := DiscoverClaudeSessionID(homeDir, cwd); got != sessionID {
		t.Errorf("got %q, want %q", got, sessionID)
	}
}

func TestDiscoverClaudeSessionID_NoFixture_ReturnsEmpty(t *testing.T) {
	noClaudeConfigDir(t)
	t.Setenv("CLAUDE_SESSION_ID", "")
	got := DiscoverClaudeSessionID(t.TempDir(), t.TempDir())
	if got != "" {
		t.Errorf("expected empty, got %q", got)
	}
}
