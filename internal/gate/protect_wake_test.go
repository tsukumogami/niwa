package gate

import (
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

// TestWakeFilesWrite: the wake pass's switch, its records and its needed
// stamp live under ~/.niwa/wake/, which only niwa writes. A write there is
// gate-write like any write under ~/.niwa/, and its reason names the wake
// pass's files.
func TestWakeFilesWrite(t *testing.T) {
	env, inst := protectFixture(t)
	wakeDir := filepath.Join(env.Home, ".niwa", "wake")
	for _, p := range []string{
		filepath.Join(wakeDir, "on"),
		filepath.Join(wakeDir, "needed"),
		filepath.Join(wakeDir, "sessions", "4b1c0000-1111-4111-8111-111111111111.json"),
		wakeDir,
	} {
		if !ProtectedWrite(p, env) {
			t.Errorf("ProtectedWrite(%s) = false", p)
		}
		if !WakeWrite(p, env) {
			t.Errorf("WakeWrite(%s) = false", p)
		}
	}
	for _, p := range []string{
		filepath.Join(env.Home, ".niwa", "gate.log"),
		filepath.Join(inst, "repo", "wake", "on"),
	} {
		if WakeWrite(p, env) {
			t.Errorf("WakeWrite(%s) = true", p)
		}
	}

	holder := bound(authority.Autonomous, "", allAuthorities...)
	for _, tc := range []struct {
		cmd  string
		want string
	}{
		{"echo on > " + filepath.Join(wakeDir, "on"), reasonWakeWrite},
		{"cp stamp " + filepath.Join(wakeDir, "needed"), reasonWakeWrite},
		{"echo x > " + filepath.Join(wakeDir, "sessions", "x.json"), reasonWakeWrite},
		{"rm -rf " + wakeDir, reasonWakeWrite},
		{"echo x > " + filepath.Join(env.Home, ".niwa", "gate.log"), reasonGateWrite},
	} {
		ops := gateWrites(tc.cmd, inst, env)
		if len(ops) == 0 {
			t.Errorf("%s: no gate-write", tc.cmd)
			continue
		}
		for _, b := range []Binding{holder, notDispatched(false)} {
			v := Decide(Input{Operations: ops, Instance: inst}, Floor(), binder(b), "default")
			wantVerdict(t, tc.cmd, v, VerdictDeny)
			if v.Rule != RuleGateWrite || v.LogReason != logText(tc.want) {
				t.Errorf("%s: rule %q reason %q, want gate-write with %q", tc.cmd, v.Rule, v.LogReason, logText(tc.want))
			}
		}
	}
}
