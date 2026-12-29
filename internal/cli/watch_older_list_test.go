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

	"github.com/tsukumogami/niwa/internal/watch"
)

// listedByAnOlderNiwa saves rec with the list of an older niwa, which lacks a
// name this one always lists.
func listedByAnOlderNiwa(t *testing.T, root string, rec watch.StagedRecord) watch.StagedRecord {
	t.Helper()
	before := len(rec.ReadPlaces.Withheld)
	rec.ReadPlaces.Withheld = slices.DeleteFunc(slices.Clone(rec.ReadPlaces.Withheld), func(n string) bool { return n == "CLAUDE_CODE_MESSAGING_TOKEN" })
	if len(rec.ReadPlaces.Withheld) != before-1 {
		t.Fatalf("the staged list doesn't hold the name: %v", rec.ReadPlaces.Withheld)
	}
	if err := watch.SaveStagedRecord(root, rec); err != nil {
		t.Fatal(err)
	}
	return rec
}

// However a review staged with an older list goes, its pull request is staged
// again at the same commit only when niwa can tell it had no draft. A review
// with this niwa's list never is, whatever else it was refused for.
func TestARemovedReviewIsStagedAgainOnlyWithoutADraft(t *testing.T) {
	const saysAgain, saysUnread = "had no draft for", "couldn't be read"
	routes := map[string]func(*testing.T, *discardEnv, watch.StagedRecord) string{
		"discarded": func(t *testing.T, d *discardEnv, rec watch.StagedRecord) string {
			out, errOut, err := d.discardNamed(t, rec.Handle, discardOpts{yes: true})
			if err != nil {
				t.Fatalf("discard: %v\n%s%s", err, out, errOut)
			}
			return out + errOut
		},
		"its session is gone": func(t *testing.T, d *discardEnv, rec watch.StagedRecord) string {
			if err := os.RemoveAll(filepath.Join(d.jobsDir, rec.ShortID)); err != nil {
				t.Fatal(err)
			}
			return d.pass(t)
		},
	}
	for name, tc := range map[string]struct {
		older, draft, unreadable bool
		again                    bool
		says                     string
	}{
		"older list, no draft":         {older: true, again: true, says: saysAgain},
		"older list, a draft":          {older: true, draft: true},
		"older list, unreadable draft": {older: true, draft: true, unreadable: true, says: saysUnread},
		"this niwa's list, no draft":   {},
	} {
		for route, remove := range routes {
			t.Run(name+", "+route, func(t *testing.T) {
				d := newDiscardEnv(t, threeStagedPRs()[:1])
				rec := d.recordFor(t, 1)
				if tc.older {
					rec = listedByAnOlderNiwa(t, d.root, rec)
				} else if got := unlistedCredentials([]string{"FOO_TOKEN=x"}, strings.Join(rec.ReadPlaces.Withheld, " ")); !slices.Equal(got, []string{"FOO_TOKEN"}) {
					t.Fatalf("the review isn't one refused for another name: %v", got)
				}
				if tc.draft {
					writeTestFile(t, filepath.Join(rec.InstancePath, watch.DefaultDraftRelPath), keptRestageDraft)
				}
				if tc.unreadable {
					failDraftReads(t)
				}
				launches := d.launches
				out := remove(t, d, rec)
				if now, err := watch.LoadStagedRecord(d.root, rec.Handle); err == nil && now.InstancePath == rec.InstancePath && now.SessionID == rec.SessionID {
					t.Fatalf("the review is still staged:\n%s", out)
				}
				d.pass(t)
				d.pass(t)
				want := 0
				if tc.again {
					want = 1
				}
				if got := d.launches - launches; got != want {
					t.Errorf("staged %d more times at the same commit, want %d:\n%s", got, want, out)
				}
				for _, s := range []string{saysAgain, saysUnread} {
					if strings.Contains(out, s) != (s == tc.says) {
						t.Errorf("output says %q: %v, want %v:\n%s", s, s != tc.says, s == tc.says, out)
					}
				}
				if !tc.again {
					return
				}
				// The review staged again has this niwa's list, so it isn't
				// staged a third time.
				d.captureSessions(t)
				remove(t, d, d.recordFor(t, 1))
				d.pass(t)
				if got := d.launches - launches; got != 1 {
					t.Errorf("staged %d times after the second review went too, want 1", got)
				}
			})
		}
	}
}

// The review staged in place of one with an older list can be refused by the
// check for stored logins. Over the pull request's own files its head is tried
// once and recorded, and over a login on every pass until the login is gone.
// Either way it is staged once, at a head that can be checked.
func TestAReviewStagedAgainMeetsTheLoginCheck(t *testing.T) {
	for name, tc := range map[string]struct {
		refused func(*testing.T, string) // the clone that is refused
		says    string
		// recorded says that the refused head isn't tried again.
		recorded bool
	}{
		"files that can't be checked": {refused: deepFetch, recorded: true,
			says: "This pull request's head " + capPassHead(1) + " won't be reviewed; its next commit will be tried"},
		"a stored login": {refused: storeLogin, says: `holds a login under "remote.origin.url"`},
	} {
		t.Run(name, func(t *testing.T) {
			d := newDiscardEnv(t, threeStagedPRs()[:1])
			destroyInstanceFunc = realDestroyInstance // newDiscardEnv restores the original
			rec := listedByAnOlderNiwa(t, d.root, d.recordFor(t, 1))
			launches, fetches, refuse := d.launches, 0, true
			fetchPRHeadFunc = func(_ context.Context, _, _, checkoutDir, _ string) error { // newDiscardEnv restores the original
				fetches++
				if refuse {
					tc.refused(t, checkoutDir)
				} else {
					fakePRClone(t, checkoutDir)
				}
				return nil
			}
			check := func(when string, wantFetches, wantLaunches int, wantHead string) {
				t.Helper()
				handled, err := watch.LoadHandledSet(d.root)
				if err != nil {
					t.Fatal(err)
				}
				if got := handled[watch.HandledIdentity("acme", "widget", 1)]; fetches != wantFetches || d.launches-launches != wantLaunches || got != wantHead {
					t.Errorf("%s: %d fetches, %d launches, handled at %q, want %d, %d and %q", when, fetches, d.launches-launches, got, wantFetches, wantLaunches, wantHead)
				}
			}

			if out, errOut, err := d.discardNamed(t, rec.Handle, discardOpts{yes: true}); err != nil {
				t.Fatalf("discard: %v\n%s%s", err, out, errOut)
			}
			check("after the discard", 0, 0, "")
			pass := func() error {
				cmd, _, _ := newWatchCharCmd()
				return runWatchOnce(cmd, nil)
			}
			if err := pass(); err == nil || !strings.Contains(err.Error(), tc.says) {
				t.Errorf("the pass doesn't say %q: %v", tc.says, err)
			}
			if tc.recorded {
				check("after the refusal", 1, 0, capPassHead(1))
				if err := pass(); err != nil {
					t.Errorf("a pass at the recorded head: %v", err)
				}
				check("a pass at the recorded head", 1, 0, capPassHead(1))
				// As when the pull request has moved on from the recorded head.
				if err := watch.AppendHandled(d.root, "acme", "widget", 1, strings.Repeat("a", 40)); err != nil {
					t.Fatal(err)
				}
			} else {
				check("after the refusal", 1, 0, "")
				if err := pass(); err == nil || !strings.Contains(err.Error(), tc.says) {
					t.Errorf("the next pass doesn't say %q: %v", tc.says, err)
				}
				check("a second refusal", 2, 0, "")
			}

			refuse = false
			before := fetches
			for range 2 {
				if err := pass(); err != nil {
					t.Fatal(err)
				}
			}
			check("once it can be checked", before+1, 1, capPassHead(1))
		})
	}
}

// When the list of handled pull requests can't be read, the mark stays and the
// line says so.
func TestAnUnreadableHandledListKeepsTheMark(t *testing.T) {
	root, inst := t.TempDir(), t.TempDir()
	rec := watch.StagedRecord{Handle: "old00001", Owner: "acme", Repo: "api", Number: 1, InstancePath: inst, DispatchedSHA: "aaaa111"}
	rec.ReadPlaces = &watch.ReadPlaces{}
	if err := os.MkdirAll(filepath.Join(root, ".niwa", "watch-handled"), 0o755); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	readOlderReview(rec).settle(&out, root, rec)
	if !strings.Contains(out.String(), "acme/api#1 stays recorded as reviewed") || !strings.Contains(out.String(), "handled-set") {
		t.Errorf("output %q doesn't say the mark stays and why", out.String())
	}
}

// A draft an earlier turn wrote is for that turn's commit, and one written since
// the last delivery is for the commit delivered. Anything that isn't plainly a
// missing draft is unread.
func TestReadOlderReview(t *testing.T) {
	const older, newer = "aaaa111", "bbbb222"
	delivered := time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano)
	draftAt := func(rec watch.StagedRecord) string { return filepath.Join(rec.InstancePath, watch.DefaultDraftRelPath) }
	for name, tc := range map[string]struct {
		set     func(*testing.T, *watch.StagedRecord)
		drafted string
		unread  bool
	}{
		"no draft":       {},
		"an empty draft": {set: func(t *testing.T, r *watch.StagedRecord) { writeTestFile(t, draftAt(*r), "") }},
		"the earlier turn's draft": {drafted: older, set: func(t *testing.T, r *watch.StagedRecord) {
			writeTestFile(t, draftAt(*r), "one")
			r.DeliveredAt = delivered
			r.DeliveredDraftDigest, _ = reviewDraftDigest(*r)
		}},
		"a draft since the delivery": {drafted: newer, set: func(t *testing.T, r *watch.StagedRecord) {
			writeTestFile(t, draftAt(*r), "one")
			r.DeliveredAt = delivered
			r.DeliveredDraftDigest, _ = reviewDraftDigest(*r)
			writeTestFile(t, draftAt(*r), "two")
		}},
		"no commit":        {unread: true, set: func(_ *testing.T, r *watch.StagedRecord) { r.DispatchedSHA = "" }},
		"no instance":      {unread: true, set: func(_ *testing.T, r *watch.StagedRecord) { r.InstancePath += "-gone"; r.DraftPath = "" }},
		"a link there":     {unread: true, set: func(t *testing.T, r *watch.StagedRecord) { linkTestFile(t, "elsewhere", draftAt(*r)) }},
		"a folder there":   {unread: true, set: func(t *testing.T, r *watch.StagedRecord) { writeTestFile(t, filepath.Join(draftAt(*r), "x"), "x") }},
		"outside of it":    {unread: true, set: func(_ *testing.T, r *watch.StagedRecord) { r.DraftPath = "/elsewhere/draft.md" }},
		"reading it fails": {unread: true, set: func(t *testing.T, r *watch.StagedRecord) { writeTestFile(t, draftAt(*r), "one"); failDraftReads(t) }},
	} {
		t.Run(name, func(t *testing.T) {
			rec := watch.StagedRecord{Owner: "acme", Repo: "api", Number: 1, InstancePath: t.TempDir(), DispatchedSHA: newer, DraftedCommit: older, ReadPlaces: &watch.ReadPlaces{}}
			if tc.set != nil {
				tc.set(t, &rec)
			}
			got := readOlderReview(rec)
			if got == nil || got.drafted != tc.drafted || (got.unread != "") != tc.unread {
				t.Errorf("read %+v, want a draft for %q, unread %v", got, tc.drafted, tc.unread)
			}
		})
	}
	for name, rec := range map[string]watch.StagedRecord{
		"a document session": {Kind: watch.RecordKindDocument, InstancePath: t.TempDir(), DispatchedSHA: newer, ReadPlaces: &watch.ReadPlaces{}},
		"a halted review":    {ContinuationHalted: newer, InstancePath: t.TempDir(), DispatchedSHA: older, ReadPlaces: &watch.ReadPlaces{}},
	} {
		if got := readOlderReview(rec); got != nil {
			t.Errorf("%s is read as a review with an older list: %+v", name, got)
		}
	}
}

func linkTestFile(t *testing.T, target, path string) {
	t.Helper()
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
}

// When the head moves, a pass doesn't wake a review staged with an older list
// or mark the new head, and says once what to do. A draft for the older head
// stays, and the new head is staged once the review is gone.
func TestAPassLeavesAReviewWithAnOlderListAsItIs(t *testing.T) {
	for name, draft := range map[string]bool{"no draft": false, "a draft for the older head": true} {
		t.Run(name, func(t *testing.T) {
			p := newWatchPassFixture(t, nil)
			rec := listedByAnOlderNiwa(t, p.root, p.loadRecord(t))
			if draft {
				writeTestFile(t, rec.DraftPath, keptRestageDraft)
			}
			first, err := p.pass(t)
			if err != nil {
				t.Fatal(err)
			}
			second, err := p.pass(t)
			if err != nil {
				t.Fatal(err)
			}
			if stops, wakes := p.counts(t); stops != 0 || wakes != 0 {
				t.Errorf("%d stops and %d wakes, want none", stops, wakes)
			}
			if got := p.handledHead(t); got != watchCharOldSHA {
				t.Errorf("handled at %q, want the older head still", got)
			}
			want, not := "It has no draft. Have a person run niwa watch discard "+rec.Handle, "leave the file there"
			if draft {
				want, not = "is for "+shortSHA(watchCharOldSHA)+". Read it and copy what you want to keep, but leave the file there", "It has no draft"
			}
			for _, s := range []string{want, "CLAUDE_CODE_MESSAGING_TOKEN", "a later pass stages the pull request again at its current commit"} {
				if strings.Count(first+second, s) != 1 {
					t.Errorf("two passes say %q %d times, want once:\n%s%s", s, strings.Count(first+second, s), first, second)
				}
			}
			if strings.Contains(first+second, not) {
				t.Errorf("the passes say %q:\n%s%s", not, first, second)
			}
			if _, err := os.Stat(rec.DraftPath); (err == nil) != draft {
				t.Errorf("draft there: %v, want %v", err == nil, draft)
			}

			provisions := p.provisions
			p.dismiss(t)
			for range 2 {
				if out, err := p.pass(t); err != nil {
					t.Fatalf("%v\n%s", err, out)
				}
			}
			if got := p.provisions - provisions; got != 1 || p.handledHead(t) != watchCharHeadSHA {
				t.Errorf("staged %d reviews with %q handled, want one at the new head", got, p.handledHead(t))
			}
		})
	}
}

// A finished review with a draft for the current head needs nothing done, so
// the pass has nothing to say.
func TestAPassIsQuietAboutADraftForTheCurrentHead(t *testing.T) {
	p := newWatchPassFixture(t, nil)
	p.setHead(watchCharOldSHA)
	rec := listedByAnOlderNiwa(t, p.root, p.loadRecord(t))
	writeTestFile(t, rec.DraftPath, keptRestageDraft)
	out, err := p.pass(t)
	if err != nil || strings.Contains(out, "older niwa") {
		t.Errorf("err %v, output:\n%s", err, out)
	}
	if err := os.Remove(rec.DraftPath); err != nil {
		t.Fatal(err)
	}
	if out, err = p.pass(t); err != nil || !strings.Contains(out, "older niwa") {
		t.Errorf("without the draft, err %v, output:\n%s", err, out)
	}
}

// Every way to wake a review refuses one with an older list before it stops
// the session.
func TestNothingWakesAReviewWithAnOlderList(t *testing.T) {
	f := newWatchContinueFixture(t, false, nil)
	if len(continuableReviews(t, f)) != 1 {
		t.Fatal("the fixture's review isn't one a pass continues")
	}
	rec := listedByAnOlderNiwa(t, f.root, f.loadRecord(t))
	if got := continuableReviews(t, f); len(got) != 0 {
		t.Errorf("a pass would continue %v", got)
	}
	const why = "an older niwa staged this review without CLAUDE_CODE_MESSAGING_TOKEN"
	wc := &watchContinuation{root: f.root, rec: rec, inst: f.inst, stderr: &bytes.Buffer{}}
	if err := wc.preStop(context.Background(), workerSnapshot{}); err == nil || !strings.Contains(err.Error(), why) {
		t.Errorf("the continuation's check gave %v, want %q", err, why)
	}

	f = newFollowupFixture(t, false, nil)
	listedByAnOlderNiwa(t, f.root, f.loadRecord(t))
	before := f.recordBytes(t)
	_, _, err := f.followup(t, false, false)
	f.assertFollowupRefused(t, err, retaskInvalidRecord, before)
	if err == nil || !strings.Contains(err.Error(), why) {
		t.Errorf("the follow-up's refusal is %v, want %q", err, why)
	}
}

// Opening a review whose session is gone leaves it to the next pass, which
// holds the lock the handled list is written under: open removes nothing and
// changes no mark, with a draft or without.
func TestOpenOfAGoneReviewWithAnOlderList(t *testing.T) {
	lockTestHome(t)
	makeJobsDir(t)
	makeSessionsDir(t, defaultJobsDir())
	for _, draft := range []string{"", keptRestageDraft} {
		f := newWatchOpenFixture(t)
		f.live = false
		f.rec.SessionID = reapLiveSessionID
		f.rec.InstancePath, f.rec.ReadPlaces = t.TempDir(), &watch.ReadPlaces{}
		writeTestFile(t, filepath.Join(f.rec.InstancePath, watch.DefaultDraftRelPath), draft)
		if err := watch.AppendHandled(f.root, "acme", "api", f.rec.Number, f.rec.DispatchedSHA); err != nil {
			t.Fatal(err)
		}
		_, err := f.open(t, &fakeWatchOpenClient{})
		if err == nil || !strings.Contains(err.Error(), "is gone; nothing to open. The next niwa watch pass removes the review") {
			t.Fatalf("err = %v; want a refusal that leaves the review to the next pass", err)
		}
		if !f.recordKept(t) || len(f.destroyed) != 0 || len(f.attached) != 0 {
			t.Errorf("with the draft %q, record kept %v, destroyed %v, attached %v; want only the record kept", draft, f.recordKept(t), f.destroyed, f.attached)
		}
		handled, err := watch.LoadHandledSet(f.root)
		if err != nil {
			t.Fatal(err)
		}
		if got := handled[watch.HandledIdentity("acme", "api", f.rec.Number)]; got != f.rec.DispatchedSHA {
			t.Errorf("with the draft %q, handled at %q, want the mark unchanged", draft, got)
		}
	}
}

// A record that can't be read says nothing about a draft: the mark stays, the
// pass names the record, and nothing is staged at that commit.
func TestAnUnreadableRecordKeepsTheMark(t *testing.T) {
	d := newDiscardEnv(t, threeStagedPRs()[:1])
	rec, launches := d.recordFor(t, 1), d.launches
	writeTestFile(t, filepath.Join(d.root, ".niwa", "watch", rec.Handle+".json"), "{")
	out := d.pass(t)
	if !strings.Contains(out, "the staged record "+rec.Handle+" can't be read") {
		t.Errorf("the pass doesn't name the record:\n%s", out)
	}
	if got := d.handledNumbers(t); !slices.Equal(got, []int{1}) || d.launches != launches {
		t.Errorf("handled %v, %d more staged; want the mark kept and none", got, d.launches-launches)
	}
}

// A review that was never woken for the current head has no draft for it, so a
// discard doesn't record that head, whatever can be told of an older draft.
func TestADiscardLeavesAHeadTheReviewWasNeverGiven(t *testing.T) {
	const older = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	for name, tc := range map[string]struct{ draft, unreadable bool }{
		"no draft": {}, "a draft for the older head": {draft: true}, "an unreadable draft": {draft: true, unreadable: true},
	} {
		t.Run(name, func(t *testing.T) {
			d := newDiscardEnv(t, threeStagedPRs()[:1])
			rec := d.recordFor(t, 1)
			rec.DispatchedSHA, rec.DraftedCommit, rec.HeadCommit = older, older, capPassHead(1)
			rec = listedByAnOlderNiwa(t, d.root, rec)
			if err := watch.AppendHandled(d.root, rec.Owner, rec.Repo, rec.Number, older); err != nil {
				t.Fatal(err)
			}
			if tc.draft {
				writeTestFile(t, filepath.Join(rec.InstancePath, watch.DefaultDraftRelPath), keptRestageDraft)
			}
			if tc.unreadable {
				failDraftReads(t)
			}
			launches := d.launches
			if out, errOut, err := d.discardNamed(t, rec.Handle, discardOpts{yes: true}); err != nil {
				t.Fatalf("discard: %v\n%s%s", err, out, errOut)
			}
			d.pass(t)
			if got := d.launches - launches; got != 1 {
				t.Errorf("staged %d reviews at the head the review was never given, want 1", got)
			}
		})
	}
}

// A draft the workspace's pre-removal command takes away was there: the mark
// stays on either way out.
func TestADraftThePreRemovalCommandMovesStillCounts(t *testing.T) {
	for _, discarded := range []bool{true, false} {
		d := newDiscardEnv(t, threeStagedPRs()[:1])
		appendWorkspaceConfig(t, d.root, "\n[session.before_remove]\ncommand = 'rm -f \"$NIWA_REMOVE_PATH/"+watch.DefaultDraftRelPath+"\"'\n")
		rec := listedByAnOlderNiwa(t, d.root, d.recordFor(t, 1))
		draft := filepath.Join(rec.InstancePath, watch.DefaultDraftRelPath)
		writeTestFile(t, draft, keptRestageDraft)
		if discarded {
			if out, errOut, err := d.discardNamed(t, rec.Handle, discardOpts{yes: true}); err != nil {
				t.Fatalf("discard: %v\n%s%s", err, out, errOut)
			}
		} else {
			if err := os.RemoveAll(filepath.Join(d.jobsDir, rec.ShortID)); err != nil {
				t.Fatal(err)
			}
			d.pass(t)
		}
		if _, err := os.Stat(draft); err == nil {
			t.Fatal("the pre-removal command didn't run")
		}
		if got := d.handledNumbers(t); !slices.Equal(got, []int{1}) {
			t.Errorf("discarded %v: handled %v, want the mark kept", discarded, got)
		}
	}
}

// While the session is working it may still write its draft, so the pass says
// nothing yet.
func TestAPassIsQuietWhileTheReviewWorks(t *testing.T) {
	d := newDiscardEnv(t, threeStagedPRs()[:1])
	listedByAnOlderNiwa(t, d.root, d.recordFor(t, 1))
	if out := d.pass(t); strings.Contains(out, "older niwa") || d.recordFor(t, 1).StagedEarlierSaid {
		t.Errorf("the pass has something to say:\n%s", out)
	}
}

// Discarding a review with an older list keeps the mark on the head its draft
// is for, whatever head it was given last.
func TestADiscardKeepsTheMarkWhereTheDraftIs(t *testing.T) {
	earlier, current := strings.Repeat("a", 40), capPassHead(1)
	delivered := time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano)
	for name, tc := range map[string]struct {
		dispatched, drafted, halted string
		mark                        string
		again                       int
	}{
		"woken for the current head, its draft is for the earlier one": {dispatched: current, drafted: earlier, mark: earlier, again: 1},
		"woken for another head, its draft is for the current one":     {dispatched: earlier, drafted: current, mark: current},
		"halted at the current head":                                   {dispatched: earlier, drafted: earlier, halted: current, mark: current},
	} {
		t.Run(name, func(t *testing.T) {
			d := newDiscardEnv(t, threeStagedPRs()[:1])
			rec := d.recordFor(t, 1)
			writeTestFile(t, filepath.Join(rec.InstancePath, watch.DefaultDraftRelPath), keptRestageDraft)
			rec.DispatchedSHA, rec.DraftedCommit, rec.HeadCommit, rec.ContinuationHalted = tc.dispatched, tc.drafted, current, tc.halted
			rec.DeliveredAt = delivered
			var err error
			if rec.DeliveredDraftDigest, err = reviewDraftDigest(rec); err != nil {
				t.Fatal(err)
			}
			rec = listedByAnOlderNiwa(t, d.root, rec)
			if err := watch.AppendHandled(d.root, rec.Owner, rec.Repo, rec.Number, tc.dispatched); err != nil {
				t.Fatal(err)
			}
			launches := d.launches
			out, errOut, err := d.discardNamed(t, rec.Handle, discardOpts{yes: true})
			if err != nil {
				t.Fatalf("discard: %v\n%s%s", err, out, errOut)
			}
			handled, err := watch.LoadHandledSet(d.root)
			if err != nil {
				t.Fatal(err)
			}
			if got := handled[watch.HandledIdentity(rec.Owner, rec.Repo, rec.Number)]; got != tc.mark {
				t.Errorf("handled at %q after the discard, want %q", got, tc.mark)
			}
			if got := strings.Contains(out+errOut, "had no draft for"); got != (tc.again == 1) {
				t.Errorf("says there was no draft: %v\n%s%s", got, out, errOut)
			}
			d.pass(t)
			d.pass(t)
			if got := d.launches - launches; got != tc.again {
				t.Errorf("staged %d more times, want %d", got, tc.again)
			}
		})
	}
}

// While the record of a review can't be deleted the mark stays, so no second
// review is staged beside it.
func TestAFailedRecordDeleteKeepsTheMark(t *testing.T) {
	d := newDiscardEnv(t, threeStagedPRs()[:1])
	rec, launches := listedByAnOlderNiwa(t, d.root, d.recordFor(t, 1)), d.launches
	if err := os.RemoveAll(filepath.Join(d.jobsDir, rec.ShortID)); err != nil {
		t.Fatal(err)
	}
	prev := deleteStagedRecordFunc
	t.Cleanup(func() { deleteStagedRecordFunc = prev })
	deleteStagedRecordFunc = func(string, string) error { return errors.New("read-only file system") }
	out := d.pass(t)
	if !strings.Contains(out, "could not delete staged record") {
		t.Fatalf("the delete didn't fail:\n%s", out)
	}
	if got := d.handledNumbers(t); !slices.Equal(got, []int{1}) || d.launches != launches {
		t.Errorf("handled %v, %d more staged; want the mark kept and none", got, d.launches-launches)
	}
}

// A mark a later step wrote at another head stands, and nothing is said about
// staging again.
func TestSettleLeavesALaterMark(t *testing.T) {
	for _, drafted := range []string{"", "aaaa111"} {
		root := t.TempDir()
		rec := watch.StagedRecord{Owner: "acme", Repo: "api", Number: 1, DispatchedSHA: "bbbb222"}
		if err := watch.AppendHandled(root, "acme", "api", 1, "cccc333"); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		(&olderReview{drafted: drafted}).settle(&out, root, rec)
		handled, err := watch.LoadHandledSet(root)
		if err != nil {
			t.Fatal(err)
		}
		if got := handled["acme/api#1"]; got != "cccc333" || out.Len() != 0 {
			t.Errorf("draft for %q: handled at %q, output %q; want the later mark and nothing said", drafted, got, out.String())
		}
	}
}

// The line says what niwa could tell of the draft, and promises a new review at
// the same commit only where one comes.
func TestOlderListTextFitsTheDraft(t *testing.T) {
	const staged, moved, again = "aaaa111", "bbbb222", "stages the pull request again at its current commit"
	for name, tc := range map[string]struct {
		head            string
		draft, unread   bool
		says, next, not string
	}{
		"no draft":                        {head: staged, says: "It has no draft. Have", next: again, not: "couldn't be read"},
		"no draft, the head moved":        {head: moved, says: "It has no draft. Have", next: again, not: "couldn't be read"},
		"a draft":                         {head: staged, draft: true, says: "leave the file there", next: freshReviewAfterDiscard, not: again},
		"a draft, the head moved":         {head: moved, draft: true, says: "leave the file there", next: again, not: "It has no draft"},
		"an unread draft":                 {head: staged, draft: true, unread: true, says: "Whether it has a draft couldn't be read", next: freshReviewAfterDiscard, not: again},
		"an unread draft, the head moved": {head: moved, draft: true, unread: true, says: "Whether it has a draft couldn't be read", next: again, not: "It has no draft"},
	} {
		t.Run(name, func(t *testing.T) {
			rec := watch.StagedRecord{Handle: "old00001", InstancePath: t.TempDir(), DispatchedSHA: staged, DraftedCommit: staged, HeadCommit: tc.head, ReadPlaces: &watch.ReadPlaces{}}
			if tc.draft {
				writeTestFile(t, filepath.Join(rec.InstancePath, watch.DefaultDraftRelPath), keptRestageDraft)
			}
			if tc.unread {
				failDraftReads(t)
			}
			got := olderListText(rec)
			if !strings.Contains(got, tc.says) || !strings.HasSuffix(got, tc.next) || strings.Contains(got, tc.not) {
				t.Errorf("%q, want %q, then %q, and not %q", got, tc.says, tc.next, tc.not)
			}
		})
	}
}

// Discarding again after the instance went but the record stayed can't read the
// draft any more, so the mark stays on the commit the draft was for.
func TestASecondDiscardKeepsTheMark(t *testing.T) {
	d := newDiscardEnv(t, threeStagedPRs()[:1])
	d.destroyForReal()
	rec := d.recordFor(t, 1)
	writeTestFile(t, filepath.Join(rec.InstancePath, watch.DefaultDraftRelPath), keptRestageDraft)
	rec.DispatchedSHA, rec.DraftedCommit, rec.HeadCommit = strings.Repeat("a", 40), capPassHead(1), capPassHead(1)
	rec.DeliveredAt = time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano)
	var err error
	if rec.DeliveredDraftDigest, err = reviewDraftDigest(rec); err != nil {
		t.Fatal(err)
	}
	rec = listedByAnOlderNiwa(t, d.root, rec)
	if err := watch.AppendHandled(d.root, rec.Owner, rec.Repo, rec.Number, rec.DispatchedSHA); err != nil {
		t.Fatal(err)
	}
	launches := d.launches

	prev := deleteStagedRecordFunc
	t.Cleanup(func() { deleteStagedRecordFunc = prev })
	deleteStagedRecordFunc = func(string, string) error { return errors.New("read-only file system") }
	if _, _, err := d.discardNamed(t, rec.Handle, discardOpts{yes: true}); err == nil {
		t.Fatal("the first discard didn't fail")
	}
	if _, err := os.Stat(rec.InstancePath); err == nil {
		t.Fatal("the instance is still there")
	}
	deleteStagedRecordFunc = prev
	out, errOut, err := d.discardNamed(t, rec.Handle, discardOpts{yes: true})
	if err != nil {
		t.Fatalf("discard: %v\n%s%s", err, out, errOut)
	}
	d.pass(t)
	if d.launches != launches {
		t.Errorf("staged %d more times, want none:\n%s%s", d.launches-launches, out, errOut)
	}
}
