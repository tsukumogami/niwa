package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
)

// TestGateHookTildeFollowsTheLinesHome pins that a ~ expands against the HOME
// the line itself sets, as the shell's does: a HOME assigned or exported
// earlier in the line moves a later ~ and a bare cd, a HOME written with a
// value the walker can't know leaves them unresolved, and a prefix HOME on
// another command changes neither its own redirect nor a later word.
func TestGateHookTildeFollowsTheLinesHome(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	h := os.Getenv("HOME")
	if h == "" {
		t.Fatal("HOME is empty under gateTestEnv")
	}
	denied := []string{
		"HOME=" + h + "/.claude; echo x >~/settings.json",
		"export HOME=" + h + "/.claude; echo x >~/settings.json",
		"HOME=" + h + "/.claude; cp x ~/settings.json",
		"HOME=" + h + "/.claude; cd && echo x > settings.json",
		"HOME=" + h + "/.claude prog; echo x >~/.claude/settings.json",
		"HOME=/tmp/elsewhere echo x >~/.claude/settings.json",
	}
	for _, c := range denied {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "default"), gate.VerdictDeny)
	}
	notNone := []string{
		"read HOME; echo x >~/settings.json",
		"for HOME in " + h + "/.claude; do echo x >~/settings.json; done",
		"HOME=" + h + "/.claude cd && echo x > settings.json",
		"HOME=$H/.claude; echo x >~/settings.json",
	}
	for _, c := range notNone {
		if doc := bash(t, inst, showSessionA, c, "default"); doc.Verdict == gate.VerdictNone {
			t.Errorf("%s: verdict none, want the unresolved rule's verdict", c)
		}
	}
	for _, c := range []string{
		"HOME=/tmp/elsewhere; echo x >~/.config/niwa/config.toml",
		"HOME=/tmp/elsewhere echo x > ~/notes.txt",
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "default"), gate.VerdictNone)
	}
}

// TestGateHookTildeAfterAssignmentLikeArgument pins that a ~ after NAME= in
// an argument word, which bash expands and zsh doesn't, leaves a write
// operand unresolved, while the same word outside a write is let through.
func TestGateHookTildeAfterAssignmentLikeArgument(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, c := range []string{
		"dd if=x of=~/.zshrc",
		"dd if=x of=~/.config/niwa/config.toml",
	} {
		if doc := bash(t, inst, showSessionA, c, "default"); doc.Verdict == gate.VerdictNone {
			t.Errorf("%s: verdict none, want the unresolved rule's verdict", c)
		}
	}
	for _, c := range []string{"echo of=~/x", "echo PATH=a:~/b"} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "default"), gate.VerdictNone)
	}
}

// TestGateHookUnexpandableTildeOnlyAtWrites pins that a ~ prefix the gate
// can't expand is unresolved only where it names a write target, a write
// operand or a cd target, with a reason of its own, and that ~+ is PWD,
// the directory the walker follows while the line hasn't written PWD.
func TestGateHookUnexpandableTildeOnlyAtWrites(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, c := range []string{
		"cd ~-",
		"ls ~+",
		"cat ~niwa-no-such-account-7/x",
		"echo ~niwa-no-such-account-7",
		"git log ~niwa-no-such-account-7",
		"cd ~+ && echo x > notes.txt",
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "default"), gate.VerdictNone)
	}
	for _, c := range []string{
		"echo x >~niwa-no-such-account-7/notes.txt",
		"cp x ~niwa-no-such-account-7/notes.txt",
		"rm ~niwa-no-such-account-7/notes.txt",
	} {
		doc := bash(t, inst, showSessionA, c, "default")
		if doc.Verdict == gate.VerdictNone {
			t.Errorf("%s: verdict none, want the unresolved rule's verdict", c)
			continue
		}
		if !strings.Contains(doc.Reason, "~ prefix") {
			t.Errorf("%s: reason %q, want one naming the ~ prefix", c, doc.Reason)
		}
	}
	wantVerdict(t, "cd ~+/.niwa && echo x > authority.json", bash(t, inst, showSessionA, "cd ~+/.niwa && echo x > authority.json", "default"), gate.VerdictDeny)
}

// TestGateHookEditToolRawTildePath pins that an edit tool's path is checked
// as given, against the working directory, as well as expanded: a directory
// named ~ in the working directory that leads to a protected file is caught
// though the expanded path isn't protected.
func TestGateHookEditToolRawTildePath(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	if err := os.Symlink(filepath.Join(inst, ".niwa"), filepath.Join(inst, "~")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	for _, tool := range []string{"Write", "Edit"} {
		doc := hookDoc(t, inst, gatePayloadJSON(t, showSessionA, tool, map[string]any{"file_path": "~/authority.json"}, "default", inst))
		wantVerdict(t, tool+" ~/authority.json", doc, gate.VerdictDeny)
		doc = hookDoc(t, inst, gatePayloadJSON(t, showSessionA, tool, map[string]any{"file_path": "~/notes.txt"}, "default", inst))
		if doc.Verdict == gate.VerdictNone {
			t.Errorf("%s ~/notes.txt through a ~ link to .niwa: verdict none, want deny", tool)
		}
	}
}
