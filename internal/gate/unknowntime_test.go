package gate

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/shellops"
)

// withoutNames makes UnknownNameWrites give up on every line, with no panic,
// until the test ends.
func withoutNames(t *testing.T) {
	t.Helper()
	unknownNamesStarted = runtime.Goexit
	t.Cleanup(func() { unknownNamesStarted = nil })
}

// When the reading of a line's unknown names gives no answer, a line that
// names a protected folder is refused, whatever writes there.
func TestNamesUnread(t *testing.T) {
	env, _ := protectFixture(t)
	withoutNames(t)
	unknownNameCases(t, env, env.Instance, true,
		`echo x > .niwa/$N`,
		`echo x >> ".niwa/$N"`,
		`cp x .niwa/$N`,
		`mv x .niwa/$N`,
		`rm -f ".niwa/$N"`,
		`echo x | tee ".niwa/$N"`,
		`sed -i s/a/b/ .niwa/$N`,
		`for n in $(ls d); do cp x .niwa/$n; done`,
		`echo a | xargs -I{} cp x .niwa/{}`,
		`find d -name '*.json' -exec cp x .niwa/{} \;`,
		`ls d | parallel cp x .niwa/{}`,
		`awk 1 x > .niwa/$N`,
		`cp x "$HOME/.niwa/$N"`,
		`cp x ~/.niwa/$N`,
		`cp x .NIWA/$N`,
		`cp x .ni"w"a/$N`,
		`cd .niwa && rm -f "$N"`,
		`cp x .niwa/worktrees/../$N`,
		`cp x .niwa/worktrees/repo-x/.niwa/$N`,
		`cp x .niwa/worktrees/repo-x/.claude/$N`,
		`cp x .claude/$N`,
		`cp x .claude/$N.json`,
		`cp x .claude/s$N`,
		"cp x .claude/`echo a`",
		`cp x .claude/$(echo a)`,
		`cp x .claude/{a,b}$N`,
		`cp x .claude/rules/../$N`,
		`cd .claude && cp x $N`,
		`ls d | xargs -I% cp x .claude/%`,
		`ls d | xargs -I N cp x .claude/N`,
		`cat .niwa/a > $N`,
		`cat .niwa/a > /dev/nullx$N`,
		`cat .niwa/a >&2$N`,
		`N=a; cat .niwa/$N`,
		`cat .niwa/$(ls d)`,
		`f() { cat .niwa/a; }; f`,
		`make test && cat .niwa/a`,
	)
	unknownNameCases(t, env, filepath.Join(env.Instance, ".niwa"), true, `rm -f "$N"`, `echo x > ./$N`)
	unknownNameCases(t, env, filepath.Join(env.Instance, ".claude"), true, `cp x $N`)
}

// Lines that only read, a checkout's own files and every other folder keep
// the first answer.
func TestNamesUnreadElsewhere(t *testing.T) {
	env, _ := protectFixture(t)
	withoutNames(t)
	at := atCheckout(env)
	rules := filepath.Join(env.Instance, ".claude", "rules")
	for _, d := range []string{at, rules} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	unknownNameCases(t, env, env.Instance, false,
		`cat .niwa/a`,
		`cat ".niwa/$N" 2>/dev/null | head -5`,
		`ls -la .niwa .claude 2>&1`,
		`cd .niwa && grep -rn "$N" . | wc -l`,
		`jq .hooks .claude/settings.json`,
		`cp x out/$N`,
		`cp x $N`,
		`rm -rf "$D"/*`,
		`cp x .niwa/worktrees/repo-x/src/$N`,
		`cp x .niwa/dispatch-briefs/$N`,
		`cd .niwa/worktrees/repo-x && make && cp x $N`,
		`cp x .claude/skills/$N`,
		`cp x .claude/$N.md`,
		`ls d | xargs -I{} cp x .claude/rules/{}`,
		`cp x a.niwa/$N`,
		`cp x .niwa.prev/$N`,
	)
	unknownNameCases(t, env, at, false, `cp x $N`, `make test`, `for n in $(ls d); do rm -f "src/$n"; done`)
	unknownNameCases(t, env, rules, false, `cp x $N`)
	unknownNameCases(t, env, filepath.Join(env.Instance, ".niwa"), false, `cat "$N"`)
}

// When the reading panics, at its start or part way, a line that may have a
// name known only at run time is refused, wherever it writes, and any other
// passes. A line that names a protected folder keeps its own refusal.
func TestNamesFailed(t *testing.T) {
	env, _ := protectFixture(t)
	env.Cwd = env.Instance
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	t.Cleanup(func() { unknownNamesStarted = nil })
	for _, shell := range sedWriteShells {
		o := Floor().ShellopsOptions()
		o.Cwd, o.Shell, o.Home, o.HomeOf = env.Instance, shell, env.Home, LookupHome
		for _, tc := range []struct{ line, reason string }{
			{`cp x out/$N`, reasonLineFailed},
			{`cp x $N`, reasonLineFailed},
			{`a=.ni b=wa; cp x "$a$b/$N"`, reasonLineFailed},
			{`cd "$D" && cp x "$N"`, reasonLineFailed},
			{"cp x out/`date`", reasonLineFailed},
			{`for n in *.md; do rm -f out/$n; done`, reasonLineFailed},
			{`echo a | xargs rm -f`, reasonLineFailed},
			{`echo a | x"ar"gs rm -f`, reasonLineFailed},
			{`ls d | parallel rm -f`, reasonLineFailed},
			{`fd . d -x rm -f`, reasonLineFailed},
			{`find d -name x -exec rm -f {} +`, reasonLineFailed},
			{"echo a | xar\\\ngs rm -f", reasonLineFailed},
			{"ls d | paral\\\nlel rm -f", reasonLineFailed},
			{"f\\\nd . d -x rm -f", reasonLineFailed},
			{`eval "x((" ; cp x out/$N`, reasonLineFailed},
			{`cp x .niwa/$N`, reasonNamesUnread},
			{`cp x out/a`, ""},
			{`rm -rf build && make test`, ""},
			{`f() { cp x out/a; }; f`, ""},
			{`for d in a b; do make -C out; done`, ""},
			{"echo a | c\\\nat", ""},
			{"make te\\\nst", ""},
			{`eval "x((" ; cp x out/a`, ""},
			{`cat out/$N`, ""},
			{`ls *.md | head -5`, ""},
		} {
			for _, at := range []string{"start", "part way"} {
				line, opts := tc.line, o
				unknownNamesStarted = func() { panic("planted") }
				if at == "part way" {
					unknownNamesStarted = nil
					line += `; ls ~planted`
					opts.HomeOf = func(string) (string, bool) { panic("planted") }
				}
				res := ClassifyLine(line, o)
				ops := UnknownNameWrites(line, opts, res, env, time.Minute)
				if tc.reason == "" {
					if len(ops) != 0 {
						t.Errorf("%s, %s: %q: %v, want none", shell, at, line, ops)
					}
					continue
				}
				v := Decide(Input{Operations: ops, Commands: res.Commands, Instance: env.Instance, Text: line}, Floor(), binder(b), "default")
				if len(ops) != 1 || v.Verdict != VerdictDeny || v.Reason != tc.reason {
					t.Errorf("%s, %s: %q: %v, %s (%s), want a deny (%s)", shell, at, line, ops, v.Verdict, v.Reason, tc.reason)
				}
			}
		}
		// A text inside the line that doesn't parse is no panic.
		unknownNamesStarted = nil
		const inner = `eval "x((" ; cp x out/$N`
		if ops := UnknownNameWrites(inner, o, ClassifyLine(inner, o), env, time.Minute); len(ops) != 0 {
			t.Errorf("%s: %q: %v, want none", shell, inner, ops)
		}
	}
}

// It holds however the reading fails to answer: no time left at the start,
// time running out, a panic, and a limit only that reading reaches. The part
// that reads the folder passes as a command of its own.
func TestNamesUnreadCauses(t *testing.T) {
	env, _ := protectFixture(t)
	env.Cwd = env.Instance
	o := Floor().ShellopsOptions()
	o.Cwd = env.Instance
	t.Cleanup(func() { unknownNamesStarted = nil })
	read := func(line string, limit time.Duration) string {
		var reasons []string
		for _, op := range UnknownNameWrites(line, o, shellops.Classify(line, o), env, limit) {
			reasons = append(reasons, op.Reason)
		}
		return strings.Join(reasons, " ")
	}
	const line, own = `make test && cat .niwa/a`, `cat .niwa/a`
	check := func(what string, limit time.Duration) {
		t.Helper()
		if got := read(line, limit); got != ReasonNamesUnread {
			t.Errorf("%s: %q, want %q", what, got, ReasonNamesUnread)
		}
		if got := read(`make test && cat out/a`, limit); got != "" {
			t.Errorf("%s: %q for another folder", what, got)
		}
	}
	check("no time left", 0)
	check("time gone already", -time.Second)
	started, end := make(chan bool, 2), make(chan bool)
	unknownNamesStarted = func() { started <- true; <-end }
	check("time running out", 20*time.Millisecond)
	<-started
	<-started
	close(end)
	unknownNamesStarted = func() { panic("test") }
	check("a panic", time.Minute)
	unknownNamesStarted = nil
	if got := read(line, time.Minute) + read(own, time.Minute); got != "" {
		t.Errorf("%q with time to spare", got)
	}
	limit := shellops.Result{Operations: []shellops.Operation{{Kind: shellops.Unresolved, Reason: shellops.ReasonLimit}}}
	if !gaveUp(limit, shellops.Result{}) || gaveUp(limit, limit) || gaveUp(shellops.Result{}, shellops.Result{}) {
		t.Error("a limit only the longer reading reaches is an answer it doesn't have, and no other")
	}
	if len(reasonNamesUnread) > MaxReason {
		t.Errorf("the reason is %d bytes, over %d", len(reasonNamesUnread), MaxReason)
	}
}
