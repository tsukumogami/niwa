package gate

import "testing"

// TestExecInputReachesLaterCommands: a bare exec's input redirect is the
// shell's own standard input from then on, so a later command reading
// standard input reads it, as it would its own redirect. That holds for
// the rest of the list it is in, and past a group, a branch, a loop, an &&
// or || list or a function call that runs it, which run in the same shell.
func TestExecInputReachesLaterCommands(t *testing.T) {
	wantOwnStdinLike(t, []struct{ line, like string }{
		{`exec < x; sh`, `sh < x`},
		{`exec 0< x; sh`, `sh < x`},
		{`exec 00< x; sh`, `sh < x`},
		{`exec <> x; sh`, `sh < x`},
		{`exec <&3; sh`, `sh <&3`},
		{`exec 0< /dev/stdin; sh`, `sh < /dev/stdin`},
		{`command exec < x; sh`, `sh < x`},
		{`X=1 exec < x; sh`, `sh < x`},
		{`exec < x; echo hi; sh`, `sh < x`},
		{`exec <<<'gh pr merge 1'; sh`, `sh <<<'gh pr merge 1'`},
		// The first command after the exec reads it whole, and a later one
		// what was left.
		{`exec <<<'gh pr merge 1'; true; sh`, `{ true; sh; } <<<'gh pr merge 1'`},
		{`exec <<EOF
gh pr merge 1
EOF
sh`, `sh <<<'gh pr merge 1'`},
		// In a body, for the rest of it.
		{`{ exec < x; sh; }`, `sh < x`},
		{`f() { exec < x; sh; }; f`, `sh < x`},
		{`sh -c "exec < x; sh"`, `sh < x`},
		{`bash -c "exec < x; sh"`, `sh < x`},
		{`zsh -c "exec < x; sh"`, `sh < x`},
		{`eval "exec < x; sh"`, `sh < x`},
		// Past the body that runs it, in the same shell.
		{`{ exec < x; }; sh`, `sh < x`},
		{`if true; then exec < x; fi; sh`, `sh < x`},
		{`for i in 1; do exec < x; done; sh`, `sh < x`},
		{`f() { exec < x; }; f; sh`, `sh < x`},
		{`f() { exec < x; }; g() { f; }; g; sh`, `sh < x`},
		{`eval 'exec < x'; sh`, `sh < x`},
		{`exec < x && sh`, `sh < x`},
		{`{ exec <<<'gh pr merge 1'; }; sh`, `sh < x`},
		// zsh runs a pipeline's last command in this shell.
		{`true | exec < x; sh`, `sh < x`},
		// An exec that may not run, or may fail to open its file, leaves
		// the input the commands had as well.
		{`echo 'gh pr merge 1' | { if false; then exec < x; fi; sh; }`, `echo 'gh pr merge 1' | sh < x`},
		{`echo 'gh pr merge 1' | { exec < x; sh; }`, `echo 'gh pr merge 1' | sh < x`},
		{`echo 'gh pr merge 1' | { exec < x; true; sh; }`, `echo 'gh pr merge 1' | sh < x`},
		// A loop whose body runs exec reads that input on its next round.
		{`while read l; do sh; exec <<<'gh pr merge 1'; done`, `sh < x`},
	})
}

// TestExecInputStaysInItsShell: a subshell's exec, a background one's, one
// on another descriptor and output-only ones leave the shell's standard
// input as it was.
func TestExecInputStaysInItsShell(t *testing.T) {
	wantRedirectNoneMain(t, []string{
		`(exec < x); sh`,
		`echo $(exec < x); sh`,
		`exec < x & sh`,
		`exec 3< x; sh`,
		`exec 10< x; sh`,
		`exec {fd}< x; sh`,
		`exec > out.txt; sh`,
		`exec 2> /dev/null; sh`,
		`exec <&0; sh`,
		`exec <&-; sh`,
		`exec <<<'echo hi'; sh`,
		`exec < x; cat`,
		`exec < x; while read l; do echo "$l"; done`,
		`f() { exec < x; }; sh`,
		`{ exec <&0; }; sh`,
		`eval 'exec 3< x'; sh`,
		`eval 'exec > out.txt'; sh`,
		`eval "exec {fd}< x"; sh`,
		// The group reads nothing after an exec whose every redirect is a
		// close on a numbered or the default descriptor, which can't fail.
		`echo 'gh pr merge 1' | { exec <&-; sh; }`,
		`echo 'gh pr merge 1' | { exec 3<&- <&-; sh; }`,
		`echo 'gh pr merge 1' | { exec 0<&- 9>&-; sh; }`,
		`bash -c "exec <&-; sh" <<<'gh pr merge 1'`,
		// /dev/null is empty text.
		`exec < /dev/null; sh`,
		`exec 0< /dev/null; sh`,
		`exec <> /dev/null; sh`,
		`N=/dev/null; exec < "$N"; sh`,
	})
}

// TestExecInputThatMayFailKeepsTheInput: when any redirect of an exec's,
// on any descriptor, opens a file or duplicates a descriptor, it may fail,
// and bash outside POSIX mode then skips the whole exec: the commands after
// it may still read the input they had. Each line is at least as strict as
// that input read alone.
func TestExecInputThatMayFailKeepsTheInput(t *testing.T) {
	wantAtLeastAs(t, []struct{ line, like string }{
		{`echo 'gh pr merge 1' | { exec 3< /nonexistent <<<'echo hi'; sh; }`, `echo 'gh pr merge 1' | { true; sh; }`},
		{`echo 'gh pr merge 1' | { exec > /nonexistent/out <<<'echo hi'; sh; }`, `echo 'gh pr merge 1' | { true; sh; }`},
		{`echo 'gh pr merge 1' | { exec 2> /nonexistent/err <&-; sh; }`, `echo 'gh pr merge 1' | { true; sh; }`},
		{`echo 'gh pr merge 1' | { exec 3<&9 <&-; sh; }`, `echo 'gh pr merge 1' | { true; sh; }`},
		{`bash -c "echo 'gh pr merge 1' | { exec < x <<<'echo hi'; sh; }"`, `bash -c "echo 'gh pr merge 1' | { true; sh; }"`},
		{`bash -c "exec < /nonexistent <<<'echo hi'; sh" <<<'gh pr merge 1'`, `bash -c "true; sh" <<<'gh pr merge 1'`},
		// Only /dev/null itself can't fail to open.
		{`echo 'gh pr merge 1' | { exec < /dev/nullx; sh; }`, `echo 'gh pr merge 1' | { true; sh; }`},
		{`echo 'gh pr merge 1' | { exec < /dev/null 2> err.txt; sh; }`, `echo 'gh pr merge 1' | { true; sh; }`},
		{`echo 'gh pr merge 1' | { exec < "$N"; sh; }`, `echo 'gh pr merge 1' | { true; sh; }`},
		// A named descriptor ({name}) may fail on any redirect: {fd}<&- with
		// fd unset or not a number is an ambiguous redirect, and {UID} and
		// {BASH_VERSINFO} are readonly, so the assignment fails.
		{`echo 'gh pr merge 1' | { exec {fd}<&- <<<'echo hi'; sh; }`, `echo 'gh pr merge 1' | { true; sh; }`},
		{`echo 'gh pr merge 1' | { unset fd; exec {fd}<&- <<<'echo hi'; sh; }`, `echo 'gh pr merge 1' | { true; sh; }`},
		{`echo 'gh pr merge 1' | { fd=x; exec {fd}<&- <<<'echo hi'; sh; }`, `echo 'gh pr merge 1' | { true; sh; }`},
		{`echo 'gh pr merge 1' | { exec {fd}>&- <&-; sh; }`, `echo 'gh pr merge 1' | { true; sh; }`},
		{`echo 'gh pr merge 1' | { exec {UID}< /dev/null <<<'echo hi'; sh; }`, `echo 'gh pr merge 1' | { true; sh; }`},
		{`echo 'gh pr merge 1' | { exec {BASH_VERSINFO}<<<'x' <<<'echo hi'; sh; }`, `echo 'gh pr merge 1' | { true; sh; }`},
		{`echo 'gh pr merge 1' | { exec {fd}<&-; sh; }`, `echo 'gh pr merge 1' | { true; sh; }`},
		{`echo 'gh pr merge 1' | { exec {fd}< /dev/null; sh; }`, `echo 'gh pr merge 1' | { true; sh; }`},
		{`echo 'gh pr merge 1' | { exec {fd}<<<'echo hi' <<<'echo hi'; sh; }`, `echo 'gh pr merge 1' | { true; sh; }`},
		{`echo 'gh pr merge 1' | { eval "exec {fd}<&- <<<'echo hi'"; sh; }`, `echo 'gh pr merge 1' | { true; sh; }`},
		{`echo 'gh pr merge 1' | { eval 'exec {UID}< /dev/null <<<"echo hi"'; sh; }`, `echo 'gh pr merge 1' | { true; sh; }`},
		{`echo 'gh pr merge 1' | sh -c "exec {fd}<&- <<<'echo hi'; sh"`, `echo 'gh pr merge 1' | sh -c "true; sh"`},
		{`echo 'gh pr merge 1' | bash -c "exec {BASH_VERSINFO}<<<'x' <<<'echo hi'; sh"`, `echo 'gh pr merge 1' | bash -c "true; sh"`},
		{`bash -c "exec {fd}>&- <&-; sh" <<<'gh pr merge 1'`, `bash -c "true; sh" <<<'gh pr merge 1'`},
		{`zsh -c "exec {fd}<&- <<<'echo hi'; sh" <<<'gh pr merge 1'`, `zsh -c "true; sh" <<<'gh pr merge 1'`},
		// A here-document or here-string needs a temporary file under bash
		// 3.2, under any bash for a document past the pipe buffer, and under
		// zsh, so an unwritable TMPDIR makes it fail.
		{`echo 'gh pr merge 1' | { exec <<<'echo hi'; sh; }`, `echo 'gh pr merge 1' | { true; sh; }`},
		{`echo 'gh pr merge 1' | { TMPDIR=/nonexistent; exec <<<'echo hi'; sh; }`, `echo 'gh pr merge 1' | { true; sh; }`},
		{`echo 'gh pr merge 1' | { exec <<<'echo hi' 3<<<'x' 4>&-; sh; }`, `echo 'gh pr merge 1' | { true; sh; }`},
		{"echo 'gh pr merge 1' | { exec <<EOF\necho hi\nEOF\nsh; }", `echo 'gh pr merge 1' | { true; sh; }`},
		{`echo 'gh pr merge 1' | { exec 2> /dev/null <<<'echo hi'; sh; }`, `echo 'gh pr merge 1' | { true; sh; }`},
		{`echo 'gh pr merge 1' | { exec 3<&- <<<'echo hi'; sh; }`, `echo 'gh pr merge 1' | { true; sh; }`},
		{`zsh -c "exec <<<'echo hi'; sh" <<<'gh pr merge 1'`, `zsh -c "true; sh" <<<'gh pr merge 1'`},
		{`echo hi | sh -c "exec <<<'gh pr merge 1'; sh"`, `sh <<<'gh pr merge 1'`},
		// Any open needs a free descriptor, and ulimit -n can leave none.
		{`echo 'gh pr merge 1' | { exec < /dev/null; sh; }`, `echo 'gh pr merge 1' | { true; sh; }`},
		{`echo 'gh pr merge 1' | { ulimit -n 3; exec < /dev/null; sh; }`, `echo 'gh pr merge 1' | { true; sh; }`},
		{`echo 'gh pr merge 1' | { exec < /dev/null; true; sh; }`, `echo 'gh pr merge 1' | { true; sh; }`},
		{`echo 'gh pr merge 1' | { exec < /dev/null 2> /dev/null; sh; }`, `echo 'gh pr merge 1' | { true; sh; }`},
		{`bash -c "exec < /dev/null; sh" <<<'gh pr merge 1'`, `bash -c "true; sh" <<<'gh pr merge 1'`},
		{`zsh -c "exec < /dev/null; sh" <<<'gh pr merge 1'`, `zsh -c "true; sh" <<<'gh pr merge 1'`},
		// A descriptor of two or more digits may be past the limit.
		{`echo 'gh pr merge 1' | { exec 10<&- <&-; sh; }`, `echo 'gh pr merge 1' | { true; sh; }`},
	})
}

// TestExecSpelledOtherwise: \exec, a quoted exec and exec -- are the same
// builtin.
func TestExecSpelledOtherwise(t *testing.T) {
	wantOwnStdinLike(t, []struct{ line, like string }{
		{`\exec < x; sh`, `sh < x`},
		{`'exec' < x; sh`, `sh < x`},
		{`"exec" < x; sh`, `sh < x`},
		{`exec -- < x; sh`, `sh < x`},
		{`command \exec < x; sh`, `sh < x`},
		{`\exec <<<'gh pr merge 1'; sh`, `sh <<<'gh pr merge 1'`},
		{`f() { \exec < x; }; f; sh`, `sh < x`},
	})
}

// wantAtLeastAs checks that each line's verdict is at least as strict as
// its like's in every reading, and that the like checks something.
func wantAtLeastAs(t *testing.T, pairs []struct{ line, like string }) {
	t.Helper()
	rank := map[string]int{VerdictNone: 0, VerdictAsk: 1, VerdictDeny: 2}
	checks := map[string]bool{}
	for _, shell := range sinkShells {
		for _, s := range sinkSessions() {
			for _, p := range pairs {
				got := decideUnder(p.line, shell, s.b)
				want := decideUnder(p.like, shell, s.b)
				if want.Verdict != VerdictNone {
					checks[p.like] = true
				}
				if rank[got.Verdict] < rank[want.Verdict] {
					t.Errorf("%s, %s: %q: %s/%s, want at least %s/%s as %s", shell, s.name, p.line, got.Verdict, got.Rule, want.Verdict, want.Rule, p.like)
				}
			}
		}
	}
	for _, p := range pairs {
		if !checks[p.like] {
			t.Errorf("%s gets none in every session; the pair checks nothing", p.like)
		}
	}
}

func wantRedirectNoneMain(t *testing.T, lines []string) {
	t.Helper()
	for _, shell := range sinkShells {
		for _, s := range sinkSessions() {
			for _, line := range lines {
				if got := decideUnder(line, shell, s.b); got.Verdict != VerdictNone {
					t.Errorf("%s, %s: %q: %s/%s, want none", shell, s.name, line, got.Verdict, got.Rule)
				}
			}
		}
	}
}
