package gate

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/shellops"
)

// unknownNameCases checks each line, in both shells, run in dir: denied as a
// gate-write, or no verdict.
func unknownNameCases(t *testing.T, env PathEnv, dir string, refused bool, lines ...string) {
	t.Helper()
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	for _, shell := range sedWriteShells {
		for _, line := range lines {
			v := decideHookLine(line, shell, dir, env, b)
			switch {
			case refused && (v.Verdict != VerdictDeny || v.Rule != RuleGateWrite):
				t.Errorf("%s: %q in %s: %s/%s (%s), want a deny", shell, line, dir, v.Verdict, v.Rule, v.Reason)
			case !refused && v.Verdict != VerdictNone:
				t.Errorf("%s: %q in %s: %s/%s (%s), want none", shell, line, dir, v.Verdict, v.Rule, v.Reason)
			}
		}
	}
}

func atCheckout(env PathEnv) string {
	return filepath.Join(env.Instance, ".niwa", "worktrees", "repo-x")
}

// A write in a .niwa directory under a name known only at run time is refused,
// however the line comes by the name.
func TestUnknownName(t *testing.T) {
	env, _ := protectFixture(t)
	unknownNameCases(t, env, env.Instance, true,
		`cp x .niwa/$N`,
		`cp x ".niwa/$N"`,
		`cp x "`+env.Instance+`/.niwa/$N"`,
		`cp x "$PWD/.niwa/$N"`,
		`cp x "$HOME/.niwa/$N"`,
		`cp x ~/.niwa/$N`,
		`echo x > .niwa/$N`,
		`rm -f ".niwa/$N"`,
		`mv x .niwa/$N`,
		`echo x | tee ".niwa/$N"`,
		`sed -i s/a/b/ .niwa/$N`,
		`cp x .niwa/$(echo a)`,
		`a=(b); cp x .niwa/${a[0]}`,
		`a=(b); for n in "${a[@]}"; do cp x .niwa/$n; done`,
		`echo a | while read -r n; do cp x .niwa/$n; done`,
		`while IFS= read -r n; do cp x .niwa/$n; done < l`,
		`read n <<< a; cp x .niwa/$n`,
		`printf -v n %s a; cp x .niwa/$n`,
		`echo a | xargs -I{} cp x .niwa/{}`,
		`find d -name '*.json' -exec cp x .niwa/{} \;`,
		`for n in $(ls d); do cp x .niwa/$n; done`,
		`for n in d/*; do cp x ".niwa/${n##*/}"; done`,
		`for n in d/*; do cp x ".niwa/$(basename $n)"; done`,
		`for n in d/a; do cp x .niwa/$(basename $n) && cp x .niwa/${n#d/}; done`,
		`f() { cp x .niwa/$1; }; f "$X"`,
		`f() { local n=$1; cp x .niwa/$n; }; f "$X"`,
		`cd .niwa && rm -f ./$N`,
		`cd .niwa && rm -f "$N"`,
		`cd "$D" && cp x .niwa/$N`,
	)
	unknownNameCases(t, env, filepath.Join(env.Instance, ".niwa"), true,
		`echo x > ./$N`,
		`rm -f "$N"`,
		`rm -f "./$D/a"`,
		`for n in $(ls d); do rm -f "$n"; done`,
	)
}

// In a .claude directory only a name that may be a settings file's counts.
func TestUnknownNameSettings(t *testing.T) {
	env, _ := protectFixture(t)
	unknownNameCases(t, env, env.Instance, true,
		`cp x .claude/$N`,
		`cp x .claude/$N.json`,
		`cp x .claude/settings.$N.json`,
		`cp x ".claude/s$N"`,
		`cd .claude && cp x $N`,
		`for n in $(ls d); do cp x .claude/$n; done`,
	)
	unknownNameCases(t, env, env.Instance, false,
		`cp x .claude/$N.md`,
		`cp x .claude/notes-$N`,
		`cp x .claude/rules/$N`,
		`cp x .claude/skills/$N`,
		`cp x ".claude/skills/$N/SKILL.md"`,
		`for f in a b; do cp x .claude/$f; done`,
		`for f in a b; do cp x .claude/$f.md; done`,
		`f() { local n=$1; cp x .claude/$n; }; f a.md`,
	)
}

// A checkout under .niwa/worktrees is judged as a path of its own, from the
// instance, from the checkout and by its full path.
func TestUnknownNameCheckout(t *testing.T) {
	env, _ := protectFixture(t)
	at := atCheckout(env)
	unknownNameCases(t, env, env.Instance, false,
		`cp x .niwa/worktrees/repo-x/$N`,
		`cp x .niwa/worktrees/repo-x/internal/$N`,
		`cp x ".niwa/worktrees/$W/a.go"`,
		`cp x "`+at+`/internal/$N"`,
		`cp x .niwa/dispatch-briefs/$N`,
	)
	unknownNameCases(t, env, at, false,
		`cp x $N`,
		`rm -f "internal/$N"`,
		`for n in $(ls d); do cp x internal/$n; done`,
	)
	unknownNameCases(t, env, env.Instance, true,
		`cp x .niwa/worktrees/repo-x/.niwa/$N`,
		`cp x .niwa/worktrees/repo-x/.claude/$N`,
		`cp x "`+at+`/.niwa/$N"`,
	)
	unknownNameCases(t, env, at, true,
		`cp x .niwa/$N`,
		`cp x .claude/$N`,
	)
}

// Reads, folders known only at run time and other directories keep their
// answer.
func TestUnknownNameElsewhere(t *testing.T) {
	env, _ := protectFixture(t)
	unknownNameCases(t, env, env.Instance, false,
		`cat .niwa/$N`,
		`cp .niwa/$N out/`,
		`cp x "$D/.niwa/$N"`,
		`cp x "$D/a"`,
		`cp x ~/$N`,
		`cp x out/$N`,
		`cd "$D" && cp x $N`,
		`d=$(mktemp -d); cp x "$d/a"; rm -rf "$d"`,
		`for n in $(ls d); do rm -f "$n"; done`,
	)
	unknownNameCases(t, env, filepath.Join(env.Instance, ".niwa"), false,
		`rm -f "$D/a"`,
		`echo x > "$D"/a.json`,
		`rm -f "$D/sub/$N"`,
	)
}

// A loop that writes more paths than the gate fills in is refused, wherever
// they are.
func TestUnknownNamePastLoopLimit(t *testing.T) {
	env, _ := protectFixture(t)
	loop := func(n int, body string) string {
		var names []string
		for i := range n {
			names = append(names, fmt.Sprintf("n%d.md", i))
		}
		return "for n in " + strings.Join(names, " ") + "; do " + body + "; done"
	}
	unknownNameCases(t, env, env.Instance, false,
		loop(shellops.MaxLoopNames, `cp x .claude/$n`),
	)
	unknownNameCases(t, env, env.Instance, true,
		loop(shellops.MaxLoopNames+1, `cp x out/$n`),
		loop(shellops.MaxLoopNames+1, `cp x .claude/$n`),
	)
}

// The reading gives up on a panic and past its limit, and its reason says what
// to do.
func TestUnknownNameGivesUp(t *testing.T) {
	env, _ := protectFixture(t)
	env.Cwd = env.Instance
	o := Floor().ShellopsOptions()
	o.Cwd = env.Instance
	read := func(limit time.Duration) int {
		n := 0
		for _, op := range UnknownNameWrites(`cp x .niwa/$N`, o, shellops.Classify(`cp x .niwa/$N`, o), env, limit) {
			if op.Reason == ReasonUnknownName {
				n++
			}
		}
		return n
	}
	defer func() { unknownNamesStarted = nil }()
	if n := read(time.Minute); n != 1 {
		t.Fatalf("%d operations, want 1", n)
	}
	unknownNamesStarted = func() { panic("test") }
	if n := read(time.Minute); n != 0 {
		t.Errorf("a panic gave %d operations", n)
	}
	started, end := make(chan bool), make(chan bool)
	unknownNamesStarted = func() { close(started); <-end }
	if n := read(50 * time.Millisecond); n != 0 {
		t.Errorf("work past its limit gave %d operations", n)
	}
	<-started
	close(end)
	unknownNamesStarted = nil
	if n := read(0); n != 0 {
		t.Errorf("no time left gave %d operations", n)
	}
	v := decideHookLine(`cp x .niwa/$N`, "/bin/bash", env.Instance, env, bound(authority.Autonomous, authority.PermissionModeNone))
	if v.LogReason != logText(reasonUnknownName) || !strings.Contains(v.Reason, "write each file name in full") {
		t.Errorf("the reason is %q", v.Reason)
	}
	if len(reasonUnknownName) > MaxReason {
		t.Errorf("the reason is %d bytes, over %d", len(reasonUnknownName), MaxReason)
	}
}

// A loop's variable is known only at run time where its item is a pattern the
// gate can't expand.
func TestUnknownNameInLoop(t *testing.T) {
	env, _ := protectFixture(t)
	unknownNameCases(t, env, env.Instance, true,
		`for n in *.md; do rm -f .niwa/$n*; done`,
		`for n in $D*; do cp x .niwa/$n; done`,
		`cd "$D"; for n in *.json; do cp $n `+env.Instance+`/.claude/$n; done`,
		`cd "$D"; for n in *; do cp $n `+env.Instance+`/.niwa/$n; done`,
	)
	unknownNameCases(t, env, env.Instance, false,
		`for n in *.md; do rm -f out/$n*; done`,
		`for n in *.md; do rm -f .niwa/worktrees/repo-x/$n*; done`,
		`for n in $D*; do cp x .claude/rules/$n; done`,
		`cd "$D"; for n in *.md; do cp $n `+env.Instance+`/.claude/$n; done`,
		`cd "$D"; for n in *.json; do cp $n `+env.Instance+`/.niwa/worktrees/repo-x/$n; done`,
	)
}

// So is one the body writes anew, however it does, and not one it only reads.
func TestUnknownNameRewritten(t *testing.T) {
	env, _ := protectFixture(t)
	loop := func(bodies ...string) (lines []string) {
		for _, b := range bodies {
			lines = append(lines, `for n in a.md b.md; do `+b+`; cp x .claude/$n; done`)
		}
		return lines
	}
	unknownNameCases(t, env, env.Instance, true, loop(
		`read n`,
		`read -r n < l`,
		`command read n`,
		`builtin read n`,
		`printf -v n %s "$X"`,
		`builtin printf -v n %s "$X"`,
		`mapfile n < l`,
		`getopts ab n`,
		`n=$X`,
		`n+=x`,
		`declare n=$X`,
		`m=n; declare $m=$X`,
		`let n=X`,
		`let "n=X"`,
		`((n++))`,
		`: ${n:=$X}`,
		`echo x {n}>l`,
		`eval "read n"`,
		`f() { read n; }; f`,
		`while read n; do echo $n; done < l`,
		`for ((n=0;n<3;n++)); do echo $n; done`,
	)...)
	unknownNameCases(t, env, env.Instance, false, loop(
		`make $n`,
		`m=$n`,
		`m=$X`,
		`read m`,
		`: ${m:=$X}`,
		`set -- $X`,
		`((i++))`,
		`let "i=i+1"`,
		`f() { echo $1; }; f $n`,
		`(cd out && make)`,
		`test -f $n || continue`,
		`while read m; do echo $m; done < l`,
		`for k in 1 2; do echo $k; done`,
	)...)
}
