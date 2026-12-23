package cli

import (
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
)

// The readers below name a session's transcript through
// sessionattach.TranscriptPath. Claude Code writes transcripts under
// $CLAUDE_CONFIG_DIR/projects when the variable is set and under
// ~/.claude/projects otherwise (niwa#978), and each reader has to look there.

const transcriptTestSession = "11111111-2222-3333-4444-555555555555"

// transcriptDirs gives the fixture home and the directory Claude Code would
// write transcripts under, with CLAUDE_CONFIG_DIR set to a fixture directory
// when set is true and cleared otherwise. enginebase.HomeDir answers the fixture
// home for the test's length.
func transcriptDirs(t *testing.T, set bool) (home, claudeDir string) {
	t.Helper()
	home = t.TempDir()
	prev := enginebase.HomeDir
	enginebase.HomeDir = func() string { return home }
	t.Cleanup(func() { enginebase.HomeDir = prev })
	if set {
		config := filepath.Join(t.TempDir(), "claude-config")
		t.Setenv("CLAUDE_CONFIG_DIR", config)
		return home, config
	}
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	return home, filepath.Join(home, ".claude")
}

// writeTranscriptUnder writes a one-line transcript for the session under
// claudeDir and returns its path.
func writeTranscriptUnder(t *testing.T, claudeDir, instance string) string {
	t.Helper()
	path := claudeconfig.TranscriptPath(claudeDir, instance, transcriptTestSession)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{\"type\":\"user\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func forConfigDir(t *testing.T, f func(t *testing.T, set bool)) {
	t.Run("CLAUDE_CONFIG_DIR unset", func(t *testing.T) { f(t, false) })
	t.Run("CLAUDE_CONFIG_DIR set", func(t *testing.T) { f(t, true) })
}

// TestObserverTranscriptHonorsClaudeConfigDir covers the session watcher's
// transcript reads: the size and turn-end reads and permission-prompt growth
// all take the path from Config.Transcript.
func TestObserverTranscriptHonorsClaudeConfigDir(t *testing.T) {
	forConfigDir(t, func(t *testing.T, set bool) {
		home, claudeDir := transcriptDirs(t, set)
		instance := filepath.Join(t.TempDir(), "ws", "inst-1")
		want := writeTranscriptUnder(t, claudeDir, instance)
		got := observerConfig(home, "", io.Discard).Transcript(observe.Marker{SessionID: transcriptTestSession, Instance: instance})
		if got != want {
			t.Fatalf("observer transcript = %q, want %q", got, want)
		}
		if _, err := os.Lstat(got); err != nil {
			t.Errorf("the observer's transcript path can't be read: %v", err)
		}
	})
}

// TestResumeTranscriptCheckHonorsClaudeConfigDir covers resume and retask's
// instance check, which refuses when the session's transcript is gone.
func TestResumeTranscriptCheckHonorsClaudeConfigDir(t *testing.T) {
	forConfigDir(t, func(t *testing.T, set bool) {
		_, claudeDir := transcriptDirs(t, set)
		root := t.TempDir()
		instance := filepath.Join(root, "inst-1")
		if _, _, err := checkWorkerInstance("resume", "x", instance, "inst-1", transcriptTestSession, transcriptTestSession); err == nil {
			t.Fatal("no transcript anywhere: want a refusal")
		}
		writeTranscriptUnder(t, claudeDir, instance)
		if _, _, err := checkWorkerInstance("resume", "x", instance, "inst-1", transcriptTestSession, transcriptTestSession); err != nil {
			t.Errorf("transcript under %s: %v", claudeDir, err)
		}
	})
}

// TestActivityTranscriptHonorsClaudeConfigDir covers the activity scan that
// session listing, stop and retask use.
func TestActivityTranscriptHonorsClaudeConfigDir(t *testing.T) {
	forConfigDir(t, func(t *testing.T, set bool) {
		_, claudeDir := transcriptDirs(t, set)
		instance := filepath.Join(t.TempDir(), "inst-1")
		c := sessionlist.Candidate{SessionID: transcriptTestSession, InstancePath: instance}
		if _, ok := sessionlist.ScanSessionTranscript(c); ok {
			t.Fatal("no transcript anywhere: want no scan")
		}
		writeTranscriptUnder(t, claudeDir, instance)
		if _, ok := sessionlist.ScanSessionTranscript(c); !ok {
			t.Errorf("transcript under %s wasn't scanned", claudeDir)
		}
	})
}

// TestStoppedActivityHonorsClaudeConfigDir covers the over question's read of
// a stopped session's last activity.
func TestStoppedActivityHonorsClaudeConfigDir(t *testing.T) {
	forConfigDir(t, func(t *testing.T, set bool) {
		home, claudeDir := transcriptDirs(t, set)
		instance := filepath.Join(t.TempDir(), "inst-1")
		path := writeTranscriptUnder(t, claudeDir, instance)
		at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
		if got := removalpass.StoppedActivity("", home, instance, transcriptTestSession); !got.Equal(at) {
			t.Errorf("stoppedActivity = %v, want the transcript's %v", got, at)
		}
	})
}
