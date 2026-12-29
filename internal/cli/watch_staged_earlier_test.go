package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/watch"
)

// earlierWords are the words every command gives a session an older niwa
// staged, and what to run about it.
func earlierWords(rec watch.StagedRecord) []string {
	return []string{
		"an older niwa staged this session, and its settings aren't the ones this niwa requires",
		"Read the draft in " + rec.InstancePath,
		"have a person run niwa watch discard " + rec.Handle + " from a terminal",
	}
}

func assertEarlierWords(t *testing.T, what, got string, rec watch.StagedRecord) {
	t.Helper()
	for _, want := range earlierWords(rec) {
		if !strings.Contains(got, want) {
			t.Errorf("%s doesn't say %q:\n%s", what, want, got)
		}
	}
	if strings.Contains(got, "niwa retask") {
		t.Errorf("%s advises retask, which refuses this session too:\n%s", what, got)
	}
}

// earlierPruneFixture is a workspace with one live, fresh, idle review.
type earlierPruneFixture struct {
	root  string
	rec   watch.StagedRecord
	saves []watch.StagedRecord
}

func newEarlierPruneFixture(t *testing.T, places *watch.ReadPlaces) *earlierPruneFixture {
	t.Helper()
	lockTestHome(t)
	makeJobsDir(t)
	makeSessionsDir(t, defaultJobsDir())
	f := &earlierPruneFixture{root: t.TempDir()}
	f.rec = watch.StagedRecord{Handle: "old00001", Owner: "acme", Repo: "api", Number: 1, InstancePath: t.TempDir(),
		DispatchedSHA: "aaaa111", Source: watch.SourceGitHub, State: watch.StateFresh, ReadPlaces: places, SessionID: reapLiveSessionID}
	if err := watch.SaveStagedRecord(f.root, f.rec); err != nil {
		t.Fatal(err)
	}
	origLive := stagedInstanceLiveFunc
	stagedInstanceLiveFunc = func(_, _ string) bool { return true }
	t.Cleanup(func() { stagedInstanceLiveFunc = origLive })
	return f
}

func (f *earlierPruneFixture) pass() string {
	prs := []github.PRRef{{Owner: "acme", Repo: "api", Number: 1}}
	client := &fakeFreshnessClient{headByNum: map[int]github.PullHead{1: {SHA: "aaaa111"}}}
	var out bytes.Buffer
	pruneStagedRecords(context.Background(), &out, f.root, client, requestedIdentities(prs), polledRequests(prs))
	return out.String()
}

func (f *earlierPruneFixture) load(t *testing.T) watch.StagedRecord {
	t.Helper()
	rec, err := watch.LoadStagedRecord(f.root, f.rec.Handle)
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

// A pass says once that an older niwa staged a review, keeps the review, and
// says nothing of one with a recorded list.
func TestPruneSaysOnceThatAReviewWasStagedEarlier(t *testing.T) {
	f := newEarlierPruneFixture(t, nil)
	first, second := f.pass(), f.pass()
	assertEarlierWords(t, "the first pass", first, f.rec)
	if n := strings.Count(first+second, "older niwa"); n != 1 {
		t.Errorf("two passes say it %d times, want once:\n%s%s", n, first, second)
	}
	// Only the note changed: the review is as open as it was.
	got := f.load(t)
	if !got.StagedEarlierSaid {
		t.Error("the record holds no note")
	}
	got.StagedEarlierSaid = false
	if watch.RecordState(got) != watch.StateFresh || got.Decided != nil || got.ContinuationHalted != "" || got.ReadPlaces != nil {
		t.Errorf("the note changed more than itself: %+v", got)
	}

	f = newEarlierPruneFixture(t, testReadPlaces(t.TempDir()))
	if out := f.pass() + f.pass(); strings.Contains(out, "older niwa") || f.load(t).StagedEarlierSaid {
		t.Errorf("a review with a list got the line:\n%s", out)
	}
}

// While the note can't be written, the line comes again rather than get lost.
func TestPruneSaysItAgainWhenTheNoteIsLost(t *testing.T) {
	f := newEarlierPruneFixture(t, nil)
	orig := saveStagedRecordFunc
	t.Cleanup(func() { saveStagedRecordFunc = orig })
	saveStagedRecordFunc = func(string, watch.StagedRecord) error { return errors.New("disk full") }
	out := f.pass() + f.pass()
	saveStagedRecordFunc = orig
	out += f.pass() + f.pass()
	if n := strings.Count(out, "older niwa"); n != 3 {
		t.Errorf("said %d times, want twice without a note and once more with one:\n%s", n, out)
	}
}

// A document session staged earlier is kept, with a line that says so.
func TestPruneDocumentStagedEarlier(t *testing.T) {
	f := setupDecide(t)
	stubDestroyAll(t)
	f.rec.ReadPlaces = nil
	if err := watch.SaveStagedRecord(f.root, f.rec); err != nil {
		t.Fatal(err)
	}
	// A document session's kept line comes on every pass, so it says each
	// time what is true of this one, and not that its question waits.
	for range 2 {
		out := f.prunePass(t, true)
		assertEarlierWords(t, "the pass", out, f.rec)
		if strings.Contains(out, "is waiting on its acceptance question") {
			t.Errorf("the pass says the question can still be answered:\n%s", out)
		}
	}
	if !f.hasRecord(t) || pathGone(f.inst) || pathGone(f.store.Live) {
		t.Error("the pass removed something of the session")
	}
}

// Discard finds and ends a review the pass said the line about, as it does
// any other.
func TestDiscardAfterTheEarlierLine(t *testing.T) {
	d := newDiscardEnv(t, threeStagedPRs())
	d.destroyForReal()
	rec := d.recordFor(t, 2)
	rec.ReadPlaces = nil
	if err := watch.SaveStagedRecord(d.root, rec); err != nil {
		t.Fatal(err)
	}
	launches := d.launches
	d.pass(t)
	if !d.recordFor(t, 2).StagedEarlierSaid {
		t.Fatal("the record holds no note")
	}
	if got := d.stagedNumbers(t); d.launches != launches || !slices.Equal(got, []int{1, 2, 3}) {
		t.Fatalf("after the line %v are staged and %d launched; want the review still there and none beside it", got, d.launches-launches)
	}
	if out, errOut, err := d.discardNamed(t, rec.Handle, discardOpts{yes: true}); err != nil {
		t.Fatalf("discard: %v\n%s%s", err, out, errOut)
	}
	if got := d.stagedNumbers(t); !slices.Equal(got, []int{1, 3}) || !pathGone(rec.InstancePath) {
		t.Errorf("staged %v after the discard, want [1 3] and the instance gone", got)
	}
}

// open refuses before it looks at anything else, with the same words, when the
// recorded niwa still works and when the settings would pass otherwise.
func TestOpenRefusesASessionStagedEarlier(t *testing.T) {
	f := newWatchContinueFixture(t, true, nil)
	rec, err := watch.LoadStagedRecord(f.root, watchContinueHandle)
	if err != nil {
		t.Fatal(err)
	}
	rec.ReadPlaces = nil
	prev := readSavedOptionsFunc
	t.Cleanup(func() { readSavedOptionsFunc = prev })
	readSavedOptionsFunc = func(string, string) ([]string, error) {
		t.Error("the saved options were read first")
		return nil, os.ErrInvalid
	}
	err = checkOpenContained(context.Background(), rec, nil)
	if !errors.Is(err, errStagedEarlier) {
		t.Fatalf("err = %v, want %v", err, errStagedEarlier)
	}

	o := newWatchOpenFixture(t)
	o.containedErr = err
	o.rec.ReadPlaces = nil
	client := &fakeWatchOpenClient{requested: requestedPR(o.rec.Number), fakeFreshnessClient: fakeFreshnessClient{
		headByNum: map[int]github.PullHead{o.rec.Number: {SHA: o.rec.DispatchedSHA}}}}
	_, err = o.open(t, client)
	if err == nil || len(o.attached) != 0 || !o.recordKept(t) {
		t.Fatalf("attached %v, err %v; want a refusal that keeps the review", o.attached, err)
	}
	assertEarlierWords(t, "open", err.Error(), o.rec)

	d := setupDecide(t)
	d.rec.ReadPlaces = nil
	if err := watch.SaveStagedRecord(d.root, d.rec); err != nil {
		t.Fatal(err)
	}
	_, attached, err := d.openDocument(t)
	if err == nil || len(attached) != 0 {
		t.Fatalf("attached %v, err %v; want a document session refused", attached, err)
	}
	assertEarlierWords(t, "open of a document session", err.Error(), d.rec)
}

// decide refuses with the same words, under its own reason word.
func TestDecideRefusesASessionStagedEarlier(t *testing.T) {
	f := setupDecide(t)
	f.rec.ReadPlaces = nil
	if err := watch.SaveStagedRecord(f.root, f.rec); err != nil {
		t.Fatal(err)
	}
	_, _, err := runDecide(t, false, decideTestHandle, "accept")
	if decideWord(err) != decideStagedEarlier {
		t.Fatalf("err = %v, want %s", err, decideStagedEarlier)
	}
	assertEarlierWords(t, "decide", err.Error(), f.rec)
	f.assertNothingRecorded(t)
}

// A follow-up is refused before the session is stopped, and before the record's
// digests are looked at: no later pass gives this review the missing one.
func TestFollowupRefusesASessionStagedEarlier(t *testing.T) {
	for _, omit := range []bool{false, true} {
		f := newFollowupFixture(t, false, func(_ *watchContinueFixture, s *watchContinueSetup) { s.OmitLaunchDigest = omit })
		dropReadPlaces(t, f)
		before := f.recordBytes(t)
		_, _, err := f.followup(t, false, false)
		f.assertFollowupRefused(t, err, retaskInvalidRecord, before)
		if calls := f.calls(t); len(calls) != 0 {
			t.Errorf("claude was called: %v", calls)
		}
		rec, lerr := watch.LoadStagedRecord(f.root, watchContinueHandle)
		if lerr != nil {
			t.Fatal(lerr)
		}
		for _, want := range earlierWords(rec) {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the refusal doesn't say %q: %v", want, err)
			}
		}
	}
}

func dropReadPlaces(t *testing.T, f *watchContinueFixture) {
	t.Helper()
	rec, err := watch.LoadStagedRecord(f.root, watchContinueHandle)
	if err != nil {
		t.Fatal(err)
	}
	rec.ReadPlaces = nil
	if err := watch.SaveStagedRecord(f.root, rec); err != nil {
		t.Fatal(err)
	}
}

// A pass never picks such a review for a continuation, and a continuation that
// finds the list gone under the lock stops nothing.
func TestContinuationLeavesASessionStagedEarlier(t *testing.T) {
	f := newWatchContinueFixture(t, false, nil)
	if _, ok := continuableReviews(t, f)[watchContinueHandle]; !ok {
		t.Fatal("the fixture's review isn't one a pass continues")
	}
	rec, err := watch.LoadStagedRecord(f.root, watchContinueHandle)
	if err != nil {
		t.Fatal(err)
	}
	dropReadPlaces(t, f)
	if got := continuableReviews(t, f); len(got) != 0 {
		t.Errorf("a pass would continue %v", got)
	}
	wc := &watchContinuation{root: f.root, rec: rec, inst: f.inst, stderr: &bytes.Buffer{}}
	err = wc.preStop(context.Background(), workerSnapshot{})
	if err == nil {
		t.Fatal("the continuation went on")
	}
	for _, want := range earlierWords(rec) {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the defer line doesn't say %q: %v", want, err)
		}
	}
}

func continuableReviews(t *testing.T, f *watchContinueFixture) map[string]bool {
	t.Helper()
	_, recs, err := liveStagedSessions(t.Context(), f.root, f.plan.sandbox)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	for _, r := range recs {
		out[r.Handle] = true
	}
	return out
}

// The settings on disk are left as they were by every refusal.
func TestStagedEarlierRefusalsWriteNothing(t *testing.T) {
	f := newWatchContinueFixture(t, false, nil)
	dropReadPlaces(t, f)
	path := filepath.Join(f.inst, ".claude", "settings.json")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := watch.LoadStagedRecord(f.root, watchContinueHandle)
	if err != nil {
		t.Fatal(err)
	}
	_ = checkOpenContained(context.Background(), rec, nil)
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Errorf("the settings changed (%v)", err)
	}
}

// Such a review's wake is held once under invalid-record and never sent, since
// no later pass can help it. A state file the wake can't use is another
// refusal with its own word: it is given once the list is there, and takes
// nothing from the first while the list is missing.
func TestWakeHoldsASessionStagedEarlierOnce(t *testing.T) {
	for name, state := range map[string]func(string) string{"no state file": nil, "damaged state file": damagedState, "newer state file": newerState} {
		t.Run(name, func(t *testing.T) {
			f := newReviewWakeFixture(t, false, nil)
			f.turnOn(t)
			rec := f.loadRecord(t)
			places := rec.ReadPlaces
			rec.ReadPlaces = nil
			if err := watch.SaveStagedRecord(f.root, rec); err != nil {
				t.Fatal(err)
			}
			var path, data string
			if state != nil {
				data = state(watchCharSessionID)
				path = writeStateFile(t, f.root, watchCharSessionID, data)
			}
			before := f.recordBytes(t)
			var since time.Time
			for i := range 3 {
				out := f.pass(t)
				if i == 0 && !strings.Contains(out, "not woken for wait "+passWait+": "+retaskInvalidRecord) {
					t.Errorf("the pass doesn't give the word:\n%s", out)
				}
				if strings.Contains(out, retaskStateUnknown) {
					t.Errorf("the pass gives the state file's word:\n%s", out)
				}
				held := f.assertHeld(t, retaskInvalidRecord)
				if i == 0 {
					since = *held.HeldSince
				} else if !held.HeldSince.Equal(since) {
					t.Errorf("pass %d moved held_since from %v to %v", i+1, since, held.HeldSince)
				}
			}
			if got := logEvents(t, f.home); !slices.Equal(got, []string{"held:" + retaskInvalidRecord}) {
				t.Errorf("log after three passes = %v, want one held line", got)
			}
			f.assertNothingSent(t)
			if !bytes.Equal(f.recordBytes(t), before) {
				t.Error("the passes changed the staged record")
			}

			rec.ReadPlaces = places
			if err := watch.SaveStagedRecord(f.root, rec); err != nil {
				t.Fatal(err)
			}
			out := f.pass(t)
			if state == nil {
				f.assertDelivered(t)
				return
			}
			if !strings.Contains(out, retaskStateUnknown+": the session's state file "+path) || strings.Contains(out, retaskInvalidRecord) {
				t.Errorf("with the list back the pass doesn't name the state file alone:\n%s", out)
			}
			f.assertNothingSent(t)
			assertStateFile(t, path, data)
		})
	}
}
