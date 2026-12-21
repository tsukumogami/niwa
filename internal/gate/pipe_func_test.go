package gate

import (
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/shellops"
)

// TestPipeIntoFuncAndEval covers pipe input reaching the body of a function
// the line defines, when the function is called in a pipe stage, and the
// text eval runs. Each line must get the verdict and rule of the plain line
// it stands for, which is never none, with both host shell hints and in five
// sessions, one of them granted every authority. As in a group, only the
// first command run reads the input, and a later one gets both readings of
// what was left: the input's text and unknown text. Harmless lines, and a
// function that calls itself, stay at none.
func TestPipeIntoFuncAndEval(t *testing.T) {
	const (
		merge   = "echo gh pr merge 1 | sh"
		unknown = `echo "$Y" | sh`
		both    = `echo gh pr merge 1 | sh; echo "$Y" | sh`
	)
	rows := []struct{ line, like string }{
		{"f() { sh; }; echo gh pr merge 1 | f", merge},
		{"f() { (sh); }; echo gh pr merge 1 | f", merge},
		{"function f { sh; }; echo gh pr merge 1 | f", merge},
		{"f() { g; }; g() { sh; }; echo gh pr merge 1 | f", merge},
		{"a() { b; }; b() { c; }; c() { d; }; d() { e; }; e() { sh; }; echo gh pr merge 1 | a", merge},
		{"f() { sh; }; echo gh pr merge 1 | (f)", merge},
		{"f() { sh; }; echo gh pr merge 1 | { cd d && f; }", both},
		{"f() { sh; }; echo gh pr merge 1 | { f; f; }", both},
		{"f() { sh; }; echo gh pr merge 1 | (f; cat; f)", both},
		{`cd "$D"; f() { sh; }; echo gh pr merge 1 | { f; f; }`, both},
		{`f() { sh; }; echo "$Y" | f`, unknown},
		{"f() { cat; sh; }; echo gh pr merge 1 | f", both},
		{"f() { while read l; do sh; done; }; echo gh pr merge 1 | f", both},
		{"echo gh pr merge 1 | eval sh", merge},
		{"echo gh pr merge 1 | (eval sh)", merge},
		{"echo gh pr merge 1 | { eval sh; }", merge},
		{`echo "$Y" | eval sh`, unknown},
		{"echo gh pr merge 1 | eval 'cat; sh'", both},
		{"f() { eval sh; }; echo gh pr merge 1 | f", merge},
		// A call runs the body the name holds at that point: a later
		// definition is walked with the input an earlier body was.
		{"f() { cat; }; echo gh pr merge 1 | f; f() { sh; }; echo gh pr merge 1 | f", merge},
		{`cd "$D"; f() { cat; }; echo gh pr merge 1 | f; f() { sh; }; echo gh pr merge 1 | f`, `cd "$D"; echo gh pr merge 1 | sh`},
		{"f() { cat; }; echo gh pr merge 1 | f; eval 'f() { sh; }'; echo gh pr merge 1 | f", merge},
		{`cd "$D"; f() { cat; }; echo gh pr merge 1 | f; eval 'f() { sh; }'; echo gh pr merge 1 | f`, `cd "$D"; echo gh pr merge 1 | sh`},
		{"eval 'f() { cat; }'; echo gh pr merge 1 | f; eval 'f() { sh; }'; echo gh pr merge 1 | f", merge},
		{"f() { f() { sh; }; cat; }; echo gh pr merge 1 | f; echo gh pr merge 1 | f", merge},
		{"f() { f() { sh; }; f; }; echo gh pr merge 1 | f", both},
		// The same one call down: g's body is unchanged, but the f it calls
		// is not. A cat stage hands on unknown text, as in a plain pipe.
		{"f() { cat; }; g() { f; }; echo gh pr merge 1 | g; f() { sh; }; echo gh pr merge 1 | g", merge},
		{"f() { cat; }; g() { cat | f; }; echo gh pr merge 1 | g; f() { sh; }; echo gh pr merge 1 | g", "echo gh pr merge 1 | cat | sh"},
		{"bash -c 'f() { cat; }; g() { f; }; echo gh pr merge 1 | g; f() { sh; }; echo gh pr merge 1 | g'", "bash -c '" + merge + "'"},
		{"bash -c 'f() { cat; }; g() { cat | f; }; echo gh pr merge 1 | g; f() { sh; }; echo gh pr merge 1 | g'", "bash -c 'echo gh pr merge 1 | cat | sh'"},
		{"zsh -c 'f() { cat; }; g() { f; }; echo gh pr merge 1 | g; f() { sh; }; echo gh pr merge 1 | g'", "zsh -c '" + merge + "'"},
		{"zsh -c 'f() { cat; }; g() { cat | f; }; echo gh pr merge 1 | g; f() { sh; }; echo gh pr merge 1 | g'", "zsh -c 'echo gh pr merge 1 | cat | sh'"},
	}
	harmless := []string{
		"f() { make; }; echo x | f",
		`f() { echo "$1"; }; echo x | f`,
		"f() { f; }; echo x | f",
		"f() { g; }; g() { f; }; echo x | f",
		"f() { f | f; }; echo x | f",
		"a() { b; }; b() { c; }; c() { d; }; d() { e; }; e() { cat; }; echo x | a",
		"a() { b; b; b; b; }; b() { c; c; c; c; }; c() { d; d; d; d; }; d() { e; e; e; e; }; e() { cat; }; echo x | a",
		"echo x | eval make",
		"echo x | eval 'cat; sort'",
		"find . | (sort; true) | wc -l",
	}
	sessions := []Binding{
		bound(authority.Autonomous, ""),
		bound(authority.Autonomous, "", allAuthorities...),
		notDispatched(false),
		notDispatched(true),
		unusable(authority.ReasonRecordMissing),
	}
	for _, shell := range []string{"/bin/bash", "/bin/zsh"} {
		p := Floor()
		in := func(cmd string) Input {
			o := p.ShellopsOptions()
			o.Cwd = testInstance
			o.Shell = shell
			r := shellops.Classify(cmd, o)
			ops := append([]shellops.Operation{}, r.Operations...)
			ops = append(ops, ResolveRefs(r.Refs)...)
			return Input{Operations: ops, Commands: r.Commands, Instance: testInstance, Text: cmd}
		}
		for _, row := range rows {
			for i, b := range sessions {
				want := Decide(in(row.like), p, binder(b), "default")
				got := Decide(in(row.line), p, binder(b), "default")
				// The session granted every authority (1) lets a plain merge
				// through; every other one stops it.
				if want.Verdict == VerdictNone && i != 1 {
					t.Fatalf("%s session %d: %q gets none", shell, i, row.like)
				}
				if got.Verdict != want.Verdict || got.Rule != want.Rule {
					t.Errorf("%s session %d: %q = %s/%s, want %s/%s as %q", shell, i, row.line, got.Verdict, got.Rule, want.Verdict, want.Rule, row.like)
				}
			}
		}
		for _, line := range harmless {
			for i, b := range sessions {
				if v := Decide(in(line), p, binder(b), "default"); v.Verdict != VerdictNone {
					t.Errorf("%s session %d: %q = %s/%s, want none", shell, i, line, v.Verdict, v.Rule)
				}
			}
		}
	}
}

// TestFindPathsIntoFuncEvalAndGroups covers a find's names reaching rm
// through a function body, eval text, or a group of several commands as a
// middle stage: the write lands under the find's paths, as without them.
func TestFindPathsIntoFuncEvalAndGroups(t *testing.T) {
	env, inst := protectFixture(t)
	for _, line := range []string{
		"f() { xargs rm; }; find .claude | f",
		"f() { (xargs rm); }; find .claude | f",
		"find .claude | eval xargs rm",
		"find .claude | (eval xargs rm)",
		"find .claude -name x | (sort; true) | xargs rm",
		"find .claude -name x | (true; sort) | xargs rm",
		"find .claude -name x | { sort; true; } | xargs rm",
		"find .claude -name x | ( (sort; true) ) | xargs rm",
		"f() { cat; }; find .claude | f; f() { xargs rm; }; find .claude | f",
	} {
		for _, cmd := range []string{line, "bash -c '" + line + "'", "zsh -c '" + line + "'"} {
			ops := gateWrites(cmd, inst, env)
			if len(ops) == 0 {
				t.Errorf("%s: no gate-write", cmd)
				continue
			}
			for _, b := range []Binding{bound(authority.Autonomous, "", allAuthorities...), notDispatched(false), unusable(authority.ReasonRecordMissing)} {
				v := Decide(Input{Operations: ops, Instance: inst}, Floor(), binder(b), "default")
				wantVerdict(t, cmd, v, VerdictDeny)
			}
		}
	}
}
