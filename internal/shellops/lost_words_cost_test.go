package shellops

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

// TestLostParameterWordsStayBounded covers a script whose loops lose the
// positional parameters many times. The words they may hold are kept for a
// later read, each one once: kept again at every loop, the list doubles,
// and this 35 KB script took seconds.
func TestLostParameterWordsStayBounded(t *testing.T) {
	data, err := os.ReadFile("../gate/testdata/shirabe-0.67.0/skills/coordinate/scripts/posture-read.sh")
	if err != nil {
		t.Fatal(err)
	}
	// Loops in a row, with the same words and with new ones in each.
	same := "set -- a b c; " + strings.Repeat("for i in 1 2; do shift $n; done; ", 2000) + `echo "$1"`
	var fresh strings.Builder
	for i := range 2000 {
		fmt.Fprintf(&fresh, "for i in 1 2; do set $n a%d; done; ", i)
	}
	fresh.WriteString(`echo "$1"`)
	for _, text := range []string{string(data), same, fresh.String()} {
		for _, shell := range []string{"/bin/bash", "/bin/zsh"} {
			opts := testOpts()
			opts.Shell = shell
			_, cpu, _ := classifyCost(t, text, opts)
			if cpu > classifyCPUBound {
				t.Errorf("%s: %d bytes of %.20q took %v of CPU, want at most %v", shell, len(text), text, cpu, classifyCPUBound)
			}
			t.Logf("%s: %d bytes of %.20q: %v CPU", shell, len(text), text, cpu)
		}
	}
}
