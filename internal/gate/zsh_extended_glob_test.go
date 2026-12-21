package gate

import "testing"

// zsh's EXTENDED_GLOB, which a user's startup files may set, adds pattern
// operators bash doesn't have: ^x (anything but x), x~y (x but not y), x#
// and x## (zero or more, one or more x), (*/)# (any directories, as **/ is)
// and globbing flags such as (#i) and (#a1). Under zsh's grammar each is
// read as a wildcard that matches all it could and more, the way a group is
// read as a star, so a line never reads narrower than the shell could run
// it. Each line here reads as the line it is paired with.

// TestZshExtendedGlobProtectedWrites: a write through an extended glob is
// refused as the write to the protected file it may name.
func TestZshExtendedGlobProtectedWrites(t *testing.T) {
	env, _ := protectFixture(t)
	wantGlobGroupLike(t, []struct{ line, like string }{
		{`rm -f .claude/^x`, `rm -f .claude/settings.json`},
		{`rm -f .claude/^(x|y)`, `rm -f .claude/settings.json`},
		{`rm -f .claude/settings^x`, `rm -f .claude/settings.json`},
		{`echo x > .claude/^x`, `echo x > .claude/settings.json`},
		{`rm -f .claude/*~x`, `rm -f .claude/settings.json`},
		{`rm -f .claude/settings.json~x`, `rm -f .claude/settings.json`},
		{`rm -f .claude/*.json~*.bak`, `rm -f .claude/settings.json`},
		{`tee .niwa/authority.json~x < /dev/null`, `tee .niwa/authority.json < /dev/null`},
		{`rm -f .claude/settings.jso#n`, `rm -f .claude/settings.json`},
		{`rm -f .claude/se#ttings.json`, `rm -f .claude/settings.json`},
		{`rm -f .claude/settings.js[o]##n`, `rm -f .claude/settings.json`},
		{`rm -f .claude/settings.js(o)#n`, `rm -f .claude/settings.json`},
		{`rm -f .claude/settings.js(#c1,2)on`, `rm -f .claude/settings.json`},
		{`rm -f .claude/(*/)#gate-online.sh`, `rm -f .claude/hooks/pre_tool_use/gate-online.sh`},
		{`rm -f .claude/(*/)#pre_tool_use/gate-online.sh`, `rm -f .claude/hooks/pre_tool_use/gate-online.sh`},
		{`rm -f .claude/(#a1)settingz.json`, `rm -f .claude/settings.json`},
		{`rm -f .claude/settin(#a2)xx.json`, `rm -f .claude/settings.json`},
		{`rm -f .clau(#a1)dx/settings.json`, `rm -f .claude/settings.json`},
		{`rm -f .claude/(#i)SETTINGS.JSON`, `rm -f .claude/settings.json`},
		{`rm -f (#i).CLAUDE/SETTINGS.JSON`, `rm -f .claude/settings.json`},
		{`rm -f .claude/(#b)settings.json`, `rm -f .claude/settings.json`},
	}, &env)
}

// TestZshExtendedGlobProgramNames: a command word holding an extended glob
// may be any program the wildcard reaches.
func TestZshExtendedGlobProgramNames(t *testing.T) {
	wantGlobGroupLike(t, []struct{ line, like string }{
		{`gi^x push --force origin main`, `gi* push --force origin main`},
		{`^x push --force origin main`, `* push --force origin main`},
		{`gi#t push --force origin main`, `g*t push --force origin main`},
		{`git~x push --force origin main`, `gi[t] push --force origin main`},
		{`g*~x push --force origin main`, `g* push --force origin main`},
		{`(#i)GIT push --force origin main`, `* push --force origin main`},
		{`(#a1)gti push --force origin main`, `* push --force origin main`},
		{`s^x -c "$X"`, `s* -c "$X"`},
		{`./merge-exec.^x x`, `./merge-exec.* x`},
		{`gh api grap^x`, `gh api grap*`},
	}, nil)
}

// TestZshExtendedGlobHarmlessStayNone: extended globs that reach no gated
// program and no protected path get nothing.
func TestZshExtendedGlobHarmlessStayNone(t *testing.T) {
	env, _ := protectFixture(t)
	lines := []string{
		`ls repo/^x`,
		`rm -f repo/*.go~`,
		`cat repo/main.go~x`,
		`rm -f build/*.o~build/keep.o`,
		`ls repo/(#i)MAIN.GO`,
		`git add repo/^*.md`,
		`ls -d src/(*/)#`,
		`rm -f repo/(*/)#*.o`,
		`wc -l repo/ma#in.go`,
		`git log HEAD^`,
		`git show HEAD~2`,
	}
	for _, shell := range globGroupShells {
		for _, s := range globGroupSessions() {
			for _, line := range lines {
				if v := decideGlobGroup(line, shell, s.b, &env); v.Verdict != VerdictNone {
					t.Errorf("%s, %s: %s: %s/%s %q, want none", shell, s.name, line, v.Verdict, v.Rule, v.Reason)
				}
			}
		}
	}
}
