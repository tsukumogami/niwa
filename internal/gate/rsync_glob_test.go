package gate

import (
	"path/filepath"
	"testing"
)

// TestRsyncGlobDestinationIsExpanded: an rsync destination that is a glob,
// a glob source rsync deletes once copied (--remove-source-files), and a glob
// operand an option or run-time word may make the destination are expanded
// and each match checked, as cp's glob destination is, in every session and
// under either host shell. A glob source rsync only reads, a harmless glob
// destination and a remote one read none.
func TestRsyncGlobDestinationIsExpanded(t *testing.T) {
	env, inst := protectFixture(t)
	globstarHarmlessTree(t, inst)
	for _, shell := range sedWriteShells {
		for _, s := range sedWriteSessions() {
			for _, line := range []string{
				`rsync x .claude/**`,
				`rsync -a x .claude/*/pre_tool_use/gate-online.sh`,
				`rsync -a x .c*/`,
				`rsync -a src/ .claude/h*`,
				`rsync x .claude/settings.jso?`,
				`rsync -a .claude/h*`,
				`rsync --remove-source-files .claude/*.json /tmp/x/`,
				`rsync -a x "$OPT" .claude/*`,
				`rsync -a x .claude/* --exclude y`,
			} {
				if v := decideSedWrite(line, shell, s.b, env); v.Verdict != VerdictDeny || v.Rule != RuleGateWrite {
					t.Errorf("%s, %s: %s: %s/%s (%s), want deny/gate-write", shell, s.name, line, v.Verdict, v.Rule, v.Reason)
				}
			}
			for _, line := range []string{
				`rsync -a .claude/* /tmp/backup/`,
				`rsync -a README .claude/* /tmp/backup/`,
				`rsync -a x build/*/`,
				`rsync -a x host:.claude/*`,
			} {
				if v := decideSedWrite(line, shell, s.b, env); v.Verdict != VerdictNone {
					t.Errorf("%s, %s: %s: %s/%s (%s), want none", shell, s.name, line, v.Verdict, v.Rule, v.Reason)
				}
			}
		}
	}
}

// TestHomeRsyncAndEditGlobsAreExpanded: an rsync destination glob and an
// in-place edit's glob operand that $HOME places are expanded and checked,
// as the same globs written with ~ are.
func TestHomeRsyncAndEditGlobsAreExpanded(t *testing.T) {
	env, inst, _ := homeWritesFixture(t)
	for _, p := range []string{"proj/r0/.git/config", "proj/r0/.claude/settings.json", "proj/r1/x.txt"} {
		writeFile(t, filepath.Join(env.Home, filepath.FromSlash(p)), "")
	}
	for _, s := range sedWriteSessions() {
		for _, line := range []string{
			`rsync x "$HOME/proj/"*/.git/config`,
			`rsync -a x "$HOME"/proj/r*/.claude/settings.json`,
			`sed -i s/a/b/ "$HOME/proj/"*/.git/config`,
			`rsync x ~/proj/*/.git/config`,
		} {
			if v := decideHomeWrite(t, line, inst, env, s.b); v.Verdict != VerdictDeny || v.Rule != RuleGateWrite {
				t.Errorf("%s: %s: %s/%s (%s), want deny/gate-write", s.name, line, v.Verdict, v.Rule, v.Reason)
			}
		}
		for _, line := range []string{
			`rsync x "$HOME/proj/"*/x.txt`,
			`sed -i s/a/b/ "$HOME/proj/"*/x.txt`,
		} {
			if v := decideHomeWrite(t, line, inst, env, s.b); v.Verdict != VerdictNone {
				t.Errorf("%s: %s: %s/%s (%s), want none", s.name, line, v.Verdict, v.Rule, v.Reason)
			}
		}
	}
}
