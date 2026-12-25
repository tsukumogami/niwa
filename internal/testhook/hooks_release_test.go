//go:build !niwa_functional

package testhook

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRelease_HooksDoNothing(t *testing.T) {
	probe := filepath.Join(t.TempDir(), "probe.jsonl")
	t.Setenv("NIWA_TEST_FAULT", "error:injected@"+LabelBorrowClone+",error:injected@"+LabelDissociateCopy)
	t.Setenv("NIWA_TEST_MIRROR_LOCK_WAIT", "1ms")
	t.Setenv("NIWA_TEST_GIT_ENV_PROBE", probe)
	for _, label := range []string{LabelBorrowClone, LabelDissociateCopy} {
		if err := Fault(label); err != nil {
			t.Fatalf("Fault(%q) = %v, want nil", label, err)
		}
	}
	if got := MirrorLockWait(10 * time.Second); got != 10*time.Second {
		t.Fatalf("MirrorLockWait(10s) = %s, want it unchanged", got)
	}
	ProbeGitEnv(KindNetwork, "clone", []string{"GIT_SSH_COMMAND=ssh"})
	if _, err := os.Lstat(probe); !os.IsNotExist(err) {
		t.Fatalf("the release build wrote the probe (%v)", err)
	}
}

// A release build never takes a terminal from the environment: a caller with
// none would give itself a person's dispatch by setting one variable.
func TestRelease_CallerTerminalIsNeverClaimed(t *testing.T) {
	t.Setenv("NIWA_TEST_CALLER_TERMINAL", "1")
	if CallerTerminal() {
		t.Fatal("CallerTerminal() = true in the release build, want false")
	}
}

// A release build never stops a dispatch's ancestry walk early, whatever the
// environment says: a stop there would let a caller in an agent session read
// as a plain terminal.
func TestRelease_AncestryWalkNeverStopsEarly(t *testing.T) {
	t.Setenv("NIWA_TEST_ANCESTRY_STOP_PID", "12345")
	if got := AncestryStopPID(); got != 0 {
		t.Fatalf("AncestryStopPID() = %d in the release build, want 0", got)
	}
}

// A release build never takes the home of the agent's session records from the
// environment: a session could otherwise plant records that make it read as
// another one.
func TestRelease_CallerRecordsHomeIsNeverTaken(t *testing.T) {
	for _, value := range []string{t.TempDir(), "relative", ""} {
		t.Setenv("NIWA_TEST_CALLER_RECORDS_HOME", value)
		if home, set, err := CallerRecordsHome(); home != "" || set || err != nil {
			t.Errorf("CallerRecordsHome() with %q = %q, %v, %v in the release build, want nothing", value, home, set, err)
		}
	}
}
