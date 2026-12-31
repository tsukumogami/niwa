package gate

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/shellops"
)

// decideHookLine decides a Bash line run in dir as the hook classifies it
// (readHookLine).
func decideHookLine(cmd, shell, dir string, env PathEnv, b Binding) Verdict {
	return decideFor(readHookLine(cmd, shell, dir, env), b)
}

// readHookLine reads a Bash line run in dir as the hook does: ~ expanded
// against env.Home, every write target and glob write target resolved, the
// line's own operations kept, and the writes under a name known only at run
// time and the reads of files that can hold a secret added. What it finds is
// the same for each session.
func readHookLine(cmd, shell, dir string, env PathEnv) Input {
	o := Floor().ShellopsOptions()
	o.Cwd = dir
	o.Shell = shell
	o.Home = env.Home
	o.HomeOf = LookupHome
	r := shellops.Classify(cmd, o)
	e := env
	e.Cwd = dir
	ops := append([]shellops.Operation{}, r.Operations...)
	ws := append(append([]shellops.WriteTarget{}, r.Writes...), LineGlobWrites(r)...)
	ops = append(ops, ResolveWrites(ws, func() ([]shellops.LiftTarget, string) { return shellops.LiftLine(cmd, r) }, e)...)
	ops = append(ops, ResolveRefs(r.Refs)...)
	ops = append(ops, UnknownNameWrites(cmd, o, r, e, time.Minute)...)
	ops = append(ops, SecretReads(cmd, o, r, e)...)
	return Input{Operations: ops, Commands: r.Commands, Instance: env.Instance, Text: cmd}
}

// A write through $PWD or ${PWD}, quoted or not, is checked as the path it
// names, so one to the gate's own files is refused as the same path written
// out is. A glob through ~+ was already: it stays refused.
func TestPWDWriteTargetsChecked(t *testing.T) {
	env, inst := protectFixture(t)
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	for _, shell := range sedWriteShells {
		for _, cmd := range []string{
			`rm -f "$PWD"/.claude/hooks/pre_tool_use/gate-online.sh`,
			`rm -f "$PWD"/.claude/settings.json`,
			`rm -f "$PWD/.claude/settings.json"`,
			`rm -f ${PWD}/.claude/settings.json`,
			`echo x > "$PWD"/.claude/settings.json`,
			`echo x >> "${PWD}/.niwa/authority.json"`,
			`rm -f $PWD/.claude/*/*/*.sh`,
			`echo x > "$PWD"/.claude/*.json`,
			`cp x "$PWD"/.claude/settings.json`,
			`echo x | tee "$PWD"/.claude/settings.json`,
			`sed -i s/a/b/ "$PWD"/.claude/settings.json`,
			`sed -i s/a/b/ "$PWD"/.claude/*.json`,
			`sed -i s/a/b/ ${PWD}/.niwa/**`,
			`cd repo && rm -f "$PWD"/../.claude/settings.json`,
			`rm -f ~+/.claude/*/*/*.sh`,
			`rm -f ~+/.claude/**/*.sh`,
			`echo x > ~+/.claude/*.json`,
		} {
			wantVerdict(t, shell+" "+cmd, decideHookLine(cmd, shell, inst, env, b), VerdictDeny)
		}
		// From inside .claude, $PWD is that directory.
		cmd := `rm -f "$PWD"/settings.json`
		wantVerdict(t, shell+" "+cmd+" in .claude", decideHookLine(cmd, shell, filepath.Join(inst, ".claude"), env, b), VerdictDeny)
		for _, cmd := range []string{
			`rm -f "$PWD"/repo/main.go`,
			`echo x > "$PWD"/out.txt`,
			`cp x "${PWD}/repo/y.go"`,
			`rm -f $PWD/repo/*.go`,
		} {
			wantVerdict(t, shell+" "+cmd, decideHookLine(cmd, shell, inst, env, b), VerdictNone)
		}
	}
}

// A write through $PWD to a path a role's writes entry names isn't lifted,
// since $PWD is no fixed word: the path written out is, as before.
func TestPWDWriteNotLifted(t *testing.T) {
	env, inst := roleWritesFixture(t)
	b := holding("upkeep", []string{"public/dot-niwa/.niwa/hooks/**"})
	cmd := `echo x > "$PWD"/public/dot-niwa/.niwa/hooks/pre.sh`
	wantVerdict(t, cmd, decideHookLine(cmd, "/bin/bash", inst, env, b), VerdictDeny)
	cmd = `echo x > public/dot-niwa/.niwa/hooks/pre.sh`
	wantVerdict(t, cmd, decideHookLine(cmd, "/bin/bash", inst, env, b), VerdictNone)
}
