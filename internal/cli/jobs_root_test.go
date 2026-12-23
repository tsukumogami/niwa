package cli

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// TestDefaultJobsDirHonorsClaudeConfigDir is niwa#791: capture, liveness and
// reap read Claude Code's jobs where Claude Code writes them,
// $CLAUDE_CONFIG_DIR/jobs when the variable is set and ~/.claude/jobs
// otherwise.
func TestDefaultJobsDirHonorsClaudeConfigDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	t.Setenv("CLAUDE_CONFIG_DIR", "")
	if got, want := defaultJobsDir(), filepath.Join(home, ".claude", "jobs"); got != want {
		t.Errorf("unset: defaultJobsDir() = %q, want %q", got, want)
	}

	config := filepath.Join(t.TempDir(), "claude-config")
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	if got, want := defaultJobsDir(), filepath.Join(config, "jobs"); got != want {
		t.Errorf("set: defaultJobsDir() = %q, want %q", got, want)
	}

	// A value Claude Code's own resolution can't be matched against reads
	// as no job state, never as the home directory's jobs.
	t.Setenv("CLAUDE_CONFIG_DIR", "relative/dir")
	if got := defaultJobsDir(); got != "" {
		t.Errorf("relative: defaultJobsDir() = %q, want empty", got)
	}
}

// TestObserverJobsDirHonorsClaudeConfigDir covers the session watcher, which
// is given its home directory and reads liveness and job state from there.
func TestObserverJobsDirHonorsClaudeConfigDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	if got, want := observerConfig(home, "", io.Discard).JobsDir, filepath.Join(home, ".claude", "jobs"); got != want {
		t.Errorf("unset: observer JobsDir = %q, want %q", got, want)
	}
	config := filepath.Join(t.TempDir(), "claude-config")
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	if got, want := observerConfig(home, "", io.Discard).JobsDir, filepath.Join(config, "jobs"); got != want {
		t.Errorf("set: observer JobsDir = %q, want %q", got, want)
	}
}

// TestClaudeRecordStoreHonorsClaudeConfigDir covers the capture path's record
// store for Claude, which read only ~/.claude/jobs before niwa#791.
func TestClaudeRecordStoreHonorsClaudeConfigDir(t *testing.T) {
	spec, ok := enginebase.DispatchLaunchSpec(agent.AgentClaude)
	if !ok {
		t.Fatal("no launch spec for claude")
	}
	home := t.TempDir()
	config := filepath.Join(t.TempDir(), "claude-config")
	env := map[string]string{"CLAUDE_CONFIG_DIR": config}
	if got, want := removal.RecordStoreRoot(spec.Records, home, func(k string) string { return env[k] }), filepath.Join(config, "jobs"); got != want {
		t.Errorf("set: removal.RecordStoreRoot = %q, want %q", got, want)
	}
	if got, want := removal.RecordStoreRoot(spec.Records, home, func(string) string { return "" }), filepath.Join(home, ".claude", "jobs"); got != want {
		t.Errorf("unset: removal.RecordStoreRoot = %q, want %q", got, want)
	}

	// A job written under the configured directory is found there.
	const sid = "11111111-2222-3333-4444-555555555555"
	jobDir := filepath.Join(config, "jobs", "11111111")
	if err := os.MkdirAll(jobDir, 0o700); err != nil {
		t.Fatal(err)
	}
	body := `{"sessionId": "` + sid + `", "cwd": "/w/inst", "template": "bg"}`
	if err := os.WriteFile(filepath.Join(jobDir, "state.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	st, ok := readJobState(defaultJobsDir(), sid)
	if !ok || st.Cwd != "/w/inst" {
		t.Fatalf("the job under CLAUDE_CONFIG_DIR wasn't found: %+v, %v", st, ok)
	}
	if !removalpass.InstanceHasLiveJob(defaultJobsDir(), "/w/inst") {
		t.Error("liveness doesn't see the job under CLAUDE_CONFIG_DIR")
	}
}
