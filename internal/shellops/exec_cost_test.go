package shellops

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// functionChain is n functions, each calling the next, with first before
// them and a call to the first and sh after: about 95 bytes a function, so
// 200 of them are about 19 KB.
func functionChain(n int, first string) string {
	var b strings.Builder
	b.WriteString(first)
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "f%d() { echo step %d of the build; f%d; cat notes.txt | grep -c x; ls -la build; }\n", i, i, i+1)
	}
	b.WriteString("f1\nsh\n")
	return b.String()
}

func readsLimit(r Result) bool {
	for _, op := range r.Operations {
		if op.Reason == ReasonLimit {
			return true
		}
	}
	return false
}

// TestExecLineCostsWhatItsWalkCosts pins that reading an exec on standard
// input costs no more than the walk it changes. A line whose exec leaves
// its calls unfed (one on another descriptor, a close, one in a function no
// one calls) is walked at the sizes the line without it is; an exec that
// feeds every later call reads as the same calls reading a redirect do;
// and a line ten times the size ends unresolved. That last case compares the
// CPU time the walk used, not the time that passed, with 1.5 s.
func TestExecLineCostsWhatItsWalkCosts(t *testing.T) {
	for _, first := range []string{"exec 3< x\n", "exec <&-\n", "f0() { exec < x; }\n"} {
		for _, n := range []int{40, 80} {
			line := denseFunctionLine(n, first, "")
			r, _, _ := classifyCost(t, line, testOpts())
			if readsLimit(r) || r.Unresolved() {
				t.Errorf("%q before %d functions that call one another: unresolved, as without it it isn't", first, n)
			}
		}
	}
	for _, first := range []string{"exec < x\n", "exec 3< x\n", "f0() { exec < x; }\n"} {
		if r, _, _ := classifyCost(t, functionChain(200, first), testOpts()); readsLimit(r) {
			t.Errorf("%q before a chain of 200 functions: the walk ran out of steps", first)
		}
	}
	// The exec feeds every call the dense line makes, as the group's
	// redirect does.
	for _, n := range []int{40, 80} {
		dense := denseFunctionLine(n, "", "")
		ex, _, _ := classifyCost(t, "exec < x\n"+dense, testOpts())
		grp, _, _ := classifyCost(t, "{\n"+dense+"} < x\n", testOpts())
		if readsLimit(ex) != readsLimit(grp) || ex.Unresolved() != grp.Unresolved() {
			t.Errorf("exec < x before %d functions: limit %v, unresolved %v; the group reading x: limit %v, unresolved %v", n, readsLimit(ex), ex.Unresolved(), readsLimit(grp), grp.Unresolved())
		}
	}
	for _, line := range []string{
		functionChain(2000, "exec < x\n"),
		functionChain(2000, "f0() { exec < x; }\n") + "f2000() { f0; }\n",
		denseFunctionLine(160, "exec < x\n", ""),
		denseFunctionLine(160, "f0() { exec < x; }\n", "f0; "),
	} {
		r, cpu, _ := classifyCost(t, line, testOpts())
		if !r.Unresolved() {
			t.Errorf("%d bytes of functions with an exec: not unresolved", len(line))
		}
		// CPU time, as for classifyCPUBound: a loaded runner delays the walk
		// without making it do more work.
		if cpu > 1500*time.Millisecond {
			t.Errorf("%d bytes of functions with an exec: %v of CPU time, want within the watchdog's 1.5 s", len(line), cpu)
		}
	}
}
