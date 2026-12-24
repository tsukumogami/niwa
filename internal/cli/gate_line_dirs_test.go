package cli

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
)

// TestGateHookRelativePatterns pins that the hook refuses a relative pattern
// in a function body, after a function call or after a move it can't read, as
// it refuses it elsewhere on the line, in bash and in zsh.
func TestGateHookRelativePatterns(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	// Time to spare, so a busy host can't change an answer.
	watchdog := gateWatchdog
	gateWatchdog = time.Minute
	t.Cleanup(func() { gateWatchdog = watchdog })
	writeFileForCLITest(t, filepath.Join(inst, ".claude/settings.json"), "{}")
	writeFileForCLITest(t, filepath.Join(inst, "docs/a.md"), "{}")
	for _, shell := range []string{"/bin/bash", "/bin/zsh"} {
		t.Setenv("CLAUDE_CODE_SHELL", shell)
		wantVerdict(t, "plain", bash(t, inst, showSessionA, `rm -f .claude/set*`, "default"), gate.VerdictDeny, "gate-write")
		for _, c := range []string{
			`f() { rm -f .claude/set*; }; f`,
			`f() { rm -f .clau*/settings.json; }; f`,
			`f() { :; }; f; rm -f .claude/set*`,
			`cd "$X"; rm -f .claude/set*`,
			`cd "$X" && cp x .claude/set*`,
			`f() { cd .claude; rm -f set*; }; f`,
			`f() { cd .claude; rm -f settings.json; }; f`,
			`cd ~/.claude; cd "$X"; cp x settings.json`,
		} {
			if doc := bash(t, inst, showSessionA, c, "default"); doc.Verdict != gate.VerdictDeny {
				t.Errorf("%s: %s: verdict %q, want deny: the gate resolved it with less information than the same words elsewhere on the line", shell, c, doc.Verdict)
			}
		}
		for _, c := range []string{
			`f() { rm -f *.o; }; f`,
			`f() { cp x docs/*.md; }; f`,
			`f() { echo x > settings.json; }; f`,
			`cd "$X"; rm -rf build dist`,
		} {
			wantVerdict(t, c, bash(t, inst, showSessionA, c, "default"), gate.VerdictNone)
		}
	}
}

// With a policy that can't load, a line keeps the two commands that say why
// and the plain reads only while the second reading finds no write either.
func TestGateHookRelativePatternsPolicyFailure(t *testing.T) {
	inst, _ := policyFailureWorkspace(t, gateBadOperation, "")
	writeFileForCLITest(t, filepath.Join(inst, ".claude/settings.json"), "{}")
	watchdog := gateWatchdog
	gateWatchdog = time.Minute
	t.Cleanup(func() { gateWatchdog = watchdog })
	for _, shell := range []string{"/bin/bash", "/bin/zsh"} {
		t.Setenv("CLAUDE_CODE_SHELL", shell)
		for _, before := range []string{``, `niwa version; `, `git log; `} {
			c := before + `f() { rm -f .claude/set*; }; f`
			if doc := bash(t, inst, showSessionA, c, "default"); doc.Verdict != gate.VerdictDeny || doc.Failure != gate.FailurePolicy {
				t.Errorf("%s: %s: doc = %+v, want deny with failure policy", shell, c, doc)
			}
			c = before + `f() { rm -f *.o; }; f`
			if doc := bash(t, inst, showSessionA, c, "default"); doc.Verdict != gate.VerdictNone || doc.Failure != "" {
				t.Errorf("%s: %s: doc = %+v, want none", shell, c, doc)
			}
		}
	}
}
