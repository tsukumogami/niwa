package shellops

import (
	"strings"
	"testing"
)

// TestLongPipelineBounded covers a long pipeline of ordinary stages. The
// parser nests a pipeline to the left, and what the left side writes to the
// pipe is worked out at each |, going back through every earlier stage: that
// work must count against the step budget. Uncounted, these lines take from
// one to sixteen seconds.
func TestLongPipelineBounded(t *testing.T) {
	tail := "rm -f .claude/settings.json"
	for _, cmd := range []string{
		strings.Repeat("grep -v x | ", 8333) + tail,
		strings.Repeat("ls . | xargs ", 7692) + tail,
		strings.Repeat("find . | cat ", 7692) + tail,
		strings.Repeat("echo a | ", 5000) + tail,
		strings.Repeat("grep -v x | ", 3000) + tail,
		strings.Repeat("sort -u | ", 5000) + tail,
		strings.Repeat("cat | ", 5000) + tail,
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
