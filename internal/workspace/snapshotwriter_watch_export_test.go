package workspace

import (
	"context"
	"testing"
)

// The helpers below let snapshotwriter_watch_test.go, which is in package
// workspace_test, drive a config-snapshot refresh. That test has to sit outside
// this package because it writes and reads niwa watch's state through
// internal/watch, and internal/watch imports this package.

// PlanSnapshotWorkspaceForTest returns a workspace root whose .niwa is an
// existing GitHub-sourced snapshot with no manifest yet.
func PlanSnapshotWorkspaceForTest(t *testing.T) (root, configDir string) {
	t.Helper()
	return planSnapshotWorkspace(t)
}

// RefreshSnapshotForTest runs EnsureConfigSnapshot against a config repo that
// has moved to oid and now holds files, so the refresh reaches
// materializeAndSwap and rotates configDir.
func RefreshSnapshotForTest(t *testing.T, configDir, oid string, files map[string]string, reporter *Reporter) error {
	t.Helper()
	return EnsureConfigSnapshot(context.Background(), configDir, upstreamFetcher(t, oid, files), reporter)
}
