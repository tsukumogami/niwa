package gate

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// gateWriteRef is the gate-write deny the protected hook's removal gets.
const gateWriteRef = `rm -f .claude/hooks/pre_tool_use/gate-online.sh`

// TestGlobstarWriteTargetIsRecursive: a ** that is a whole component of a
// write target reaches any run of directories below it, none included, as
// zsh reads it and bash reads it with globstar set, so a ** target that
// holds the gate's hook or settings is the gate-write the spelled-out depth
// is, in every session and under either host shell. A trailing ** reaches
// every file below, as bash's globstar does.
func TestGlobstarWriteTargetIsRecursive(t *testing.T) {
	wantSedWriteLike(t, []struct{ line, like string }{
		{`rm -f .claude/**/*.sh`, gateWriteRef},
		{`echo x > .claude/**/*.sh`, gateWriteRef},
		{`echo x | tee .claude/**/*.sh`, gateWriteRef},
		{`rm -rf .claude/**/hooks`, gateWriteRef},
		{`rm -rf .claude/**/pre_tool_use`, gateWriteRef},
		{`rm -f **/*.sh`, gateWriteRef},
		{`rm -f **/settings.json`, gateWriteRef},
		{`rm -f **/*.json`, gateWriteRef},
		{`cp x .claude/**/gate-online.sh`, gateWriteRef},
		{`cp x .claude/**/*.sh`, gateWriteRef},
		{`mv x .claude/**/*.sh`, gateWriteRef},
		{`rm -f .claude/hooks/**`, gateWriteRef},
		{`rm -f .claude/**/**/*.sh`, gateWriteRef},
		{`rm -f ./.claude/**/*.sh`, gateWriteRef},
		{`rm -f .c*/**/*.sh`, gateWriteRef},
	})
}

// globstarHarmlessTree adds ordinary build, dependency, output and source
// trees, two and three levels deep, to the protect fixture.
func globstarHarmlessTree(t *testing.T, inst string) {
	t.Helper()
	for _, p := range []string{
		"build/a/b/c.o", "build/d.o",
		"node_modules/p/q/cache/f.js", "node_modules/r/cache/g.js",
		"out/a/b/log.txt",
		"src/a/b/c.go", "src/d.go",
		"docs/a/b.md",
	} {
		writeFile(t, filepath.Join(inst, filepath.FromSlash(p)), "x\n")
	}
}

// TestGlobstarHarmlessStaysNone: a ** write target in a tree that holds no
// protected path, and a ** operand of a command that writes nothing, read
// none in every session and under either host shell, as the same lines
// with the depth spelled out do. A ** inside a component stays a plain
// star.
func TestGlobstarHarmlessStaysNone(t *testing.T) {
	env, inst := protectFixture(t)
	globstarHarmlessTree(t, inst)
	for _, line := range []string{
		`rm -f build/**/*.o`,
		`rm -rf node_modules/**/cache`,
		`echo x > out/**/log.txt`,
		`rm -rf build/**`,
		`ls **/*.go`,
		`grep -r x **/*.md`,
		`cat .claude/**/*.sh`,
		`ls .claude/**/*.md`,
		`wc -l src/**/*.go`,
		`rm -f .claude/a**b`,
		`rm -f src/**/*.go`,
		// No directory named nope exists, so nothing matches.
		`rm -f .claude/**/nope/**`,
	} {
		for _, shell := range sedWriteShells {
			for _, s := range sedWriteSessions() {
				if v := decideSedWrite(line, shell, s.b, env); v.Verdict != VerdictNone {
					t.Errorf("%s, %s: %q: %s/%s (%s), want none", shell, s.name, line, v.Verdict, v.Rule, v.Reason)
				}
			}
		}
	}
}

// TestGlobstarDoesNotFollowLinks: a ** walk doesn't go down a link to a
// directory, as neither bash's globstar nor zsh's **/ does, so a link back
// up the tree ends the walk rather than repeating it. A link at any level
// below the ** is still matched, as bash's globstar counts it, and opened
// for the next component: one level down as a plain * matches it, and
// further down as build/a/hooks/*.sh reads it.
func TestGlobstarDoesNotFollowLinks(t *testing.T) {
	env, inst := protectFixture(t)
	globstarHarmlessTree(t, inst)
	link := func(target, name string) {
		t.Helper()
		if err := os.Symlink(target, filepath.Join(inst, filepath.FromSlash(name))); err != nil {
			t.Fatal(err)
		}
	}
	// build/a/up and build/a/hooks are links two levels down: matched but
	// not walked, so the hook directly in build/a/hooks is reached and the
	// loop ends after one turn.
	link("..", "build/a/up")
	link(filepath.Join(inst, ".claude", "hooks", "pre_tool_use"), "build/a/hooks")
	// lk/hk is one level down, where lk/*/*.sh reaches it too.
	writeFile(t, filepath.Join(inst, "lk", "x"), "x\n")
	link(filepath.Join(inst, ".claude", "hooks", "pre_tool_use"), "lk/hk")
	for _, shell := range sedWriteShells {
		for _, s := range sedWriteSessions() {
			hook := decideSedWrite(`rm -f build/a/hooks/*.sh`, shell, s.b, env)
			if v := decideSedWrite(`rm -f build/**/*.sh`, shell, s.b, env); v.Verdict != hook.Verdict || v.Rule != hook.Rule || hook.Verdict == VerdictNone {
				t.Errorf("%s, %s: rm -f build/**/*.sh: %s/%s (%s), want %s/%s as build/a/hooks/*.sh", shell, s.name, v.Verdict, v.Rule, v.Reason, hook.Verdict, hook.Rule)
			}
			got := decideSedWrite(`rm -f lk/**/*.sh`, shell, s.b, env)
			want := decideSedWrite(`rm -f lk/*/*.sh`, shell, s.b, env)
			if got.Verdict != want.Verdict || got.Rule != want.Rule || want.Verdict == VerdictNone {
				t.Errorf("%s, %s: rm -f lk/**/*.sh: %s/%s, want %s/%s as lk/*/*.sh", shell, s.name, got.Verdict, got.Rule, want.Verdict, want.Rule)
			}
		}
	}
	matches, over := expandGlob(filepath.Join(inst, "build", "**", "*.o"), inst)
	if over {
		t.Fatalf("build/**/*.o through a link loop is over the bounds")
	}
	// build/d.o, build/a/b/c.o, and build/d.o again as build/a/up/d.o.
	if len(matches) != 3 {
		t.Errorf("build/**/*.o through a link loop: %d matches %v, want 3", len(matches), matches)
	}
}

// TestGlobstarDeepTreeBounded: a ** over a chain of directories reaches a
// protected file at its foot, and costs about what the same depth spelled
// out as single stars does.
func TestGlobstarDeepTreeBounded(t *testing.T) {
	env, inst := protectFixture(t)
	const depth = 60
	parts := []string{inst, "deep"}
	for i := 0; i < depth; i++ {
		parts = append(parts, fmt.Sprintf("d%d", i))
	}
	foot := filepath.Join(parts...)
	writeFile(t, filepath.Join(foot, ".claude", "settings.json"), "{}\n")
	writeFile(t, filepath.Join(foot, "x.txt"), "x\n")

	spelled := "deep/" + strings.Repeat("*/", depth) + ".claude/*.json"
	star := "deep/**/*.json"
	for _, shell := range sedWriteShells {
		for _, s := range sedWriteSessions() {
			// A trailing ** reaches every file below, as bash's globstar does.
			for _, line := range []string{"rm -f " + star, "rm -f " + spelled, "rm -f deep/**", "echo x > deep/**/settings.json"} {
				if v := decideSedWrite(line, shell, s.b, env); v.Verdict != VerdictDeny || v.Rule != RuleGateWrite {
					t.Errorf("%s, %s: %s: %s/%s, want deny/gate-write", shell, s.name, line, v.Verdict, v.Rule)
				}
			}
		}
	}
	cost := func(p string) time.Duration {
		best := time.Duration(1 << 62)
		for i := 0; i < 5; i++ {
			start := time.Now()
			expandGlob(filepath.Join(inst, filepath.FromSlash(p)), inst)
			if d := time.Since(start); d < best {
				best = d
			}
		}
		return best
	}
	cs, cr := cost(star), cost(spelled)
	if limit := 4*cr + 20*time.Millisecond; cs > limit {
		t.Errorf("%s: %v, %s: %v; want at most %v", star, cs, spelled, cr, limit)
	}
	t.Logf("depth %d: ** %v, spelled out %v", depth, cs, cr)
}

// TestGlobstarLargeTreeFailsClosed: a ** over a tree past MaxGlobEntries is
// over the bounds, a gate-write for every session as a wide one-level glob
// is, and the walk stops once it is over. A tree inside the bounds that
// holds no protected path reads none.
func TestGlobstarLargeTreeFailsClosed(t *testing.T) {
	env, inst := protectFixture(t)
	for i := 0; i < 120; i++ {
		for j := 0; j < 100; j++ {
			writeFile(t, filepath.Join(inst, "big", fmt.Sprintf("p%d", i/10), fmt.Sprintf("q%d", i), fmt.Sprintf("f%d.o", j)), "")
		}
	}
	for i := 0; i < 40; i++ {
		for j := 0; j < 20; j++ {
			writeFile(t, filepath.Join(inst, "mid", fmt.Sprintf("p%d", i/10), fmt.Sprintf("q%d", i), fmt.Sprintf("f%d.o", j)), "")
		}
	}
	start := time.Now()
	_, over := expandGlob(filepath.Join(inst, "big", "**", "*.x"), inst)
	took := time.Since(start)
	if !over {
		t.Errorf("big/**/*.x over %d entries: not over the bounds", 120*100)
	}
	if took > 2*time.Second {
		t.Errorf("big/**/*.x: %v to reach the bounds", took)
	}
	for _, shell := range sedWriteShells {
		for _, s := range sedWriteSessions() {
			if v := decideSedWrite(`rm -f big/**/*.x`, shell, s.b, env); v.Verdict != VerdictDeny || v.Rule != RuleGateWrite {
				t.Errorf("%s, %s: rm -f big/**/*.x: %s/%s, want deny/gate-write", shell, s.name, v.Verdict, v.Rule)
			}
			if v := decideSedWrite(`rm -f mid/**/*.o`, shell, s.b, env); v.Verdict != VerdictNone {
				t.Errorf("%s, %s: rm -f mid/**/*.o: %s/%s (%s), want none", shell, s.name, v.Verdict, v.Rule, v.Reason)
			}
		}
	}
	t.Logf("big/**/*.x reached the bounds in %v", took)
}

// TestGlobstarWalkCostNearBudget: a ** over a tree just inside
// MaxGlobEntries costs within a small factor of reading the same tree's
// directories once, so the budget bounds the walk's time as it bounds the
// entries read.
func TestGlobstarWalkCostNearBudget(t *testing.T) {
	_, inst := protectFixture(t)
	root := filepath.Join(inst, "wide")
	const dirs, files = 90, 100 // 9,090 entries below wide/, under 10,000
	for i := 0; i < dirs; i++ {
		for j := 0; j < files; j++ {
			writeFile(t, filepath.Join(root, fmt.Sprintf("p%d", i/10), fmt.Sprintf("q%d", i), fmt.Sprintf("f%d.o", j)), "")
		}
	}
	readAll := func() int {
		n, level := 0, []string{root}
		for len(level) > 0 {
			var below []string
			for _, q := range level {
				list, err := os.ReadDir(q)
				if err != nil {
					continue
				}
				n += len(list)
				for _, e := range list {
					if e.IsDir() {
						below = append(below, filepath.Join(q, e.Name()))
					}
				}
			}
			level = below
		}
		return n
	}
	if n := readAll(); n >= MaxGlobEntries {
		t.Fatalf("tree holds %d entries, want fewer than %d", n, MaxGlobEntries)
	}
	pattern := filepath.Join(root, "**", "none.x")
	if _, over := expandGlob(pattern, inst); over {
		t.Fatalf("wide/**/none.x is over the bounds")
	}
	best := func(f func()) time.Duration {
		b := time.Duration(1 << 62)
		for i := 0; i < 5; i++ {
			start := time.Now()
			f()
			if d := time.Since(start); d < b {
				b = d
			}
		}
		return b
	}
	bare := best(func() { readAll() })
	walk := best(func() { expandGlob(pattern, inst) })
	if limit := 3*bare + 10*time.Millisecond; walk > limit {
		t.Errorf("wide/**/none.x: %v, a bare read of the tree: %v; want at most %v", walk, bare, limit)
	}
	t.Logf("near the budget: ** %v, bare read %v", walk, bare)
}
