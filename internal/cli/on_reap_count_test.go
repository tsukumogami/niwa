package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// readOnlySessionsDir makes the workspace's session mapping store read-only,
// so a mapping write fails while the mapping can still be read, and puts the
// mode back when the test ends.
func readOnlySessionsDir(t *testing.T, root string) string {
	t.Helper()
	if os.Getuid() == 0 {
		t.Skip("root writes through a read-only directory")
	}
	dir := workspace.SessionsDir(root)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	return dir
}

// heldCountDir is where a failure count the mapping store couldn't take is
// held: the workspace's host directory under the sandbox HOME.
func heldCountDir(t *testing.T, root string) string {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(hostdir.WorkspaceDir(home, root), "on-reap-failures")
}

// TestReap_AFailedMappingWriteStillReachesTheLimit: when the raised failure
// count can't be written back to the mapping, the next reap still counts the
// failed run, so a command that keeps failing reaches the ten-run limit.
func TestReap_AFailedMappingWriteStillReachesTheLimit(t *testing.T) {
	root := setupHookWorkspace(t, true)
	stderr := captureReapStderr(t)
	logPath := filepath.Join(t.TempDir(), "runs.log")
	appendOnReapConfig(t, root, `command = "echo run >> '`+logPath+`'; exit 1"`)
	writeMapping(t, root, workspace.SessionMapping{SessionID: reapDeadSessionID, InstancePath: filepath.Join(root, "gone"), Ephemeral: true, OnReapFailures: removalpass.OnReapFailureLimit - 2})
	dir := readOnlySessionsDir(t, root)
	jobsDir := emptyJobsRoot(t)

	if _, err := reapWorkspace(root, jobsDir, time.Now()); err != nil {
		t.Fatal(err)
	}
	stderr.Reset()
	if _, err := reapWorkspace(root, jobsDir, time.Now()); err != nil {
		t.Fatal(err)
	}
	gaveUp := false
	for _, w := range onReapWarnings(stderr.String()) {
		if strings.Contains(w, "gave up after 10 failed runs") {
			gaveUp = true
		}
	}
	if !gaveUp {
		t.Fatalf("a failed mapping write loses the raised failure count, so the ten-run limit is never reached: the tenth failed run printed %q", stderr.String())
	}

	// The store still refuses the delete, so the mapping stays; the reaps
	// after the limit run no command and only try the removal again.
	if _, err := reapWorkspace(root, jobsDir, time.Now()); err != nil {
		t.Fatal(err)
	}
	if runs := onReapRuns(t, logPath); len(runs) != 2 {
		t.Errorf("runs = %d, want 2: a reap after the limit ran the command again", len(runs))
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := reapWorkspace(root, jobsDir, time.Now()); err != nil {
		t.Fatal(err)
	}
	if mappingExists(t, root, reapDeadSessionID) {
		t.Error("the mapping survived once its store took the delete")
	}
	if runs := onReapRuns(t, logPath); len(runs) != 2 {
		t.Errorf("runs = %d, want 2: the reap that dropped the mapping ran the command", len(runs))
	}
	if _, err := os.Stat(filepath.Join(heldCountDir(t, root), reapDeadSessionID)); !os.IsNotExist(err) {
		t.Errorf("the held count outlived its mapping: %v", err)
	}
}

// TestReap_AHeldCountReturnsToTheMapping: a count held while the mapping
// couldn't be written goes back into the mapping at the next write that
// succeeds, and the held copy is removed.
func TestReap_AHeldCountReturnsToTheMapping(t *testing.T) {
	root := setupHookWorkspace(t, true)
	captureReapStderr(t)
	appendOnReapConfig(t, root, `command = "exit 1"`)
	writeMapping(t, root, workspace.SessionMapping{SessionID: reapDeadSessionID, InstancePath: filepath.Join(root, "gone"), Ephemeral: true})
	dir := readOnlySessionsDir(t, root)
	jobsDir := emptyJobsRoot(t)

	if _, err := reapWorkspace(root, jobsDir, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := reapWorkspace(root, jobsDir, time.Now()); err != nil {
		t.Fatal(err)
	}
	m, err := workspace.ReadSessionMapping(root, reapDeadSessionID)
	if err != nil {
		t.Fatal(err)
	}
	if m.OnReapFailures != 2 {
		t.Errorf("a failed mapping write loses the raised failure count: after two failed runs the count is %d, want 2", m.OnReapFailures)
	}
	if _, err := os.Stat(filepath.Join(heldCountDir(t, root), reapDeadSessionID)); !os.IsNotExist(err) {
		t.Errorf("the held count is still there after the mapping took it back: %v", err)
	}
}

// TestReap_AFreshMappingIgnoresAnOldHeldCount: a count held for one mapping
// isn't read for a fresh mapping written later under the same session id, as
// resume writes one. The resumed session's command still runs at its next
// reap, rather than being given up on for runs an earlier mapping failed.
func TestReap_AFreshMappingIgnoresAnOldHeldCount(t *testing.T) {
	root := setupHookWorkspace(t, true)
	captureReapStderr(t)
	logPath := filepath.Join(t.TempDir(), "runs.log")
	appendOnReapConfig(t, root, `command = "echo run >> '`+logPath+`'; exit 1"`)
	writeMapping(t, root, workspace.SessionMapping{SessionID: reapDeadSessionID, InstancePath: filepath.Join(root, "gone"), Ephemeral: true, OnReapFailures: removalpass.OnReapFailureLimit - 1})
	dir := readOnlySessionsDir(t, root)
	jobsDir := emptyJobsRoot(t)

	// The tenth failed run gives up, can't drop the mapping, and holds the
	// limit for it.
	if _, err := reapWorkspace(root, jobsDir, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(heldCountDir(t, root), reapDeadSessionID)); err != nil {
		t.Fatalf("no count was held at the limit: %v", err)
	}

	// The store comes back and the session is resumed: a fresh mapping with
	// no failures, created now.
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeMapping(t, root, workspace.SessionMapping{SessionID: reapDeadSessionID, InstancePath: filepath.Join(root, "gone"), Ephemeral: true, Created: time.Now().UTC().Add(time.Minute)})

	if _, err := reapWorkspace(root, jobsDir, time.Now()); err != nil {
		t.Fatal(err)
	}
	if runs := onReapRuns(t, logPath); len(runs) != 2 {
		t.Errorf("runs = %d, want 2: the resumed session's command was given up on for an earlier mapping's held count", len(runs))
	}
	m, err := workspace.ReadSessionMapping(root, reapDeadSessionID)
	if err != nil {
		t.Fatalf("the resumed session's mapping was dropped at its first failed run: %v", err)
	}
	if m.OnReapFailures != 1 {
		t.Errorf("the resumed mapping's count is %d after one failed run, want 1", m.OnReapFailures)
	}
}

// TestReap_ASucceededRunRemovesTheHeldCount: a run that succeeds deletes the
// mapping and the count held for it, so a later session with the same id
// starts at zero.
func TestReap_ASucceededRunRemovesTheHeldCount(t *testing.T) {
	root := setupHookWorkspace(t, true)
	captureReapStderr(t)
	flag := filepath.Join(t.TempDir(), "succeed")
	appendOnReapConfig(t, root, `command = "[ -e '`+flag+`' ]"`)
	writeMapping(t, root, workspace.SessionMapping{SessionID: reapDeadSessionID, InstancePath: filepath.Join(root, "gone"), Ephemeral: true})
	dir := readOnlySessionsDir(t, root)
	jobsDir := emptyJobsRoot(t)

	if _, err := reapWorkspace(root, jobsDir, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(flag, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := reapWorkspace(root, jobsDir, time.Now()); err != nil {
		t.Fatal(err)
	}
	if mappingExists(t, root, reapDeadSessionID) {
		t.Error("the mapping was kept after the run succeeded")
	}
	if _, err := os.Stat(filepath.Join(heldCountDir(t, root), reapDeadSessionID)); !os.IsNotExist(err) {
		t.Errorf("the held count outlived its mapping: %v", err)
	}
}
