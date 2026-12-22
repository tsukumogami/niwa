package shellops

import (
	"fmt"
	"strings"
	"testing"
)

// TestNestedFunctionsBounded pins that a function defined inside another is
// read once, whatever the depth. Reading each body's whole text again at
// every level around it costs the square of the depth, and 4,000 levels
// took more than classifyCPUBound.
func TestNestedFunctionsBounded(t *testing.T) {
	for _, named := range []bool{true, false} {
		cmd := nestedFunctions(4000, named)
		_, cpu, _ := classifyCost(t, cmd, testOpts())
		if cpu > classifyCPUBound {
			t.Errorf("Classify(%d bytes of %q...) took %v of CPU, want at most %v", len(cmd), cmd[:9], cpu, classifyCPUBound)
		}
	}
}

// nestedFunctions defines levels functions, each in the body of the one
// before and running a program first, and then writes a file.
func nestedFunctions(levels int, named bool) string {
	var b strings.Builder
	for i := range levels {
		if named {
			fmt.Fprintf(&b, "f%d", i)
		}
		b.WriteString("() { ls; ")
	}
	return b.String() + "X=1; " + strings.Repeat("}; ", levels) + "echo x > notes.txt"
}

// TestNestedFunctionsStayLinear pins that a nested function costs the same at
// any depth: a list of the functions around it, or a record of each call for
// every one of them, makes twice the depth allocate four times as much.
func TestNestedFunctionsStayLinear(t *testing.T) {
	for _, named := range []bool{true, false} {
		_, _, half := classifyCost(t, nestedFunctions(1000, named), testOpts())
		r, _, full := classifyCost(t, nestedFunctions(2000, named), testOpts())
		if got := summary(r); got != "" {
			t.Fatalf("named %v: %q, want \"\" (a walk that stopped early)", named, got)
		}
		t.Logf("named %v: %d KB, then %d KB at twice the depth", named, half>>10, full>>10)
		if full > 5*half/2 {
			t.Errorf("named %v: twice the depth allocated %d KB against %d KB, want about twice", named, full>>10, half>>10)
		}
	}
}

// TestNestedFunctionCallsMoveTheCaller covers a body that defines another: a
// call the inner one makes counts for every body around it, whether what it
// calls moves the directory, is defined before or after, or is defined again.
func TestNestedFunctionCallsMoveTheCaller(t *testing.T) {
	const run = "a; echo x > notes.txt"
	for _, tc := range []struct {
		line  string
		moves bool
	}{
		{"m() { cd /tmp; }; a() { b() { m; }; }; " + run, true},
		{"a() { b() { m; }; }; m() { cd /tmp; }; " + run, true},
		{"a() { b() { c() { m; }; }; }; m() { cd /tmp; }; " + run, true},
		{"a() { () { m; }; }; m() { cd /tmp; }; " + run, true},
		{"a() { b() { n; }; }; n() { m; }; m() { cd /tmp; }; " + run, true},
		{"z() { a; }; a() { b() { m; }; }; m() { cd /tmp; }; z; echo x > notes.txt", true},
		{"a() { b() { m; }; }; a() { ls; }; m() { cd /tmp; }; " + run, true},
		{"a() { b() { m; }; }; m() { ls; }; " + run, false},
		{"b() { a; m; }; a() { ls; }; m() { cd /tmp; }; " + run, false},
	} {
		moved := false
		for _, op := range Classify(tc.line, testOpts()).Operations {
			moved = moved || op.Reason == ReasonMovedDir
		}
		if moved != tc.moves {
			t.Errorf("%s: a moved-dir operation is %v, want %v", tc.line, moved, tc.moves)
		}
	}
}
