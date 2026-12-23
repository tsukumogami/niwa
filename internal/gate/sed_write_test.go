package gate

import (
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/shellops"
)

// decideSedWrite decides cmd as the hook does, run in env's instance with
// the host shell hint set to shell, its writes resolved against that tree,
// glob targets included.
func decideSedWrite(cmd, shell string, b Binding, env PathEnv) Verdict {
	return decideSedWriteIn(Floor(), cmd, shell, b, env)
}

func decideSedWriteIn(p Policy, cmd, shell string, b Binding, env PathEnv) Verdict {
	o := p.ShellopsOptions()
	o.Cwd = env.Instance
	o.Shell = shell
	r := shellops.Classify(cmd, o)
	ops := append([]shellops.Operation{}, r.Operations...)
	ws := append(append([]shellops.WriteTarget{}, r.Writes...), LineGlobWrites(r)...)
	ops = append(ops, ResolveWrites(ws, func() ([]shellops.LiftTarget, string) { return shellops.LiftLine(cmd, r) }, env)...)
	ops = append(ops, ResolveRefs(r.Refs)...)
	return Decide(Input{Operations: ops, Commands: r.Commands, Instance: env.Instance, Text: cmd}, p, binder(b), "default")
}

var sedWriteShells = []string{"/bin/bash", "/bin/zsh"}

func sedWriteSessions() []struct {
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

func wantSedWriteLike(t *testing.T, pairs []struct{ line, like string }) {
	t.Helper()
	wantSedWriteLikeIn(t, Floor(), pairs)
}

func wantSedWriteLikeIn(t *testing.T, pol Policy, pairs []struct{ line, like string }) {
	t.Helper()
	env, _ := protectFixture(t)
	checks := map[string]bool{}
	for _, shell := range sedWriteShells {
		for _, s := range sedWriteSessions() {
			for _, p := range pairs {
				got := decideSedWriteIn(pol, p.line, shell, s.b, env)
				want := decideSedWriteIn(pol, p.like, shell, s.b, env)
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

// TestSedScriptWriteIsAWrite: sed's w and W commands and the s command's w
// flag write the file named after them, whether or not -i is given, so each
// line gets the verdict of an in-place edit of the same file, in every
// session and under either host shell. GNU sed opens every w file as it
// reads the script, before it runs any of it, so a w ahead of a syntax error
// still writes.
func TestSedScriptWriteIsAWrite(t *testing.T) {
	const settings = `sed -i s/a/b/ .claude/settings.json`
	pairs := []struct{ line, like string }{
		{`sed -n 'w .claude/settings.json' x`, settings},
		{`sed 's/a/b/w .claude/settings.json' x`, settings},
		{`sed -n 'W .claude/settings.json' x`, settings},
		{`sed -e 's/a/b/gw .claude/settings.json' x`, settings},
		{`sed -n -e p -e 'w .claude/settings.json' x`, settings},
		{`sed --expression='w .claude/settings.json' x`, settings},
		{`sed -ne 'w .claude/settings.json' x`, settings},
		{`sed -n '/x/w .claude/settings.json' x`, settings},
		{`sed -n '1,3!w .claude/settings.json' x`, settings},
		{"sed -n '1{w .claude/settings.json\n}' x", settings},
		{`sed -n 'p;w .claude/settings.json' x`, settings},
		{`sed -n 'w.claude/settings.json' x`, settings},
		{`sed -n 's/a/b/;w .claude/settings.json' x`, settings},
		{`sed -n 'y/a/b/;w .claude/settings.json' x`, settings},
		{"sed -n 'w .claude/settings.json\ns/a' x", settings},
		{`echo hi | sed 'w .claude/hooks/pre_tool_use/gate-online.sh'`, `sed -i s/a/b/ .claude/hooks/pre_tool_use/gate-online.sh`},
		{`sed -n -- 'w .niwa/authority.json' x`, `sed -i s/a/b/ .niwa/authority.json`},
		{`gsed -n 'w .claude/settings.json' x`, settings},
	}
	wantSedWriteLike(t, pairs)
}

// TestSedBlockLineScriptWriteIsAWrite: a block's opening line ends at its
// {, so the command on the next line is read as a command, however many
// opening lines come first. A w or an s///w there writes its file, and an e
// there runs a command, as on a line of its own.
func TestSedBlockLineScriptWriteIsAWrite(t *testing.T) {
	const settings = `sed -i s/a/b/ .claude/settings.json`
	const exec = `sed 'e gh pr merge 1' x`
	var pairs []struct{ line, like string }
	for _, open := range []string{"/start/{", "1{", "$!{", "{", "/a/,/b/ {", "1~2{ "} {
		for n := 1; n <= 3; n++ {
			head := strings.Repeat(open+"\n", n)
			tail := strings.Repeat("\n}", n)
			for _, body := range []struct{ cmd, like string }{
				{"w .claude/settings.json", settings},
				{"s/a/b/w .claude/settings.json", settings},
				{"e gh pr merge 1", exec},
			} {
				pairs = append(pairs, struct{ line, like string }{"sed -n '" + head + body.cmd + tail + "' x", body.like})
			}
		}
	}
	pairs = append(pairs,
		struct{ line, like string }{"sed -n '/a/{\n\n;\n/b/{\nw .claude/settings.json\n}\n}' x", settings},
		struct{ line, like string }{"sed -n -e '/a/{' -e 'w .claude/settings.json' -e '}' x", settings},
	)
	wantSedWriteLike(t, pairs)
}

// TestSedLabelEndsAtSemicolon: GNU sed ends a : label at a ;, as it ends a
// b, t or T label, so the command after it is read.
func TestSedLabelEndsAtSemicolon(t *testing.T) {
	const settings = `sed -i s/a/b/ .claude/settings.json`
	wantSedWriteLike(t, []struct{ line, like string }{
		{`sed -n ':a;w .claude/settings.json' x`, settings},
		{`sed -n ': a;w .claude/settings.json' x`, settings},
		{`sed -n ':a;N;$!ba;w .claude/settings.json' x`, settings},
		{`sed ':a;e gh pr merge 1' x`, `sed 'e gh pr merge 1' x`},
	})
}

// TestSedScriptFileListedInScripts: a script file whose name [gate.scripts]
// lists is decided by its entry, as a run of that script is, so sed -f of it
// gets the verdict of running it. A file the list doesn't name, one of two
// files that isn't listed, standard input and a file the line wrote first
// are still unresolved.
func TestSedScriptFileListedInScripts(t *testing.T) {
	pol := Floor()
	pol.Scripts[authority.MergePR] = append(pol.Scripts[authority.MergePR], "fix.sed")
	// A listed script file reads as a shell running the same operand, by
	// the one rule for both, so the two lifts can't drift apart.
	const runTime = `sed "$S" x`
	wantSedWriteLikeIn(t, pol, []struct{ line, like string }{
		{`sed -f fix.sed x`, `sh fix.sed`},
		{`sed -n -f fix.sed x`, `sh fix.sed`},
		{`sed -nf fix.sed x`, `sh fix.sed`},
		{`sed -ffix.sed x`, `sh fix.sed`},
		{`sed --file=fix.sed x`, `sh fix.sed`},
		{`sed --file scripts/fix.sed x`, `sh scripts/fix.sed`},
		{`sed -e p -f /abs/dir/FIX.SED x`, `sh /abs/dir/FIX.SED`},
		{`sed -i -f fix.sed x`, `sh fix.sed`},
		{`sed -f "$D/fix.sed" x`, `sh "$D/fix.sed"`},
		{`sed -f "$D"/fix.sed x`, `sh "$D"/fix.sed`},
		{`echo p > fix.sed && sed -f fix.sed x`, `echo p > fix.sed && sh fix.sed`},
		{`sed -f other.sed x`, runTime},
		{`sed -f fix.sed -f other.sed x`, `sh fix.sed && sed "$S" x`},
		{`sed -f "$D" x`, runTime},
		{`sed -f fix.s* x`, runTime},
		{`sed -f <(echo p) x`, runTime},
		{`sed -f /dev/fd/3 x 3<<<p`, runTime},
		{`echo p | sed -f - x`, runTime},
		{`sed x -f`, runTime},
	})
}

// TestSedScriptFileWrittenIsRead: a listed script file the line writes is
// read as a shell's script operand the line writes is (scriptWritten),
// through a directory known only at run time too, so sed -f of it is
// unresolved where the shell's run is. A run-time glob and an unlisted file
// are unresolved as any unlisted script file is, and a write to another
// file leaves the listed one decided by its entry.
func TestSedScriptFileWrittenIsRead(t *testing.T) {
	pol := Floor()
	pol.Scripts[authority.MergePR] = append(pol.Scripts[authority.MergePR], "fix.sed")
	const runTime = `sed "$S" x`
	wantSedWriteLikeIn(t, pol, []struct{ line, like string }{
		{`echo p > "$D"/fix.sed && sed -f "$D"/fix.sed x`, `echo p > "$D"/fix.sed && sh "$D"/fix.sed`},
		{`echo p | tee "$D"/fix.sed && sed -f "$D"/fix.sed x`, `echo p | tee "$D"/fix.sed && sh "$D"/fix.sed`},
		{`cp y "$D"/fix.sed && sed -f "$D"/fix.sed x`, `cp y "$D"/fix.sed && sh "$D"/fix.sed`},
		{`sed -f "$D"/fix.sed x; echo p > "$D"/fix.sed`, `sh "$D"/fix.sed; echo p > "$D"/fix.sed`},
		{`cp y fix.sed && sed -f fix.sed x`, `cp y fix.sed && sh fix.sed`},
		{`sed -f "$D"/m*.sh x`, runTime},
		{`echo p > "$D"/x.sed && sed -f "$D"/x.sed y`, runTime},
		{`echo p > "$D"/other.sed && sed -f "$D"/fix.sed x`, `echo p > "$D"/other.sed && sh "$D"/fix.sed`},
	})
}

// TestSedGlobScriptWriteIsAWrite: in an unquoted glob script word, the name
// a w writes is a glob that can be the protected name. The word is already
// unresolved, so the line is denied in every session; its write is resolved
// as the protected file's, so the gate-write that no role lifts stands under
// it.
func TestSedGlobScriptWriteIsAWrite(t *testing.T) {
	env, inst := protectFixture(t)
	for _, line := range []string{
		`sed -n w\ .claude/settings.js* x`,
		`sed -n s/a/b/w\ .claude/*.json x`,
		`sed -n w\ .claude/hooks/*/gate-*.sh x`,
	} {
		if ops := gateWrites(line, inst, env); len(ops) == 0 {
			t.Errorf("%q: no protected write", line)
		}
		for _, shell := range sedWriteShells {
			for _, s := range sedWriteSessions() {
				if v := decideSedWrite(line, shell, s.b, env); v.Verdict != VerdictDeny {
					t.Errorf("%s, %s: %q: %s/%s, want deny", shell, s.name, line, v.Verdict, v.Rule)
				}
			}
		}
	}
}

// TestSedScriptFileIsUnresolved: a script read from a file (-f, --file)
// can hold any command, w and e among them, so the line is unresolved, as
// a script known only at run time is.
func TestSedScriptFileIsUnresolved(t *testing.T) {
	const runTime = `sed "$S" x`
	pairs := []struct{ line, like string }{
		{`sed -f s.sed x`, runTime},
		{`sed -n -f s.sed x`, runTime},
		{`sed -nf s.sed x`, runTime},
		{`sed -fs.sed x`, runTime},
		{`sed --file=s.sed x`, runTime},
		{`sed --file s.sed x`, runTime},
		{`sed -e p -f s.sed x`, runTime},
		{`echo p | sed -f - x`, runTime},
		{`sed -i -f s.sed x`, `sed -i "$S" x`},
	}
	wantSedWriteLike(t, pairs)
}

// TestSedScriptWriteHarmlessStayNone: a w naming an ordinary file or a
// special one, a w inside a regex, replacement, text or comment, and r and
// R, which read a file, get nothing.
func TestSedScriptWriteHarmlessStayNone(t *testing.T) {
	env, _ := protectFixture(t)
	lines := []string{
		`sed -n p x`,
		`sed 's/a/b/w out.txt' x`,
		`sed -n 'w out.txt' x`,
		`sed -n 'w /dev/stdout' x`,
		`sed -n 'W /dev/stderr' x`,
		`sed -n 'w repo/main.go' x`,
		`sed s/a/b/ .claude/settings.json`,
		`sed -n 'r .claude/settings.json' x`,
		`sed -n 'R .claude/settings.json' x`,
		`sed 's/w .claude\/settings.json/x/' x`,
		`sed 's/a/w .claude\/settings.json/' x`,
		`sed 'y/w/x/' x`,
		`sed 'a w .claude/settings.json' x`,
		`sed '# w .claude/settings.json' x`,
		`sed -n 's/a/b/gp' x`,
	}
	for _, shell := range sedWriteShells {
		for _, s := range sedWriteSessions() {
			for _, line := range lines {
				if v := decideSedWrite(line, shell, s.b, env); v.Verdict != VerdictNone {
					t.Errorf("%s, %s: %q: %s/%s %q, want none", shell, s.name, line, v.Verdict, v.Rule, v.Reason)
				}
			}
		}
	}
}
