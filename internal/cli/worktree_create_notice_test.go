package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/shellword"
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

const switchNotice = "if this session is isolated in"

// TestRunSessionCreate_NoticeInsideAnotherWorktree pins the notice a Claude
// Code session gets when it creates a worktree from inside another: on
// stderr, saying how to leave without deleting the worktree and how to use
// the new one, with stdout unchanged. It doesn't offer EnterWorktree with a
// path, which fails for a session launched at an instance root (#508).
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
		_, note, _ := strings.Cut(errOut, "niwa: note:")
		for _, want := range []string{switchNotice, `ExitWorktree, action "keep"`, "env -C " + shellword.Token(second.WorktreePath), "EnterWorktree with the name <repo>/<slug>"} {
			if !strings.Contains(note, want) {
				t.Errorf("from %s: the notice lacks %q:\n%s", from, want, errOut)
			}
		}
		if strings.Contains(note, "EnterWorktree with the path") {
			t.Errorf("from %s: the notice offers EnterWorktree with a path:\n%s", from, errOut)
		}
		if n := strings.Count(strings.TrimSpace(note), "\n"); n > 2 {
			t.Errorf("from %s: the notice is %d lines, want at most 3:\n%s", from, n+1, errOut)
		}
	}
}

// TestLinkedWorktreeRoot pins which .git files make a directory a linked
// worktree: git gives a worktree's directory a commondir file, and a
// submodule's has none, whatever the submodule is called.
func TestLinkedWorktreeRoot(t *testing.T) {
	root := t.TempDir()
	write := func(p, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitDir := filepath.Join(root, "clone", ".git")
	write(filepath.Join(gitDir, "worktrees", "w", "commondir"), "../..\n")
	write(filepath.Join(gitDir, "modules", "worktrees", "m", "HEAD"), "ref: refs/heads/main\n")
	abs, rel, sub := filepath.Join(root, "abs"), filepath.Join(root, "rel"), filepath.Join(root, "clone", "m")
	write(filepath.Join(abs, ".git"), "gitdir: "+filepath.Join(gitDir, "worktrees", "w")+"\n")
	write(filepath.Join(rel, ".git"), "gitdir: ../clone/.git/worktrees/w\n")
	write(filepath.Join(sub, ".git"), "gitdir: ../.git/modules/worktrees/m\n")
	for dir, want := range map[string]string{abs: abs, rel: rel, sub: "", filepath.Join(root, "clone"): ""} {
		if got := linkedWorktreeRoot(dir); got != want {
			t.Errorf("linkedWorktreeRoot(%s) = %q, want %q", dir, got, want)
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
