package watch

import (
	"os"
)

// The live gate for a review continuation, TestResumedSessionDeniesEgress_OnHarness,
// lives in internal/cli (watch_continuation_live_test.go), where it can reach the
// production stage launch, the pre-wake gate and the flagless wake. The live
// gates in this package run through internal/testutil/livegate, which decides
// whether they run and keeps everything they start in one temp root.

// fileExists reports whether path names an existing (non-dir) file.
func fileExists(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && !fi.IsDir()
}
