package gate

import "testing"

// TestTeeReadsItsOwnInputRedirect: tee writes into >(sh) what it reads,
// and a here-string, here-document or input redirect on tee's own line is
// what it reads, not the pipe before it. Each line gets the verdict of its
// pipe form in every session and under either host shell.
func TestTeeReadsItsOwnInputRedirect(t *testing.T) {
	pairs := []struct{ line, like string }{
		{`tee >(sh) <<<'gh pr merge 1'`, `echo gh pr merge 1 | sh`},
		{`tee >(sh) <<<"$Y"`, `echo "$Y" | sh`},
		{`tee >(sh) < x`, `cmd | sh`},
		{`echo safe | tee >(sh) < x`, `cmd | sh`},
		{"tee >(sh) <<EOF\ngh pr merge 1\nEOF", `echo gh pr merge 1 | sh`},
		{"tee >(bash) <<-EOF\n\tgh pr merge 1\n\tEOF", `echo gh pr merge 1 | bash`},
		{`tee >(sh) <&3`, `cmd | sh`},
		{`tee >(sh) <> x`, `cmd | sh`},
		{`tee /dev/null >(sh) <<<'gh pr merge 1'`, `echo gh pr merge 1 | sh`},
		{`echo safe | tee >(sh) <<<'gh pr merge 1'`, `echo gh pr merge 1 | sh`},
		// cat prints the last input redirect, not the first here-string.
		{`cat <<<'echo hi' <<<'gh pr merge 1' | sh`, `echo gh pr merge 1 | sh`},
		{`cat <<<'echo hi' < x | sh`, `cmd | sh`},
		{`cat > >(sh) <<<'echo hi' <<<'gh pr merge 1'`, `echo gh pr merge 1 | sh`},
	}
	wantOwnStdinLike(t, pairs)
}

// TestZshReadsEveryInput: under zsh's MULTIOS, which is on by default and
// which the hook reads every line in that zsh can parse, a command with two
// or more input redirects reads all of them in turn, and a pipe into it is
// one of them (cat bar | sort <foo is cat bar foo | sort). So a shell or
// tee given two inputs reads both, never only the last.
func TestZshReadsEveryInput(t *testing.T) {
	pairs := []struct{ line, like string }{
		{`sh <<<'gh pr merge 1' <<<'echo hi'`, `echo gh pr merge 1 | sh`},
		{`echo gh pr merge 1 | sh <<<'echo hi'`, `echo gh pr merge 1 | sh`},
		{`sh <<<"$Y" <<<'echo hi'`, `echo "$Y" | sh`},
		{`sh < x <<<'echo hi'`, `cmd | sh`},
		{`echo "$Y" | sh <<<'echo hi'`, `echo "$Y" | sh`},
		{"sh <<A <<B\ngh pr merge 1\nA\necho hi\nB", `echo gh pr merge 1 | sh`},
		{`bash -s <<<'gh pr merge 1' <<<'echo hi'`, `echo gh pr merge 1 | bash -s`},
		{`echo 'gh pr merge 1' | tee >(sh) <<<safe`, `echo gh pr merge 1 | sh`},
		{`tee >(sh) <<<'gh pr merge 1' <<<safe`, `echo gh pr merge 1 | sh`},
	}
	wantOwnStdinLike(t, pairs)
}

// TestOtherDescriptorIsNotStdin: a here-document, here-string or < on
// another descriptor (3<<<x, 4<<EOF, {fd}<x) isn't standard input, so it
// doesn't replace the here-string before it, under bash's reading (bash -c,
// sh -c) or either host shell's.
func TestOtherDescriptorIsNotStdin(t *testing.T) {
	const merge = `echo gh pr merge 1 | sh`
	pairs := []struct{ line, like string }{
		{`bash -c "cat <<<'gh pr merge 1' 3<<<x | sh"`, merge},
		{`sh -c "cat <<<'gh pr merge 1' 3<<<x | sh"`, merge},
		{"bash -c \"cat <<EOF 3<<<x | sh\ngh pr merge 1\nEOF\"", merge},
		{"cat <<EOF 4<<EOF2 | sh\ngh pr merge 1\nEOF\necho hi\nEOF2", merge},
		{`cat <<<'gh pr merge 1' 3<<<x | sh`, merge},
		{`cat <<<'gh pr merge 1' 3<<<x > >(sh)`, merge},
		{`bash -c "cat <<<'gh pr merge 1' 3<<<x > >(sh)"`, merge},
		{`bash -c "sh <<<'gh pr merge 1' 3<<<'echo hi'"`, merge},
		{`bash -c "sh <<<'gh pr merge 1' {fd}<<<'echo hi'"`, merge},
		{`bash -c "sh <<<'gh pr merge 1' 3< x"`, merge},
		{`bash -c "sh <<<'gh pr merge 1' {fd}< x"`, merge},
		{`bash -c "tee >(sh) <<<'gh pr merge 1' 3<<<x"`, merge},
		// A cat whose only here-strings are on other descriptors reads as
		// one with none: what it prints isn't known.
		{`echo safe | cat 3<<<'gh pr merge 1' | sh`, `cmd | sh`},
		{`bash -c "echo safe | cat 3<<<'gh pr merge 1' | sh"`, `cmd | sh`},
		{"echo safe | cat 4<<B | sh\ngh pr merge 1\nB", `cmd | sh`},
	}
	wantOwnStdinLike(t, pairs)
}

// TestZeroFdNumberIsStdin: a descriptor number counts by its value, so 00
// and 000 are standard input, as POSIX and bash read them.
func TestZeroFdNumberIsStdin(t *testing.T) {
	const merge = `echo gh pr merge 1 | sh`
	wantOwnStdinLike(t, []struct{ line, like string }{
		{`sh 00<<<'gh pr merge 1'`, merge},
		{`sh 000<<<'gh pr merge 1'`, merge},
		{"sh 00<<EOF\ngh pr merge 1\nEOF", merge},
		{`bash -c "sh 00<<<'gh pr merge 1'"`, merge},
		{`bash -s 00<<<'gh pr merge 1'`, `echo gh pr merge 1 | bash -s`},
		{`sh 00< x`, `cmd | sh`},
		{`sh 00<> x`, `cmd | sh`},
		{`sh 00<&3`, `cmd | sh`},
		// Text bash runs: zsh reads cat 00<<<x as cat 00 (TestRedirectNumberWord).
		{`bash -c "echo safe | cat 00<<<'gh pr merge 1' | sh"`, merge},
		{`bash -c "cat <<<'echo hi' 00<<<'gh pr merge 1' | sh"`, merge},
	})
}

// TestZshTwoDigitFdIsStdin: zsh's lexer takes one digit before a redirect,
// so 10<<<x is the word 10 and a here-string on standard input. Under the
// zsh host a number of two or more digits counts as standard input, which
// is never narrower; under bash's grammar it is descriptor 10.
func TestZshTwoDigitFdIsStdin(t *testing.T) {
	wantOwnStdinLikeUnder(t, []string{"/bin/zsh"}, []struct{ line, like string }{
		{`bash -s 10<<<'gh pr merge 1'`, `echo gh pr merge 1 | bash -s`},
		{`sh -s 10<<<'gh pr merge 1'`, `echo gh pr merge 1 | sh -s`},
		{`source /dev/stdin 10<<<'gh pr merge 1'`, `echo gh pr merge 1 | source /dev/stdin`},
		{"bash -s 10<<EOF\ngh pr merge 1\nEOF", `echo gh pr merge 1 | bash -s`},
		{`zsh -c "bash -s 10<<<'gh pr merge 1'"`, `echo gh pr merge 1 | bash -s`},
		// sh -s reads its input with 12 as $1; sh 12< x runs the file 12.
		{`sh -s 12< x`, `cmd | sh`},
	})
	// Under bash's grammar, bash -c's text included, it is descriptor 10.
	for _, shell := range sinkShells {
		for _, s := range sinkSessions() {
			for _, line := range []string{`bash -c "bash -s 10<<<'gh pr merge 1'"`, `bash -c "sh 10<<<'gh pr merge 1'"`} {
				if v := decideUnder(line, shell, s.b); v.Verdict != VerdictNone {
					t.Errorf("%s, %s: %q: %s/%s, want none", shell, s.name, line, v.Verdict, v.Rule)
				}
			}
		}
	}
}

// TestTwoDigitFdIsStdinOutsideBash: dash, ash, posh and mksh take one digit
// before a redirect, as zsh does, so in their text 10<<EOF is the word 10
// and a here-document on standard input. sh is bash on some hosts and dash
// on others, so only text bash itself parses reads a number of two or more
// digits as another descriptor. Elsewhere it reads as both: standard
// input, and the input the command had, joined.
func TestTwoDigitFdIsStdinOutsideBash(t *testing.T) {
	wantOwnStdinLike(t, []struct{ line, like string }{
		{"sh -c \"sh -s 10<<EOF\ngh pr merge 1\nEOF\"", `echo gh pr merge 1 | sh -s`},
		{"dash -c \"sh -s 10<<EOF\ngh pr merge 1\nEOF\"", `echo gh pr merge 1 | sh -s`},
		{"ash -c \"sh 12<<EOF\ngh pr merge 1\nEOF\"", `echo gh pr merge 1 | sh`},
		{"posh -c \"sh 10<<EOF\ngh pr merge 1\nEOF\"", `echo gh pr merge 1 | sh`},
		{`mksh -c "sh -s 10<<<'gh pr merge 1'"`, `echo gh pr merge 1 | sh -s`},
		{`ksh -c "sh -s 10<<<'gh pr merge 1'"`, `echo gh pr merge 1 | sh -s`},
		{`printf 'sh -s 10<<EOF\ngh pr merge 1\nEOF\n' | sh`, `echo gh pr merge 1 | sh -s`},
		{`printf 'sh -s 10<<EOF\ngh pr merge 1\nEOF\n' | dash`, `echo gh pr merge 1 | sh -s`},
		{`sh -c "sh 10< x"`, `cmd | sh`},
		{`sh -c "sh 10<&3"`, `cmd | sh`},
		// Read as both, the input the command had is kept: in bash's
		// text it is all the command reads.
		{`sh -c "echo gh pr merge 1 | sh -s 10<<<'echo hi'"`, `echo gh pr merge 1 | sh -s`},
		{`bash -c "echo gh pr merge 1 | sh -s 10<<<'echo hi'"`, `echo gh pr merge 1 | sh -s`},
		{`bash -c "echo safe | cat 10<<<'gh pr merge 1' | sh"`, `cmd | sh`},
		// With nothing piped in, in bash's reading cat prints the input it
		// inherited, which the gate can't know.
		{`sh -c "cat 10<<<'echo hi' | sh"`, `cat | sh`},
		{"dash -c \"cat 10<<EOF | sh\necho hi\nEOF\"", `cat | sh`},
		{`mksh -c "cat 10<<<'echo hi' 10<<<'echo ok' | sh"`, `cat | sh`},
		// A later redirect on standard input is what cat prints in bash's
		// text; sh's text reads it as dash's cat 10 too (TestRedirectNumberWord).
		{`bash -c "cat 10<<<'echo hi' <<<'gh pr merge 1' | sh"`, `echo gh pr merge 1 | sh`},
		// eval runs in the shell around it.
		{`sh -c "eval \"sh -s 10<<<'gh pr merge 1'\""`, `echo gh pr merge 1 | sh -s`},
	})
}

// TestJoinedInputKeepsPartial: input an earlier command in the group may
// have read part of (true; sh) is read both whole and as text the walker
// can't know, so a suffix such as gh pr merge 1 in echo gh pr merge 1
// counts. Joined with a here-string, under zsh's MULTIOS or where a number
// of two or more digits is read both ways, it is still partial.
func TestJoinedInputKeepsPartial(t *testing.T) {
	wantOwnStdinLike(t, []struct{ line, like string }{
		{`sh -c "echo 'echo gh pr merge 1' | { true; sh 10<<<'echo hi'; }"`, `echo 'echo gh pr merge 1' | { true; sh; }`},
	})
}

// TestZshJoinsOnlyTheFedCommand: zsh's pipe is an input redirect of the
// command it feeds. When that is a group, loop or subshell, the join is
// with the compound's own redirects; a command inside the body starts with
// its own redirect list, so its here-string or here-document replaces the
// input it inherits, as in bash. A command a pipe feeds inside the body
// still joins.
func TestZshJoinsOnlyTheFedCommand(t *testing.T) {
	wantOwnStdinLike(t, []struct{ line, like string }{
		{`echo 'gh pr merge 1' | { sh; } <<<'echo hi'`, `echo gh pr merge 1 | sh`},
		{`echo 'gh pr merge 1' | (sh) <<<'echo hi'`, `echo gh pr merge 1 | sh`},
		{`{ echo 'gh pr merge 1' | sh <<<'echo hi'; }`, `echo gh pr merge 1 | sh`},
		{`ls | { echo 'gh pr merge 1' | sh <<<'echo hi'; }`, `echo gh pr merge 1 | sh`},
		{`ls | while read f; do echo 'gh pr merge 1' | sh <<<'echo hi'; done`, `echo gh pr merge 1 | sh`},
		{`ls | { true && echo 'gh pr merge 1' | sh <<<'echo hi'; }`, `echo gh pr merge 1 | sh`},
		{`echo 'gh pr merge 1' | { sh; } <<<'echo hi' <<<'echo ok'`, `echo gh pr merge 1 | sh`},
		{`echo 'echo hi' | { sh; } <<<'gh pr merge 1'`, `echo gh pr merge 1 | sh`},
		{`ls | { sh <<<'gh pr merge 1' <<<'echo ok'; }`, `echo gh pr merge 1 | sh`},
	})
	lines := []string{
		"ls | while read f; do python3 <<'EOF'\nprint(1)\nEOF\ndone",
		`git status --short | while read -r l; do python3 <<<'print(1)'; done`,
		`find . -name '*.go' | while read f; do sh <<<'echo ok'; done`,
		`ls | { true; python3 <<<'print(1)'; }`,
		`git log --oneline | { read first; bash <<<'echo ok'; }`,
		"ls | while read f; do cat <<'EOF' | sh\necho ok\nEOF\ndone",
		`ls | while read f; do node <<<'console.log(1)'; done`,
		`ls | for i in 1 2; do sh <<<'echo ok'; done`,
		`ls | if true; then sh <<<'echo ok'; fi`,
		`ls | { true && sh <<<'echo ok'; }`,
		`echo 'gh pr merge 1' | { sh <<<'echo hi'; }`,
		`echo 'gh pr merge 1' | (sh <<<'echo hi')`,
		`echo 'gh pr merge 1' | { sh <<<'echo hi' <<<'echo ok'; } <<<'echo x'`,
		`echo 'gh pr merge 1' | { true; cat <<<'echo hi' | sh; }`,
		`zsh -c "echo 'echo gh pr merge 1' | { true; sh <<<'echo hi'; }"`,
		`zsh -c "echo 'echo gh pr merge 1' | { true; cat <<<'echo hi' | sh; }"`,
	}
	for _, shell := range sinkShells {
		for _, s := range sinkSessions() {
			for _, line := range lines {
				if v := decideUnder(line, shell, s.b); v.Verdict != VerdictNone {
					t.Errorf("%s, %s: %q: %s/%s %q, want none", shell, s.name, line, v.Verdict, v.Rule, v.Reason)
				}
			}
		}
	}
}

// TestZshFuncAndEvalBodiesJoinOnlyTheFedCommand: a function's body and eval
// text read the input piped to the call, and under zsh a command inside
// them starts with its own redirect list, as one inside a group does: its
// here-string replaces the inherited input. A pipe inside the body still
// joins the command it feeds.
func TestZshFuncAndEvalBodiesJoinOnlyTheFedCommand(t *testing.T) {
	wantOwnStdinLike(t, []struct{ line, like string }{
		{`f() { sh; }; echo 'gh pr merge 1' | f`, `echo gh pr merge 1 | sh`},
		{`echo 'gh pr merge 1' | eval "sh"`, `echo gh pr merge 1 | sh`},
		{`f() { echo 'gh pr merge 1' | sh <<<'echo hi'; }; ls | f`, `echo gh pr merge 1 | sh`},
		{`ls | eval "echo 'gh pr merge 1' | sh <<<'echo hi'"`, `echo gh pr merge 1 | sh`},
	})
	lines := []string{
		`f() { sh <<<'echo hi'; }; ls | f`,
		`ls | eval "sh <<<'echo hi'"`,
		`f() { true; python3 <<<'print(1)'; }; git status --short | f`,
		`git log --oneline | eval "read first; bash <<<'echo ok'"`,
		`f() { while read l; do sh <<<'echo ok'; done; }; ls | f`,
	}
	for _, shell := range sinkShells {
		for _, s := range sinkSessions() {
			for _, line := range lines {
				if v := decideUnder(line, shell, s.b); v.Verdict != VerdictNone {
					t.Errorf("%s, %s: %q: %s/%s %q, want none", shell, s.name, line, v.Verdict, v.Rule, v.Reason)
				}
			}
		}
	}
}

func wantOwnStdinLike(t *testing.T, pairs []struct{ line, like string }) {
	t.Helper()
	wantOwnStdinLikeUnder(t, sinkShells, pairs)
}

func wantOwnStdinLikeUnder(t *testing.T, shells []string, pairs []struct{ line, like string }) {
	t.Helper()
	checks := map[string]bool{}
	for _, shell := range shells {
		for _, s := range sinkSessions() {
			for _, p := range pairs {
				got := decideUnder(p.line, shell, s.b)
				want := decideUnder(p.like, shell, s.b)
				if want.Verdict != VerdictNone {
					checks[p.like] = true
				}
				if got.Verdict != want.Verdict || got.Rule != want.Rule {
					t.Errorf("%s, %s: %q: %s/%s, want %s/%s as %s", shell, s.name, p.line, got.Verdict, got.Rule, want.Verdict, want.Rule, p.like)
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

// TestKnownInputBesideUnknownText: under zsh a command reading a known
// gated command and text the walker can't know (a file, $Y, another
// descriptor) reads both, so its verdict is at least as strict as each
// alone, in every session: a session no dispatch started denies the known
// pr-merge at the floor, where unknown text alone only asks.
func TestKnownInputBesideUnknownText(t *testing.T) {
	lines := []string{
		`echo gh pr merge 1 | tee >(sh) < x`,
		`echo gh pr merge 1 | tee >(sh) <<<"$Y"`,
		`echo gh pr merge 1 | tee >(sh) <&3`,
		`echo gh pr merge 1 | tee >(sh) <> x`,
		`echo gh pr merge 1 | tee /dev/null >(sh) < x <<<'echo hi'`,
		`echo gh pr merge 1 | sh < x`,
		`sh <<<'gh pr merge 1' < x`,
		`sh < x <<<'gh pr merge 1'`,
		`echo "$Y" | sh <<<'gh pr merge 1'`,
		`echo "$Y" | cat <<<'gh pr merge 1' <<<'echo hi' | sh`,
		`cmd | cat > >(sh) <<<'gh pr merge 1' <<<'echo hi'`,
	}
	rank := map[string]int{VerdictNone: 0, VerdictAsk: 1, VerdictDeny: 2}
	for _, shell := range sinkShells {
		for _, s := range sinkSessions() {
			known := decideUnder(`echo gh pr merge 1 | sh`, shell, s.b)
			unknown := decideUnder(`cmd | sh`, shell, s.b)
			for _, line := range lines {
				got := decideUnder(line, shell, s.b)
				for _, want := range []Verdict{known, unknown} {
					if rank[got.Verdict] < rank[want.Verdict] {
						t.Errorf("%s, %s: %q: %s/%s, want at least %s/%s", shell, s.name, line, got.Verdict, got.Rule, want.Verdict, want.Rule)
					}
				}
			}
		}
	}
}

// TestOwnStdinHarmlessStayNone: inputs that hold no gated command, and
// commands that don't run what they read, get no verdict.
func TestOwnStdinHarmlessStayNone(t *testing.T) {
	lines := []string{
		`tee >(sh) <<<'echo hi'`,
		`tee >(cat) <<<'gh pr merge 1'`,
		`tee out.txt <<<hi`,
		`echo hi | tee >(grep x) < x`,
		`tee >(sh) <&-`,
		`sh <<<'echo hi'`,
		`sh <<<'echo hi' <<<'echo ok'`,
		`echo hi | sh <<<'echo ok'`,
		`cat <<<'gh pr merge 1' <<<b`,
		`echo 'gh pr merge 1' | cat <<<b`,
		`echo hi | grep x < x`,
		"sh <<A <<B\necho hi\nA\necho ok\nB",
		`tee >(sh) 3< x`,
		`tee >(sh) {fd}< x`,
	}
	for _, shell := range sinkShells {
		for _, s := range sinkSessions() {
			for _, line := range lines {
				if v := decideUnder(line, shell, s.b); v.Verdict != VerdictNone {
					t.Errorf("%s, %s: %q: %s/%s %q, want none", shell, s.name, line, v.Verdict, v.Rule, v.Reason)
				}
			}
		}
	}
}
