package gate

import "testing"

// TestShellCTextJoinsOnlyTheFedCommand: a shell's -c text reads the input
// of the command that runs it as a body does (stdin.body). Under zsh a
// command in the text whose own redirect names its input reads that
// redirect alone, since no pipe feeds it there; a pipe inside the text
// still joins with the redirect.
func TestShellCTextJoinsOnlyTheFedCommand(t *testing.T) {
	wantOwnStdinLike(t, []struct{ line, like string }{
		{`echo 'gh pr merge 1' | zsh -c "sh"`, `echo gh pr merge 1 | sh`},
		{`echo 'gh pr merge 1' | sh -c "sh"`, `echo gh pr merge 1 | sh`},
		{`ls | zsh -c "echo 'gh pr merge 1' | sh <<<'echo hi'"`, `echo gh pr merge 1 | sh`},
	})
	wantShellNone(t, []string{
		// bash text: the here-string replaces the pipe.
		`ls | bash -c "echo 'gh pr merge 1' | sh <<<'echo hi'"`,
		`ls | zsh -c "sh <<<'echo hi'"`,
		`ls | sh -c "sh <<<'echo hi'"`,
		`ls | bash -c "true; sh <<<'echo hi'"`,
		`git log --oneline | zsh -c "read first; bash <<<'echo ok'"`,
		`ls | zsh -c "while read l; do sh <<<'echo ok'; done"`,
	})
}
