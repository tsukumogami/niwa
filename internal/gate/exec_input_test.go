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
		{`echo hi | sh -c "exec <<<'gh pr merge 1'; sh"`, `sh <<<'gh pr merge 1'`},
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
		// The exec's own text replaces what the group read.
		`echo 'gh pr merge 1' | { exec <<<'echo hi'; sh; }`,
	})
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
