package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/activity"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// transcriptFiller is at least n bytes of assistant lines, which hold no
// prompt.
func transcriptFiller(n int) string {
	unit := `{"type":"assistant","timestamp":"2026-12-07T10:00:01Z","message":{"content":"` + strings.Repeat("a", 4000) + `"}}` + "\n"
	return strings.Repeat(unit, n/len(unit)+1)
}

// A writing command saves the checkpoint, and sessions reads the person's
// time from it once the typed turn has fallen out of the transcript's tail,
// until the transcript grows past the checkpoint by more than the read.
func TestActivityCheckpointCarriesPastTheRead(t *testing.T) {
	f := newModeFixture(t, "auto")
	start := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	typed := start.Add(time.Minute)
	f.writeTranscript(t, transcriptTurn(start.Format(time.RFC3339Nano), "human", "go")+
		transcriptTurn(typed.Format(time.RFC3339Nano), "human", "keep going"))

	if _, err := f.set(t, "interactive", "--session", modeTestSession); err != nil {
		t.Fatal(err)
	}
	st, err := workspace.ReadSessionState(f.root, modeTestSession)
	if err != nil {
		t.Fatal(err)
	}
	if st.Checkpoint == nil || st.Checkpoint.LastPersonAt == nil || !st.Checkpoint.LastPersonAt.Equal(typed) {
		t.Fatalf("checkpoint %+v, want the typed turn's time", st.Checkpoint)
	}

	// Grown by most of the read: the typed turn is out of the tail, and the
	// checkpoint still is in it.
	f.appendTranscript(t, transcriptFiller(int(activity.MaxRead)-64<<10))
	want := clidoc.Activity{State: clidoc.ActivityAt, At: typed.Format(time.RFC3339)}
	doc, _ := f.facts(t, modeTestSession)
	if doc.Activity != want {
		t.Errorf("activity = %+v, want %+v from the checkpoint", doc.Activity, want)
	}

	// A second refresh keeps the time even though its own scan no longer
	// reaches the typed turn.
	if _, err := f.set(t, "auto", "--session", modeTestSession); err != nil {
		t.Fatal(err)
	}
	if st, _ = workspace.ReadSessionState(f.root, modeTestSession); st.Checkpoint == nil || st.Checkpoint.LastPersonAt == nil || !st.Checkpoint.LastPersonAt.Equal(typed) {
		t.Fatalf("refreshed checkpoint %+v, want the typed turn's time kept", st.Checkpoint)
	}

	// Grown past the read since the last refresh: beyond-read.
	f.appendTranscript(t, transcriptFiller(int(activity.MaxRead)+64<<10))
	doc, _ = f.facts(t, modeTestSession)
	if doc.Activity != (clidoc.Activity{State: clidoc.ActivityUnknown, Reason: clidoc.ActivityReasonBeyondRead}) {
		t.Errorf("activity = %+v, want unknown beyond-read", doc.Activity)
	}
}

// A busy state lock costs the checkpoint, not the command.
func TestActivityCheckpointBusyLockWarns(t *testing.T) {
	if testing.Short() {
		t.Skip("waits out the five-second lock timeout")
	}
	f := newModeFixture(t, "auto")
	start := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	f.writeTranscript(t, transcriptTurn(start.Format(time.RFC3339Nano), "human", "go"))
	holdStateLock(t, f.root, modeTestSession)

	var stderr strings.Builder
	c, err := resolveDispatchedSession(f.root, "test", modeTestSession)
	if err != nil {
		t.Fatal(err)
	}
	refreshActivityCheckpoint(t.Context(), c, &stderr)
	if !strings.Contains(stderr.String(), "could not save the activity checkpoint") {
		t.Errorf("stderr = %q, want the warning", stderr.String())
	}
}

// A state file of a newer schema costs the checkpoint silently: the
// command's own write already refused it, and the file is left as it was.
func TestActivityCheckpointNewerSchemaIsSilent(t *testing.T) {
	f := newModeFixture(t, "auto")
	start := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	f.writeTranscript(t, transcriptTurn(start.Format(time.RFC3339Nano), "human", "go"))
	path, err := workspace.SessionStatePath(f.root, modeTestSession)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	data := []byte(`{"schema":"niwa.session-state/v2","session_id":"` + modeTestSession + `",` +
		`"ledger":[{"at":"2026-12-01T09:30:00Z","kind":"outside-resume"}]}`)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}

	var stderr strings.Builder
	c, err := resolveDispatchedSession(f.root, "test", modeTestSession)
	if err != nil {
		t.Fatal(err)
	}
	refreshActivityCheckpoint(t.Context(), c, &stderr)
	if stderr.Len() != 0 {
		t.Errorf("stderr = %q, want nothing", stderr.String())
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(after, data) {
		t.Errorf("the state file changed: %q, %v", after, err)
	}
}
