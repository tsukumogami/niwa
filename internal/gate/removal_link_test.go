package gate

import (
	"os"
	"path/filepath"
	"testing"
)

// removalLinkFixture adds links and a hard link to protected places:
// build/a/cl leads to the instance's .claude, repo/link.json to its
// authority record, lk2 to its .niwa, build/x/.claude to build/a, and
// hard.json is the authority record under another name.
func removalLinkFixture(t *testing.T) PathEnv {
	t.Helper()
	env, inst := protectFixture(t)
	writeFile(t, filepath.Join(inst, "build", "a", "c.o"), "")
	writeFile(t, filepath.Join(inst, "build", "x", "y.o"), "")
	for _, l := range []struct{ target, at string }{
		{filepath.Join(inst, ".claude"), filepath.Join(inst, "build", "a", "cl")},
		{filepath.Join(inst, ".niwa", "authority.json"), filepath.Join(inst, "repo", "link.json")},
		{filepath.Join(inst, ".niwa"), filepath.Join(inst, "lk2")},
		{filepath.Join(inst, "build", "a"), filepath.Join(inst, "build", "x", ".claude")},
	} {
		if err := os.Symlink(l.target, l.at); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Link(filepath.Join(inst, ".niwa", "authority.json"), filepath.Join(inst, "hard.json")); err != nil {
		t.Fatal(err)
	}
	return env
}

// TestRemovalTakesTheNameNotWhatItLeadsTo: rm, rmdir and unlink remove the
// name they're given, a link itself and not what it leads to, one name of a
// hard-linked file and not the file. So removing a link or a hard link to a
// protected path, by name or through a glob, is no write to that path.
func TestRemovalTakesTheNameNotWhatItLeadsTo(t *testing.T) {
	env := removalLinkFixture(t)
	for _, shell := range sedWriteShells {
		for _, s := range sedWriteSessions() {
			for _, line := range []string{
				`rm -f build/a/cl`,
				`rm build/a/cl`,
				`rm -rf build/a/cl`,
				`unlink build/a/cl`,
				`rmdir build/a/cl`,
				`rm -f build/a/**`,
				`rm -f build/a/*`,
				`rm -rf build/a/c*`,
				`rm -f repo/link.json`,
				`rm -f repo/*.json`,
				`rm -rf lk2`,
				`rm -f hard.json`,
				`rm -f h*.json`,
			} {
				if v := decideSedWrite(line, shell, s.b, env); v.Verdict != VerdictNone {
					t.Errorf("%s, %s: %s: %s/%s (%s), want none", shell, s.name, line, v.Verdict, v.Rule, v.Reason)
				}
			}
		}
	}
}

// TestRemovalThroughALinkStaysAWrite: a removal still goes through every
// link before the name it removes, and a trailing slash or /. makes rm
// follow the last one too; a * before the last component may stand for a
// link. A name protected as written stays protected, and a command that
// writes through a link (a redirect, tee, cp, mv, ln) is unchanged.
func TestRemovalThroughALinkStaysAWrite(t *testing.T) {
	env := removalLinkFixture(t)
	for _, shell := range sedWriteShells {
		for _, s := range sedWriteSessions() {
			for _, line := range []string{
				`rm -rf build/a/cl/`,
				`rm -rf build/a/cl/.`,
				`rm -f build/a/cl/settings.json`,
				`rm -f build/a/cl/hooks/pre_tool_use/*.sh`,
				`rm -rf build/*/cl`,
				`rm -rf lk2/x`,
				`rm -f lk2/*`,
				`rm -rf build/x/.claude`,
				// build/x/.claude is a link named .claude, protected as named.
				`rm -f build/**`,
				`rm -f .niwa/authority.json`,
				`rm -rf .claude`,
				`echo x > repo/link.json`,
				`echo x | tee hard.json`,
				`cp x repo/link.json`,
				`cp x build/a/cl`,
				`mv x repo/link.json`,
				`ln -sf x repo/link.json`,
			} {
				if v := decideSedWrite(line, shell, s.b, env); v.Verdict != VerdictDeny || v.Rule != RuleGateWrite {
					t.Errorf("%s, %s: %s: %s/%s, want deny/gate-write", shell, s.name, line, v.Verdict, v.Rule)
				}
			}
		}
	}
}
