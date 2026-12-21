package shellops

import (
	"strings"
	"testing"
)

// TestExecSlotChainsBounded covers a long chain of programs that run the
// command in their words: xargs, find -exec, and a debugger's program after
// --args or --. Each level hands the rest of the line on, so that rest must
// count against the step budget. Uncounted, a 100 KB chain takes from
// seconds to most of a minute.
func TestExecSlotChainsBounded(t *testing.T) {
	tail := "rm -f .claude/settings.json"
	for _, cmd := range []string{
		strings.Repeat("xargs ", 16666) + tail,
		strings.Repeat("find . -exec ", 7692) + tail + " ;",
		strings.Repeat("gdb --args ", 9090) + tail,
		strings.Repeat("gdb --args ", 15000) + tail,
		strings.Repeat("lldb -- ", 12500) + tail,
	} {
		r, cpu, _ := classifyCost(t, cmd, testOpts())
		if cpu > classifyCPUBound {
			t.Errorf("Classify(%d bytes of %q...) took %v of CPU, want at most %v", len(cmd), cmd[:16], cpu, classifyCPUBound)
		}
		if !r.Unresolved() {
			t.Errorf("Classify(%d bytes of %q...) = %q, want it unresolved", len(cmd), cmd[:16], summary(r))
		}
	}
}
