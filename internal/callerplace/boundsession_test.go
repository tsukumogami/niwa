package callerplace

import (
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
)

// TestUnmarkedWalkRefusesMarkedAncestors: the walk that finds the bound root
// session's claude process refuses when any process on the way, the claude
// process included, started with the caller key or the dispatch mode in its
// environment, so a dispatched session's command is never placed as the
// bound session.
func TestUnmarkedWalkRefusesMarkedAncestors(t *testing.T) {
	key := []string{"PATH", config.CallerKeyEnv}
	mode := []string{"PATH", config.DispatchModeEnv}
	for _, tc := range []struct {
		name   string
		tree   fakeTree
		pid    int
		wantOK bool
	}{
		{"unmarked", fakeTree{10: {PPid: 5, Argv0: "zsh", Start: 900}, 5: {PPid: 1, Argv0: "claude", Start: 800}}, 5, true},
		{"claude started with the dispatch mode", fakeTree{10: {PPid: 5, Argv0: "zsh", Start: 900}, 5: {PPid: 1, Argv0: "claude", Start: 800, EnvNames: mode}}, 0, false},
		{"a shell on the way carries the dispatch mode", fakeTree{10: {PPid: 5, Argv0: "zsh", Start: 900, EnvNames: mode}, 5: {PPid: 1, Argv0: "claude", Start: 800}}, 0, false},
		{"claude started with the caller key", fakeTree{10: {PPid: 5, Argv0: "zsh", Start: 900}, 5: {PPid: 1, Argv0: "claude", Start: 800, EnvNames: key}}, 0, false},
		{"a shell on the way carries the caller key", fakeTree{10: {PPid: 5, Argv0: "zsh", Start: 900, EnvNames: key}, 5: {PPid: 1, Argv0: "claude", Start: 800}}, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree := tc.tree.with()
			pid, ok := nearestAgentProcess(fakeSelf, tree.read, tree.ppidOf, "claude", unmarkedEnvs...)
			if pid != tc.pid || ok != tc.wantOK {
				t.Fatalf("nearestAgentProcess = %d, %v; want %d, %v", pid, ok, tc.pid, tc.wantOK)
			}
		})
	}
}

// TestNearestSessionRecordID: the session id is the one the nearest claude
// process's own session record holds, read from the account's sessions
// directory; no claude process, or no record, gives none.
func TestNearestSessionRecordID(t *testing.T) {
	dir := writeRecord(t, recordBody(recordPID, recordSID))
	t.Run("the record of the claude process", func(t *testing.T) {
		t.Cleanup(StubSessionRecord(recordPID, dir))
		if id, ok := NearestSessionRecordID(); !ok || id != recordSID {
			t.Fatalf("NearestSessionRecordID = %q, %v; want %q", id, ok, recordSID)
		}
	})
	t.Run("no claude process", func(t *testing.T) {
		t.Cleanup(StubSessionRecord(0, dir))
		if id, ok := NearestSessionRecordID(); ok || id != "" {
			t.Fatalf("NearestSessionRecordID = %q, %v; want none", id, ok)
		}
	})
	t.Run("no record for the process", func(t *testing.T) {
		t.Cleanup(StubSessionRecord(recordPID+1, dir))
		if id, ok := NearestSessionRecordID(); ok || id != "" {
			t.Fatalf("NearestSessionRecordID = %q, %v; want none", id, ok)
		}
	})
	t.Run("no sessions directory", func(t *testing.T) {
		t.Cleanup(StubSessionRecord(recordPID, filepath.Join(t.TempDir(), "missing")))
		if id, ok := NearestSessionRecordID(); ok || id != "" {
			t.Fatalf("NearestSessionRecordID = %q, %v; want none", id, ok)
		}
	})
	// The pid was reused: the record left by an earlier claude process with
	// that pid names its start, not the walked process's.
	t.Run("a record from an earlier process with the pid", func(t *testing.T) {
		stale := writeRecord(t, recordBodyStarted(recordPID, recordSID, formatProcStart(recordStart-3600*procStartUnitsPerSecond)))
		t.Cleanup(StubSessionRecord(recordPID, stale))
		if id, ok := NearestSessionRecordID(); ok || id != "" {
			t.Fatalf("NearestSessionRecordID = %q, %v; want none", id, ok)
		}
	})
	t.Run("the process's start can't be read", func(t *testing.T) {
		t.Cleanup(StubSessionRecord(recordPID, dir))
		prev := procStartOf
		procStartOf = func(int) (uint64, bool) { return 0, false }
		t.Cleanup(func() { procStartOf = prev })
		if id, ok := NearestSessionRecordID(); ok || id != "" {
			t.Fatalf("NearestSessionRecordID = %q, %v; want none", id, ok)
		}
	})
}
