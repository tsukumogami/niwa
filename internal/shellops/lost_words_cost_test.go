package shellops

import (
	"os"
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
	for _, shell := range []string{"/bin/bash", "/bin/zsh"} {
		opts := testOpts()
		opts.Shell = shell
		if _, cpu, _ := classifyCost(t, string(data), opts); cpu > classifyCPUBound {
			t.Errorf("%s: %d bytes took %v of CPU, want at most %v", shell, len(data), cpu, classifyCPUBound)
		}
	}
}
