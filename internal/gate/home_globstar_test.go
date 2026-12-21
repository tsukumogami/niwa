package gate

import (
	"fmt"
	"path/filepath"
	"testing"
)

// homeGlobstarFixture puts two trees under the hook's home, proj and src,
// each with ten checkouts one level down holding a .claude/settings.json and
// a .git with its config and a pre-commit hook, and 12,000 more files below
// them, so a ** over either goes past MaxGlobEntries while the same pattern
// with each ** read as a single * stays inside the bounds.
func homeGlobstarFixture(t *testing.T) (PathEnv, string) {
	t.Helper()
	env, inst, _ := homeWritesFixture(t)
	for _, top := range []string{"proj", "src"} {
		for r := 0; r < 10; r++ {
			repo := filepath.Join(env.Home, top, fmt.Sprintf("r%d", r))
			writeFile(t, filepath.Join(repo, ".claude", "settings.json"), "{}\n")
			writeFile(t, filepath.Join(repo, ".git", "config"), "")
			writeFile(t, filepath.Join(repo, ".git", "hooks", "pre-commit"), "")
			for d := 0; d < 12; d++ {
				for f := 0; f < 100; f++ {
					writeFile(t, filepath.Join(repo, "deps", fmt.Sprintf("d%d", d), fmt.Sprintf("f%d.js", f)), "")
				}
			}
		}
	}
	return env, inst
}

// TestHomeGlobstarPastTheBoundsNeverNarrowerThanAStar: a ** written after
// $HOME that goes past the bounds is never read more narrowly than the same
// pattern with each ** as a single *, which stays inside them and reaches
// the protected names one level down, and a protected name written after
// the glob counts past the bounds as it does inside them. A ** past the
// bounds that names nothing protected, after $HOME, still reads none.
func TestHomeGlobstarPastTheBoundsNeverNarrowerThanAStar(t *testing.T) {
	env, inst := homeGlobstarFixture(t)
	if _, over := expandGlob(filepath.Join(env.Home, "proj", "**", ".git"), inst); !over {
		t.Fatalf("the fixture's ** isn't past the bounds")
	}
	for _, s := range sedWriteSessions() {
		for _, line := range []string{
			`rm -f "$HOME/proj/"**/.claude/settings.json`,
			`rm -rf "$HOME/proj/"**/.git`,
			`rm -rf "$HOME/proj/"**/.claude`,
			`tee "$HOME/src/"**/.git/hooks/pre-commit < /dev/null`,
			`rm -f "$HOME/proj/"**/.c*/settings.json`,
			`rm -f "$HOME/proj/"**/.g?t/config`,
			`rm -rf "$HOME/proj/"**/.*`,
			`rm -f "$HOME"/proj/**/.git/config`,
		} {
			if v := decideHomeWrite(t, line, inst, env, s.b); v.Verdict != VerdictDeny || v.Rule != RuleGateWrite {
				t.Errorf("%s: %s: %s/%s (%s), want deny/gate-write", s.name, line, v.Verdict, v.Rule, v.Reason)
			}
		}
		for _, line := range []string{
			`rm -rf "$HOME/proj/"**/cache`,
			`rm -f "$HOME/proj/"**/*.o`,
		} {
			if v := decideHomeWrite(t, line, inst, env, s.b); v.Verdict != VerdictNone {
				t.Errorf("%s: %s: %s/%s (%s), want none", s.name, line, v.Verdict, v.Rule, v.Reason)
			}
		}
	}
}
