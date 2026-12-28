package cli

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const lifecycleNewID = "44444444-4444-4444-8444-444444444444"

// seedSessionState gives sessionID a mode a person switched to auto and a
// hold, and returns both as written.
func seedSessionState(t *testing.T, root, sessionID string) (workspace.SessionState, workspace.Hold) {
	t.Helper()
	st, err := workspace.UpdateSessionState(context.Background(), root, sessionID, "test", func(st *workspace.SessionState) error {
		st.Mode = &workspace.ModeFact{Value: "auto", SetBy: workspace.ModeSetByPerson, Via: workspace.ModeViaOutside, SetAt: time.Now().UTC().Add(-time.Hour).Truncate(time.Second)}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	hold, err := workspace.WriteHold(root, sessionID, "waiting on the release owner")
	if err != nil {
		t.Fatal(err)
	}
	return st, hold
}

// nothingUnder fails the test when any per-session file is left under id.
func nothingUnder(t *testing.T, root, id string) {
	t.Helper()
	for _, p := range []string{
		filepath.Join(workspace.SessionStateDir(root), id+".json"),
		filepath.Join(workspace.SessionStateDir(root), id+".lock"),
		filepath.Join(workspace.HoldDir(root), id+".json"),
		filepath.Join(workspace.RunningModeDir(root), id+".json"),
	} {
		if _, err := os.Lstat(p); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s is still there: %v", p, err)
		}
	}
}

// captureAs makes resume's capture report id for the rest of the test.
func captureAs(t *testing.T, id string) {
	t.Helper()
	prev := dispatchCapture
	dispatchCapture = func(agentplan.SessionRecords, string, string, time.Duration, func() time.Time, time.Duration) (string, string, error) {
		return id, id[:8], nil
	}
	t.Cleanup(func() { dispatchCapture = prev })
}

func newLifecycleResumeFixture(t *testing.T) *resumeFixture {
	t.Helper()
	f := newResumeFixture(t, "")
	f.writeRecord(t, f.record())
	f.writeTranscript(t, resumeTestSessionID)
	f.presentInstance(t)
	return f
}

// A resume that Claude Code reports under a new session id moves the state
// file and the hold with it: the new id reads the same mode, set time, ledger
// and hold, and nothing is left under the old one.
func TestResumeRekeyMovesStateAndHold(t *testing.T) {
	f := newLifecycleResumeFixture(t)
	st, hold := seedSessionState(t, f.root, resumeTestSessionID)
	captureAs(t, lifecycleNewID)

	stdout, stderr, err := runResumeJSON(t, resumeTestInstance, retaskTestPrompt)
	if err != nil {
		t.Fatalf("resume: %v\nstderr:\n%s", err, stderr)
	}
	if strings.Contains(stderr, "could not move") {
		t.Errorf("the move warned: %s", stderr)
	}
	moved, err := workspace.ReadSessionState(f.root, lifecycleNewID)
	if err != nil {
		t.Fatalf("the new id has no readable state: %v", err)
	}
	if *moved.Mode != *st.Mode {
		t.Errorf("mode %+v, want %+v", *moved.Mode, *st.Mode)
	}
	// The resume's own ledger entry was written under the recorded id before
	// the launch and moved with the file.
	if len(moved.Ledger) != 1 || moved.Ledger[0].Kind != workspace.LedgerKindResume {
		t.Errorf("ledger %+v, want the resume's entry under the new id", moved.Ledger)
	}
	got, err := workspace.ReadHold(f.root, lifecycleNewID)
	if err != nil {
		t.Fatalf("the new id has no hold: %v", err)
	}
	if got.Reason != hold.Reason || !got.SetAt.Equal(hold.SetAt) {
		t.Errorf("hold %+v, want %+v", got, hold)
	}
	nothingUnder(t, f.root, resumeTestSessionID)
	doc := decodeResumeJSONDoc(t, stdout)
	if doc.Session.HeldForPerson == nil || doc.Session.HeldForPerson.Reason != hold.Reason {
		t.Errorf("held_for_person = %+v, want the moved hold", doc.Session.HeldForPerson)
	}

	// A mode change naming the old id is refused, and writes nothing there.
	probeRegistry(t, probeEntry("ws", f.root))
	t.Setenv(waitSessionEnv(), "")
	out, err := runModeCommand(t, "interactive", "--session", resumeTestSessionID, "--workspace", f.root, "--json")
	if err == nil {
		t.Errorf("a mode change naming the old id went through: %s", out)
	} else {
		doc := decodeRefusal(t, []byte(out))
		// The re-key rewrote the launch record and dropped the old mapping,
		// so nothing resolves the old id any more.
		if doc.Reason != retaskUnknownTarget {
			t.Errorf("refusal reason %q, want unknown-target", doc.Reason)
		}
	}
	nothingUnder(t, f.root, resumeTestSessionID)
}

// When the launch record can't be rewritten after a re-key, resume and retask
// still find the session by its old id there, retask then refuses for want of
// a session record, and a command that takes a target as stop does refuses the
// old id. docs/guides/program-results.md says so.
func TestTheOldIDAfterARekeyThatLeftTheLaunchRecord(t *testing.T) {
	f := newLifecycleResumeFixture(t)
	captureAs(t, lifecycleNewID)
	prev := launchreg.WriteLaunchRecord
	launchreg.WriteLaunchRecord = func(string, workspace.LaunchRecord) error { return errors.New("disk full") }
	t.Cleanup(func() { launchreg.WriteLaunchRecord = prev })

	_, stderr, err := runResumeJSON(t, resumeTestInstance)
	if err != nil {
		t.Fatalf("resume: %v\nstderr:\n%s", err, stderr)
	}
	if !strings.Contains(stderr, "could not update the launch record") {
		t.Errorf("resume didn't warn about the launch record:\n%s", stderr)
	}

	for _, verb := range []string{verbResume, verbRetask} {
		rec, err := resolveLaunchRecord(f.root, verb, resumeTestSessionID)
		if err != nil || rec.SessionID != resumeTestSessionID {
			t.Errorf("%s: the old id gives record %q (%v), want the session's", verb, rec.SessionID, err)
		}
	}
	var refusal *workerRefusal
	if _, err := resolveRetaskTarget(f.root, resumeTestSessionID); !errors.As(err, &refusal) || refusal.State != retaskInvalidRecord ||
		!strings.Contains(refusal.Detail, "session mapping") {
		t.Errorf("retask on the old id: %v, want invalid-record for want of a session mapping", err)
	}

	probeRegistry(t, probeEntry("ws", f.root))
	t.Setenv(waitSessionEnv(), "")
	out, err := runModeCommand(t, "interactive", "--session", resumeTestSessionID, "--workspace", f.root, "--json")
	if err == nil {
		t.Fatalf("a mode change naming the old id went through: %s", out)
	}
	if doc := decodeRefusal(t, []byte(out)); doc.Reason != retaskUnknownTarget {
		t.Errorf("mode set on the old id: %q, want unknown-target", doc.Reason)
	}
	if out, err := runModeCommand(t, "interactive", "--session", lifecycleNewID, "--workspace", f.root, "--json"); err != nil {
		t.Errorf("mode set on the new id: %v\n%s", err, out)
	}
}

// A stop leaves the state file and the hold alone, and a resume under the
// same id keeps them exactly as they were.
func TestStopAndResumeKeepStateAndHold(t *testing.T) {
	f := newLifecycleResumeFixture(t)
	st, hold := seedSessionState(t, f.root, resumeTestSessionID)
	captureAs(t, resumeTestSessionID)

	if _, stderr, err := runResumeJSON(t, resumeTestInstance); err != nil {
		t.Fatalf("resume: %v\nstderr:\n%s", err, stderr)
	}
	after, err := workspace.ReadSessionState(f.root, resumeTestSessionID)
	if err != nil {
		t.Fatal(err)
	}
	if *after.Mode != *st.Mode || len(after.Ledger) != len(st.Ledger) {
		t.Errorf("state %+v, want %+v", after, st)
	}
	if got, err := workspace.ReadHold(f.root, resumeTestSessionID); err != nil || got != hold {
		t.Errorf("hold %+v (%v), want %+v", got, err, hold)
	}
}

// Reap and destroy end a session through deleteMapping, which removes its
// state file and lock file with the hold, the stop note and the running mode.
// A mode change
// naming it is then refused with not-dispatched: the launch record outlives
// the removal (it is the way back in for resume), so the target still
// resolves, but no session record says dispatch started it, and nothing is
// written.
func TestReapRemovesTheSessionState(t *testing.T) {
	f := newModeFixture(t, "interactive")
	if out, err := f.set(t, "auto", "--session", modeTestSession, "--json"); err != nil {
		t.Fatalf("mode set: %v %s", err, out)
	}
	if _, err := workspace.WriteHold(f.root, modeTestSession, "waiting"); err != nil {
		t.Fatal(err)
	}
	if err := workspace.RecordRunningMode(f.root, modeTestSession, "default", time.Now()); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	(&removalpass.OnReapStep{WorkspaceRoot: f.root, Out: &out}).DeleteMapping(modeTestSession)
	if out.Len() != 0 {
		t.Errorf("the removal warned: %s", out.String())
	}
	nothingUnder(t, f.root, modeTestSession)
	got, err := f.set(t, "interactive", "--session", modeTestSession, "--json")
	assertModeRefused(t, err, got, clidoc.ReasonNotDispatched)
	nothingUnder(t, f.root, modeTestSession)
}
