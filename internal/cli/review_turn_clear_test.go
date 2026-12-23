package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/testutil/claudestub"
	"github.com/tsukumogami/niwa/internal/watch"
)

// giveNeedFields puts one review need in state on f's anchor for rec's
// session, records the wait on it, and writes the matching need fields into
// rec. It returns the need's identity. A settled need is settled through the
// stand-in only, after the wait was set, as a person's answer would be.
func giveNeedFields(rec *watch.StagedRecord, f *needKoto, state string) string {
	f.anchor = watch.ReviewAnchor(rec.SessionID)
	id := f.add(digestOf("LGTM"), watch.KotoNeedOpen)
	f.setWait([][]string{{id}})
	f.find(id).state = state
	rec.KotoSession = f.anchor
	rec.Needs = []watch.ReviewNeedRecord{{Lane: watch.LaneReview, Digest: digestOf("LGTM"),
		DraftedCommit: watch.RecordDraftedCommit(*rec), Identity: id, State: state}}
	rec.WaitID, rec.WaitNames = f.waitID, []string{id}
	return id
}

// clearRecord is a review record holding a session id of the UUID form.
func clearRecord(t *testing.T) watch.StagedRecord {
	rec := reviewRowRecord(t.TempDir())
	rec.ReapKey = "reap-1"
	return rec
}

// A record with no koto session and no needs or wait makes no koto call and
// comes back as it was.
func TestReviewWaitClear_NoKotoFieldsNoCall(t *testing.T) {
	asked := stubNeedKoto(t, newFakeKoto(t).run)
	rec := clearRecord(t)
	for _, kind := range []string{retaskCallerReviewFollowup, retaskCallerWatch, retaskCallerWake} {
		got, cleared, err := clearReviewWaitBeforeTurn(context.Background(), kind, t.TempDir(), rec)
		if err != nil || cleared || got.WaitID != "" || got.NeedNote != nil {
			t.Fatalf("%s: (%+v, %v, %v), want the record back untouched", kind, got, cleared, err)
		}
	}
	if *asked != 0 {
		t.Fatalf("koto was asked %d times for a record with no koto fields", *asked)
	}
}

// Only the kinds that give a review a turn clear its wait; any other kind is
// refused not-dispatched with nothing cleared and no koto call.
func TestReviewWaitClear_OtherKindsRefused(t *testing.T) {
	f := newFakeKoto(t)
	asked := stubNeedKoto(t, f.run)
	rec := clearRecord(t)
	giveNeedFields(&rec, f, watch.KotoNeedOpen)
	for _, kind := range []string{retaskCallerCLI, retaskCallerObserve, retaskCallerAuthorityChange, "made-up"} {
		_, cleared, err := clearReviewWaitBeforeTurn(context.Background(), kind, t.TempDir(), rec)
		var cr *reviewClearRefusal
		if !errors.As(err, &cr) || cr.Word != retaskNotDispatched || cleared {
			t.Errorf("%s: (%v, %v), want not-dispatched", kind, cleared, err)
		}
	}
	if *asked != 0 || f.wait == nil {
		t.Fatalf("koto asked %d times, wait %v; want nothing cleared", *asked, f.wait)
	}
}

// A record whose need fields niwa didn't write is refused invalid-record
// without a koto call.
func TestReviewWaitClear_InvalidRecord(t *testing.T) {
	f := newFakeKoto(t)
	asked := stubNeedKoto(t, f.run)
	rec := clearRecord(t)
	giveNeedFields(&rec, f, watch.KotoNeedOpen)
	rec.KotoSession = "anchor-someone-else"
	_, _, err := clearReviewWaitBeforeTurn(context.Background(), retaskCallerReviewFollowup, t.TempDir(), rec)
	var cr *reviewClearRefusal
	if !errors.As(err, &cr) || cr.Word != retaskInvalidRecord || *asked != 0 {
		t.Fatalf("err %v, koto asked %d times; want invalid-record and no call", err, *asked)
	}
}

// A clear koto refuses, with the wait still standing, refuses the turn; a
// note written for a settled need goes back, since that wait's wake can
// still come.
func TestReviewWaitClear_RefusedClear(t *testing.T) {
	f := newFakeKoto(t)
	stubNeedKoto(t, f.run)
	root := t.TempDir()
	rec := clearRecord(t)
	giveNeedFields(&rec, f, watch.KotoNeedSettled)
	if err := watch.SaveStagedRecord(root, rec); err != nil {
		t.Fatal(err)
	}
	f.fail["wait clear"] = 1
	got, cleared, err := clearReviewWaitBeforeTurn(context.Background(), retaskCallerReviewFollowup, root, rec)
	var cr *reviewClearRefusal
	if !errors.As(err, &cr) || cr.Word != reviewWaitClearFailed || cleared {
		t.Fatalf("(%v, %v), want wait-clear-failed", cleared, err)
	}
	if f.wait == nil || got.NeedNote != nil {
		t.Fatalf("wait %v, note %+v; want the wait standing and no note", f.wait, got.NeedNote)
	}
	if saved, err := watch.LoadStagedRecord(root, rec.Handle); err != nil || saved.NeedNote != nil {
		t.Fatalf("saved record %+v (%v); the note should have gone back", saved, err)
	}
	if f.count("wait show") < 2 {
		t.Errorf("the wait wasn't read again after the failed clear: calls %v", f.calls)
	}
}

// A clear that reports failure but did end the wait is a wait ended: the
// second read shows none, and the turn goes ahead.
func TestReviewWaitClear_FailedClearThenNoWait(t *testing.T) {
	f := newFakeKoto(t)
	stubNeedKoto(t, func(ctx context.Context, args ...string) ([]byte, int, error) {
		out, code, err := f.run(ctx, args...)
		if strings.Join(args[:2], " ") == "wait clear" {
			return refusal("timeout", "", "the clear timed out"), 2, nil
		}
		return out, code, err
	})
	rec := clearRecord(t)
	giveNeedFields(&rec, f, watch.KotoNeedOpen)
	got, cleared, err := clearReviewWaitBeforeTurn(context.Background(), retaskCallerWatch, t.TempDir(), rec)
	if err != nil || !cleared || got.WaitID != "" || len(got.WaitNames) != 0 {
		t.Fatalf("(%+v, %v, %v), want the wait read as ended", got, cleared, err)
	}
}

// The clear note is saved before the clear when the wait names a settled
// need.
func TestReviewWaitClear_NoteBeforeClear(t *testing.T) {
	f := newFakeKoto(t)
	root := t.TempDir()
	rec := clearRecord(t)
	id := giveNeedFields(&rec, f, watch.KotoNeedSettled)
	waitID := rec.WaitID
	var noteAtClear *watch.NeedNote
	stubNeedKoto(t, func(ctx context.Context, args ...string) ([]byte, int, error) {
		if strings.Join(args[:2], " ") == "wait clear" {
			if saved, err := watch.LoadStagedRecord(root, rec.Handle); err == nil {
				noteAtClear = saved.NeedNote
			}
		}
		return f.run(ctx, args...)
	})
	got, cleared, err := clearReviewWaitBeforeTurn(context.Background(), retaskCallerReviewFollowup, root, rec)
	if err != nil || !cleared {
		t.Fatalf("(%v, %v)", cleared, err)
	}
	if noteAtClear == nil || noteAtClear.Cause != watch.NoteCauseClear || noteAtClear.Need != id || noteAtClear.WaitID != waitID {
		t.Fatalf("note on disk at the clear = %+v", noteAtClear)
	}
	if text := sessionlist.ReviewNeedNoteText(got); !strings.Contains(text, "hasn't been told") || !strings.Contains(text, "follow-up") {
		t.Fatalf("note text = %q", text)
	}
}

// clearProbe wraps f so the moment of the clear is seen: the transcript's
// prompts, the fixture's events and the staged record as they stood then.
type clearProbe struct {
	prompts []string
	events  []string
	note    *watch.NeedNote
	seen    bool
}

func probeClear(t *testing.T, fx *watchContinueFixture, f *needKoto) *clearProbe {
	p := &clearProbe{}
	stubNeedKoto(t, func(ctx context.Context, args ...string) ([]byte, int, error) {
		if strings.Join(args[:2], " ") == "wait clear" {
			p.seen = true
			p.prompts, _ = claudestub.TranscriptPrompts(sessionattach.TranscriptPath(fx.home, fx.inst, watchCharSessionID))
			p.events = fx.eventLog()
			if rec, err := watch.LoadStagedRecord(fx.root, watchContinueHandle); err == nil {
				p.note = rec.NeedNote
			}
		}
		return f.run(ctx, args...)
	})
	return p
}

// A follow-up ends the review's wait before its turn reaches the session:
// at the clear the wake hasn't run and the transcript doesn't hold the text.
// A wait naming a settled need gets the note first, and the delivered
// follow-up removes it.
func TestReviewFollowup_ClearsTheWaitBeforeTheTurn(t *testing.T) {
	for _, state := range []string{watch.KotoNeedOpen, watch.KotoNeedSettled} {
		t.Run(state, func(t *testing.T) {
			f := newFakeKoto(t)
			fx := newFollowupFixture(t, false, func(_ *watchContinueFixture, s *watchContinueSetup) {
				giveNeedFields(&s.Record, f, state)
			})
			p := probeClear(t, fx, f)
			if _, _, err := fx.followup(t, false, false); err != nil {
				t.Fatalf("follow-up refused: %v", err)
			}
			if !p.seen {
				t.Fatal("the wait was never cleared")
			}
			if slices.Contains(p.events, "wake") || slices.Contains(p.prompts, followupText) {
				t.Fatalf("at the clear: events %q, prompts %q; the turn went first", p.events, p.prompts)
			}
			if state == watch.KotoNeedSettled && (p.note == nil || p.note.Cause != watch.NoteCauseClear) {
				t.Fatalf("no clear note on disk at the clear: %+v", p.note)
			}
			prompts, _ := claudestub.TranscriptPrompts(sessionattach.TranscriptPath(fx.home, fx.inst, watchCharSessionID))
			if len(prompts) == 0 || prompts[len(prompts)-1] != followupText {
				t.Fatalf("the turn = %q, want the follow-up", prompts)
			}
			rec := fx.loadRecord(t)
			if f.wait != nil || rec.WaitID != "" || rec.NeedNote != nil {
				t.Fatalf("koto wait %v, record wait %q, note %+v; want no wait and no note", f.wait, rec.WaitID, rec.NeedNote)
			}
			if rec.KotoSession == "" || len(rec.Needs) != 1 {
				t.Fatalf("the need fields went: %+v", rec)
			}
		})
	}
}

// A clear koto refuses refuses the follow-up with wait-clear-failed: the
// clear runs after the stop, so the session is left stopped, but nothing is
// sent and the record is as it was.
func TestReviewFollowup_RefusedClear(t *testing.T) {
	f := newFakeKoto(t)
	fx := newFollowupFixture(t, false, func(_ *watchContinueFixture, s *watchContinueSetup) {
		giveNeedFields(&s.Record, f, watch.KotoNeedOpen)
	})
	stubNeedKoto(t, f.run)
	f.fail["wait clear"] = 1
	before := fx.recordBytes(t)
	_, _, err := fx.followup(t, false, false)
	if err == nil {
		t.Fatal("the follow-up was sent")
	}
	if reason, _ := refusalReasonAndDetail(err); reason != reviewWaitClearFailed || !strings.Contains(err.Error(), reviewUnchangedNote) {
		t.Fatalf("refusal %v (reason %q), want %s with the unchanged note", err, reason, reviewWaitClearFailed)
	}
	if wakes := wakeCalls(fx.calls(t)); len(wakes) != 0 {
		t.Fatalf("wakes %q, want none", wakes)
	}
	if got := fx.recordBytes(t); string(got) != string(before) {
		t.Fatalf("the record changed:\n%s\n%s", before, got)
	}
	if f.wait == nil {
		t.Fatal("the wait is gone")
	}
}

// A follow-up whose clear is refused leaves the review stopped with nothing
// sent, since PreDeliver runs after the core's stop. The next pass's prune
// still reads the session as live (its job entry stays after a stop), so it
// keeps the review: the record, its needs, its wait and its instance, with no
// withdrawal and no discard.
func TestReviewFollowup_RefusedClearKeptByTheNextPass(t *testing.T) {
	f := newFakeKoto(t)
	var id string
	fx := newFollowupFixture(t, false, func(_ *watchContinueFixture, s *watchContinueSetup) {
		id = giveNeedFields(&s.Record, f, watch.KotoNeedOpen)
	})
	stubNeedKoto(t, f.run)
	stubReviewKoto(t, true)
	stubReviewListing(t, &removal.Listing{Err: os.ErrInvalid})
	f.fail["wait clear"] = 1
	if _, _, err := fx.followup(t, false, false); err == nil {
		t.Fatal("the follow-up was sent")
	}
	if !slices.Contains(fx.eventLog(), "stop:"+watchCharShortID) || slices.Contains(fx.eventLog(), "wake") {
		t.Fatalf("events %q; want the session stopped and not woken", fx.eventLog())
	}
	waitID := f.waitID

	f.calls = nil
	var out bytes.Buffer
	requested := map[string]bool{watch.HandledIdentity("acme", "widget", 7): true}
	pruneStagedRecords(context.Background(), &out, fx.root, fx.client, requested, nil)
	if strings.Contains(out.String(), "no longer live") || strings.Contains(out.String(), "discard") {
		t.Fatalf("the pass discarded the stopped review:\n%s", out.String())
	}
	rec, err := watch.LoadStagedRecord(fx.root, watchContinueHandle)
	if err != nil {
		t.Fatalf("the record is gone: %v\n%s", err, out.String())
	}
	if rec.KotoSession == "" || len(rec.Needs) != 1 || rec.Needs[0].Identity != id || rec.Needs[0].State != watch.KotoNeedOpen {
		t.Fatalf("the need fields changed: %+v", rec)
	}
	if f.wait == nil || f.waitID != waitID || rec.WaitID != waitID {
		t.Fatalf("koto wait %v (%s), record wait %q; want the wait %s kept", f.wait, f.waitID, rec.WaitID, waitID)
	}
	if f.count("decisions answer") != 0 || f.count("wait clear") != 0 {
		t.Fatalf("the pass withdrew or cleared: %v", f.calls)
	}
	// The pass did read the stopped review's needs and wait, as an idle
	// review's, and kept them, rather than skipping it.
	if f.count("wait show") == 0 || rec.State != watch.StateFresh {
		t.Fatalf("koto calls %v, state %q; want the wait read and the review kept fresh", f.calls, rec.State)
	}
	if _, err := os.Stat(fx.inst); err != nil {
		t.Fatalf("the instance went: %v", err)
	}
	if d := fx.fakes.destroyed; d != nil && len(*d) != 0 {
		t.Fatalf("destroyed %v", *d)
	}
}

// A failed clear whose second read shows no wait lets the follow-up go.
func TestReviewFollowup_FailedClearThenNoWait(t *testing.T) {
	f := newFakeKoto(t)
	fx := newFollowupFixture(t, false, func(_ *watchContinueFixture, s *watchContinueSetup) {
		giveNeedFields(&s.Record, f, watch.KotoNeedOpen)
	})
	stubNeedKoto(t, func(ctx context.Context, args ...string) ([]byte, int, error) {
		out, code, err := f.run(ctx, args...)
		if strings.Join(args[:2], " ") == "wait clear" {
			return nil, -1, errors.New("killed")
		}
		return out, code, err
	})
	if _, _, err := fx.followup(t, false, false); err != nil {
		t.Fatalf("follow-up refused: %v", err)
	}
	if wakes := wakeCalls(fx.calls(t)); len(wakes) != 1 {
		t.Fatalf("wakes %q, want one", wakes)
	}
}

// A follow-up given the record a watch pass wrote need fields into after the
// guard read it works on the record read under the lock: the need fields stay,
// and the replace note the pass left is removed on delivery.
func TestReviewFollowup_TakesTheRecordReadUnderTheLock(t *testing.T) {
	f := newFakeKoto(t)
	fx := newFollowupFixture(t, false, nil)
	stubNeedKoto(t, f.run)
	stale := fx.loadRecord(t)
	rec := stale
	id := giveNeedFields(&rec, f, watch.KotoNeedOpen)
	rec.NeedNote = &watch.NeedNote{Cause: watch.NoteCauseReplace, WaitID: rec.WaitID, Need: id, At: "2026-12-20T10:00:00Z"}
	if err := watch.SaveStagedRecord(fx.root, rec); err != nil {
		t.Fatal(err)
	}
	cmd, _, _ := newWatchCharCmd()
	cmd.SetContext(context.Background())
	if err := runReviewFollowup(cmd, reviewMatch{Root: fx.root, Record: stale}, watchContinueHandle, followupText, false, false); err != nil {
		t.Fatalf("follow-up refused: %v", err)
	}
	got := fx.loadRecord(t)
	if got.KotoSession != rec.KotoSession || len(got.Needs) != 1 || got.NeedNote != nil || f.wait != nil {
		t.Fatalf("record after = %+v, koto wait %v; want the need fields kept, no note and no wait", got, f.wait)
	}
}

// A continuation ends the wait after its preWake and before the wake, and
// a delivered continuation removes the note.
func TestContinueReview_ClearsTheWaitBeforeTheWake(t *testing.T) {
	f := newFakeKoto(t)
	fx := newWatchContinueFixture(t, false, func(_ *watchContinueFixture, s *watchContinueSetup) {
		giveNeedFields(&s.Record, f, watch.KotoNeedSettled)
	})
	p := probeClear(t, fx, f)
	out, _, err := fx.run(t)
	if err != nil || !strings.Contains(out, "continued review") {
		t.Fatalf("continuation: %v\n%s", err, out)
	}
	if !p.seen || !slices.Contains(p.events, "fetch") || slices.Contains(p.events, "wake") {
		t.Fatalf("events at the clear %q; want after the fetch and before the wake", p.events)
	}
	if p.note == nil || p.note.Cause != watch.NoteCauseClear {
		t.Fatalf("no clear note on disk at the clear: %+v", p.note)
	}
	rec := fx.loadRecord(t)
	if f.wait != nil || rec.WaitID != "" || rec.NeedNote != nil || rec.ContinuationHalted != "" {
		t.Fatalf("record after = %+v, koto wait %v", rec, f.wait)
	}
}

// A continuation whose clear koto refuses defers with wait-clear-failed:
// nothing is woken and the pending marker is cleared.
func TestContinueReview_RefusedClearDefers(t *testing.T) {
	f := newFakeKoto(t)
	fx := newWatchContinueFixture(t, false, func(_ *watchContinueFixture, s *watchContinueSetup) {
		giveNeedFields(&s.Record, f, watch.KotoNeedOpen)
	})
	stubNeedKoto(t, f.run)
	f.fail["wait clear"] = 1
	out, _, err := fx.run(t)
	if err != nil {
		t.Fatalf("continuation: %v", err)
	}
	assertDeferLine(t, out, reviewWaitClearFailed)
	if slices.Contains(fx.eventLog(), "wake") {
		t.Fatalf("woken: %q", fx.eventLog())
	}
	if rec := fx.loadRecord(t); rec.ContinuationHalted != "" || rec.WaitID == "" || f.wait == nil {
		t.Fatalf("record after = %+v, koto wait %v", rec, f.wait)
	}
}

// A continuation handed the sweep's record from before a pass wrote need
// fields keeps them: its marker and outcome writes start from the record read
// under the lock.
func TestContinueReview_TakesTheRecordReadUnderTheLock(t *testing.T) {
	f := newFakeKoto(t)
	fx := newWatchContinueFixture(t, false, nil)
	stubNeedKoto(t, f.run)
	stale := fx.loadRecord(t)
	rec := stale
	giveNeedFields(&rec, f, watch.KotoNeedOpen)
	if err := watch.SaveStagedRecord(fx.root, rec); err != nil {
		t.Fatal(err)
	}
	cmd, out, _ := newWatchCharCmd()
	if err := continueReview(cmd, fx.root, fx.root, "", fx.client, watchCharPR, stale, fx.plan); err != nil || !strings.Contains(out.String(), "continued review") {
		t.Fatalf("continuation: %v\n%s", err, out.String())
	}
	got := fx.loadRecord(t)
	if got.KotoSession != rec.KotoSession || len(got.Needs) != 1 || got.WaitID != "" || f.wait != nil {
		t.Fatalf("record after = %+v, koto wait %v; want the need fields kept and the wait gone", got, f.wait)
	}
}

// A follow-up against a real koto in a temporary store: the need raised and
// its wait recorded, the follow-up ends the wait before its turn.
func TestReviewFollowup_ClearAgainstKoto(t *testing.T) {
	run := realNeedKoto(t)
	fx := newFollowupFixture(t, false, nil)
	scratch := t.TempDir()
	c := watch.NeedClient{Run: run, Anchor: watch.ReviewAnchor(watchCharSessionID), ScratchDir: scratch}
	ctx := context.Background()
	rec := fx.loadRecord(t)
	if err := c.Open(ctx, rec.SessionID, rec.ReapKey, fx.root); err != nil {
		t.Fatalf("opening the anchor: %v", err)
	}
	need := watch.ReviewNeed{Handle: rec.Handle, Owner: rec.Owner, Repo: rec.Repo, Number: rec.Number,
		DraftedCommit: watch.RecordDraftedCommit(rec), Digest: digestOf("LGTM")}
	id, err := c.Raise(ctx, need)
	if err != nil {
		t.Fatalf("raising: %v", err)
	}
	if err := c.SetWait(ctx, [][]string{{id}}); err != nil {
		t.Fatalf("setting the wait: %v", err)
	}
	w, err := c.Wait(ctx)
	if err != nil || !w.InEffect {
		t.Fatalf("wait %+v, %v", w, err)
	}
	rec.KotoSession = c.Anchor
	rec.Needs = []watch.ReviewNeedRecord{{Lane: watch.LaneReview, Digest: need.Digest, DraftedCommit: need.DraftedCommit, Identity: id, State: watch.KotoNeedOpen}}
	rec.WaitID, rec.WaitNames = w.ID, []string{id}
	if err := watch.SaveStagedRecord(fx.root, rec); err != nil {
		t.Fatal(err)
	}
	var wokenAtClear bool
	stubNeedKoto(t, func(ctx context.Context, args ...string) ([]byte, int, error) {
		if strings.Join(args[:2], " ") == "wait clear" {
			wokenAtClear = slices.Contains(fx.eventLog(), "wake")
		}
		return run(ctx, args...)
	})
	if _, _, err := fx.followup(t, false, false); err != nil {
		t.Fatalf("follow-up refused: %v", err)
	}
	if wokenAtClear {
		t.Fatal("the wake ran before the clear")
	}
	if w, err := c.Wait(ctx); err != nil || w.InEffect {
		t.Fatalf("koto's wait after the follow-up = %+v, %v", w, err)
	}
	if got := fx.loadRecord(t); got.WaitID != "" || len(got.Needs) != 1 {
		t.Fatalf("record after = %+v", got)
	}
}
