package gate

import "testing"

// A shell run with -c doesn't read its standard input as code, but every
// command in the text inherits it: the first reads it, and each later one
// what may be left of it. Each line here reads as the line it is paired
// with, in every session and under either host shell.

// TestShellCTextReadsItsInput: a pipe or a here-string into sh -c reaches
// the commands in the text.
func TestShellCTextReadsItsInput(t *testing.T) {
	wantShellLike(t, []struct{ line, like string }{
		{`echo gh pr merge 1 | sh -c sh`, `echo gh pr merge 1 | sh`},
		{`echo gh pr merge 1 | bash -c "bash -s"`, `echo gh pr merge 1 | bash -s`},
		{`echo gh pr merge 1 | zsh -c zsh`, `echo gh pr merge 1 | zsh`},
		{`echo gh pr merge 1 | dash -c 'dash -s'`, `echo gh pr merge 1 | dash -s`},
		{`echo gh pr merge 1 | env sh -c sh`, `echo gh pr merge 1 | sh`},
		{`echo gh pr merge 1 | sudo sh -c sh`, `echo gh pr merge 1 | sh`},
		{`echo gh pr merge 1 | sh -c "source /dev/stdin"`, `echo gh pr merge 1 | source /dev/stdin`},
		{`echo gh pr merge 1 | sh -c ". /dev/stdin"`, `echo gh pr merge 1 | source /dev/stdin`},
		{`echo gh pr merge 1 | sh -c "{ sh; }"`, `echo gh pr merge 1 | sh`},
		{`echo gh pr merge 1 | sh -c "(sh)"`, `echo gh pr merge 1 | sh`},
		{`echo gh pr merge 1 | sh -c "sh -c sh"`, `echo gh pr merge 1 | sh`},
		{`echo "import os; os.system('gh pr merge 1')" | sh -c 'python3 -'`, `echo "import os; os.system('gh pr merge 1')" | python3 -`},
		{`sh -c sh <<<'gh pr merge 1'`, `sh <<<'gh pr merge 1'`},
		{"sh -c sh <<EOF\ngh pr merge 1\nEOF", `sh <<<'gh pr merge 1'`},
		{`bash -c "echo gh pr merge 1 | sh -c sh"`, `bash -c "echo gh pr merge 1 | sh"`},
		{`printf 'gh pr merge 1\n' | sh -c 'sh' sh x y`, `echo gh pr merge 1 | sh`},
		// After a command that may have read some of it, the next reads
		// what is left, which may be any part of it.
		{`echo gh pr merge 1 | sh -c "true; sh"`, `echo gh pr merge 1 | { true; sh; }`},
		{`echo 'echo gh pr merge 1' | sh -c "read x; sh"`, `echo 'echo gh pr merge 1' | { read x; sh; }`},
		{`echo gh pr merge 1 | sh -c "cat | sh"`, `echo gh pr merge 1 | cat | sh`},
	})
}

// TestRunTextReadsItsInput: eval's text runs in the shell around it, and
// find's -exec command inherits find's input, once for each match, so it
// may read any part of it, as the second command of a group does.
func TestRunTextReadsItsInput(t *testing.T) {
	wantShellLike(t, []struct{ line, like string }{
		{`echo gh pr merge 1 | eval sh`, `echo gh pr merge 1 | sh`},
		{`echo gh pr merge 1 | eval 'sh -c sh'`, `echo gh pr merge 1 | sh`},
		{`echo gh pr merge 1 | sh -c 'eval sh'`, `echo gh pr merge 1 | sh`},
		{`echo gh pr merge 1 | find . -maxdepth 0 -exec sh \;`, `echo gh pr merge 1 | { true; sh; }`},
		{`echo gh pr merge 1 | find . -maxdepth 0 -exec sh -c sh \;`, `echo gh pr merge 1 | { true; sh; }`},
		{`echo gh pr merge 1 | find . -maxdepth 0 -execdir sh -c sh \;`, `echo gh pr merge 1 | { true; sh; }`},
		{`echo gh pr merge 1 | find . -maxdepth 0 -ok sh \;`, `echo gh pr merge 1 | { true; sh; }`},
		// xargs gives its command no input of its own (GNU and BSD open
		// /dev/null), and reads the pipe itself: unresolved, as before.
		{`echo gh pr merge 1 | xargs sh -c sh`, `cmd | sh`},
	})
	wantShellNone(t, []string{
		`find . -maxdepth 0 -exec sh -c 'echo hi' \;`,
		`echo x | find . -name '*.go' -exec cat {} \;`,
		`echo 'echo hi' | eval sh`,
	})
}

// TestShellCTextInputHarmless: text that reads its input into nothing gated
// stays none.
func TestShellCTextInputHarmless(t *testing.T) {
	wantShellNone(t, []string{
		`echo 'echo hi' | sh -c sh`,
		`echo x | sh -c cat`,
		`echo gh pr merge 1 | sh -c 'cat > out.txt'`,
		`echo gh pr merge 1 | sh -c 'grep merge'`,
		`echo gh pr merge 1 | sh -c 'wc -l; echo done'`,
		`echo ls | bash -c bash`,
	})
}

// TestUnlistedShellNames: the other names of a POSIX shell (ksh93, the
// restricted rbash, rksh and rzsh, the pdksh family, a name with a version
// in it, toybox's sh) run their text as the shell they name does.
func TestUnlistedShellNames(t *testing.T) {
	wantShellLike(t, []struct{ line, like string }{
		{`ksh93 -c "gh pr merge 1"`, `ksh -c "gh pr merge 1"`},
		{`/bin/ksh93 -c "gh pr merge 1"`, `ksh -c "gh pr merge 1"`},
		{`rbash -c "gh pr merge 1"`, `bash -c "gh pr merge 1"`},
		{`rksh -c "gh pr merge 1"`, `ksh -c "gh pr merge 1"`},
		{`rzsh -c "gh pr merge 1"`, `zsh -c "gh pr merge 1"`},
		{`oksh -c "gh pr merge 1"`, `ksh -c "gh pr merge 1"`},
		{`loksh -c "gh pr merge 1"`, `ksh -c "gh pr merge 1"`},
		{`pdksh -c "gh pr merge 1"`, `ksh -c "gh pr merge 1"`},
		{`lksh -c "gh pr merge 1"`, `ksh -c "gh pr merge 1"`},
		{`bash5 -c "gh pr merge 1"`, `bash -c "gh pr merge 1"`},
		{`bash5.2 -c "gh pr merge 1"`, `bash -c "gh pr merge 1"`},
		{`bash-5.2 -c "gh pr merge 1"`, `bash -c "gh pr merge 1"`},
		{`zsh-5.9 -c "gh pr merge 1"`, `zsh -c "gh pr merge 1"`},
		{`zsh-static -c "gh pr merge 1"`, `zsh -c "gh pr merge 1"`},
		{`bash-static -c "gh pr merge 1"`, `bash -c "gh pr merge 1"`},
		{`mksh-R59 -c "gh pr merge 1"`, `mksh -c "gh pr merge 1"`},
		{`mksh-static -c "gh pr merge 1"`, `mksh -c "gh pr merge 1"`},
		{`toybox sh -c "gh pr merge 1"`, `sh -c "gh pr merge 1"`},
		{`echo gh pr merge 1 | rbash`, `echo gh pr merge 1 | bash`},
		{`echo gh pr merge 1 | ksh93`, `echo gh pr merge 1 | ksh`},
		{`echo gh pr merge 1 | rksh`, `echo gh pr merge 1 | ksh`},
		{`echo gh pr merge 1 | oksh`, `echo gh pr merge 1 | ksh`},
		{`echo gh pr merge 1 | toybox sh`, `echo gh pr merge 1 | sh`},
		{`sh -c "rbash -s <<<'gh pr merge 1'"`, `sh -c "bash -s <<<'gh pr merge 1'"`},
		{`ksh93 -c "$X"`, `ksh -c "$X"`},
		{`rbash ./merge-exec.sh`, `bash ./merge-exec.sh`},
	})
	wantShellNone(t, []string{
		`ksh93 -c "echo hi"`,
		`rbash -c ls`,
		`echo ls | oksh`,
		// Not shells: a name with a shell's letters in it stays an unknown
		// program.
		`rsh host true`,
		`bashful -c "gh pr merge 1"`,
		`shx -c "gh pr merge 1"`,
		`zsh5x -c "gh pr merge 1"`,
	})
}

func wantShellLike(t *testing.T, pairs []struct{ line, like string }) {
	t.Helper()
	checks := map[string]bool{}
	for _, shell := range sinkShells {
		for _, s := range sinkSessions() {
			for _, p := range pairs {
				got := decideUnder(p.line, shell, s.b)
				want := decideUnder(p.like, shell, s.b)
				if want.Verdict != VerdictNone {
					checks[p.like] = true
				}
				if got.Verdict != want.Verdict || got.Rule != want.Rule {
					t.Errorf("%s, %s: %s: %s/%s, want %s/%s as %s", shell, s.name, p.line, got.Verdict, got.Rule, want.Verdict, want.Rule, p.like)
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

func wantShellNone(t *testing.T, lines []string) {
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
