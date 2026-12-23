package gate

import "testing"

// TestDevNullInputReadsEmpty: standard input from /dev/null is empty text,
// which holds no command, so a shell or interpreter reading it reads none.
// Under zsh's input join it adds nothing to the other inputs' text.
func TestDevNullInputReadsEmpty(t *testing.T) {
	lines := []string{
		`sh < /dev/null`,
		`sh 0< /dev/null`,
		`sh <> /dev/null`,
		`sh 0<> /dev/null`,
		`sh < "/dev/null"`,
		`bash -s < /dev/null`,
		`python3 - < /dev/null`,
		`sh -c sh < /dev/null`,
		`{ sh; } < /dev/null`,
		`(sh) < /dev/null`,
		`echo hi | sh < /dev/null`,
		`sh < /dev/null < /dev/null`,
		`f() { sh; }; f < /dev/null`,
		`eval sh < /dev/null`,
		`while read l; do sh; done < /dev/null`,
	}
	for _, shell := range sinkShells {
		for _, s := range sinkSessions() {
			for _, line := range lines {
				if v := decideUnder(line, shell, s.b); v.Verdict != VerdictNone {
					t.Errorf("%s, %s: %s: %s/%s %q, want none", shell, s.name, line, v.Verdict, v.Rule, v.Reason)
				}
			}
		}
	}
	wantOwnStdinLike(t, []struct{ line, like string }{
		// zsh joins the pipe and the empty file: the pipe's text alone.
		{`echo 'gh pr merge 1' | sh < /dev/null`, `echo gh pr merge 1 | sh`},
		{`sh <<<'gh pr merge 1' < /dev/null`, `echo gh pr merge 1 | sh`},
		{`sh < /dev/null <<<'gh pr merge 1'`, `echo gh pr merge 1 | sh`},
		// A file that isn't /dev/null, or may not be, stays text the
		// walker can't know.
		{`sh < /dev/nullx`, `sh < x`},
		{`sh < /dev/null/x`, `sh < x`},
		{`sh < dev/null`, `sh < x`},
		{`sh < "$F"`, `sh < x`},
		{`sh < /dev/nul?`, `sh < x`},
		{`sh < /dev/stdin`, `sh < x`},
		{`sh < /dev/fd/0`, `sh < x`},
		{`sh 3< /dev/null <&3`, `sh < x`},
	})
}
