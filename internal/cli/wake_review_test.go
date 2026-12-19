package cli

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/wake"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const passWatchShort = "4b1c2222"

// newReviewPassFixture is the pass fixture with its waits command answering
// the met wait for the watch review instead of the dispatched worker, and
// the review's view standing in for the staged record read.
func newReviewPassFixture(t *testing.T) *wakePassFixture {
	t.Helper()
	f := newWakePassFixture(t)
	f.writeConfig(t, answersTable("waits", f.script(t, "waits-review.sh", "cat >/dev/null\necho '"+waitsTestDoc(passWatchSession)+"'\n")))
	old := wakeResolveReview
	t.Cleanup(func() { wakeResolveReview = old })
	wakeResolveReview = func(root, sid, inst string) (workerView, error) {
		rec := watch.StagedRecord{Handle: "h1", SessionID: sid, ShortID: passWatchShort, InstancePath: inst}
		return workerView{SessionID: sid, ShortID: passWatchShort, InstancePath: inst, Root: root, Staged: &rec, WithholdCredentials: true}, nil
	}
	return f
}

// A review with a met wait is handed to retaskCore and held
// review-path-missing by the wake's PreStop: its record names the wait and
// the met item, nothing is sent, and a second pass logs nothing new.
func TestWakePassHoldsAReviewReviewPathMissing(t *testing.T) {
	f := newReviewPassFixture(t)
	f.turnOn(t)
	out := f.run(t)
	if len(f.cores) != 1 || f.cores[0] != passWatchSession {
		t.Fatalf("retaskCore was handed %v, want only the review %s", f.cores, passWatchSession)
	}
	if f.sent != 0 {
		t.Fatalf("%d turns sent to a review", f.sent)
	}
	if !strings.Contains(out, passWatchSession+": not woken for wait "+passWait+": "+wakeReasonReviewPathMissing) {
		t.Errorf("the pass's output doesn't say the review was held:\n%s", out)
	}
	rec, err := wake.ReadRecord(f.home, passWatchSession)
	if err != nil {
		t.Fatal(err)
	}
	if rec.State != wake.StateHeld || rec.Reason != wakeReasonReviewPathMissing || rec.WaitID != passWait || len(rec.Met) != 1 {
		t.Fatalf("record = %+v, want held %s for %s with its met item", rec, wakeReasonReviewPathMissing, passWait)
	}
	before := reviewLogLines(t, f.home)
	f.run(t)
	if f.sent != 0 {
		t.Fatalf("%d turns sent to a review on the second pass", f.sent)
	}
	if after := reviewLogLines(t, f.home); len(after) != len(before) {
		t.Errorf("the second pass logged %d new lines for the review's standing hold: %+v", len(after)-len(before), after[len(before):])
	}
}

// A live idle review is held review-path-missing too, not running: the hold
// says why it's never woken, whatever its process does.
func TestWakePassHoldsALiveIdleReviewReviewPathMissing(t *testing.T) {
	f := newReviewPassFixture(t)
	f.turnOn(t)
	f.state = liveIdle
	f.run(t)
	rec, err := wake.ReadRecord(f.home, passWatchSession)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Reason != wakeReasonReviewPathMissing {
		t.Errorf("a live idle review is held %q, want %s", rec.Reason, wakeReasonReviewPathMissing)
	}
}

// With the switch off a review is still held review-path-missing: that
// reason comes before the switch, so status names it.
func TestWakePassHoldsAReviewBeforeTheSwitch(t *testing.T) {
	f := newReviewPassFixture(t)
	f.run(t)
	rec, err := wake.ReadRecord(f.home, passWatchSession)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Reason != wakeReasonReviewPathMissing {
		t.Errorf("with the switch off a review is held %q, want %s", rec.Reason, wakeReasonReviewPathMissing)
	}
}

// A watch mapping no staged record names is skipped with a line, and never
// reaches retaskCore: a mapping alone isn't trusted.
func TestWakePassSkipsAReviewWithNoStagedRecord(t *testing.T) {
	f := newWakePassFixture(t)
	f.writeConfig(t, answersTable("waits", f.script(t, "waits-review.sh", "cat >/dev/null\necho '"+waitsTestDoc(passWatchSession)+"'\n")))
	f.turnOn(t)
	out := f.run(t)
	for _, sid := range f.cores {
		if sid == passWatchSession {
			t.Fatal("a review with no staged record was handed to retaskCore")
		}
	}
	if !strings.Contains(out, passWatchSession+": skipped: "+errNoStagedReview.Error()) {
		t.Errorf("the pass doesn't say it skipped the review:\n%s", out)
	}
	if _, err := wake.ReadRecord(f.home, passWatchSession); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a skipped review has a wake record (err %v)", err)
	}
}

// resolveWakeReview builds watch's own view from the staged record that names
// the session, and refuses a record whose instance isn't the mapping's or
// whose ids niwa wouldn't pass to a command.
func TestResolveWakeReviewBuildsWatchsView(t *testing.T) {
	root := t.TempDir()
	inst := t.TempDir()
	save := func(rec watch.StagedRecord) {
		t.Helper()
		if err := watch.SaveStagedRecord(root, rec); err != nil {
			t.Fatal(err)
		}
	}
	save(watch.StagedRecord{Handle: "h1", Owner: "acme", Repo: "api", Number: 42, SessionID: passWatchSession, ShortID: passWatchShort, InstancePath: inst})
	v, err := resolveWakeReview(root, passWatchSession, inst)
	if err != nil {
		t.Fatal(err)
	}
	if v.Staged == nil || v.Record != nil || v.SessionID != passWatchSession || v.ShortID != passWatchShort || v.InstancePath != inst || v.Root != root || !v.WithholdCredentials {
		t.Errorf("view = %+v, want watch's view of the staged review", v)
	}
	if v.dispatchID() != "" {
		t.Errorf("a review's dispatch id = %q, want none", v.dispatchID())
	}
	if _, err := resolveWakeReview(root, passWatchSession, t.TempDir()); err == nil {
		t.Error("a mapping naming another instance than the staged record resolved")
	}
	if _, err := resolveWakeReview(root, "4b1c0000-9999-4999-8999-999999999999", inst); !errors.Is(err, errNoStagedReview) {
		t.Errorf("a session no record names: err %v, want %v", err, errNoStagedReview)
	}
	save(watch.StagedRecord{Handle: "h2", Owner: "acme", Repo: "api", Number: 43, SessionID: "4b1c0000-8888-4888-8888-888888888888", ShortID: "a/b", InstancePath: inst})
	if _, err := resolveWakeReview(root, "4b1c0000-8888-4888-8888-888888888888", inst); err == nil || errors.Is(err, errNoStagedReview) {
		t.Errorf("an unsafe short id: err %v, want a refusal", err)
	}
}

// The wake runs the launch record checks only for a target that has one: a
// review, which has none, skips them as watch's continuation does.
func TestRunsOptionChecksAsksTheViewForTheWake(t *testing.T) {
	staged := watch.StagedRecord{}
	for _, tc := range []struct {
		kind string
		v    workerView
		want bool
	}{
		{retaskCallerWake, workerView{Record: &workspace.LaunchRecord{}}, true},
		{retaskCallerWake, workerView{Staged: &staged}, false},
		{retaskCallerCLI, workerView{}, true},
		{retaskCallerObserve, workerView{}, true},
		{retaskCallerAuthorityChange, workerView{}, true},
		{retaskCallerWatch, workerView{Staged: &staged}, false},
	} {
		if got := runsOptionChecks(tc.kind, tc.v); got != tc.want {
			t.Errorf("runsOptionChecks(%s, record %v) = %v, want %v", tc.kind, tc.v.Record != nil, got, tc.want)
		}
	}
}

// Status says what a review-path-missing hold means.
func TestWakeStatusSaysAReviewIsntWokenYet(t *testing.T) {
	got := wakeReleaseText(t.TempDir(), passWatchSession, wakeReasonReviewPathMissing)
	if !strings.Contains(got, "niwa watch review") || !strings.Contains(got, "niwa watch continues it") {
		t.Errorf("release text = %q", got)
	}
}

// reviewLogLines are the wake log's entries for the watch review under home.
func reviewLogLines(t *testing.T, home string) []wake.Entry {
	t.Helper()
	es, err := wake.ReadLog(home)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	var out []wake.Entry
	for _, e := range es {
		if e.SessionID == passWatchSession {
			out = append(out, e)
		}
	}
	return out
}
