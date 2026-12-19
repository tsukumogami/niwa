package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// createSplit runs runSessionCreate from fromDir and returns its stdout and
// its stderr apart.
func (f *createFlowFixture) createSplit(t *testing.T, fromDir string, args ...string) (string, string) {
	t.Helper()
	t.Chdir(fromDir)
	var out, errOut bytes.Buffer
	sessionCreateCmd.SetOut(&out)
	sessionCreateCmd.SetErr(&errOut)
	defer func() {
		sessionCreateCmd.SetOut(os.Stdout)
		sessionCreateCmd.SetErr(os.Stderr)
	}()
	if err := runSessionCreate(sessionCreateCmd, args); err != nil {
		t.Fatalf("runSessionCreate: %v\nstderr:\n%s", err, errOut.String())
	}
	return out.String(), errOut.String()
}

const switchNotice = "can't work in the new one until it switches"

// TestRunSessionCreate_NoticeInsideAnotherWorktree pins the notice a Claude
// Code session gets when it creates a worktree from inside another: on
// stderr, naming the new path and how to switch, with stdout unchanged.
func TestRunSessionCreate_NoticeInsideAnotherWorktree(t *testing.T) {
	f := newCreateFlowFixture(t)
	resetSessionCreateFlags(t)
	defer resetSessionCreateFlags(t)
	sessionCreateJSON = true
	t.Setenv("CLAUDECODE", "1")

	out, errOut := f.createSplit(t, f.repoPath, f.repo, "first")
	var first sessionCreateJSONOutput
	if err := json.Unmarshal([]byte(out), &first); err != nil {
		t.Fatalf("stdout isn't one JSON object: %v\n%s", err, out)
	}
	if strings.Contains(errOut, switchNotice) {
		t.Errorf("a create from the clone printed the notice:\n%s", errOut)
	}

	sub := filepath.Join(first.WorktreePath, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, from := range []string{first.WorktreePath, sub} {
		out, errOut = f.createSplit(t, from, f.repo, "second")
		var second sessionCreateJSONOutput
		if err := json.Unmarshal([]byte(out), &second); err != nil {
			t.Fatalf("stdout isn't one JSON object: %v\n%s", err, out)
		}
		for _, want := range []string{switchNotice, second.WorktreePath, "ExitWorktree", "EnterWorktree"} {
			if !strings.Contains(errOut, want) {
				t.Errorf("from %s: stderr lacks %q:\n%s", from, want, errOut)
			}
		}
	}
}

// TestRunSessionCreate_NoNoticeOutsideClaudeCode pins that a person's shell
// in a worktree gets no notice: nothing isolates it there.
func TestRunSessionCreate_NoNoticeOutsideClaudeCode(t *testing.T) {
	f := newCreateFlowFixture(t)
	resetSessionCreateFlags(t)
	defer resetSessionCreateFlags(t)
	sessionCreateJSON = true
	t.Setenv("CLAUDECODE", "")
	t.Setenv("CLAUDE_CODE_ENTRYPOINT", "")

	out, _ := f.createSplit(t, f.repoPath, f.repo, "first")
	var first sessionCreateJSONOutput
	if err := json.Unmarshal([]byte(out), &first); err != nil {
		t.Fatalf("stdout isn't one JSON object: %v\n%s", err, out)
	}
	if _, errOut := f.createSplit(t, first.WorktreePath, f.repo, "second"); strings.Contains(errOut, switchNotice) {
		t.Errorf("a create outside Claude Code printed the notice:\n%s", errOut)
	}
}
