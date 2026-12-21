package gate

import "testing"

// TestRedirectNumberWord: zsh, dash, ash, posh and mksh take one digit
// before a redirect, so in their text a number of two or more digits is a
// word of the command, in its place among the words, and the redirect is on
// its operator's own descriptor: cat 10<<<x is cat 10 with a here-string on
// standard input. In text sh runs (bash on some hosts, dash on others) both
// readings count.
func TestRedirectNumberWord(t *testing.T) {
	wantOwnStdinLike(t, []struct{ line, like string }{
		{`zsh -c "cat 10<<<'echo hi' | sh"`, `cat 10 | sh`},
		{`dash -c "cat 10<<<'echo hi' | sh"`, `cat 10 | sh`},
		{`sh -c "cat 10<<<'echo hi' | sh"`, `cat 10 | sh`},
		{`zsh -c "cat 10<<<'gh pr merge 1' | sh"`, `cat 10 | sh`},
		{`zsh -c "cat 00<<<'echo hi' | sh"`, `cat 00 | sh`},
		{`zsh -c "10<<<'echo hi' cat | sh"`, `10 cat | sh`},
		// The number joins the command's words as zsh reads the line.
		{`cat 10<<<'gh pr merge 1' | sh`, `cat 10 | sh`},
		// zsh's output redirect with a number of two digits is on standard
		// output: echo .. 02> >(sh) is echo .. 02 > >(sh).
		{`zsh -c "echo gh pr merge 1 02> >(sh)"`, `echo gh pr merge 1 02 > >(sh)`},
	})
	wantRedirectNone(t, []string{
		`zsh -c "cat <<<'echo hi' | sh"`,
		`bash -c "cat 10<<<'echo hi' 0<<<'echo ok' | sh"`,
		`zsh -c "cat 1<<<'echo hi' 0<<<'echo ok' | sh"`,
		`zsh -c "echo hi 10> out.txt"`,
		`zsh -c "ls 2> /dev/null"`,
	})
}

// TestStdoutNumberLeadingZero: a number whose value is 1 (01, 001) on an
// output redirect is standard output, as 1> is.
func TestStdoutNumberLeadingZero(t *testing.T) {
	var pairs []struct{ line, like string }
	for _, op := range []string{"01>", "001>", "01>>", "01>|"} {
		pairs = append(pairs,
			struct{ line, like string }{`echo gh pr merge 1 ` + op + ` >(sh)`, `echo gh pr merge 1 1> >(sh)`},
			struct{ line, like string }{`sh -c "echo gh pr merge 1 ` + op + ` >(sh)"`, `sh -c "echo gh pr merge 1 1> >(sh)"`},
			struct{ line, like string }{`bash -c "echo gh pr merge 1 ` + op + ` >(sh)"`, `bash -c "echo gh pr merge 1 1> >(sh)"`},
		)
	}
	wantOwnStdinLike(t, pairs)
	wantRedirectNone(t, []string{
		`echo hi 01> >(cat)`,
		`echo hi 001> >(cat)`,
		`bash -c "echo hi 01> >(cat)"`,
	})
}

func wantRedirectNone(t *testing.T, lines []string) {
	t.Helper()
	for _, shell := range sinkShells {
		for _, s := range sinkSessions() {
			for _, line := range lines {
				if v := decideUnder(line, shell, s.b); v.Verdict != VerdictNone {
					t.Errorf("%s, %s: %s: %s/%s %q, want none", shell, s.name, line, v.Verdict, v.Rule, v.Reason)
				}
			}
		}
	}
}
