package gate

import (
	"path/filepath"
	"testing"
)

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
		{`/usr/bin/gi^x push --force origin main`, `/usr/bin/gi* push --force origin main`},
		{`sh ./merge-exec.^x`, `sh ./merge-exec.*`},
	}, nil)
}

// TestZshExtendedGlobRunTimeDirNames: a program or script name in a
// directory known only at run time reads its file-name part's extended
// pattern as the same name in a literal directory does.
func TestZshExtendedGlobRunTimeDirNames(t *testing.T) {
	wantGlobGroupLike(t, []struct{ line, like string }{
		{`sh "$D"/merge-exec.^x`, `sh merge-exec.*`},
		{`sh $D/merge-exec.^x`, `sh merge-exec.*`},
		{`source "$D"/merge-exec.^x`, `source merge-exec.*`},
		{`sh "$D"/merge-exec.sh~x`, `sh "$D"/merge-exec.s[h]`},
		{`"$D"/merge-exec.^x x`, `./merge-exec.* x`},
		{`$D/gi^x push --force origin main`, `./gi* push --force origin main`},
	}, nil)
	wantGlobGroupNone(t, []string{
		`sh "$D"/notes.^x`,
		`bash $D/setup.sh~1`,
		`"$D"/build~x --release`,
		`$D/bin/fmt#x -l .`,
	}, nil)
}

// TestZshExtendedGlobOperandsReadLiteral: a word that is a glob only through
// an EXTENDED_GLOB operator, outside a program name or a write target, reads
// as the literal word it is with the option off, as each line's quoted
// form does, whether or not a file named HEAD exists. With the option on,
// zsh either expands it to a file that matches or, matching none, leaves it
// as typed (NO_NOMATCH) or runs nothing (NOMATCH); it never becomes another
// word unless such a file exists.
func TestZshExtendedGlobOperandsReadLiteral(t *testing.T) {
	env, inst := protectFixture(t)
	pairs := []struct{ line, like string }{
		{`git push origin HEAD~1:main`, `git push origin 'HEAD~1:main'`},
		{`git push --force origin HEAD^:main`, `git push --force origin 'HEAD^:main'`},
	}
	none := []string{
		`gh api repos/o/r/pulls/1/merge~x -X PUT`,
		`git rebase -i HEAD~3`,
		`git diff HEAD^ HEAD`,
		`git checkout @~1`,
		`parallel cp x out/{#} ::: a ::: b`,
		`git log --oneline HEAD~5..HEAD`,
		`git reset --soft HEAD~1`,
	}
	for _, planted := range []bool{false, true} {
		if planted {
			writeFile(t, filepath.Join(inst, "HEAD"), "\n")
		}
		wantGlobGroupLike(t, pairs, &env)
		wantGlobGroupNone(t, none, &env)
	}
}

func wantGlobGroupNone(t *testing.T, lines []string, env *PathEnv) {
	t.Helper()
	for _, shell := range globGroupShells {
		for _, s := range globGroupSessions() {
			for _, line := range lines {
				if v := decideGlobGroup(line, shell, s.b, env); v.Verdict != VerdictNone {
					t.Errorf("%s, %s: %s: %s/%s %q, want none", shell, s.name, line, v.Verdict, v.Rule, v.Reason)
				}
			}
		}
	}
}

// TestZshExtendedGlobWriteNeedsMatch: a write target whose only operator is
// x~y names x only when x exists: .claude/settings.json~bak reads as the
// settings file, which the fixture holds, and repo/notes.txt~bak, with no
// repo/notes.txt, as the literal name.
func TestZshExtendedGlobWriteNeedsMatch(t *testing.T) {
	env, inst := protectFixture(t)
	wantGlobGroupLike(t, []struct{ line, like string }{
		{`cp x .claude/settings.json~bak`, `cp x .claude/settings.json`},
		{`echo x > .niwa/authority.json~bak`, `echo x > .niwa/authority.json`},
		{`rm -f .claude/settings.json~`, `rm -f .claude/settings.json`},
	}, &env)
	wantGlobGroupNone(t, []string{
		`rm -f '.claude/settings.json~'`,
		`rm -f .claude/settings.json\~`,
		`cp x repo/notes.txt~bak`,
		`echo x > repo/main.go~`,
		`rm -f .claude/HEAD~1`,
	}, &env)
	// A backup-name glob in a directory holding .claude and .niwa: under
	// the option *~ is *, which reaches them. An escaped or quoted ~ is
	// literal, and a backup name is all it matches.
	wantGlobGroupLike(t, []struct{ line, like string }{
		{`rm -f *~`, `rm -f *`},
		{`rm -f **/*~`, `rm -f **/*`},
		{`rm -f *#`, `rm -f *`},
		{`rm -f ^*.go`, `rm -f *`},
		{`cp x *~`, `cp x *`},
		{`echo x > *~`, `echo x > *`},
	}, &env)
	wantGlobGroupNone(t, []string{
		`rm -f *\~`,
		`rm -f '*~'`,
		`rm -f **/*\~`,
		`rm -f *\#`,
	}, &env)
	// A file named HEAD where the target points: the pattern matches it,
	// so the write is the write to that file.
	writeFile(t, filepath.Join(inst, ".claude", "hooks", "HEAD"), "\n")
	wantGlobGroupLike(t, []struct{ line, like string }{
		{`rm -f .claude/hooks/HEAD~1`, `rm -f .claude/hooks/HEAD`},
	}, &env)
}

// TestZshExtendedGlobKnownGap: the case the literal reading of an operand
// gives up. With EXTENDED_GLOB set and a file planted under the exact name
// the pattern reaches, zsh runs the planted name, which the gate doesn't
// see: these read none though, run there, they would be gh api graphql and
// a push to main. A conditional operation, one that holds only if the
// pattern matches a file, would close it; until then the rows pin the gap.
func TestZshExtendedGlobKnownGap(t *testing.T) {
	env, inst := protectFixture(t)
	writeFile(t, filepath.Join(inst, "graphql"), "\n")
	writeFile(t, filepath.Join(inst, "refs", "heads", "main"), "\n")
	lines := []string{
		`gh api grap^x -f query=x`,
		`git push origin HEAD:refs/heads/mai^x`,
		`git push origin HEAD:refs/heads/mai#n`,
	}
	for _, shell := range globGroupShells {
		for _, s := range globGroupSessions() {
			for _, line := range lines {
				if v := decideGlobGroup(line, shell, s.b, &env); v.Verdict != VerdictNone {
					t.Errorf("%s, %s: %s: %s/%s %q; the known gap changed, update this test and the guide", shell, s.name, line, v.Verdict, v.Rule, v.Reason)
				}
			}
		}
	}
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
