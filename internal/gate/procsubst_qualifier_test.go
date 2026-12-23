package gate

import (
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/shellops"
)

// decideUnder decides cmd with the host shell hint set to shell, as the
// hook does from CLAUDE_CODE_SHELL or SHELL.
func decideUnder(cmd, shell string, b Binding) Verdict {
	p := Floor()
	o := p.ShellopsOptions()
	o.Cwd = testInstance
	o.Shell = shell
	r := shellops.Classify(cmd, o)
	ops := append([]shellops.Operation{}, r.Operations...)
	ops = append(ops, ResolveRefs(r.Refs)...)
	in := Input{Operations: ops, Commands: r.Commands, Instance: testInstance, Text: cmd}
	return Decide(in, p, binder(b), "default")
}

// sinkShells are the host shells the rows are decided under.
var sinkShells = []string{"/bin/bash", "/bin/zsh"}

// sinkSessions: a bound session holding nothing, one holding every
// authority and role (so a resolved kind's grant lifts it), and one no
// dispatch started.
func sinkSessions() []struct {
	name string
	b    Binding
} {
	return []struct {
		name string
		b    Binding
	}{
		{"bound holding nothing", bound(authority.Autonomous, authority.PermissionModeNone)},
		{"bound holding everything", everyRole(bound(authority.Autonomous, authority.PermissionModeNone, allAuthorities...))},
		{"not dispatched", notDispatched(false)},
	}
}

// TestProcSubstShellReadsLikeAPipe: a shell inside an output process
// substitution reads what the command writes there, as a shell after a pipe
// does, so each line gets the verdict of its pipe form in every session and
// under either host shell: unresolved for text the gate can't read, the
// resolved kind (lifted by a held grant) for literal text. An input process
// substitution's shell reads the command's own standard input.
func TestProcSubstShellReadsLikeAPipe(t *testing.T) {
	pairs := []struct{ line, like string }{
		{`echo "$Y" > >(sh)`, `echo "$Y" | sh`},
		{`echo gh pr merge 1 > >(sh)`, `echo gh pr merge 1 | sh`},
		{`echo gh pr merge 1 >> >(sh)`, `echo gh pr merge 1 | sh`},
		{`echo gh pr merge 1 &> >(sh)`, `echo gh pr merge 1 | sh`},
		{`echo gh pr merge 1 1> >(sh -s)`, `echo gh pr merge 1 | sh -s`},
		{`printf '%s\n' "$Y" > >(bash)`, `printf '%s\n' "$Y" | bash`},
		{`printf 'gh pr merge 1\n' > >(bash)`, `printf 'gh pr merge 1\n' | bash`},
		{`print gh pr merge 1 > >(zsh)`, `print gh pr merge 1 | zsh`},
		{`print -r -- "$Y" > >(zsh)`, `print -r -- "$Y" | zsh`},
		// Standard error, and a file a program writes, carry text the gate
		// can't read.
		{`echo "$Y" 2> >(sh)`, `cmd | sh`},
		{`echo gh pr merge 1 2> >(sh)`, `cmd | sh`},
		{`cp x >(sh)`, `cmd | sh`},
		{`{ echo gh pr merge 1; } > >(sh)`, `cmd | sh`},
		// tee writes what it reads.
		{`cmd | tee >(sh)`, `cmd | sh`},
		{`echo gh pr merge 1 | tee >(sh)`, `echo gh pr merge 1 | sh`},
		{`echo "$Y" | tee >(sh) > /dev/null`, `echo "$Y" | sh`},
		// A shell in <(...) reads the command's own standard input.
		{`echo gh pr merge 1 | cat <(sh)`, `echo gh pr merge 1 | sh`},
		{`echo "$Y" | diff <(sh) x`, `echo "$Y" | sh`},
	}
	for _, shell := range sinkShells {
		for _, s := range sinkSessions() {
			for _, p := range pairs {
				got := decideUnder(p.line, shell, s.b)
				want := decideUnder(p.like, shell, s.b)
				if got.Verdict != want.Verdict || got.Rule != want.Rule {
					t.Errorf("%s, %s: %s: %s/%s, want %s/%s as %s", shell, s.name, p.line, got.Verdict, got.Rule, want.Verdict, want.Rule, p.like)
				}
			}
		}
	}
}

// TestProcSubstAndQualifierHarmlessStayNone: process substitutions that run
// no shell on the text, and zsh glob qualifiers that run no code, get no
// verdict.
func TestProcSubstAndQualifierHarmlessStayNone(t *testing.T) {
	lines := []string{
		`echo hi > >(cat)`,
		`ls > >(grep x)`,
		`cmd 2> >(tee err.log >&2)`,
		`cmd 2> >(grep x >&2)`,
		`diff <(ls a) <(ls b)`,
		`echo hi | cat <(ls)`,
		`ls *(.)`,
		`ls -d *(/)`,
		`ls *(om[1,3])`,
		`ls **/*(.N)`,
		`ls *(.L+10)`,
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
}

// TestZshQualifierCodeIsUnresolved: under zsh's grammar, which the hook
// reads every line in that zsh can parse, a glob word whose qualifier runs
// code (e:code: or +function) is unresolved: the code can set reply and
// replace the word's matches with any words, and it reads the command's
// standard input. Literal code is still read as shell text, so its resolved
// kind is kept: no session's verdict gets looser.
func TestZshQualifierCodeIsUnresolved(t *testing.T) {
	unresolved := []string{
		`ls -d [!.]*(e:'sh':) "$X"`,
		`ls [!.]*(e:x:)`,
		`ls *(e:'[[ -s $REPLY ]]':)`,
		`ls *(e:'reply=(authority)':) bind-$X`,
		`echo gh pr merge 1 | ls *(e:'sh':)`,
		`ls *(+x)`,
	}
	for _, shell := range sinkShells {
		for _, s := range sinkSessions() {
			if s.name == "bound holding everything" {
				continue
			}
			for _, line := range unresolved {
				v := decideUnder(line, shell, s.b)
				if v.Verdict == VerdictNone {
					t.Errorf("%s, %s: %s: none, want an unresolved verdict", shell, s.name, line)
				}
			}
		}
		// Literal code keeps its resolved kind: the floor still denies it
		// for a session no dispatch started.
		v := decideUnder(`ls *(e:'gh pr merge 1':)`, shell, notDispatched(false))
		if v.Verdict != VerdictDeny {
			t.Errorf("%s, not dispatched: ls *(e:'gh pr merge 1':): %s/%s, want deny", shell, v.Verdict, v.Rule)
		}
		// The unresolved operation stays, so a held merge grant doesn't
		// lift it; running gh pr merge directly does.
		every := everyRole(bound(authority.Autonomous, authority.PermissionModeNone, allAuthorities...))
		if v := decideUnder(`ls *(e:'gh pr merge 1':)`, shell, every); v.Verdict != VerdictDeny || v.Rule != RuleUnresolved {
			t.Errorf("%s, bound holding everything: ls *(e:'gh pr merge 1':): %s/%s, want deny/unresolved", shell, v.Verdict, v.Rule)
		}
		if v := decideUnder(`gh pr merge 1`, shell, every); v.Verdict == VerdictDeny {
			t.Errorf("%s, bound holding everything: gh pr merge 1: %s/%s, want the grant to lift it", shell, v.Verdict, v.Rule)
		}
	}
}
