package gate

import (
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

// TestRedirectGlobTargetsAreReadAsWrites: a redirect whose target is a glob
// writes the file the glob expands to, so it is read against the filesystem
// as a glob operand of tee is, and gets the verdict and reason the tee form of
// the same glob gets. Every redirect operator that writes is covered, and so
// is a relative glob. A glob that matches only ordinary files is nothing.
func TestRedirectGlobTargetsAreReadAsWrites(t *testing.T) {
	env, inst := protectFixture(t)
	// The fixture holds .claude/settings.json and .niwa/authority.json in
	// the instance; a session record and the wake switch are added.
	writeFile(t, filepath.Join(env.Home, ".claude", "sessions", "1.json"), "{}\n")
	writeFile(t, filepath.Join(env.Home, ".niwa", "wake", "on"), "\n")
	holder := bound(authority.Autonomous, "", allAuthorities...)

	for _, tc := range []struct{ redirect, tee string }{
		{"echo x > " + filepath.Join(inst, ".claude", "settings.jso?"), "echo x | tee " + filepath.Join(inst, ".claude", "settings.jso?")},
		{"echo x >> " + filepath.Join(env.Home, ".claude", "sessions", "1.jso[n]"), "echo x | tee -a " + filepath.Join(env.Home, ".claude", "sessions", "1.jso[n]")},
		{"echo x > " + filepath.Join(env.Home, ".niwa", "wake", "o?"), "echo x | tee " + filepath.Join(env.Home, ".niwa", "wake", "o?")},
		{"echo x 2> " + filepath.Join(inst, ".niwa", "authority.js*"), "echo x | tee " + filepath.Join(inst, ".niwa", "authority.js*")},
		{"echo x &> " + filepath.Join(inst, ".niwa", "authority.js*"), "echo x | tee " + filepath.Join(inst, ".niwa", "authority.js*")},
		{"echo x &>> " + filepath.Join(inst, ".niwa", "authority.js*"), "echo x | tee " + filepath.Join(inst, ".niwa", "authority.js*")},
		{"echo x >| " + filepath.Join(inst, ".niwa", "authority.js*"), "echo x | tee " + filepath.Join(inst, ".niwa", "authority.js*")},
		{"echo x 1<> " + filepath.Join(inst, ".niwa", "authority.js*"), "echo x | tee " + filepath.Join(inst, ".niwa", "authority.js*")},
		{"echo x >& " + filepath.Join(inst, ".niwa", "authority.js*"), "echo x | tee " + filepath.Join(inst, ".niwa", "authority.js*")},
		{"echo x > .claude/settings.js?n", "echo x | tee .claude/settings.js?n"},
	} {
		teeOps := gateWrites(tc.tee, inst, env)
		if len(teeOps) == 0 {
			t.Fatalf("%s: the tee form gives no gate-write", tc.tee)
		}
		ops := gateWrites(tc.redirect, inst, env)
		if len(ops) == 0 {
			t.Errorf("%s: no gate-write", tc.redirect)
			continue
		}
		for _, b := range []Binding{holder, notDispatched(false)} {
			want := Decide(Input{Operations: teeOps, Instance: inst}, Floor(), binder(b), "default")
			got := Decide(Input{Operations: ops, Instance: inst}, Floor(), binder(b), "default")
			wantVerdict(t, tc.redirect, got, VerdictDeny)
			if got.Rule != RuleGateWrite || got.Reason != want.Reason {
				t.Errorf("%s: rule %q reason %q, want gate-write with the tee form's %q", tc.redirect, got.Rule, got.Reason, want.Reason)
			}
		}
	}

	for _, cmd := range []string{
		"echo x > " + filepath.Join(inst, "repo", "mai?.go"),
		"echo x >> repo/*.go",
		"echo x > " + filepath.Join(inst, "repo", "notes*.txt"),
	} {
		if ops := gateWrites(cmd, inst, env); len(ops) != 0 {
			t.Errorf("%s: %d operations for a glob matching only ordinary files, want none", cmd, len(ops))
		}
	}
}
