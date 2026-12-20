package gate

import (
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

// TestProtectedClaudeSessionEnv: Claude Code sources the *.sh files under
// <config dir>/session-env/<session>/ before it runs a Bash command, so a
// write there changes how a later command runs after the gate has decided
// it. A write to such a file, or the removal or renaming of the directory,
// under home's .claude, the account home's or CLAUDE_CONFIG_DIR, is
// gate-write, for every write form gate-write reads.
func TestProtectedClaudeSessionEnv(t *testing.T) {
	env, inst := protectFixture(t)
	env.ClaudeConfigDir = filepath.Join(filepath.Dir(env.Home), "claude-config")
	env.AccountHome = filepath.Join(filepath.Dir(env.Home), "account")
	for _, base := range []string{
		filepath.Join(env.Home, ".claude"),
		filepath.Join(env.AccountHome, ".claude"),
		env.ClaudeConfigDir,
	} {
		dir := filepath.Join(base, "session-env")
		session := filepath.Join(dir, "4b1c0000-1111-4111-8111-111111111111")
		file := filepath.Join(session, "x.sh")
		writeFile(t, file, "\n")
		for _, p := range []string{file, session, dir, filepath.Join(session, "new.sh")} {
			if !ProtectedWrite(p, env) {
				t.Errorf("ProtectedWrite(%s) = false, want true", p)
			}
		}
		holder := bound(authority.Autonomous, "", allAuthorities...)
		for _, cmd := range []string{
			"echo 'alias gh=true' > " + file,
			"echo 'export GH_HOST=x' >> " + file,
			"tee " + file + " < payload.sh",
			"cp payload.sh " + filepath.Join(session, "new.sh"),
			"mv payload.sh " + file,
			"mv " + dir + " /tmp/elsewhere",
			"ln -s payload.sh " + filepath.Join(session, "new.sh"),
			"sed -i 's/a/b/' " + file,
			"rm -rf " + dir,
		} {
			ops := gateWrites(cmd, inst, env)
			if len(ops) == 0 {
				t.Errorf("%s: no gate-write", cmd)
				continue
			}
			for _, b := range []Binding{holder, notDispatched(false)} {
				v := Decide(Input{Operations: ops, Instance: inst}, Floor(), binder(b), "default")
				wantVerdict(t, cmd, v, VerdictDeny)
				if v.Rule != RuleGateWrite {
					t.Errorf("%s: rule %q, want gate-write", cmd, v.Rule)
				}
			}
		}
	}
	// A directory of the same name inside the instance isn't guarded by this.
	if p := filepath.Join(inst, "repo", "session-env", "x.sh"); ProtectedWrite(p, env) {
		t.Errorf("ProtectedWrite(%s) = true, want false", p)
	}
}
