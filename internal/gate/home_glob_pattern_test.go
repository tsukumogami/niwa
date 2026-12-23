package gate

import (
	"fmt"
	"path/filepath"
	"testing"
)

// TestHomeRedirectGlobIsExpanded: a redirect whose target is a glob $HOME
// places is expanded and each match checked, as a tee operand of the same
// glob is, in every session and with $HOME written every way.
func TestHomeRedirectGlobIsExpanded(t *testing.T) {
	env, inst, _ := homeWritesFixture(t)
	for _, p := range []string{"proj/r0/.git/hooks/pre-commit", "proj/r0/.git/config", "proj/r0/.claude/settings.json", "proj/r1/x.txt"} {
		writeFile(t, filepath.Join(env.Home, filepath.FromSlash(p)), "")
	}
	for _, s := range sedWriteSessions() {
		for _, line := range []string{
			`echo x > "$HOME/proj/"*/.git/hooks/pre-commit`,
			`echo x > "$HOME"/proj/*/.git/hooks/pre-commit`,
			`echo x > $HOME/proj/*/.git/hooks/pre-commit`,
			`echo x > "${HOME}/proj/"*/.git/hooks/pre-commit`,
			`echo x >> "$HOME/proj/"r*/.claude/settings.json`,
			`echo x > "$HOME/proj/"r?/.git/config`,
			`echo x &> "$HOME/proj/"*/.git/config`,
			`echo x >& "$HOME/proj/"*/.git/config`,
			`echo x >| "$HOME/proj/"*/.git/config`,
		} {
			if v := decideHomeWrite(t, line, inst, env, s.b); v.Verdict != VerdictDeny || v.Rule != RuleGateWrite {
				t.Errorf("%s: %s: %s/%s (%s), want deny/gate-write", s.name, line, v.Verdict, v.Rule, v.Reason)
			}
		}
		for _, line := range []string{
			`echo x > "$HOME/proj/"*/x.txt`,
			`echo x > "$HOME/proj/"r*/new.log`,
		} {
			if v := decideHomeWrite(t, line, inst, env, s.b); v.Verdict != VerdictNone {
				t.Errorf("%s: %s: %s/%s (%s), want none", s.name, line, v.Verdict, v.Rule, v.Reason)
			}
		}
	}
}

// TestHomeGlobPastTheBoundsCountsAPatternThatCouldBeProtected: past the
// bounds, a glob $HOME places counts when a component pattern after the
// glob could match a protected name, as a literal one counts, however deep
// the protected file sits and however many ** the pattern holds. As the
// shells read a pattern by default, only a component that starts with a dot
// matches a name that does, so a ** or * alone doesn't stand for .niwa or
// .git, and a pattern no protected path could match still reads none.
func TestHomeGlobPastTheBoundsCountsAPatternThatCouldBeProtected(t *testing.T) {
	env, inst := homeGlobstarFixture(t)
	for r := 0; r < 10; r++ {
		repo := filepath.Join(env.Home, "proj3", "a", "b", fmt.Sprintf("r%d", r))
		writeFile(t, filepath.Join(repo, ".claude", "settings.json"), "{}\n")
		writeFile(t, filepath.Join(repo, ".git", "config"), "")
		for d := 0; d < 12; d++ {
			for f := 0; f < 100; f++ {
				writeFile(t, filepath.Join(repo, "deps", fmt.Sprintf("d%d", d), fmt.Sprintf("f%d.js", f)), "")
			}
		}
	}
	// The ** goes past the bounds, while the same pattern with each ** as *
	// stays inside them and matches nothing, the protected files sitting
	// deeper than it looks.
	for _, p := range []string{"proj3/**/.c*/settings.json", "proj/**/**/.c*/settings.json"} {
		if _, over := expandGlob(filepath.Join(env.Home, filepath.FromSlash(p)), inst); !over {
			t.Fatalf("%s isn't past the bounds", p)
		}
		if m, over := expandGlob(filepath.Join(env.Home, filepath.FromSlash(starsOnly(p))), inst); over || len(m) > 0 {
			t.Fatalf("%s: over %v, %d matches, want inside the bounds with none", starsOnly(p), over, len(m))
		}
	}
	for _, s := range sedWriteSessions() {
		for _, line := range []string{
			`rm -f "$HOME/proj3/"**/.c*/settings.json`,
			`rm -f "$HOME/proj3/"**/.g?t/config`,
			`rm -rf "$HOME/proj3/"**/.*`,
			`rm -f "$HOME/proj3/"**/.cl[a]ude/settings.json`,
			`rm -f "$HOME/proj3/"**/.c*/s*.json`,
			`rm -rf "$HOME/proj3/"**/.n*`,
			`rm -rf "$HOME/proj3/"**/.c*/**`,
			`rm -f "$HOME/proj/"**/**/.c*/settings.json`,
			`echo x > "$HOME/proj3/"**/.g?t/config`,
			`echo x | tee "$HOME/proj3/"**/.cl?ude/settings.json`,
		} {
			if v := decideHomeWrite(t, line, inst, env, s.b); v.Verdict != VerdictDeny || v.Rule != RuleGateWrite {
				t.Errorf("%s: %s: %s/%s (%s), want deny/gate-write", s.name, line, v.Verdict, v.Rule, v.Reason)
			}
		}
		for _, line := range []string{
			`rm -rf "$HOME/proj3/"**/cache`,
			`rm -f "$HOME/proj3/"**/*.o`,
			`rm -rf "$HOME/proj3/"**/node_modules`,
			`rm -rf "$HOME/proj3/"**/.cache`,
			`rm -rf "$HOME/proj3/"**/.c*/cache`,
			`rm -f "$HOME/proj3/"**/*.swp`,
			`echo x > "$HOME/proj3/"**/*.log`,
		} {
			if v := decideHomeWrite(t, line, inst, env, s.b); v.Verdict != VerdictNone {
				t.Errorf("%s: %s: %s/%s (%s), want none", s.name, line, v.Verdict, v.Rule, v.Reason)
			}
		}
	}
}
