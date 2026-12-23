package sessionattach

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestPushHint_PastesTheBranchOrNoCommand pins the push command attach
// prints for a session branch with unpushed commits. The branch comes from
// the session record, and git's ref rules allow ; $ | & ` and quotes, so the
// name pastes as one word, bare or single-quoted, or no command is printed:
// when a cleaner would change the name, or when it starts with a dash, which
// git push would read as an option.
func TestPushHint_PastesTheBranchOrNoCommand(t *testing.T) {
	cases := []struct {
		branch string
		want   string
	}{
		{"session/abcd1234", "push with `git push -u origin session/abcd1234`"},
		{"session/feat;x", "push with `git push -u origin 'session/feat;x'`"},
		{"it's", `push with ` + "`" + `git push -u origin 'it'\''s'` + "`"},
		{"--force", ""},
		{"a\u200bb", ""},
		{"a\x1b[2Kb", ""},
		// git push reads a leading + as a force push (#1613).
		{"+main", ""},
		// Not branch names git would make: the record's own check refuses them.
		{"a..b", ""},
		{"x.lock", ""},
		{"a~b", ""},
	}
	for _, c := range cases {
		got := pushHint(c.branch)
		if c.want != "" {
			if got != c.want {
				t.Errorf("pushHint(%q) = %q, want %q", c.branch, got, c.want)
			}
			continue
		}
		if strings.Contains(got, "git push") || !strings.Contains(got, "no command is printed") {
			t.Errorf("pushHint(%q) = %q, want no command and a note saying so", c.branch, got)
		}
		if strings.ContainsAny(got, "\u200b\x1b") {
			t.Errorf("pushHint(%q) = %q carries the invisible character", c.branch, got)
		}
	}
}

// TestWarningsUnpushedCommits_BranchNameReachesTheTerminalClean runs the
// unpushed check on real branches whose names git allows: one with shell
// syntax, quoted in the command, and one with a zero-width space, which the
// warning line drops and the command isn't printed for.
func TestWarningsUnpushedCommits_BranchNameReachesTheTerminalClean(t *testing.T) {
	cases := []struct {
		branch string
		want   string
	}{
		{"session/feat;x", "`git push -u origin 'session/feat;x'`"},
		{"session/a\u200bb", "no command is printed"},
	}
	for _, c := range cases {
		wt, _ := initWorktreeRepo(t)
		mustGit(t, wt, "checkout", "-q", "-b", c.branch)
		upstream := t.TempDir() + "/upstream.git"
		mustGit(t, ".", "init", "--bare", "-q", upstream)
		mustGit(t, wt, "remote", "add", "origin", upstream)
		mustGit(t, wt, "push", "-q", "-u", "origin", c.branch)
		if err := os.WriteFile(filepath.Join(wt, "follow-up.txt"), []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		mustGit(t, wt, "add", "follow-up.txt")
		mustGit(t, wt, "commit", "-q", "-m", "follow-up")

		var buf bytes.Buffer
		Warnings(wt, c.branch, &buf)
		out := buf.String()
		if !strings.Contains(out, "ahead by 1 commit") || !strings.Contains(out, c.want) {
			t.Errorf("branch %q: want %q in:\n%s", c.branch, c.want, out)
		}
		if strings.ContainsRune(out, '\u200b') {
			t.Errorf("branch %q: the output carries the zero-width space: %q", c.branch, out)
		}
	}
}
