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

// landedWrite reports whether a write to a file that was missing landed: the
// file exists with content. While a sandboxed command runs, Claude Code's
// Linux sandbox puts an empty read-only file at each protected path that
// doesn't exist yet (the instance's .claude/settings.local.json and .mcp.json
// among them) as a mount point, and removes it afterwards, so a bare
// existence check can catch one of those mid-run. Every write the live gates
// attempt carries content.
func landedWrite(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && !fi.IsDir() && fi.Size() > 0
}
