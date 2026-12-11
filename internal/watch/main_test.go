package watch

import (
	"os"
	"testing"

	"github.com/tsukumogami/niwa/internal/testutil/livegate"
)

// TestMain hands the test binary to livegate first: when a live gate starts
// this binary as one of its helper processes, livegate does that job and
// exits without running any test.
func TestMain(m *testing.M) {
	os.Exit(livegate.Main(m))
}
