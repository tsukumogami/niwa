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

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/watch"
)

// giveTwoLaneNeeds gives rec an open review need and an open prompt need on
// f's anchor, each in an item of its own in the wait, and returns their
// identities.
func giveTwoLaneNeeds(rec *watch.StagedRecord, f *needKoto) (review, prompt string) {
	review = giveNeedFields(rec, f, watch.KotoNeedOpen)
	prompt = f.add(digestOf("prompt"), watch.KotoNeedOpen)
	rec.Needs = append(rec.Needs, watch.ReviewNeedRecord{Lane: watch.LanePrompt, Identity: prompt, State: watch.KotoNeedOpen})
	f.setWait([][]string{{review}, {prompt}})
	rec.WaitID, rec.WaitNames = f.waitID, []string{review, prompt}
	return review, prompt
}

// kotoNoAnswer is a koto seam that can't be run.
func kotoNoAnswer(t *testing.T) *int {
	t.Helper()
	asked := 0
	prev := reviewNeedKotoFunc
	reviewNeedKotoFunc = func(context.Context, string) (watch.KotoRunner, string, func(), error) {
		asked++
		return nil, "", nil, errors.New("koto isn't on PATH")
	}
	t.Cleanup(func() { reviewNeedKotoFunc = prev })
	return &asked
}

// removalRecord stages a review whose instance holds nothing the removal
// rule keeps, for discardStagedRecord.
func removalRecord(t *testing.T, root string) watch.StagedRecord {
	t.Helper()
	inst := makeReapInstance(t, root, "test-ws+watch-acme-widget-7-0a1b2c3d")
	rec := watch.StagedRecord{
		Handle: "watch-acme-widget-7", Owner: watchCharPR.Owner, Repo: watchCharPR.Repo, Number: watchCharPR.Number,
		URL: watchCharPR.URL, InstancePath: inst, SessionID: rbSessionB, ShortID: "0b000000",
		DraftPath: filepath.Join(inst, watch.DefaultDraftRelPath), DispatchedSHA: watchCharHeadSHA,
	}
	return rec
}

func saveRecord(t *testing.T, root string, rec watch.StagedRecord) {
	t.Helper()
	if err := watch.SaveStagedRecord(root, rec); err != nil {
		t.Fatal(err)
	}
}

func recordThere(root, handle string) bool {
	_, err := watch.LoadStagedRecord(root, handle)
	return err == nil
}

// Each automatic removal withdraws every open need, in both lanes, and
// confirms none is open before anything is removed; then the wait goes, and
// the review with it.
func TestDiscardStagedRecord_WithdrawsFirst(t *testing.T) {
	root, _, _ := watchFactsEnv(t)
	f := newFakeKoto(t)
	rec := removalRecord(t, root)
	giveTwoLaneNeeds(&rec, f)
	saveRecord(t, root, rec)
	var atFirst struct {
		seen, record, instance bool
	}
	stubNeedKoto(t, func(ctx context.Context, args ...string) ([]byte, int, error) {
		if strings.Join(args[:2], " ") == "decisions answer" && !atFirst.seen {
			atFirst.seen = true
			atFirst.record = recordThere(root, rec.Handle)
			_, err := os.Stat(rec.InstancePath)
			atFirst.instance = err == nil
		}
		return f.run(ctx, args...)
	})
	var out bytes.Buffer
	if !discardStagedRecord(&out, root, rec.Handle, rec, "session no longer live", removalpass.NewRemovalGate(root, removeStepWatchDiscard, &out)) {
		t.Fatalf("kept:\n%s", out.String())
	}
	if !atFirst.seen || !atFirst.record || !atFirst.instance {
		t.Fatalf("at the first withdrawal: %+v; want the record and instance still there", atFirst)
	}
	for _, n := range f.needs {
		if n.state != watch.KotoNeedWithdrawn {
			t.Errorf("need %s is %s, want withdrawn", n.id, n.state)
		}
	}
	answers := slices.Index(f.calls, "decisions answer")
	confirm := slices.Index(f.calls[answers+2:], "decisions raised")
	if f.wait != nil || confirm < 0 || f.count("wait clear") != 1 {
		t.Fatalf("calls %v, wait %v; want both withdrawn, a confirming read, then the clear", f.calls, f.wait)
	}
	assertInstanceGone(t, rec.InstancePath)
	if recordThere(root, rec.Handle) {
		t.Fatal("the record is still there")
	}
}

// When koto can't answer, the whole review is kept with a line saying why,
// and the next pass tries again.
func TestDiscardStagedRecord_KotoUnreadableKeepsTheReview(t *testing.T) {
	for name, setup := range map[string]func(t *testing.T, f *needKoto){
		"koto can't run":    func(t *testing.T, _ *needKoto) { kotoNoAnswer(t) },
		"needs unreadable":  func(t *testing.T, f *needKoto) { stubNeedKoto(t, f.run); f.fail["decisions raised"] = 1 },
		"withdrawal fails":  func(t *testing.T, f *needKoto) { stubNeedKoto(t, f.run); f.fail["decisions answer"] = 9 },
		"clear fails":       func(t *testing.T, f *needKoto) { stubNeedKoto(t, f.run); f.fail["wait clear"] = 1 },
		"confirm can't run": func(t *testing.T, f *needKoto) { stubNeedKoto(t, confirmFails(f)) },
	} {
		t.Run(name, func(t *testing.T) {
			root, _, _ := watchFactsEnv(t)
			f := newFakeKoto(t)
			rec := removalRecord(t, root)
			giveTwoLaneNeeds(&rec, f)
			saveRecord(t, root, rec)
			setup(t, f)
			var out bytes.Buffer
			if discardStagedRecord(&out, root, rec.Handle, rec, "session no longer live", removalpass.NewRemovalGate(root, removeStepWatchDiscard, &out)) {
				t.Fatalf("discarded:\n%s", out.String())
			}
			assertInstanceListed(t, root, rec.InstancePath)
			if !recordThere(root, rec.Handle) {
				t.Fatal("the record is gone")
			}
			if !strings.Contains(out.String(), "niwa watch: kept staged review for acme/widget#7 (handle watch-acme-widget-7): session no longer live, but ") ||
				!strings.Contains(out.String(), "the next pass tries again") {
				t.Fatalf("no line saying why it was kept:\n%s", out.String())
			}
		})
	}
}

// confirmFails is f, except that the read confirming no need is open fails.
func confirmFails(f *needKoto) watch.KotoRunner {
	raised := 0
	return func(ctx context.Context, args ...string) ([]byte, int, error) {
		if strings.Join(args[:2], " ") == "decisions raised" {
			raised++
			if raised == 2 {
				return refusal("io", "", "the store can't be read"), 2, nil
			}
		}
		return f.run(ctx, args...)
	}
}

// A record with no koto session makes no koto call, as before.
func TestDiscardStagedRecord_NoKotoSessionNoCall(t *testing.T) {
	root, _, _ := watchFactsEnv(t)
	asked := kotoNoAnswer(t)
	rec := removalRecord(t, root)
	saveRecord(t, root, rec)
	var out bytes.Buffer
	if !discardStagedRecord(&out, root, rec.Handle, rec, "session no longer live", removalpass.NewRemovalGate(root, removeStepWatchDiscard, &out)) {
		t.Fatalf("kept:\n%s", out.String())
	}
	if *asked != 0 {
		t.Fatalf("koto asked %d times", *asked)
	}
}

// When the pre-removal command keeps the instance, nothing is withdrawn.
func TestDiscardStagedRecord_GateKeepsWithdrawsNothing(t *testing.T) {
	root, _, _ := watchFactsEnv(t)
	f := newFakeKoto(t)
	asked := stubNeedKoto(t, f.run)
	rec := removalRecord(t, root)
	giveTwoLaneNeeds(&rec, f)
	saveRecord(t, root, rec)
	var out bytes.Buffer
	gate := removalpass.NewRemovalGate(root, removeStepWatchDiscard, &out)
	gate.Loaded, gate.CfgErr = true, errors.New("the test's setting can't be read")
	if discardStagedRecord(&out, root, rec.Handle, rec, "session no longer live", gate) {
		t.Fatalf("discarded:\n%s", out.String())
	}
	if *asked != 0 || f.count("decisions answer") != 0 {
		t.Fatalf("koto asked %d times, calls %v; want nothing withdrawn", *asked, f.calls)
	}
	if !recordThere(root, rec.Handle) {
		t.Fatal("the record is gone")
	}
}

// A record whose need fields niwa didn't write is kept whole with
// invalid-record, and koto isn't asked.
func TestDiscardStagedRecord_InvalidRecordKeepsTheReview(t *testing.T) {
	root, _, _ := watchFactsEnv(t)
	f := newFakeKoto(t)
	asked := stubNeedKoto(t, f.run)
	rec := removalRecord(t, root)
	giveTwoLaneNeeds(&rec, f)
	rec.Needs[0].Digest = "not-a-digest"
	saveRecord(t, root, rec)
	var out bytes.Buffer
	if discardStagedRecord(&out, root, rec.Handle, rec, "session no longer live", removalpass.NewRemovalGate(root, removeStepWatchDiscard, &out)) {
		t.Fatalf("discarded:\n%s", out.String())
	}
	if *asked != 0 || !strings.Contains(out.String(), watch.NeedOutcomeInvalidRecord) || !recordThere(root, rec.Handle) {
		t.Fatalf("koto asked %d times; record there %v; output:\n%s", *asked, recordThere(root, rec.Handle), out.String())
	}
	assertInstanceListed(t, root, rec.InstancePath)
}

// A need a person answered just before the withdrawal isn't withdrawn, and
// the pass's output says so.
func TestDiscardStagedRecord_SettledNeedSaid(t *testing.T) {
	root, _, _ := watchFactsEnv(t)
	f := newFakeKoto(t)
	stubNeedKoto(t, f.run)
	rec := removalRecord(t, root)
	review, _ := giveTwoLaneNeeds(&rec, f)
	saveRecord(t, root, rec)
	f.beforeWithdraw = func(n *fakeNeed) {
		if f.identity(n) == review {
			n.state = watch.KotoNeedSettled
		}
	}
	var out bytes.Buffer
	if !discardStagedRecord(&out, root, rec.Handle, rec, "session no longer live", removalpass.NewRemovalGate(root, removeStepWatchDiscard, &out)) {
		t.Fatalf("kept:\n%s", out.String())
	}
	if st := f.find(review).state; st != watch.KotoNeedSettled {
		t.Fatalf("the answered need is %s", st)
	}
	if !strings.Contains(out.String(), "need "+review+" was answered by a person, so it isn't withdrawn") {
		t.Fatalf("the answer was dropped without a word:\n%s", out.String())
	}
}

// discardJSON runs niwa watch discard <handle> --json and returns its one
// review entry and exit code.
func (d *discardEnv) discardJSON(t *testing.T, handle string) (clidoc.WatchDiscardReview, string, int) {
	t.Helper()
	out, errOut, err := d.discardNamed(t, handle, discardOpts{jsonOut: true})
	doc := decodeDiscard(t, out)
	if len(doc.Reviews) != 1 {
		t.Fatalf("reviews %+v\n%s", doc.Reviews, errOut)
	}
	return doc.Reviews[0], errOut, discardExit(err)
}

// discardWithNeeds is a discard harness whose review for PR 2 holds an open
// review need and an open prompt need on f's anchor.
func discardWithNeeds(t *testing.T) (*discardEnv, *needKoto, watch.StagedRecord, string, string) {
	t.Helper()
	d := newDiscardEnv(t, threeStagedPRs())
	d.destroyForReal()
	f := newFakeKoto(t)
	rec := d.recordFor(t, 2)
	review, prompt := giveTwoLaneNeeds(&rec, f)
	saveRecord(t, d.root, rec)
	return d, f, rec, review, prompt
}

// Discard withdraws every open need and confirms none is open before it
// marks the pull request or touches the session, ends the wait after, and
// then removes the review.
func TestWatchDiscardNeeds_WithdrawsThenClears(t *testing.T) {
	d, f, rec, _, _ := discardWithNeeds(t)
	var touched []string
	stubNeedKoto(t, func(ctx context.Context, args ...string) ([]byte, int, error) {
		verb := strings.Join(args[:2], " ")
		if (verb == "decisions answer" || verb == "wait clear") && (len(d.claude.stops)+len(d.claude.rms)+len(*d.destroyed) > 0) {
			touched = append(touched, verb)
		}
		return f.run(ctx, args...)
	})
	res, errOut, code := d.discardJSON(t, rec.Handle)
	if code != 0 || res.Outcome != clidoc.WatchDiscarded {
		t.Fatalf("exit %d, %+v\n%s", code, res, errOut)
	}
	if len(touched) != 0 {
		t.Fatalf("%v ran after the session or instance was touched", touched)
	}
	for _, n := range f.needs {
		if n.state != watch.KotoNeedWithdrawn {
			t.Errorf("need %s is %s", n.id, n.state)
		}
	}
	last := slices.Index(f.calls, "wait clear")
	if f.wait != nil || last < 0 || slices.Index(f.calls, "decisions answer") > last {
		t.Fatalf("calls %v, wait %v", f.calls, f.wait)
	}
	assertInstanceGone(t, rec.InstancePath)
}

// A withdrawal that fails after another succeeded keeps the review at the
// needs step, exits 1, and records the wait again without the withdrawn need.
func TestWatchDiscardNeeds_WithdrawalFailure(t *testing.T) {
	d, f, rec, review, prompt := discardWithNeeds(t)
	answers := 0
	stubNeedKoto(t, func(ctx context.Context, args ...string) ([]byte, int, error) {
		if strings.Join(args[:2], " ") == "decisions answer" {
			answers++
			if answers == 2 {
				return refusal("io", "", "the store is busy"), 2, nil
			}
		}
		return f.run(ctx, args...)
	})
	res, errOut, code := d.discardJSON(t, rec.Handle)
	if code != 1 || res.Outcome != clidoc.WatchKept || res.Step != clidoc.DiscardStepNeeds || res.Answer != clidoc.AnswerCouldNotCheck {
		t.Fatalf("exit %d, %+v\n%s", code, res, errOut)
	}
	if f.find(review).state != watch.KotoNeedWithdrawn || f.find(prompt).state != watch.KotoNeedOpen {
		t.Fatalf("needs %+v %+v", f.find(review), f.find(prompt))
	}
	if len(f.wait) != 1 || !slices.Equal(f.wait[0], []string{prompt}) {
		t.Fatalf("wait %v, want it recorded again on the open need alone", f.wait)
	}
	if len(*d.destroyed) != 0 || len(d.claude.stops) != 0 || !recordThere(d.root, rec.Handle) {
		t.Fatalf("something was removed: destroyed %v, stops %v", *d.destroyed, d.claude.stops)
	}
	saved, _ := watch.LoadStagedRecord(d.root, rec.Handle)
	if !slices.Equal(saved.WaitNames, []string{prompt}) {
		t.Errorf("record's wait names %v", saved.WaitNames)
	}

	// A rerun with koto answering finishes it.
	stubNeedKoto(t, f.run)
	if res, errOut, code := d.discardJSON(t, rec.Handle); code != 0 || res.Outcome != clidoc.WatchDiscarded {
		t.Fatalf("rerun: exit %d, %+v\n%s", code, res, errOut)
	}
}

// A need already answered during the discard isn't withdrawn, and discard
// says so.
func TestWatchDiscardNeeds_SettledNeedSaid(t *testing.T) {
	d, f, rec, review, _ := discardWithNeeds(t)
	stubNeedKoto(t, f.run)
	f.beforeWithdraw = func(n *fakeNeed) {
		if f.identity(n) == review {
			n.state = watch.KotoNeedSettled
		}
	}
	res, errOut, code := d.discardJSON(t, rec.Handle)
	if code != 0 || res.Outcome != clidoc.WatchDiscarded {
		t.Fatalf("exit %d, %+v\n%s", code, res, errOut)
	}
	if f.find(review).state != watch.KotoNeedSettled || !strings.Contains(errOut, "need "+review+" was answered by a person") {
		t.Fatalf("state %s; output:\n%s", f.find(review).state, errOut)
	}
}

// A failed clear stops at the wait step and exits 1; a rerun picks up and
// finishes.
func TestWatchDiscardNeeds_FailedClear(t *testing.T) {
	d, f, rec, _, _ := discardWithNeeds(t)
	stubNeedKoto(t, f.run)
	f.fail["wait clear"] = 1
	res, errOut, code := d.discardJSON(t, rec.Handle)
	if code != 1 || res.Step != clidoc.DiscardStepWait || len(*d.destroyed) != 0 || len(d.claude.stops) != 0 {
		t.Fatalf("exit %d, %+v, destroyed %v\n%s", code, res, *d.destroyed, errOut)
	}
	if res, errOut, code := d.discardJSON(t, rec.Handle); code != 0 || res.Outcome != clidoc.WatchDiscarded || f.wait != nil {
		t.Fatalf("rerun: exit %d, %+v, wait %v\n%s", code, res, f.wait, errOut)
	}
}

// A record whose need fields niwa didn't write is kept whole with
// invalid-record; koto isn't asked.
func TestWatchDiscardNeeds_InvalidRecord(t *testing.T) {
	d, f, rec, _, _ := discardWithNeeds(t)
	asked := stubNeedKoto(t, f.run)
	rec.KotoSession = "anchor-someone-else"
	saveRecord(t, d.root, rec)
	res, errOut, code := d.discardJSON(t, rec.Handle)
	if code != 1 || res.Step != clidoc.DiscardStepNeeds || res.Answer != clidoc.AnswerHeld || !strings.Contains(res.Reason, watch.NeedOutcomeInvalidRecord) {
		t.Fatalf("exit %d, %+v\n%s", code, res, errOut)
	}
	if *asked != 0 || len(*d.destroyed) != 0 || len(d.claude.stops) != 0 {
		t.Fatalf("koto asked %d, destroyed %v, stops %v", *asked, *d.destroyed, d.claude.stops)
	}
}

// A review that never had a need or an anchor is discarded when koto is
// missing or too old, with no koto call.
func TestWatchDiscardNeeds_NoAnchorWithoutKoto(t *testing.T) {
	d := newDiscardEnv(t, threeStagedPRs())
	d.destroyForReal()
	stubReviewKoto(t, false)
	asked := kotoNoAnswer(t)
	rec := d.recordFor(t, 2)
	res, errOut, code := d.discardJSON(t, rec.Handle)
	if code != 0 || res.Outcome != clidoc.WatchDiscarded || *asked != 0 {
		t.Fatalf("exit %d, %+v, koto asked %d\n%s", code, res, *asked, errOut)
	}
}
