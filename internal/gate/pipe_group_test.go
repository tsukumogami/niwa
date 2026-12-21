package gate

import (
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/shellops"
)

// TestPipeIntoGroup covers pipe input reaching the statements of a
// subshell, a { } group or another compound command (a loop, if or case).
// Each line must get the verdict and rule of the plain line it stands for,
// which is never none, with both host shell hints and in all three kinds of
// session, one of them granted every authority. Only the first command run
// is given the input; a later one, or any command in a loop, reads some part
// of it or none, so it gets both readings: the input's text as it stands,
// and unknown text. A process substitution's commands read their input the
// same way. Harmless lines stay at none.
func TestPipeIntoGroup(t *testing.T) {
	const (
		merge   = "echo gh pr merge 1 | sh"
		unknown = `echo "$Y" | sh`
		both    = `echo gh pr merge 1 | sh; echo "$Y" | sh`
	)
	rows := []struct{ line, like string }{
		{"echo gh pr merge 1 | (sh)", merge},
		{"echo gh pr merge 1 | { sh; }", merge},
		{"echo gh pr merge 1 | ( (sh) )", merge},
		{"echo gh pr merge 1 | ( { sh; } )", merge},
		{"echo gh pr merge 1 | { (sh); }", merge},
		{`echo "$Y" | (sh)`, unknown},
		{`echo "$Y" | { sh; }`, unknown},
		{"echo gh pr merge 1 | (cat; sh)", both},
		{"echo gh pr merge 1 | (true; sh)", both},
		{"echo gh pr merge 1 | { read x; sh; }", both},
		{"echo gh pr merge 1 | (cd d && sh)", both},
		{"echo gh pr merge 1 | { cd d; sh; }", both},
		{"echo gh pr merge 1 | (cat) | sh", unknown},
		{"(sh) <<EOF\ngh pr merge 1\nEOF", merge},
		{"echo gh pr merge 1 | while read l; do sh; done", both},
		{"echo gh pr merge 1 | while read l; do $l; done", unknown},
		{"echo gh pr merge 1 | until false; do sh; done", both},
		{"echo gh pr merge 1 | for x in a; do sh; done", both},
		{"echo gh pr merge 1 | select x in a; do sh; done", both},
		{"echo gh pr merge 1 | if true; then sh; fi", both},
		{"echo gh pr merge 1 | if sh; then :; fi", merge},
		{"echo gh pr merge 1 | case x in *) sh;; esac", merge},
		{"echo gh pr merge 1 | case x in a) :;& *) sh;; esac", both},
		{`echo "$Y" | while read l; do sh; done`, unknown},
		{"echo gh pr merge 1 > >(sh)", merge},
		{"echo gh pr merge 1 > >(cat; sh)", both},
		{"echo gh pr merge 1 > >(true; sh)", both},
		{"echo gh pr merge 1 | tee >(cat; sh)", both},
		{"echo gh pr merge 1 | cat <(true; sh)", both},
		{"echo gh pr merge 1 | cat <(true; python3)", `echo gh pr merge 1 | python3; echo "$Y" | python3`},
	}
	harmless := []string{
		"echo x | (cd d && make)",
		"echo x | { cat; echo; } > f",
		`echo x | while read l; do echo "$l"; done`,
		`find . | while read f; do wc -l "$f"; done`,
		"echo x | (cat)",
		"echo x | if true; then cat; fi",
		"echo x | case x in *) sort;; esac",
		"echo x | for f in a b; do grep x; done",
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

// TestFindPathsIntoGroup covers a find's names piped into a subshell or
// { } group whose first statement hands them to rm: the write lands under
// the find's paths, as without the group.
func TestFindPathsIntoGroup(t *testing.T) {
	env, inst := protectFixture(t)
	for _, line := range []string{
		"find .claude | (xargs rm)",
		"find .claude | { xargs rm; }",
		"find .claude | ( (xargs rm) )",
		"find .claude | (sort) | xargs rm",
		"find .claude | (cd . && xargs rm)",
		"find .claude | { sort; } | (xargs rm)",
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
