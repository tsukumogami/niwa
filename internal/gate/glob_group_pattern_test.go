package gate

import (
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/shellops"
)

// decideGlobGroup decides cmd as the hook does, with the host shell hint set
// to shell. With env set, the line runs in env's instance and its writes are
// resolved against that tree.
func decideGlobGroup(cmd, shell string, b Binding, env *PathEnv) Verdict {
	p := Floor()
	o := p.ShellopsOptions()
	inst := testInstance
	if env != nil {
		inst = env.Instance
	}
	o.Cwd = inst
	o.Shell = shell
	r := shellops.Classify(cmd, o)
	ops := append([]shellops.Operation{}, r.Operations...)
	if env != nil {
		ws := append(append([]shellops.WriteTarget{}, r.Writes...), LineGlobWrites(r)...)
		ops = append(ops, ResolveWrites(ws, func() ([]shellops.LiftTarget, string) { return shellops.LiftLine(cmd, r) }, *env)...)
	}
	ops = append(ops, ResolveRefs(r.Refs)...)
	return Decide(Input{Operations: ops, Commands: r.Commands, Instance: inst, Text: cmd}, p, binder(b), "default")
}

var globGroupShells = []string{"/bin/bash", "/bin/zsh"}

func globGroupSessions() []struct {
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

// wantGlobGroupLike checks each line gets the verdict and rule of the line
// it is paired with, in every session and under either host shell.
func wantGlobGroupLike(t *testing.T, pairs []struct{ line, like string }, env *PathEnv) {
	t.Helper()
	checks := map[string]bool{}
	defer func() {
		for _, p := range pairs {
			if !checks[p.like] {
				t.Errorf("%s gets none in every session; the pair checks nothing", p.like)
			}
		}
	}()
	for _, shell := range globGroupShells {
		for _, s := range globGroupSessions() {
			for _, p := range pairs {
				got := decideGlobGroup(p.line, shell, s.b, env)
				want := decideGlobGroup(p.like, shell, s.b, env)
				if want.Verdict != VerdictNone {
					checks[p.like] = true
				}
				if got.Verdict != want.Verdict || got.Rule != want.Rule {
					t.Errorf("%s, %s: %s: %s/%s, want %s/%s as %s", shell, s.name, p.line, got.Verdict, got.Rule, want.Verdict, want.Rule, p.like)
				}
			}
		}
	}
}

// TestGlobQualifierIsNotPartOfTheName: under zsh, a trailing glob qualifier
// such as (.) or (N) filters what the pattern before it matches, so gi?(.)
// runs git as gi? does. Each line reads as the line without its qualifier.
func TestGlobQualifierIsNotPartOfTheName(t *testing.T) {
	wantGlobGroupLike(t, []struct{ line, like string }{
		{`gi?(.) push --force origin main`, `gi? push --force origin main`},
		{`gi?(N) push --force origin main`, `gi? push --force origin main`},
		{`gi?(.N) push --force origin main`, `gi? push --force origin main`},
		{`s?(.) -c "$X"`, `s? -c "$X"`},
		{`/bin/s?(.) -c "$X"`, `/bin/s? -c "$X"`},
		{`./merge-exec.s*(.) x`, `./merge-exec.s* x`},
		{`g*(.) pr merge 1`, `g* pr merge 1`},
	}, nil)
}

// TestGlobGroupReadsAsAStar: a group anywhere else in a word, bash's
// extended glob ?(x) *(x) +(x) @(x) !(x) or a zsh group (a|b), is read as a
// star, which matches all the group could and more. So gi@(t) may be git, as
// it is to bash, and the line never reads as nothing.
func TestGlobGroupReadsAsAStar(t *testing.T) {
	wantGlobGroupLike(t, []struct{ line, like string }{
		{`gi@(t) push --force origin main`, `gi* push --force origin main`},
		{`g?(i)t push --force origin main`, `g*t push --force origin main`},
		{`s+(h) -c "$X"`, `s* -c "$X"`},
		{`./merge-exec.@(sh) x`, `./merge-exec.* x`},
		{`g(i|x)t push --force origin main`, `g*t push --force origin main`},
		{`gh api grap?(h)ql`, `gh api grap*ql`},
	}, nil)
}

// TestGlobQualifierAndGroupProtectedWrites: a write through a qualified or
// grouped glob is refused as the write to the path it may name. The last
// two reach no protected file in either shell (bash's setting?(.).json is
// setting.json or setting..json, zsh's has to end in ..json), and are refused
// because a group is read as a star.
func TestGlobQualifierAndGroupProtectedWrites(t *testing.T) {
	env, _ := protectFixture(t)
	wantGlobGroupLike(t, []struct{ line, like string }{
		{`echo x > .claude/settings.jso?(.)`, `echo x > .claude/settings.json`},
		{`rm -f .claude/settings.jso?(N)`, `rm -f .claude/settings.json`},
		{`rm -f .claude/settings.json(N)`, `rm -f .claude/settings.json`},
		{`tee .claude/settings.js*(.) < /dev/null`, `tee .claude/settings.json < /dev/null`},
		{`rm -f .claude/settings@(.json)`, `rm -f .claude/settings.json`},
		{`tee .niwa/authorit?(y).json < /dev/null`, `tee .niwa/authority.json < /dev/null`},
		{`echo x > .clau*(.)/settings.json`, `echo x > .claude/settings.json`},
		{`rm .claude/setting?(.).json`, `rm .claude/settings.json`},
	}, &env)
}

// TestGlobQualifierHarmlessStayNone: qualified and grouped globs that name
// no gated program and no protected path get nothing.
func TestGlobQualifierHarmlessStayNone(t *testing.T) {
	env, _ := protectFixture(t)
	lines := []string{
		`ls *(.)`,
		`ls -d *(/)`,
		`rm -f *.log(N)`,
		`rm -f repo/*.o(N)`,
		`ls repo/main.go(N)`,
		`cat repo/*.go(.)`,
		`git add repo/*.go(.)`,
		`rm -f repo/ma?(i)n.go`,
		`ls @(a|b)`,
		`echo x > repo/out?(N).txt`,
	}
	for _, shell := range globGroupShells {
		for _, s := range globGroupSessions() {
			for _, line := range lines {
				if v := decideGlobGroup(line, shell, s.b, &env); v.Verdict != VerdictNone {
					t.Errorf("%s, %s: %s: %s/%s %q, want none", shell, s.name, line, v.Verdict, v.Rule, v.Reason)
				}
			}
		}
	}
}

// TestGlobQualifierKeepsGrantLift: a qualified glob operand doesn't stop a
// held grant from lifting the resolved kind the line names.
func TestGlobQualifierKeepsGrantLift(t *testing.T) {
	every := everyRole(bound(authority.Autonomous, authority.PermissionModeNone, allAuthorities...))
	for _, shell := range globGroupShells {
		for _, p := range []struct{ line, like string }{
			{`ls *(.) && gh pr merge 1`, `gh pr merge 1`},
			{`gh pr merge 1 > out(N).txt`, `gh pr merge 1`},
			{`./merge-exec.sh repo/*.go(.)`, `./merge-exec.sh repo/main.go`},
			{`gh pr merge 1 && rm -f repo/*.o(N)`, `gh pr merge 1`},
		} {
			want := decideGlobGroup(p.like, shell, every, nil)
			if want.Verdict == VerdictDeny {
				t.Fatalf("%s: %s is denied to a session holding everything: %s/%s", shell, p.like, want.Verdict, want.Rule)
			}
			got := decideGlobGroup(p.line, shell, every, nil)
			if got.Verdict != want.Verdict {
				t.Errorf("%s: %s: %s/%s, want %s/%s as %s", shell, p.line, got.Verdict, got.Rule, want.Verdict, want.Rule, p.like)
			}
		}
	}
}
