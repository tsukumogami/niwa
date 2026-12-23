package shellops

import (
	"fmt"
	"strings"
	"testing"
)

// numbered is format filled with each number below n.
func numbered(n int, format string) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, format, i)
	}
	return b.String()
}

// TestBackgroundCommandsBounded pins that giving each background command a
// scope of its own stays cheap, for many in a row, for one inside another,
// and between assignments, which copy the variables each scope shares.
func TestBackgroundCommandsBounded(t *testing.T) {
	const n = 4000
	for name, cmd := range map[string]string{
		"in a row":      strings.Repeat("ls & ", n),
		"assigning":     strings.Repeat("A=x & ", n),
		"nested":        strings.Repeat("{ ", n) + "ls & " + strings.Repeat("} & ", n),
		"between":       numbered(n, "V%d=x; ls & "),
		"declaring":     numbered(n, "readonly V%d=x & "),
		"in functions":  numbered(n, "f%d() { V=x & }; "),
		"lists":         strings.Repeat("A=x && ls & ", n),
		"one long list": strings.Repeat("ls && ", n) + "ls & ",
		"nested lists":  strings.Repeat("{ ls && ", 1000) + "ls & " + strings.Repeat("} & ", 1000),
		"waits":         strings.Repeat("A=x & wait; ", n),
		"evals":         strings.Repeat("eval 'A=x & ls'; ", 1000),
		"nested evals":  strings.Repeat("eval 'A=x & ls'\n", 200) + "eval \"eval 'eval ls \\& A=x \\&'\"\n",
		"coprocesses":   numbered(1000, "V%d=x; ") + numbered(1000, "coproc V%d { ls; }; "),
		"named again":   strings.Repeat("V=x; coproc V { V=y; }; bash -c 'V=x & ls'; ", 500),
		"nested bodies": numbered(1000, "f%d() { ls & ") + strings.Repeat("}; ", 1000),
	} {
		line := cmd + "echo x > notes.txt"
		_, cpu, alloc := classifyCost(t, line, testOpts())
		t.Logf("%s: %v of CPU, %d KB", name, cpu, alloc>>10)
		if cpu > classifyCPUBound {
			t.Errorf("%s: Classify took %v of CPU, want at most %v", name, cpu, classifyCPUBound)
		}
	}
}
