package gate

import (
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

// TestClaudeSessionDirGlobsGetTheirOwnReason: a glob whose every match lies
// in one of Claude Code's session directories is refused with that
// directory's reason, as the same write named in full is. A glob whose
// matches span both directories keeps the gate's own reason, since no one
// reason says what all of them are. The verdict and rule don't change.
func TestClaudeSessionDirGlobsGetTheirOwnReason(t *testing.T) {
	env, inst := protectFixture(t)
	env.ClaudeConfigDir = filepath.Join(filepath.Dir(env.Home), "claude-config")
	env.AccountHome = filepath.Join(filepath.Dir(env.Home), "account")
	holder := bound(authority.Autonomous, "", allAuthorities...)
	const id = "4b1c0000-3333-4333-8333-333333333333"
	for _, base := range []string{
		filepath.Join(env.Home, ".claude"),
		filepath.Join(env.AccountHome, ".claude"),
		env.ClaudeConfigDir,
	} {
		envDir := filepath.Join(base, "session-env")
		recDir := filepath.Join(base, "sessions")
		writeFile(t, filepath.Join(envDir, id, "x.sh"), "\n")
		writeFile(t, filepath.Join(envDir, id, "y.sh"), "\n")
		writeFile(t, filepath.Join(recDir, "4242.json"), "{}\n")
		writeFile(t, filepath.Join(recDir, "4343.json"), "{}\n")
		for _, tc := range []struct {
			cmd, word, why string
		}{
			{"rm -f " + envDir + "/*/x.sh", ReasonSessionEnv, reasonSessionEnvWrite},
			{"rm -rf " + envDir + "/*", ReasonSessionEnv, reasonSessionEnvWrite},
			{"tee " + envDir + "/" + id + "/*.sh < /dev/null", ReasonSessionEnv, reasonSessionEnvWrite},
			{"rm -f " + recDir + "/*.json", ReasonSessionRecords, reasonSessionRecordWrite},
			{"tee " + recDir + "/4?42.json < /dev/null", ReasonSessionRecords, reasonSessionRecordWrite},
			{"rm -rf " + base + "/sessions*", ReasonSessionRecords, reasonSessionRecordWrite},
			// Both directories match: the gate's own reason stays.
			{"rm -rf " + base + "/session*", "", reasonGateWrite},
		} {
			ops := gateWrites(tc.cmd, inst, env)
			if len(ops) == 0 {
				t.Errorf("%s: no gate-write", tc.cmd)
				continue
			}
			if ops[0].Reason != tc.word {
				t.Errorf("%s: operation reason %q, want %q", tc.cmd, ops[0].Reason, tc.word)
			}
			for _, b := range []Binding{holder, notDispatched(false)} {
				v := Decide(Input{Operations: ops, Instance: inst}, Floor(), binder(b), "default")
				wantVerdict(t, tc.cmd, v, VerdictDeny)
				if v.Rule != RuleGateWrite || v.LogReason != logText(tc.why) {
					t.Errorf("%s: rule %q reason %q, want gate-write with %q", tc.cmd, v.Rule, v.LogReason, logText(tc.why))
				}
			}
		}
	}
}
