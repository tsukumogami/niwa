package cli

import (
	"os"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
)

// TestGateHookTildeAfterHomeSetOutOfSight pins that a HOME, PWD or working
// directory the line changes where the walker doesn't follow the value (eval
// text, a trap, a function run under a HOME= prefix, a sourced file, unset)
// leaves a later ~, ~+ or bare cd unresolved rather than read against the
// old value, and that a cd to a known directory after the walker lost track
// of it is followed again.
func TestGateHookTildeAfterHomeSetOutOfSight(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	h := os.Getenv("HOME")
	if h == "" {
		t.Fatal("HOME is empty under gateTestEnv")
	}
	set := "HOME=" + h + "/.claude"
	notNone := []string{
		"eval " + set + "; echo x >~/settings.json",
		"eval '" + set + "'; echo x >~/settings.json",
		"builtin eval " + set + "; echo x >~/settings.json",
		"command eval " + set + "; echo x >~/settings.json",
		"x=1 eval " + set + "; echo x >~/settings.json",
		"eval " + set + "; cd; echo x > settings.json",
		"trap '" + set + "' DEBUG; echo x >~/settings.json",
		"trap '" + set + "' EXIT; echo x >~/settings.json",
		"h2() { echo x >~/settings.json; }; " + set + " h2",
		"h2() { cd; echo x > settings.json; }; " + set + " h2",
		"source f; echo x >~/settings.json",
		"source f; cd; echo x > settings.json",
		". f; echo x >~/settings.json",
		"PWD=" + h + "/.claude; echo x >~+/settings.json",
		"PWD=" + h + "/.claude; cd ~+ && echo x > settings.json",
		"HOME=/tmp/elsewhere; unset HOME; echo x >~/.claude/settings.json",
	}
	for _, c := range notNone {
		if doc := bash(t, inst, showSessionA, c, "default"); doc.Verdict == gate.VerdictNone {
			t.Errorf("%s: verdict none, want a deny or the unresolved rule's verdict", c)
		}
	}
	for _, c := range []string{
		`cd "$X"; cd ` + h + `/.claude; echo x > settings.json`,
		`cd "$X"; cd; echo x > .claude/settings.json`,
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "default"), gate.VerdictDeny)
	}
	for _, c := range []string{
		"eval echo hi; echo x > notes.txt",
		"h2() { echo x > notes.txt; }; h2",
		`cd "$X"; cd /tmp; echo x > notes.txt`,
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "default"), gate.VerdictNone)
	}
}

// TestGateHookRelativeWriteAfterSource pins that a sourced file, which may
// change directory (cd ~/.claude), leaves a later relative write target
// unresolved with a reason that names the way out, while an absolute target,
// or a relative one after a cd to a known directory, is checked as usual.
func TestGateHookRelativeWriteAfterSource(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, c := range []string{
		"source f; echo x > settings.json",
		". f; echo x > settings.json",
		"source .venv/bin/activate && cmd > out",
		"source f; cp x settings.json",
		"source f; cd sub; echo x > settings.json",
	} {
		doc := bash(t, inst, showSessionA, c, "default")
		if doc.Verdict == gate.VerdictNone {
			t.Errorf("%s: verdict none, want the unresolved rule's verdict", c)
			continue
		}
		if !strings.Contains(doc.Reason, "a sourced file may change directory") ||
			!strings.Contains(doc.Reason, "run the source as its own command") {
			t.Errorf("%s: reason %q, want one naming the sourced file and the way out", c, doc.Reason)
		}
	}
	for _, c := range []string{
		"source f; echo x > /tmp/out",
		"source f; cd /tmp; echo x > out",
		"source f; cat notes.txt",
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "default"), gate.VerdictNone)
	}
}
