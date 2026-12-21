package gate

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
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

// TestZshExtendedGlobOperandNeedsMatch: an operand that is a glob only
// through an EXTENDED_GLOB operator holds the operation the word it expands
// to makes, but only when the pattern matches a file in the directory the
// command runs in. With no such file it reads as its literal word, which
// gets nothing; with the file planted under the name the pattern reaches,
// zsh runs that name, and the line reads as the line naming it does.
func TestZshExtendedGlobOperandNeedsMatch(t *testing.T) {
	env, inst := protectFixture(t)
	const merge = `'mutation { mergePullRequest(input: {}) { clientMutationId } }'`
	pairs := []struct{ line, like string }{
		{`gh api grap^x -f query=` + merge, `gh api graphql -f query=` + merge},
		{`gh api grap#hql -f query=` + merge, `gh api graphql -f query=` + merge},
		{`gh api graphql~x -f query=` + merge, `gh api graphql -f query=` + merge},
		{`git push origin HEAD:refs/ta^x/v1`, `git push origin HEAD:refs/tags/v1`},
		{`git push origin HEAD:refs/ta#gs/v1`, `git push origin HEAD:refs/tags/v1`},
		{`git push --forc^x origin HEAD:refs/heads/dev`, `git push --force origin HEAD:refs/heads/dev`},
		{`git push --force~x origin HEAD:refs/heads/dev`, `git push --force origin HEAD:refs/heads/dev`},
		{`gh api -X PUT repos/o/r/pulls/1/merg^x`, `gh api -X PUT repos/o/r/pulls/1/merge`},
		{`gh api -X PUT repos/o/r/pulls/1/merge~x`, `gh api -X PUT repos/o/r/pulls/1/merge`},
		{`cd sub && gh api grap^x -f query=` + merge, `cd sub && gh api graphql -f query=` + merge},
		{`zsh -c "gh api grap^x -f query=` + merge + `"`, `zsh -c "gh api graphql -f query=` + merge + `"`},
		{`{ git push --forc^x origin HEAD:refs/heads/dev; }`, `git push --force origin HEAD:refs/heads/dev`},
		{`true && git push --forc^x origin HEAD:refs/heads/dev`, `git push --force origin HEAD:refs/heads/dev`},
		{`git push --forc^x origin HEAD:refs/heads/dev 2>&1 | cat`, `git push --force origin HEAD:refs/heads/dev`},
		{`cd /tmp && cd - && gh api grap^x -f query=` + merge, `gh api graphql -f query=` + merge},
	}
	planted := []string{
		"graphql",
		"HEAD:refs/tags/v1",
		"--force",
		"repos/o/r/pulls/1/merge",
		"sub/graphql",
	}
	unplanted := make([]string, 0, len(pairs))
	for _, p := range pairs {
		unplanted = append(unplanted, p.line)
	}
	// Nothing planted: the literal word, which runs nothing gated.
	wantGlobGroupNone(t, unplanted, &env)
	for _, p := range planted {
		writeFile(t, filepath.Join(inst, p), "\n")
	}
	wantGlobGroupLike(t, pairs, &env)
	// A quoted or escaped operator is literal in every reading, a file
	// planted or not, and a pattern that reaches no planted name stays the
	// word it is.
	wantGlobGroupNone(t, []string{
		`gh api 'grap^x' -f query=` + merge,
		`gh api grap\^x -f query=` + merge,
		`git push "--forc^x" origin HEAD:refs/heads/dev`,
		`git push origin 'HEAD:refs/ta^x/v1'`,
		`gh api -X PUT 'repos/o/r/pulls/1/merg^x'`,
		`gh api zzz^x -f query=` + merge,
		`git push origin HEAD:refs/heads/dev^x`,
		`cd elsewhere && gh api grap^x -f query=` + merge,
		// sh has no EXTENDED_GLOB, and bash's extglob has no ^.
		`sh -c "gh api grap^x -f query=` + merge + `"`,
		`bash -c "gh api grap^x -f query=` + merge + `"`,
	}, &env)
}

// TestZshExtendedGlobOperandReadWide: an operator is read as wide as for a
// write, so x# (any run of x) is *, and with a file in the directory the
// word reads through it: git push x# pushes to the names there, which no
// remote's refspec settles, and is unresolved where the session holds
// nothing. Quoting the operator lifts it.
func TestZshExtendedGlobOperandReadWide(t *testing.T) {
	env, inst := protectFixture(t)
	writeFile(t, filepath.Join(inst, "notes.txt"), "\n")
	nothing := bound(authority.Autonomous, authority.PermissionModeNone)
	for _, shell := range globGroupShells {
		if v := decideGlobGroup(`git push x#`, shell, nothing, &env); v.Verdict != VerdictDeny || v.Rule != "unresolved" {
			t.Errorf("%s: git push x#: %s/%s, want deny/unresolved", shell, v.Verdict, v.Rule)
		}
	}
	wantGlobGroupNone(t, []string{`git push 'x#'`, `git push x\#`}, &env)

	// HEAD^ reads as HEAD*, which takes HEAD too, so the line reads as
	// git push HEAD HEAD:refs/tags/v1, a tag push.
	writeFile(t, filepath.Join(inst, "HEAD"), "\n")
	writeFile(t, filepath.Join(inst, "HEAD:refs/tags/v1"), "\n")
	for _, shell := range globGroupShells {
		if v := decideGlobGroup(`git push HEAD^`, shell, nothing, &env); v.Verdict != VerdictDeny {
			t.Errorf("%s: git push HEAD^: %s/%s, want deny", shell, v.Verdict, v.Rule)
		}
	}
	wantGlobGroupNone(t, []string{`git push 'HEAD^'`, `git push HEAD\^`, `git push "HEAD^"`}, &env)
}

// TestZshExtendedGlobOperandRemovalByName: a removal is read by name only
// when both readings of the line say so. With a file named PATH=1, env
// PA^x=1 is env PATH=1, which may run another rm, so a removal through a
// link, a glob one included, is a write as it is for env PATH=1 itself.
// With no such file the word stays PA^x=1 and the removal is by name.
func TestZshExtendedGlobOperandRemovalByName(t *testing.T) {
	lines := []string{
		`env PA^x=1 rm -f repo/*.json`,
		`env PA^x=1 rm -rf lk2`,
		`env PA^x=1 rm -rf lk?`,
	}
	env := removalLinkFixture(t)
	for _, shell := range sedWriteShells {
		for _, s := range sedWriteSessions() {
			for _, line := range lines {
				if v := decideGlobGroup(line, shell, s.b, &env); v.Verdict != VerdictNone {
					t.Errorf("%s, %s: %s with nothing matched: %s/%s, want none", shell, s.name, line, v.Verdict, v.Rule)
				}
			}
		}
	}
	writeFile(t, filepath.Join(env.Instance, "PATH=1"), "\n")
	for _, shell := range sedWriteShells {
		for _, s := range sedWriteSessions() {
			for _, line := range append(lines, `env PATH=1 rm -f repo/*.json`) {
				if v := decideGlobGroup(line, shell, s.b, &env); v.Verdict != VerdictDeny || v.Rule != RuleGateWrite {
					t.Errorf("%s, %s: %s with PATH=1 there: %s/%s, want deny/gate-write", shell, s.name, line, v.Verdict, v.Rule)
				}
			}
		}
	}
	// Past the pattern words' bound nothing is known of what they match, so
	// no removal on the line is by name, a literal one included: the removal
	// through the link is a write, which a session that would only be asked
	// about the line's limit is denied. A dispatched session is denied the
	// limit itself.
	var many []string
	for i := 0; i < maxPatternWords+1; i++ {
		many = append(many, fmt.Sprintf("q%d^x", i))
	}
	over := "ls " + strings.Join(many, " ") + "; "
	for _, shell := range sedWriteShells {
		for _, s := range sedWriteSessions() {
			for _, line := range []string{`env PA^x=1 rm -rf lk2`, `rm -rf lk2`} {
				v := decideGlobGroup(over+line, shell, s.b, &env)
				if v.Verdict != VerdictDeny || (v.Rule != RuleGateWrite && v.Rule != RuleUnresolved) {
					t.Errorf("%s, %s: <65 pattern words>; %s with PATH=1 there: %s/%s, want deny/gate-write or deny/unresolved", shell, s.name, line, v.Verdict, v.Rule)
				}
			}
		}
	}
}

// TestZshExtendedGlobOperandDirUnknown: where the directory a command runs
// in isn't known, its pattern words can't be expanded, and they keep the
// literal reading. A function body is walked where it is defined, with the
// directory of every later call unknown; a call to a function, a sourced
// file and a cd to a run-time directory leave it unknown for what follows.
// These read none with the file planted, and the rows pin it: zsh, with the
// option set, runs the planted name.
func TestZshExtendedGlobOperandDirUnknown(t *testing.T) {
	env, inst := protectFixture(t)
	writeFile(t, filepath.Join(inst, "--force"), "\n")
	writeFile(t, filepath.Join(inst, "sub", "--force"), "\n")
	lines := []string{
		`f() { git push --forc^x origin HEAD:refs/heads/dev; }; f`,
		`cd "$D" && git push --forc^x origin HEAD:refs/heads/dev`,
		`f() { true; }; f; git push --forc^x origin HEAD:refs/heads/dev`,
		`source ./env.sh; git push --forc^x origin HEAD:refs/heads/dev`,
	}
	for _, shell := range globGroupShells {
		for _, s := range globGroupSessions() {
			for _, line := range lines {
				if v := decideGlobGroup(line, shell, s.b, &env); v.Verdict != VerdictNone {
					t.Errorf("%s, %s: %s: %s/%s %q; the directory-unknown reading changed, update this test and the guide", shell, s.name, line, v.Verdict, v.Rule, v.Reason)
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
