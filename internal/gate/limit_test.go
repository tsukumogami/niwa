package gate

import (
	"fmt"
	"strings"
	"testing"
)

// pastLimit is text whose reading runs the step budget out: functions each
// calling the one before from a loop that shifts, many levels deep.
func pastLimit() string {
	var b strings.Builder
	b.WriteString("f0() { rm \"$1\"; }; ")
	for i := 1; i <= 60; i++ {
		fmt.Fprintf(&b, "f%d() { while [ $# -gt 0 ]; do local p=$1; f%d \"$p\"; f%d \"$p\"; shift; done; }; ", i, i-1, i-1)
	}
	return b.String() + "f60 x y; "
}

// A line that runs the budget out keeps each refusal found before that: the
// limit adds that the line could be anything, and takes nothing back.
func TestLimitKeepsWhatWasFound(t *testing.T) {
	env, _ := protectFixture(t)
	const write = "rm -f .claude/settings.json; "
	for _, sh := range sedWriteShells {
		for _, s := range sedWriteSessions() {
			d := decideHookLine(pastLimit(), sh, env.Instance, env, s.b)
			if !strings.Contains(d.Reason, "limit") {
				t.Fatalf("%s: %s/%s: %s, want the line past the limit", sh, d.Verdict, d.Rule, d.Reason)
			}
			for name, line := range map[string]string{
				"found at once":            write + pastLimit(),
				"found in -c text":         "bash -c 'rm -f .claude/settings.json; ls'; " + pastLimit(),
				"found in an earlier walk": write + "x=1; { x=2; } & " + pastLimit(),
			} {
				d := decideHookLine(line, sh, env.Instance, env, s.b)
				// The limit alone only asks a session no dispatch started.
				if d.Verdict != VerdictDeny || s.name == "not dispatched" && d.Rule != "gate-write" {
					t.Errorf("%s, %s, %s: got %s/%s: %s, want the write refused", name, sh, s.name, d.Verdict, d.Rule, d.Reason)
				}
			}
		}
	}
}
