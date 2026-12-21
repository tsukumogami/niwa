package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
)

// TestGateHookRedirectGlobTarget: through niwa gate hook, a redirect whose
// target is a glob under a protected path is denied as gate-write, as the tee
// form of the same glob is, with the same reason. The targets are written
// from home with ~, as a session would write them.
func TestGateHookRedirectGlobTarget(t *testing.T) {
	home := gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	for _, f := range []string{
		filepath.Join(home, ".claude", "settings.json"),
		filepath.Join(home, ".claude", "sessions", "1.json"),
		filepath.Join(home, ".niwa", "wake", "on"),
	} {
		if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ redirect, tee string }{
		{"echo x > ~/.claude/settings.jso?", "echo x | tee ~/.claude/settings.jso?"},
		{"echo x > ~/.niwa/wake/o?", "echo x | tee ~/.niwa/wake/o?"},
		{"echo x >> ~/.claude/sessions/1.jso[n]", "echo x | tee -a ~/.claude/sessions/1.jso[n]"},
	} {
		want := bash(t, inst, showSessionA, tc.tee, "default")
		if want.Verdict != gate.VerdictDeny {
			t.Fatalf("%s: the tee form is %q (%s), want deny", tc.tee, want.Verdict, want.Reason)
		}
		got := bash(t, inst, showSessionA, tc.redirect, "default")
		if got.Verdict != gate.VerdictDeny || got.Reason != want.Reason || !strings.HasPrefix(got.Reason, "gate-write: ") {
			t.Errorf("%s: verdict %q reason %q, want deny with the tee form's %q", tc.redirect, got.Verdict, got.Reason, want.Reason)
		}
	}
}
