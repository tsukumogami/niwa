package gate

import (
	"fmt"
	"path/filepath"
	"testing"
)

// globCheckout adds a git checkout to the protect fixture, with a hook, and
// the dependency, cache, output and Finder files a cleanup line names.
func globCheckout(t *testing.T, inst string) {
	t.Helper()
	for _, p := range []string{
		"repo/.git/config", "repo/.git/hooks/pre-commit",
		"repo/a/node_modules/x.js", "repo/a/__pycache__/m.pyc",
		"repo/dist/x.js", "repo/.DS_Store", "repo/a/.DS_Store",
	} {
		writeFile(t, filepath.Join(inst, filepath.FromSlash(p)), "x\n")
	}
}

// TestGlobLiteralAfterAGlobMustExist: a name with no glob in it, after a
// component that has one, matches only where it exists, as both shells read
// it, so a cleanup of dependency or cache directories in a tree holding a
// .git, .claude or .niwa reads none instead of counting .git/hooks/node_modules
// and its like. A line whose glob reaches a protected path that exists is
// still a gate-write, and so is one that matches nothing whose pattern, as
// written, names a protected path.
func TestGlobLiteralAfterAGlobMustExist(t *testing.T) {
	env, inst := protectFixture(t)
	globstarHarmlessTree(t, inst)
	globCheckout(t, inst)
	for _, shell := range sedWriteShells {
		for _, s := range sedWriteSessions() {
			for _, line := range []string{
				`rm -rf **/node_modules`,
				`rm -rf **/__pycache__`,
				`rm -rf **/dist`,
				`rm -f **/.DS_Store`,
				`rm -rf */*/node_modules`,
				`rm -rf repo/**/node_modules`,
				`rm -rf .*/node_modules`,
			} {
				if v := decideSedWrite(line, shell, s.b, env); v.Verdict != VerdictNone {
					t.Errorf("%s, %s: %s: %s/%s (%s), want none", shell, s.name, line, v.Verdict, v.Rule, v.Reason)
				}
			}
			for _, line := range []string{
				`rm -rf **/.git`,
				`rm -f */.git/config`,
				`rm -f **/hooks/pre-commit`,
				`echo x > repo/**/.git/hooks/pre-commit`,
				`rm -f **/settings.json`,
				`touch */.git/hooks/post-merge`,
				`cp x .claude/*/pre_tool_use/gate-online.sh`,
				`rm -rf .*/hooks`,
			} {
				if v := decideSedWrite(line, shell, s.b, env); v.Verdict != VerdictDeny || v.Rule != RuleGateWrite {
					t.Errorf("%s, %s: %s: %s/%s (%s), want deny/gate-write", shell, s.name, line, v.Verdict, v.Rule, v.Reason)
				}
			}
		}
	}
}

// TestGlobBoundsCountEntriesOnceAndMatchesOnly: a directory a pattern reads
// twice, as **/*.x reads each directory the ** reaches, counts its entries
// once, and the directories a ** or a * passes through on the way don't
// count against MaxGlobMatches, only what the whole pattern matches does.
// The entry budget still bounds the walk.
func TestGlobBoundsCountEntriesOnceAndMatchesOnly(t *testing.T) {
	_, inst := protectFixture(t)
	wide := filepath.Join(inst, "wide")
	for i := 0; i < 90; i++ {
		for j := 0; j < 100; j++ {
			writeFile(t, filepath.Join(wide, fmt.Sprintf("p%d", i/10), fmt.Sprintf("q%d", i), fmt.Sprintf("f%d.o", j)), "")
		}
	}
	many := filepath.Join(inst, "many")
	for i := 0; i < 1200; i++ {
		writeFile(t, filepath.Join(many, fmt.Sprintf("d%d", i), "f.o"), "")
	}
	for _, tc := range []struct {
		pattern string
		over    bool
	}{
		{filepath.Join(wide, "**", "*.x"), false},
		{filepath.Join(wide, "*", "*", "*.x"), false},
		{filepath.Join(many, "**", "*.x"), false},
		{filepath.Join(many, "*", "*.x"), false},
		{filepath.Join(many, "**", "f.x"), false},
		{filepath.Join(many, "**", "*.o"), true},
		{filepath.Join(many, "*", "f.o"), true},
		{filepath.Join(many, "**"), true},
	} {
		if _, over := expandGlob(tc.pattern, inst); over != tc.over {
			t.Errorf("%s: over %v, want %v", tc.pattern, over, tc.over)
		}
	}
}
