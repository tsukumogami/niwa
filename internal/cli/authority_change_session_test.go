package cli

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// recordSession has the launch record name id.
func (f *changeFixture) recordSession(t *testing.T, id string) {
	t.Helper()
	rec, err := workspace.ReadLaunchRecord(f.root, modeTestDispatch)
	if err != nil {
		t.Fatal(err)
	}
	rec.SessionID = id
	if err := workspace.WriteLaunchRecord(f.root, rec); err != nil {
		t.Fatal(err)
	}
}

func (f *changeFixture) entryPath() string {
	return filepath.Join(workspace.LineageDir(f.root), modeTestDispatch+".json")
}

func (f *changeFixture) launchPath(t *testing.T) string {
	t.Helper()
	path, err := workspace.LaunchRecordPath(f.root, modeTestDispatch)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func (f *changeFixture) addAuthority(t *testing.T) error {
	t.Helper()
	_, _, err := runChangeCommand(t, "--session", modeTestSession, "--add", "close-issue", "-w", f.root)
	return err
}

// wantUnusable fails the test unless err refuses with detail and the change
// wrote nothing and woke nothing.
func (f *changeFixture) wantUnusable(t *testing.T, err error, detail, root, instance string) {
	t.Helper()
	var wr *waitRefusal
	if !errors.As(err, &wr) || wr.word != clidoc.ReasonTargetUnusable || wr.detail != detail {
		t.Errorf("err = %v, want target-unusable: %s", err, detail)
	}
	if atRoot, inInstance := f.recordFiles(t); atRoot != root || inInstance != instance {
		t.Errorf("the refused change wrote the record:\n%s\n%s", atRoot, inInstance)
	}
	if f.wakes != 0 {
		t.Errorf("the refused change woke the session %d times", f.wakes)
	}
}

// The refusals of a change whose record is another session's, by the record that
// says so.
const (
	launchNamesOther = "niwa's launch record for this instance names session " + modeTestOther + ", not " + modeTestSession +
		", so nothing was changed; if a resume was cut short, run niwa resume " + modeTestOther + " again; to change " + modeTestOther +
		"'s authority, name it with --session"
	entryNamesOther = "niwa's lineage entry for this instance names session " + modeTestOther + ", not " + modeTestSession +
		", so nothing was changed; to change " + modeTestOther + "'s authority, name it with --session"
)

// A change asked for while the instance's launch is composed for another session
// waits for that, and then changes nothing.
func TestAuthorityChange_WaitsForAnotherSessionsLaunch(t *testing.T) {
	f := newChangeFixture(t)
	if err := launchreg.WritePending(f.instance); err != nil {
		t.Fatal(err)
	}
	key, err := launchreg.NewCallerKey()
	if err != nil {
		t.Fatal(err)
	}
	if err := launchreg.Register(t.Context(), launchreg.Registering{
		Root: f.root, Instance: f.instance, SessionID: modeTestOther, DispatchID: modeTestDispatch, CallerKey: key,
		Agent: "claude", Program: "a.program", CopyID: "copy-1",
	}); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	write := launchreg.WriteLaunchRecord
	t.Cleanup(func() { launchreg.WriteLaunchRecord = write })
	launchreg.WriteLaunchRecord = func(root string, rec workspace.LaunchRecord) error {
		go func() {
			_, _, err := runChangeCommand(t, "--session", modeTestSession, "--add", "close-issue", "-w", f.root)
			done <- err
		}()
		select {
		case err := <-done:
			t.Errorf("the change didn't wait: %v", err)
			done <- err
		case <-time.After(200 * time.Millisecond):
		}
		return write(root, rec)
	}
	if err := launchreg.Compose(t.Context(), launchreg.Composing{
		Root: f.root, Instance: f.instance, SessionID: modeTestOther, DispatchID: modeTestDispatch,
		Launch: workspace.LaunchRecord{Schema: workspace.LaunchRecordSchema, Agent: "claude", Settings: "{}", Env: map[string]string{}},
	}); err != nil {
		t.Fatal(err)
	}
	root, instance := f.recordFiles(t)
	f.wantUnusable(t, <-done, launchNamesOther, root, instance)
}

// The launch record says whose the authority record is when it names a session,
// and the lineage entry when it doesn't.
func TestAuthorityChange_WhoseRecordItIs(t *testing.T) {
	for name, tc := range map[string]struct {
		launch, entry string // the session each names, "" for none
		noLaunch      bool
		allowed       bool
	}{
		"right after a dispatch, with no session named": {allowed: true},
		"with no launch record and no session named":    {noLaunch: true, allowed: true},
		"after a dispatch": {launch: modeTestSession, entry: modeTestSession, allowed: true},
		// A resume moves the launch record to the new id and leaves the entry.
		"after a resume under a new id":             {launch: modeTestSession, entry: modeTestOther, allowed: true},
		"the old id after a resume under a new one": {launch: modeTestOther, entry: modeTestSession},
		"the entry alone names it":                  {entry: modeTestSession, allowed: true},
		"the entry alone names another":             {entry: modeTestOther},
		"no launch record, the entry names another": {noLaunch: true, entry: modeTestOther},
		"both name another":                         {launch: modeTestOther, entry: modeTestOther},
	} {
		t.Run(name, func(t *testing.T) {
			f := newChangeFixture(t)
			f.recordSession(t, tc.launch)
			if tc.noLaunch {
				if err := os.Remove(f.launchPath(t)); err != nil {
					t.Fatal(err)
				}
			}
			if tc.entry != "" {
				if err := workspace.CompleteLineageEntry(f.root, modeTestDispatch, tc.entry); err != nil {
					t.Fatal(err)
				}
			}
			root, instance := f.recordFiles(t)
			err := f.addAuthority(t)
			if !tc.allowed {
				want := entryNamesOther
				if tc.launch != "" {
					want = launchNamesOther
				}
				f.wantUnusable(t, err, want, root, instance)
				return
			}
			if err != nil || f.wakes != 1 {
				t.Errorf("err = %v after %d wakes", err, f.wakes)
			}
			if atRoot, _ := f.recordFiles(t); atRoot == root {
				t.Error("the change wasn't written")
			}
		})
	}
}

// With a record that says whose the authority record is and can't be read,
// nothing is changed. The entry isn't read while the launch record names a session.
func TestAuthorityChange_UnreadableSessionRecords(t *testing.T) {
	const what = ", which says which session this authority record belongs to (is malformed), so nothing was changed"
	for name, tc := range map[string]struct {
		broken func(f *changeFixture, t *testing.T) string
		launch string
		fine   bool
	}{
		"the launch record": {broken: func(f *changeFixture, t *testing.T) string { return f.launchPath(t) }, launch: modeTestSession},
		"the lineage entry": {broken: func(f *changeFixture, _ *testing.T) string { return f.entryPath() }},
		"the lineage entry, with a launch record that names the session": {
			broken: func(f *changeFixture, _ *testing.T) string { return f.entryPath() }, launch: modeTestSession, fine: true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newChangeFixture(t)
			f.recordSession(t, tc.launch)
			path := tc.broken(f, t)
			if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
				t.Fatal(err)
			}
			root, instance := f.recordFiles(t)
			if tc.fine {
				// An addition needs the entry for its own bounds, a removal doesn't.
				if _, _, err := runChangeCommand(t, "--session", modeTestSession, "--remove", "merge-pr", "-w", f.root); err != nil {
					t.Error(err)
				}
				return
			}
			f.wantUnusable(t, f.addAuthority(t), "niwa can't read "+path+what, root, instance)
		})
	}
}
