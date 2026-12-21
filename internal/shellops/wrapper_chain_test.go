package shellops

import (
	"strings"
	"testing"
)

// TestWrapperChainsBounded covers a long chain of wrappers or runners, each
// handing the rest of the line on to the next. The rest each one hands on
// must count against the step budget, so a chain runs it out and is
// unresolved quickly. Uncounted, each level's tail costs time the budget
// never sees, and a 100 KB chain takes seconds.
func TestWrapperChainsBounded(t *testing.T) {
	tail := "rm -f .claude/settings.json"
	for _, cmd := range []string{
		strings.Repeat("nice ", 20000) + tail,
		strings.Repeat("env -u a ", 10000) + tail,
		strings.Repeat("timeout 1 ", 10000) + tail,
		strings.Repeat("sudo /a=b ", 10000) + tail,
		strings.Repeat("npx ", 25000) + tail,
		strings.Repeat("jobs -x ", 12500) + tail,
		strings.Repeat("script -q f ", 8000) + tail,
		strings.Repeat("nice ", (MaxInput-40)/5) + tail,
		strings.Repeat("env -u a ", (MaxInput-40)/9) + tail,
		strings.Repeat("timeout 1 ", (MaxInput-40)/10) + tail,
	} {
		r, cpu, _ := classifyCost(t, cmd, testOpts())
		if cpu > classifyCPUBound/10 {
			t.Errorf("Classify(%d bytes of %q...) took %v of CPU, want at most %v", len(cmd), cmd[:16], cpu, classifyCPUBound/10)
		}
		if !r.Unresolved() {
			t.Errorf("Classify(%d bytes of %q...) = %q, want it unresolved", len(cmd), cmd[:16], summary(r))
		}
		t.Logf("%q... (%d bytes): %v CPU, %q", cmd[:16], len(cmd), cpu, summary(r))
	}
}
