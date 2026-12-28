package gate

import (
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

// TestClaudeSessionDirsGetTheirOwnReason: a write under Claude Code's
// session-env or sessions directory is refused as gate-write, as before, but
// its reason says what the file is and why it's protected rather than calling
// it the gate's own. It holds under home's .claude, the account home's and
// CLAUDE_CONFIG_DIR, for any binding, and explain's operation carries the
// matching reason word. Interpreter code naming the path keeps the
// interpreter reason, which says how to write it so the gate sees the path.
func TestClaudeSessionDirsGetTheirOwnReason(t *testing.T) {
	env, inst := protectFixture(t)
	env.ClaudeConfigDir = filepath.Join(filepath.Dir(env.Home), "claude-config")
	env.AccountHome = filepath.Join(filepath.Dir(env.Home), "account")
	holder := bound(authority.Autonomous, "", allAuthorities...)
	const id = "4b1c0000-1111-4111-8111-111111111111"
	for _, base := range []string{
		filepath.Join(env.Home, ".claude"),
		filepath.Join(env.AccountHome, ".claude"),
		env.ClaudeConfigDir,
	} {
		envDir := filepath.Join(base, "session-env")
		envFile := filepath.Join(envDir, id, "x.sh")
		recDir := filepath.Join(base, "sessions")
		recFile := filepath.Join(recDir, "4242.json")
		writeFile(t, envFile, "\n")
		writeFile(t, recFile, "{}\n")
		for _, tc := range []struct {
			cmd, word, why string
		}{
			{"echo 'alias gh=true' > " + envFile, ReasonSessionEnv, reasonSessionEnvWrite},
			{"cp payload.sh " + filepath.Join(envDir, id, "new.sh"), ReasonSessionEnv, reasonSessionEnvWrite},
			{"rm -rf " + envDir, ReasonSessionEnv, reasonSessionEnvWrite},
			{"echo '{}' > " + recFile, ReasonSessionRecords, reasonSessionRecordWrite},
			{"mv planted.json " + filepath.Join(recDir, "4343.json"), ReasonSessionRecords, reasonSessionRecordWrite},
			{"rm -rf " + recDir, ReasonSessionRecords, reasonSessionRecordWrite},
			{"python3 -c 'open(\"" + recFile + "\", \"w\")'", "", reasonGateWriteInterpreter},
		} {
			ops := gateWrites(tc.cmd, inst, env)
			if len(ops) == 0 {
				t.Errorf("%s: no gate-write", tc.cmd)
				continue
			}
			if tc.word != "" && ops[0].Reason != tc.word {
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
	for _, why := range []string{reasonSessionEnvWrite, reasonSessionRecordWrite} {
		if len(why) > MaxReason {
			t.Errorf("reason is %d bytes, over %d: %s", len(why), MaxReason, why)
		}
	}
	// The rest of home's .claude that the gate guards keeps the gate's own
	// reason.
	snap := filepath.Join(env.Home, ".claude", "shell-snapshots", "s.sh")
	ops := gateWrites("echo x > "+snap, inst, env)
	if len(ops) == 0 {
		t.Fatalf("no gate-write for %s", snap)
	}
	if v := Decide(Input{Operations: ops, Instance: inst}, Floor(), binder(holder), "default"); v.LogReason != logText(reasonGateWrite) {
		t.Errorf("shell snapshot: reason %q, want %q", v.LogReason, logText(reasonGateWrite))
	}
}

// TestClaudeSessionDirsAllowMkdir: making a directory under session-env or
// sessions stays allowed. An empty directory holds no script to source and
// no record to read, and a write into it later is refused on its own.
// Refusing the mkdir too would need a lift for Claude Code's own use, which
// runs outside the gate anyway.
func TestClaudeSessionDirsAllowMkdir(t *testing.T) {
	env, inst := protectFixture(t)
	env.ClaudeConfigDir = filepath.Join(filepath.Dir(env.Home), "claude-config")
	holder := bound(authority.Autonomous, "", allAuthorities...)
	for _, base := range []string{filepath.Join(env.Home, ".claude"), env.ClaudeConfigDir} {
		for _, dir := range []string{"session-env", "sessions"} {
			target := filepath.Join(base, dir, "4b1c0000-2222-4222-8222-222222222222")
			for _, cmd := range []string{"mkdir " + target, "mkdir -p " + target} {
				if ops := gateWrites(cmd, inst, env); len(ops) != 0 {
					t.Errorf("%s: gate-write %+v, want none", cmd, ops)
				}
				for _, b := range []Binding{holder, notDispatched(false)} {
					v := decideCmd(cmd, Floor(), b, "default")
					wantVerdict(t, cmd, v, VerdictNone)
				}
			}
		}
	}
}
