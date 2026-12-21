package gate

import "testing"

// TestFuncFedWalkKeyedByInput: a function called twice with inputs that
// differ only in what zsh joins (known) or in whether the input came from a
// body rather than the pipe (body) is walked for each, so the second call
// reads as it does alone.
func TestFuncFedWalkKeyedByInput(t *testing.T) {
	wantOwnStdinLike(t, []struct{ line, like string }{
		// known: the joined inputs differ only in the text the walker knows.
		{`f() { sh; }; echo hi | f < y; echo 'gh pr merge 1' | f < x`, `f() { sh; }; echo 'gh pr merge 1' | f < x`},
		{`f() { sh; }; echo 'gh pr merge 1' | f < x; echo hi | f < y; echo 'gh pr merge 1' | f < x`, `f() { sh; }; echo 'gh pr merge 1' | f < x`},
		// body: the definition's own redirect joins a pipe into the call,
		// not input the call inherits from a group around it.
		{`f() { sh; } <<<'echo hi'; echo 'gh pr merge 1' | { f; }; echo 'gh pr merge 1' | f`, `f() { sh; } <<<'echo hi'; echo 'gh pr merge 1' | f`},
	})
}
