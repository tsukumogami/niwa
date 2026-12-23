package gate

import "testing"

// TestNumberOnlyStatementIsACall: in zsh's and dash's reading a statement
// made of a number of two or more digits and its redirect, with no other
// word, calls a command named by the number, as it does with a command
// after it (TestRedirectNumberWord). A function of that name defined on the
// line runs, reading the redirect's text.
func TestNumberOnlyStatementIsACall(t *testing.T) {
	wantOwnStdinLike(t, []struct{ line, like string }{
		{`10() { sh; }; 10<<<'gh pr merge 1'`, `10() { sh; }; 10 <<<'gh pr merge 1'`},
		{`10() { sh; }; 10< x`, `10() { sh; }; 10 < x`},
		{`10() { sh; }; X=1 10<<<'gh pr merge 1'`, `10() { sh; }; X=1 10 <<<'gh pr merge 1'`},
		{`10() { sh; }; 10<<<'gh pr merge 1' 2> /dev/null`, `10() { sh; }; 10 <<<'gh pr merge 1' 2> /dev/null`},
		{`zsh -c "function 10 { sh; }; 10<<<'gh pr merge 1'"`, `zsh -c "function 10 { sh; }; 10 <<<'gh pr merge 1'"`},
		{`zsh -c "10() { sh; }; 10<<<'gh pr merge 1'"`, `zsh -c "10() { sh; }; 10 <<<'gh pr merge 1'"`},
		{`sh -c "10() { sh; }; 10<<<'gh pr merge 1'"`, `sh -c "10() { sh; }; 10 <<<'gh pr merge 1'"`},
		{`dash -c "10() { sh; }; 10< x"`, `dash -c "10() { sh; }; 10 < x"`},
		// The first redirect needn't hold the number: <<<x 10<y is the word
		// 10 with both redirects.
		{`10() { sh; }; <<<'gh pr merge 1' 10< /dev/null`, `10() { sh; }; 10 <<<'gh pr merge 1' < /dev/null`},
		{`10() { sh; }; 10< /dev/null <<<'gh pr merge 1'`, `10() { sh; }; 10 < /dev/null <<<'gh pr merge 1'`},
	})
	wantRedirectNone(t, []string{
		`exec 10< x`,
		`{ ls; } 10>&1`,
		`10<<<'gh pr merge 1'`,
		`10< x`,
		`10>&2`,
		`3<<<'gh pr merge 1'`,
		`f() { sh; }; 10<<<'gh pr merge 1'`,
		`bash -c "10() { sh; }; 10<<<'gh pr merge 1'"`,
	})
}
