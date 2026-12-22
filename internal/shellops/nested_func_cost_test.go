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
	const levels = 4000
	var named strings.Builder
	for i := range levels {
		fmt.Fprintf(&named, "f%d() { ls; ", i)
	}
	end := "X=1; " + strings.Repeat("}; ", levels) + "echo x > notes.txt"
	for _, cmd := range []string{
		named.String() + end,
		strings.Repeat("() { ls; ", levels) + end,
	} {
		_, cpu, _ := classifyCost(t, cmd, testOpts())
		if cpu > classifyCPUBound {
			t.Errorf("Classify(%d bytes of %q...) took %v of CPU, want at most %v", len(cmd), cmd[:9], cpu, classifyCPUBound)
		}
	}
}
