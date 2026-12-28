package livegate

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestVMGateHintsMeetTheirGuards compares the hints of vmGates with the guards
// those gates call before they start anything. The variable is the one
// newLiveSeedGuard reads, and the timeout the one the guards' refusals ask for,
// so a guard that changes fails this test until the hint follows.
func TestVMGateHintsMeetTheirGuards(t *testing.T) {
	read := func(file string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join("..", "..", "cli", file))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	variable := regexp.MustCompile(`disposable:\s+os\.Getenv\("(\w+)"\)`).FindStringSubmatch(read("liveseed_test.go"))
	if variable == nil {
		t.Fatal("can't find the variable newLiveSeedGuard reads in liveseed_test.go")
	}
	// worktree_move's gate starts through startLiveProbe, whose refusal names
	// the timeout; wake_review's two gates each have a refusal of their own.
	var timeouts []string
	for _, file := range []string{"liveprobe_live_test.go", "wake_review_live_test.go"} {
		found := regexp.MustCompile(`pass (-timeout \w+)`).FindAllStringSubmatch(read(file), -1)
		if len(found) == 0 {
			t.Fatalf("can't find the timeout the guard in %s asks for", file)
		}
		for _, m := range found {
			timeouts = append(timeouts, m[1])
		}
	}
	for _, gate := range vmGates {
		hint := RunCommand(gate)
		if !strings.HasPrefix(hint, variable[1]+"=1 ") {
			t.Errorf("the hint of %s doesn't set %s=1, which its guard needs: %s", gate, variable[1], hint)
		}
		for _, timeout := range timeouts {
			if !strings.HasSuffix(hint, " "+timeout) {
				t.Errorf("the hint of %s doesn't end with %q, which the guards ask for: %s", gate, timeout, hint)
			}
		}
	}
}
