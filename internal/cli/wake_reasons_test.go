package cli

import (
	"os"
	"regexp"
	"testing"

	"github.com/tsukumogami/niwa/internal/clidoc"
)

// Every reason word the wake's hooks and pass write is in a closed set: the
// wake hold reasons internal/clidoc records, or retask's own refusal words,
// which a refused line carries from retaskCore's result. The words are read
// from the source, so a new constant that isn't in either set fails here.
func TestWakeReasonsAreInAClosedSet(t *testing.T) {
	known := map[string]bool{}
	for _, r := range clidoc.WakeHoldReasons() {
		known[r.Word] = true
	}
	for _, r := range clidoc.Reasons() {
		known[r.Word] = true
	}
	def := regexp.MustCompile(`(?m)^\s*wakeReason\w+\s*=\s*"([^"]+)"`)
	found := 0
	for _, file := range []string{"wake_hooks.go", "wake.go"} {
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range def.FindAllStringSubmatch(string(src), -1) {
			found++
			if !known[m[1]] {
				t.Errorf("%s writes reason %q, which is neither a wake hold reason nor a retask refusal word", file, m[1])
			}
		}
	}
	if found != len(clidoc.WakeHoldReasons()) {
		t.Errorf("found %d wake reason constants, want one for each of the %d wake hold reasons", found, len(clidoc.WakeHoldReasons()))
	}
}
