package watch

import (
	"fmt"
	"os"
	"testing"

	"github.com/tsukumogami/niwa/internal/testutil/kotoenv"
	"github.com/tsukumogami/niwa/internal/testutil/livegate"
)

// TestMain hands the test binary to livegate: when a live gate starts this
// binary as one of its helper processes, livegate does that job and exits
// without running any test. Before that it unsets the calling shell's koto
// session settings, and it fails the run when a test starts an installed koto
// with a session backend in its environment (niwa#1654).
func TestMain(m *testing.M) {
	os.Exit(runWithKotoGuard(m))
}

func runWithKotoGuard(m *testing.M) int {
	if err := kotoenv.Clear(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	dir, err := os.MkdirTemp("", "niwa-watch-koto-")
	if err != nil {
		fmt.Fprintf(os.Stderr, "creating the koto guard directory: %v\n", err)
		return 1
	}
	defer os.RemoveAll(dir)
	leaks, err := kotoenv.Guard(dir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "putting the koto guard on PATH: %v\n", err)
		return 1
	}
	code := livegate.Main(m)
	if got := leaks(); got != "" {
		fmt.Fprintf(os.Stderr, "FAIL: a test in this package started koto with a session backend in its environment:\n%s", got)
		return 1
	}
	return code
}
