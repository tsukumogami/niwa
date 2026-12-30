package removalpass

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/sessionhold"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// goneReview is the staged review of heldSession on a machine where Claude Code
// writes no process records: its instance and its job entry are gone, and
// another session's entry is there.
func goneReview(t *testing.T) *heldFixture {
	t.Helper()
	f := newHeldFixture(t)
	f.stage(t, "review_a-0a1b2c3d", heldSession)
	f.jobEntry(t, otherSession, f.root, "")
	must(t, os.RemoveAll(f.instance))
	must(t, os.RemoveAll(f.sessionsDir()))
	return f
}

func (f *heldFixture) stage(t *testing.T, handle, session string) {
	t.Helper()
	must(t, watch.SaveStagedRecord(f.root, watch.StagedRecord{Handle: handle, SessionID: session, InstancePath: f.instance}))
}

func (f *heldFixture) askGone() KeepWhy {
	why, _ := f.askGoneWake()
	return why
}

func (f *heldFixture) askGoneWake() (why KeepWhy, wake bool) {
	q := f.ask(f.instance)
	q.Sessions = []OpenSession{{ID: heldSession}}
	why, wake, _ = GoneReviewHold(q)
	return why, wake
}

// The record of a review whose instance is gone may go although niwa can't tell
// whether its session is open, and stays when any one of the conditions fails.
func TestGoneReviewHold(t *testing.T) {
	f := goneReview(t)
	q := f.ask(f.instance)
	wantUntold(t, OpenHold(q), sessionhold.ReasonOpenElsewhereUnknown, f.sessionsDir())
	wantFree(t, f.askGone())

	const unknown = sessionhold.ReasonOpenElsewhereUnknown
	// JOBS stands for the jobs folder.
	ownEntry := "it still has the job entry JOBS/" + heldSession[:8]
	link := func(t *testing.T, at string) {
		must(t, os.RemoveAll(at))
		must(t, os.Symlink(filepath.Join(t.TempDir(), "nothing"), at))
	}
	file := func(t *testing.T, at string) {
		must(t, os.RemoveAll(at))
		must(t, os.WriteFile(at, nil, 0o600))
	}
	for name, tc := range map[string]struct {
		change func(*testing.T, *heldFixture)
		held   bool
		word   string
	}{
		"the instance is there":                               {func(t *testing.T, f *heldFixture) { must(t, os.Mkdir(f.instance, 0o700)) }, false, "something is at "},
		"a link that leads nowhere is where the instance was": {func(t *testing.T, f *heldFixture) { link(t, f.instance) }, false, "something is at "},
		"the folder the instance was in is missing": {func(t *testing.T, f *heldFixture) {
			f.instance = filepath.Join(t.TempDir(), "unmounted", filepath.Base(f.instance))
			f.stage(t, "review_a-0a1b2c3d", heldSession)
		}, false, "whether its instance is gone"},
		"a file is where the instance's folder was": {func(t *testing.T, f *heldFixture) {
			at := filepath.Join(t.TempDir(), "disk")
			file(t, at)
			f.instance = filepath.Join(at, filepath.Base(f.instance))
			f.stage(t, "review_a-0a1b2c3d", heldSession)
		}, false, ""},
		"the job entry is there": {func(t *testing.T, f *heldFixture) { f.jobEntry(t, heldSession, f.instance, "") }, false, ownEntry},
		"a job entry of the name leads nowhere": {func(t *testing.T, f *heldFixture) {
			link(t, filepath.Join(f.jobsDir(), heldSession[:8]))
		}, false, ownEntry},
		"a job entry of its name gives another session": {func(t *testing.T, f *heldFixture) {
			dir := filepath.Join(f.jobsDir(), heldSession[:8])
			must(t, os.Mkdir(dir, 0o700))
			must(t, os.WriteFile(filepath.Join(dir, "state.json"), []byte(`{"sessionId":"`+thirdSession+`"}`), 0o600))
		}, false, ownEntry},
		"another job entry says the session runs under it": {func(t *testing.T, f *heldFixture) {
			f.jobEntry(t, thirdSession, f.root, heldSession)
		}, false, "it still has the job entry JOBS/" + thirdSession[:8]},
		"another job entry can't be read": {func(t *testing.T, f *heldFixture) {
			dir := filepath.Join(f.jobsDir(), "zz")
			must(t, os.Mkdir(dir, 0o700))
			must(t, os.WriteFile(filepath.Join(dir, "state.json"), []byte("{"), 0o600))
		}, false, "JOBS/zz"},
		"the jobs folder is missing":      {func(t *testing.T, f *heldFixture) { must(t, os.RemoveAll(f.jobsDir())) }, false, "folder JOBS can't be listed"},
		"the jobs folder can't be listed": {func(t *testing.T, f *heldFixture) { file(t, f.jobsDir()) }, false, "JOBS readable"},
		"the sessions folder is there and holds a program": {func(t *testing.T, f *heldFixture) {
			must(t, os.MkdirAll(f.sessionsDir(), 0o700))
			f.open(t, "held", heldSession)
		}, true, sessionhold.ReasonOpenElsewhere},
		"the sessions folder is there and holds a damaged record": {func(t *testing.T, f *heldFixture) {
			must(t, os.MkdirAll(f.sessionsDir(), 0o700))
			f.open(t, "can't tell", heldSession)
		}, false, unknown},
		"the sessions folder is there":             {func(t *testing.T, f *heldFixture) { must(t, os.MkdirAll(f.sessionsDir(), 0o700)) }, false, "is there now"},
		"the sessions folder can't be listed":      {func(t *testing.T, f *heldFixture) { file(t, f.sessionsDir()) }, false, unknown},
		"the sessions folder is a link to nowhere": {func(t *testing.T, f *heldFixture) { link(t, f.sessionsDir()) }, false, "is there now"},
		"a registered hold":                        {func(t *testing.T, f *heldFixture) { f.write(t, f.hold()) }, true, heldSession},
		"a registered hold that can't be read":     {func(t *testing.T, f *heldFixture) { f.writeText(t, heldSession, "{") }, false, heldSession},
		"a mapping of another session names the folder": {func(t *testing.T, f *heldFixture) {
			f.mapSession(t, f.instance, thirdSession, thirdDispatch)
		}, false, thirdSession},
		"a staged record of another session names the folder": {func(t *testing.T, f *heldFixture) {
			f.stage(t, "review_b-0a1b2c3d", thirdSession)
		}, false, thirdSession},
		"a staged record without a session names the folder": {func(t *testing.T, f *heldFixture) {
			f.stage(t, "review_b-0a1b2c3d", "")
		}, false, "review_b-0a1b2c3d"},
		"a staged record that can't be read": {func(t *testing.T, f *heldFixture) {
			dir := filepath.Dir(stagedPath(t, f.root))
			must(t, os.WriteFile(filepath.Join(dir, "review_b-0a1b2c3d.json"), []byte("{"), 0o600))
		}, false, "review_b-0a1b2c3d"},
		"a damaged record of another instance": {func(t *testing.T, f *heldFixture) {
			other := f.addInstance(t, "ws+b-bbbbbbbb", otherDispatch)
			f.mapSession(t, other, otherSession, otherDispatch)
			record := filepath.Join(workspace.SessionsDir(f.root), otherSession+".json")
			must(t, os.WriteFile(record, []byte("{"), 0o600))
		}, false, otherSession + ".json"},
		"a wake owed to the session": {oweWake, false, "niwa stopped it"},
	} {
		t.Run(name, func(t *testing.T) {
			f := goneReview(t)
			tc.change(t, f)
			why, wake := f.askGoneWake()
			word := strings.ReplaceAll(tc.word, "JOBS", f.jobsDir())
			if tc.held {
				wantHeld(t, why, word)
			} else {
				wantUntold(t, why, word)
			}
			if want := name == "a wake owed to the session"; wake != want {
				t.Errorf("wake %v, want %v", wake, want)
			}
		})
	}
}

func oweWake(t *testing.T, f *heldFixture) {
	home := filepath.Dir(f.claude)
	must(t, hostdir.EnsureObserverTree(home))
	stopped := time.Now().Add(-time.Hour)
	must(t, observe.WriteUnstickState(home, heldSession, observe.UnstickState{
		Updated: stopped, PendingWake: &observe.PendingWake{StoppedAt: stopped, TurnID: "call-1"},
	}))
}

// A session that is owed a wake and still has its job entry is kept for the wake,
// and the reason has no word on removing the session. Without the wake it says
// when to remove it, and when not to.
func TestGoneReviewHold_TheWakeComesBeforeTheJobEntry(t *testing.T) {
	f := goneReview(t)
	f.jobEntry(t, heldSession, f.instance, "")
	why, wake := f.askGoneWake()
	wantUntold(t, why, "only once its work is over and nobody has it open", "leave it when unsure")
	if wake {
		t.Errorf("a wake is given as the reason: %s", why.Reason)
	}
	oweWake(t, f)
	why, wake = f.askGoneWake()
	wantUntold(t, why, "niwa stopped it")
	if !wake || strings.Contains(why.Reason, "agent view") {
		t.Errorf("wake %v, reason: %s", wake, why.Reason)
	}
}

// The session's own mapping names the folder too, and is no other session's.
func TestGoneReviewHold_ItsOwnMapping(t *testing.T) {
	f := goneReview(t)
	f.mapSession(t, f.instance, heldSession, heldDispatch)
	wantFree(t, f.askGone())
}
