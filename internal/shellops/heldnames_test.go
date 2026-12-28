package shellops

import (
	"maps"
	"math/rand"
	"strconv"
	"strings"
	"testing"
)

// TestDropHeldMatchesAFullClimb: dropHeld, which stops early, leaves every
// scope holding what a climb through all the scopes around it leaves. The
// sequences are random and also change scopes that others were copied from.
func TestDropHeldMatchesAFullClimb(t *testing.T) {
	type node struct {
		sc   *scope
		held map[string]bool // what a full climb leaves
		up   *node
	}
	names := []string{"a", "b", "c"}
	drops := 0
	for seed := int64(0); seed < 3000; seed++ {
		r := rand.New(rand.NewSource(seed))
		nodes := []*node{{sc: newScope("/w"), held: map[string]bool{}}}
		for op := 0; op < 60; op++ {
			// Mostly the newest scopes, as a walk does, and any at times.
			n := nodes[len(nodes)-1-min(r.Intn(3), len(nodes)-1)]
			if r.Intn(4) == 0 {
				n = nodes[r.Intn(len(nodes))]
			}
			name := names[r.Intn(len(names))]
			switch r.Intn(10) {
			case 0, 1, 2:
				nodes = append(nodes, &node{sc: n.sc.clone(), held: maps.Clone(n.held), up: n})
			case 3:
				kind := []func() *scope{n.sc.childScope, n.sc.remoteScope, n.sc.spent}[r.Intn(3)]
				nodes = append(nodes, &node{sc: kind(), held: map[string]bool{}, up: n})
			case 4, 5:
				n.sc.keepUnknown(name)
				n.held[name] = true
			case 6:
				n.sc.dropVar(name)
				delete(n.held, name)
			default:
				if r.Intn(6) == 0 {
					name = ""
				}
				n.sc.dropHeld(name)
				drops++
				for p := n; p != nil; p = p.up {
					if name == "" {
						clear(p.held)
					}
					delete(p.held, name)
				}
			}
			for i, n := range nodes {
				for _, name := range names {
					if n.sc.held[name] != n.held[name] {
						t.Fatalf("seed %d, step %d: scope %d holds %s: %v, a full climb leaves %v", seed, op, i, name, n.sc.held[name], n.held[name])
					}
				}
			}
		}
	}
	if drops == 0 {
		t.Error("no sequence dropped a name")
	}
}

// TestDropHeldStopsWhereNoScopeHoldsTheName: over random lines, wherever the
// walk stops dropping a name early, neither that scope nor one around it
// holds the name. The lines take names and write them again in subshells,
// groups, functions and their calls, eval, conditions, substitutions, traps,
// background commands and pipelines, with local, export, read and unset.
func TestDropHeldStopsWhereNoScopeHoldsTheName(t *testing.T) {
	stops, held, line := 0, 0, ""
	onDropHeld = func(p *scope, name string, stop bool) {
		if !stop {
			if len(p.held) > 0 {
				held++
			}
			return
		}
		stops++
		for q := p; q != nil; q = q.up {
			if q.held[name] || name == "" && len(q.held) > 0 {
				t.Fatalf("%q: stopped for %q below a scope that holds %v", line, name, q.held)
			}
		}
	}
	t.Cleanup(func() { onDropHeld = nil })
	simple := []string{
		"A=1", "B=$A", "A=$1", "export A", "export B=2", "local A=$1", "local B", "declare A=$B", "read A B", "read $x",
		"unset A", "eval 'A=1'", `eval "$x"`, `eval "B=$A"`, "f a b", "g $A", "cat $A", "echo $B", "A=2 cat", "((B++))", "let A=1",
		"printf -v A x", `. "$x"`, "set -- $A", "bash -c 'A=1; echo $A'", "trap 'A=1' EXIT",
	}
	around := []string{
		"for A in a b; do %; done", "for B in $A c; do %; %; done", "for A in a; do for B in b; do %; done; %; done",
		"(%; %)", "{ %; %; }", "% | %", "% && %", "% || %", "%; %", "if %; then %; else %; fi", "while %; do %; done",
		"f() { %; %; }; f x", "g() { local A=$1; %; }; g y; %", "B=$(%; %)", "case $A in a) % ;; *) % ;; esac", "{ %; } & %",
		"eval '%'", "echo x | while read A; do %; done",
	}
	for seed := int64(0); seed < 1000; seed++ {
		r := rand.New(rand.NewSource(seed))
		var build func(depth int) string
		build = func(depth int) string {
			if depth == 0 || r.Intn(4) == 0 {
				return simple[r.Intn(len(simple))]
			}
			parts := strings.Split(around[r.Intn(len(around))], "%")
			s := parts[0]
			for _, p := range parts[1:] {
				s += build(depth-1) + p
			}
			return s
		}
		line = build(4)
		Classify(line, testOpts())
		ClassifyUnknown(line, testOpts())
	}
	if stops == 0 || held == 0 {
		t.Errorf("%d stops and %d scopes holding a name, want both, or the test checks nothing", stops, held)
	}
	t.Logf("%d stops checked, %d scopes gone through that held a name", stops, held)
}

// stages is stage n times over, each with its own number for #.
func stages(stage string, n int) string {
	var b strings.Builder
	for i := range n {
		b.WriteString(strings.ReplaceAll(stage, "#", strconv.Itoa(i)))
	}
	return b.String()
}

// TestHeldNamesMarksAreBounded: a line with many names leaves no more than
// maxHeldFree marks in a scope.
func TestHeldNamesMarksAreBounded(t *testing.T) {
	most := 0
	onDropHeld = func(p *scope, _ string, _ bool) { most = max(most, len(p.heldFree)) }
	t.Cleanup(func() { onDropHeld = nil })
	const names = 5 * maxHeldFree
	ClassifyUnknown(stages("for A# in a b; do :; done; ", names)+stages("A#=1 | ", names)+"cat", testOpts())
	if most != maxHeldFree {
		t.Errorf("a scope has %d marks, want %d", most, maxHeldFree)
	}
}

// TestHeldNamesCostGrowsWithTheLine: twice the stages go through at most
// about twice the scopes, in both readings of a line. The scopes are counted,
// so a slow machine changes nothing.
func TestHeldNamesCostGrowsWithTheLine(t *testing.T) {
	climbed := 0
	onDropHeld = func(_ *scope, _ string, stop bool) {
		if !stop {
			climbed++
		}
	}
	t.Cleanup(func() { onDropHeld = nil })
	count := func(read func(string, Options) Result, line string) int {
		climbed = 0
		if r := read(line, testOpts()); len(r.Operations) > 0 && r.Operations[0].Reason == ReasonLimit {
			t.Fatalf("%.40q... passes a limit, so it counts nothing", line)
		}
		return climbed
	}
	some := false
	for _, line := range []struct{ before, stage string }{
		{"", "A=1 | "},
		{"", "export A | "},
		{"", "A=$x | "},
		{"", "for A in a b; do echo $A; done | "},
		{"", "{ cat; for A in a b; do echo $A; done; A=1; } | "},
		{"for A in a b; do echo $A; done; ", "A=1 | "},
		{"cat; for A in a b; do echo $A; done; ", "read $x | "},
		{"", "for A# in a b; do :; done | "},
		{"", "for A# in a b; do echo $A#; done; A#=1 | "},
	} {
		for name, read := range map[string]func(string, Options) Result{"Classify": Classify, "ClassifyUnknown": ClassifyUnknown} {
			const n = 200
			one := count(read, line.before+stages(line.stage, n)+"cat")
			two := count(read, line.before+stages(line.stage, 2*n)+"cat")
			if two > 2*one+one/4+20 {
				t.Errorf("%s of %q: %d scopes gone through for %d stages, %d for %d", name, line.before+line.stage, one, n, two, 2*n)
			}
			some = some || one > 0
		}
	}
	if !some {
		t.Error("no line went through a scope, so the test measures nothing")
	}
}
