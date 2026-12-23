package shellops

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// denseFunctionLine defines first, then n functions that each call all the
// others, the last of them running last before its calls, and then calls f1
// and writes a file.
func denseFunctionLine(n int, first, last string) string {
	var b strings.Builder
	b.WriteString(first)
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "f%d() { ", i)
		if i == n {
			b.WriteString(last)
		}
		for j := 1; j <= n; j++ {
			if j != i {
				fmt.Fprintf(&b, "f%d; ", j)
			}
		}
		b.WriteString("}\n")
	}
	b.WriteString("f1\necho x > notes.txt\n")
	return b.String()
}

// TestDenseFunctionLineIsFast pins that a line defining many functions that
// call one another is walked in time that grows with its calls: reading
// which callee moves the directory mustn't cost a walk of every function at
// every call.
//
// It compares the CPU time of n functions with that of n/2, not either with
// a fixed limit, so neither a slow host nor the race detector trips it.
// Twice the functions make four times the calls, so about four times the
// CPU; following every function at every call takes it to 12 or more. The
// walker's step count wouldn't do: following calls between functions isn't
// charged to it.
func TestDenseFunctionLineIsFast(t *testing.T) {
	const n = 80
	// The last function moves or doesn't; a move must still reach f1's
	// caller. A function no one calls that moves, defined first, must
	// neither slow the walk nor reach f1.
	for _, first := range []string{"", "g() { cd /tmp; }\n"} {
		for _, last := range []string{"", "cd /tmp; "} {
			half, full := denseFunctionLine(n/2, first, last), denseFunctionLine(n, first, last)
			bestHalf, bestFull := time.Hour, time.Hour
			var r Result
			for k := 0; k < 3; k++ {
				_, cpu, _ := classifyCost(t, half, testOpts())
				bestHalf = min(bestHalf, cpu)
				r, cpu, _ = classifyCost(t, full, testOpts())
				bestFull = min(bestFull, cpu)
			}
			ratio := float64(bestFull) / float64(bestHalf)
			t.Logf("g defined: %v, last moves: %v: %v CPU for %d functions, %v for %d, %.1f times", first != "", last != "", bestHalf, n/2, bestFull, n, ratio)
			if ratio > 8 {
				t.Errorf("g defined: %v, last moves: %v: doubling the functions to %d took %.1f times the CPU (%v to %v), want about 4 and at most 8", first != "", last != "", n, ratio, bestHalf, bestFull)
			}
			moved := false
			for _, op := range r.Operations {
				if op.Reason == ReasonMovedDir {
					moved = true
				}
			}
			if moved != (last != "") {
				t.Errorf("last moves: %v: a moved-dir operation is %v, want %v", last != "", moved, last != "")
			}
		}
	}
}
