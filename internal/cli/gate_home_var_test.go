package cli

import (
	"os"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
)

// TestGateHookHomeVariableReadsAsTilde pins that $HOME and ${HOME}, unquoted
// or in double quotes, expand from the hook's HOME wherever a leading ~ does,
// so each line gets the verdict and reason its ~ spelling gets.
func TestGateHookHomeVariableReadsAsTilde(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, tc := range []struct{ line, verdict string }{
		{"echo x > H/.claude/settings.json", gate.VerdictDeny},
		{"echo x >> H/.claude/settings.json", gate.VerdictDeny},
		{"cp x H/.claude/settings.json", gate.VerdictDeny},
		{"tee H/.claude/settings.json < x", gate.VerdictDeny},
		{"rm -rf H/.claude", gate.VerdictDeny},
		{"cd H/.claude; echo x > settings.json", gate.VerdictDeny},
		{"cd H/.claude && echo x > settings.json", gate.VerdictDeny},
		{"cd H && echo x > .claude/settings.json", gate.VerdictDeny},
		{"pushd H/.claude && echo x > settings.json", gate.VerdictDeny},
		{"cd H/.claude && cd /tmp && cd - && echo x > settings.json", gate.VerdictDeny},
		{"X=H/.claude; echo x > $X/settings.json", gate.VerdictDeny},
		{"HOME=/tmp/elsewhere echo x > H/.claude/settings.json", gate.VerdictDeny},
		{"echo x > H/notes.txt", gate.VerdictNone},
		{"cat H/.claude/settings.json", gate.VerdictNone},
		{"cd H/src && make > log", gate.VerdictNone},
		{". H/.cargo/env && cargo build > log.txt", gate.VerdictNone},
	} {
		tilde := strings.ReplaceAll(tc.line, "H/", "~/")
		tilde = strings.ReplaceAll(tilde, "cd H ", "cd ~ ")
		want := bash(t, inst, showSessionA, tilde, "default")
		wantVerdict(t, tilde, want, tc.verdict)
		for _, spelling := range []string{`$HOME`, `${HOME}`, `"$HOME"`, `"${HOME}"`} {
			c := strings.ReplaceAll(tc.line, "H/", spelling+"/")
			c = strings.ReplaceAll(c, "cd H ", "cd "+spelling+" ")
			got := bash(t, inst, showSessionA, c, "default")
			wantVerdict(t, c, got, tc.verdict)
			if got.Reason != want.Reason {
				t.Errorf("%s: reason %q, want %q as for %s", c, got.Reason, want.Reason, tilde)
			}
		}
	}
	// The whole path in double quotes.
	for _, c := range []string{
		`echo x > "$HOME/.claude/settings.json"`,
		`cd "${HOME}/.claude" && echo x > settings.json`,
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "default"), gate.VerdictDeny)
	}
	trusted := `. "$HOME/.cargo/env" && cargo build > log.txt`
	wantVerdict(t, trusted, bash(t, inst, showSessionA, trusted, "default"), gate.VerdictNone)
	// The first source may set HOME, and a command before a source may have
	// written its file: both keep no directory, as with ~.
	for _, c := range []string{
		`. "$HOME/.cargo/env" && . "$HOME/.nvm/nvm.sh" && make > log`,
		`cp x "$HOME/.cargo/env" && . "$HOME/.cargo/env" && make > log`,
		`. "$HOME/$X/env" && make > log`,
	} {
		if doc := bash(t, inst, showSessionA, c, "default"); !strings.Contains(doc.Reason, "sourced") {
			t.Errorf("%s: verdict %q (reason %q), want the sourced reason", c, doc.Verdict, doc.Reason)
		}
	}
	// Single quotes and a backslash name no variable.
	for _, c := range []string{
		`echo x > '$HOME/.claude/settings.json'`,
		`echo x > \$HOME/.claude/settings.json`,
	} {
		if doc := bash(t, inst, showSessionA, c, "default"); strings.Contains(doc.Reason, "~") {
			t.Errorf("%s: reason %q, want the $ read as text", c, doc.Reason)
		}
	}
}

// TestGateHookHomeVariableFollowsTheLinesHome pins that $HOME is the value
// the line gave HOME once the line writes it, and that one the gate can't
// know leaves a write target, write operand or cd target unresolved, as a ~
// there is.
func TestGateHookHomeVariableFollowsTheLinesHome(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	h := os.Getenv("HOME")
	if h == "" {
		t.Fatal("HOME is empty under gateTestEnv")
	}
	wantVerdict(t, "assigned", bash(t, inst, showSessionA, "HOME="+h+"/.claude; echo x > $HOME/settings.json", "default"), gate.VerdictDeny)
	wantVerdict(t, "from itself", bash(t, inst, showSessionA, "HOME=$HOME/.claude; echo x > $HOME/settings.json", "default"), gate.VerdictDeny)
	wantVerdict(t, "elsewhere", bash(t, inst, showSessionA, "HOME=/tmp/elsewhere; echo x > $HOME/.claude.txt", "default"), gate.VerdictNone)
	for _, c := range []string{
		"read HOME; echo x > $HOME/settings.json",
		"read HOME; echo x > \"$HOME/settings.json\"",
		"read HOME; cp x ${HOME}/settings.json",
		"read HOME; cd $HOME; echo x > /tmp/out",
		"HOME=$(pwd); echo x > $HOME/settings.json",
		"for HOME in " + h + "/.claude; do echo x > $HOME/settings.json; done",
		"unset HOME; echo x > $HOME/.claude/settings.json",
		"eval 'HOME=" + h + "/.claude'; echo x > $HOME/settings.json",
		"source f; echo x > $HOME/settings.json",
		"f() { echo x > $HOME/settings.json; }; HOME=" + h + "/.claude f",
	} {
		doc := bash(t, inst, showSessionA, c, "default")
		if doc.Verdict == gate.VerdictNone {
			t.Errorf("%s: verdict none, want the unresolved rule's verdict", c)
			continue
		}
		if !strings.Contains(doc.Reason, "~ prefix or $HOME") {
			t.Errorf("%s: reason %q, want one naming $HOME", c, doc.Reason)
		}
	}
	// Outside a write or a cd, an unknown HOME changes nothing.
	for _, c := range []string{"read HOME; echo $HOME", "read HOME; ls \"$HOME\""} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "default"), gate.VerdictNone)
	}
}
