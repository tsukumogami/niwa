package gate

import (
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/shellops"
)

// decideInPlace decides cmd as the hook does, with the host shell hint set
// to shell. With env set, the line runs in env's instance and its writes are
// resolved against that tree, glob targets included.
func decideInPlace(cmd, shell string, b Binding, env *PathEnv) Verdict {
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

var inPlaceShells = []string{"/bin/bash", "/bin/zsh"}

func inPlaceSessions() []struct {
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

// TestInPlaceEditGlobOperandIsAWrite: an in-place editor writes every file
// its glob operand expands to, so each line gets the verdict of the same
// edit naming the protected file, in every session and under either host
// shell.
func TestInPlaceEditGlobOperandIsAWrite(t *testing.T) {
	env, _ := protectFixture(t)
	pairs := []struct{ line, like string }{
		{`sed -i s/a/b/ .claude/settings.js*`, `sed -i s/a/b/ .claude/settings.json`},
		{`sed -i.bak s/a/b/ .claude/settings.js?n`, `sed -i.bak s/a/b/ .claude/settings.json`},
		{`sed -i -e s/a/b/ .claude/*.json`, `sed -i -e s/a/b/ .claude/settings.json`},
		{`sed --in-place -e s/a/b/ .claude/settings.js*`, `sed --in-place -e s/a/b/ .claude/settings.json`},
		{`sed -ni -e p .claude/settings.js*`, `sed -ni -e p .claude/settings.json`},
		{`sed -i -- s/a/b/ .claude/settings.js*`, `sed -i -- s/a/b/ .claude/settings.json`},
		{`gsed -i s/a/b/ .niwa/authorit*.json`, `gsed -i s/a/b/ .niwa/authority.json`},
		{`sed -i s/a/b/ .claude/hooks/*/gate-*.sh`, `sed -i s/a/b/ .claude/hooks/pre_tool_use/gate-online.sh`},
		// BSD sed's -I edits in place too.
		{`sed -I '' s/a/b/ .claude/settings.js*`, `sed -i '' s/a/b/ .claude/settings.json`},
		{`sed -I.bak s/a/b/ .claude/settings.js*`, `sed -i.bak s/a/b/ .claude/settings.json`},
		{`sed -I s/a/b/ .claude/settings.json`, `sed -i s/a/b/ .claude/settings.json`},
		{`perl -pi -e s/a/b/ .claude/settings.js*`, `perl -pi -e s/a/b/ .claude/settings.json`},
		{`perl -i -pe s/a/b/ .claude/hooks/pre_tool_use/*.sh`, `perl -i -pe s/a/b/ .claude/hooks/pre_tool_use/gate-online.sh`},
		{`perl -i.bak -pe s/a/b/ .niwa/*.json`, `perl -i.bak -pe s/a/b/ .niwa/authority.json`},
		{`ruby -pi -e 1 .claude/settings.js*`, `ruby -pi -e 1 .claude/settings.json`},
		{`gawk -i inplace 1 .claude/settings.js*`, `gawk -i inplace 1 .claude/settings.json`},
		{`gofmt -w .claude/hooks/pre_tool_use/*.sh`, `gofmt -w .claude/hooks/pre_tool_use/gate-online.sh`},
	}
	checks := map[string]bool{}
	for _, shell := range inPlaceShells {
		for _, s := range inPlaceSessions() {
			for _, p := range pairs {
				got := decideInPlace(p.line, shell, s.b, &env)
				want := decideInPlace(p.like, shell, s.b, &env)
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

// TestInPlaceEditHarmlessStayNone: an in-place edit of ordinary files, and a
// read of protected ones, get nothing.
func TestInPlaceEditHarmlessStayNone(t *testing.T) {
	env, _ := protectFixture(t)
	lines := []string{
		`sed -i s/a/b/ repo/*.go`,
		`sed -i.bak -e s/a/b/ repo/ma?n.go`,
		`sed -I '' s/a/b/ repo/*.go`,
		`sed s/a/b/ .claude/settings.js*`,
		`sed -n p .claude/*.json`,
		`perl -pi -e s/a/b/ repo/*.go`,
		`perl -ne print .claude/settings.js*`,
		`ruby -pi -e 1 repo/*.go`,
		`gawk -i inplace 1 repo/*.go`,
		`gawk 1 .claude/settings.js*`,
		`gofmt -w repo/*.go`,
		`gofmt -l .claude/hooks/pre_tool_use/*.sh`,
	}
	for _, shell := range inPlaceShells {
		for _, s := range inPlaceSessions() {
			for _, line := range lines {
				if v := decideInPlace(line, shell, s.b, &env); v.Verdict != VerdictNone {
					t.Errorf("%s, %s: %s: %s/%s %q, want none", shell, s.name, line, v.Verdict, v.Rule, v.Reason)
				}
			}
		}
	}
}

// TestInPlaceEditKeepsGrantLift: an in-place edit of ordinary files doesn't
// stop a held grant from lifting the resolved kind the line names.
func TestInPlaceEditKeepsGrantLift(t *testing.T) {
	env, _ := protectFixture(t)
	every := everyRole(bound(authority.Autonomous, authority.PermissionModeNone, allAuthorities...))
	for _, shell := range inPlaceShells {
		for _, p := range []struct{ line, like string }{
			{`sed -i s/a/b/ repo/*.go && gh pr merge 1`, `gh pr merge 1`},
			{`gh pr merge 1 && perl -pi -e s/a/b/ repo/*.go`, `gh pr merge 1`},
		} {
			want := decideInPlace(p.like, shell, every, &env)
			if want.Verdict == VerdictDeny {
				t.Fatalf("%s: %s is denied to a session holding everything: %s/%s", shell, p.like, want.Verdict, want.Rule)
			}
			if got := decideInPlace(p.line, shell, every, &env); got.Verdict != want.Verdict {
				t.Errorf("%s: %s: %s/%s, want %s/%s as %s", shell, p.line, got.Verdict, got.Rule, want.Verdict, want.Rule, p.like)
			}
		}
	}
}
