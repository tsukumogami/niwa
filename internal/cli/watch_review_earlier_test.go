package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/provision"
	"github.com/tsukumogami/niwa/internal/watch"
)

// A staged review's name beside what came before it: an ended review of the
// same pull request that is still on record, and a record with an older name.
// The helpers are in watch_review_names_test.go.

// TestWatchReviewNames_KeepTheWholeNumber: the number is never cut, however
// long the repository's name is, and the part before the random digits
// never passes the length limit or carries a doubled underscore.
func TestWatchReviewNames_KeepTheWholeNumber(t *testing.T) {
	for length := 18; length <= 36; length++ {
		for _, number := range []int{7, 1234567890} {
			// The dash falls on every position around the cut.
			p := &namedPR{"o", strings.Repeat("r", length) + "-" + strings.Repeat("s", 20), number, namedHead(1)}
			slug := reviewSlug(p.owner, p.repo, p.number)
			if !strings.HasSuffix(slug, fmt.Sprintf("_%d", number)) {
				t.Errorf("%s gives %q, which cuts its number", p.label(), slug)
			}
			if len(slug) > provision.MaxSlugRunes || strings.Contains(slug, "__") || provision.Slug(slug) != slug {
				t.Errorf("%s gives %q, which isn't a slug of at most %d characters", p.label(), slug, provision.MaxSlugRunes)
			}
		}
	}
	if got := reviewSlug("acme", "widget", 7); got != "watch_acme_widget_7" {
		t.Errorf("a short name is %q, want it whole", got)
	}
}

// endSession removes the k-th launch's job entry, as dismissing it does. It
// takes the place of capPassEnv's, whose launches have other session ids.
func (e *reviewNamesEnv) endSession(t *testing.T, k int) {
	t.Helper()
	if err := os.RemoveAll(filepath.Join(e.jobsDir, namedSession(k)[:8])); err != nil {
		t.Fatal(err)
	}
}

// keepReviewInstances makes the workspace's pre-removal command keep every
// instance until a file called let-go is at the root.
func (e *reviewNamesEnv) keepReviewInstances(t *testing.T) (letGo func()) {
	t.Helper()
	appendWorkspaceConfig(t, e.root, "\n[session.before_remove]\ncommand = \"test -e let-go || { echo not yet; exit 1; }\"\n")
	return func() { writeTestFile(t, filepath.Join(e.root, "let-go"), "") }
}

// keptEarlierReview stages a review, ends its session while the workspace
// keeps its instance, and stages the pull request again at a new commit.
func keptEarlierReview(t *testing.T) (e *reviewNamesEnv, pr *namedPR, letGo func()) {
	t.Helper()
	pr = &namedPR{"acme", "widget", 7, namedHead(1)}
	e = newReviewNamesEnv(t, "watch_max_staged = 1\n", pr)
	letGo = e.keepReviewInstances(t)
	e.pass(t)
	e.endSession(t, 1)
	pr.head = namedHead(2)
	out := e.pass(t)
	if e.launches != 2 || len(e.records()) != 2 {
		t.Fatalf("%d launches and %d records, want the kept review and the new one\n%s", e.launches, len(e.records()), out)
	}
	return e, pr, letGo
}

func (e *reviewNamesEnv) recordOfLaunch(t *testing.T, k int) watch.StagedRecord {
	t.Helper()
	for _, r := range e.records() {
		if r.InstancePath == e.instances[k-1] {
			return r
		}
	}
	t.Fatalf("no record for launch %d", k)
	return watch.StagedRecord{}
}

// TestWatchReviewNames_AnEarlierReviewStaysReachable: a review whose instance
// the pre-removal command kept when its session ended stays beside the one
// staged at a later commit. It takes no place under the cap, its name still
// prints its draft and the commit that is for, and it goes, with its instance,
// once the instance can be removed.
func TestWatchReviewNames_AnEarlierReviewStaysReachable(t *testing.T) {
	e, _, letGo := keptEarlierReview(t)
	earlier, later := e.recordOfLaunch(t, 1), e.recordOfLaunch(t, 2)
	if got := e.draft(t, earlier.Handle); got != namedDraft(1) {
		t.Errorf("the earlier review's draft is %q", got)
	}
	if got := e.draft(t, later.Handle); got != namedDraft(2) {
		t.Errorf("the later review's draft is %q", got)
	}
	for k, rec := range map[int]watch.StagedRecord{1: earlier, 2: later} {
		var out, errOut bytes.Buffer
		var doc clidoc.WatchDraft
		if err := watchDraftCommand(&out, &errOut, true, []string{e.root}, rec.Handle, time.Now()); err != nil {
			t.Fatalf("draft %s --json: %v\n%s", rec.Handle, err, errOut.String())
		}
		if err := json.Unmarshal(out.Bytes(), &doc); err != nil || doc.DraftedCommit != namedHead(k) {
			t.Errorf("review %d is for commit %q (%v), want %s", k, doc.DraftedCommit, err, namedHead(k))
		}
	}
	live, _, err := liveStagedSessions(context.Background(), e.root, true)
	if err != nil || len(live) != 1 {
		t.Errorf("live reviews %v (%v), want the later one only", live, err)
	}
	if len(*e.destroyed) != 0 {
		t.Fatalf("destroyed %v before the workspace let anything go", *e.destroyed)
	}
	if err := os.Remove(filepath.Join(earlier.InstancePath, watch.DefaultDraftRelPath)); err != nil {
		t.Fatal(err)
	}
	letGo()
	e.pass(t)
	if left := e.records(); len(left) != 1 || left[0].Handle != later.Handle || !slices.Equal(*e.destroyed, []string{earlier.InstancePath}) {
		t.Errorf("records %+v, destroyed %v; want the earlier review gone and the later one kept", left, *e.destroyed)
	}
	if e.launches != 2 {
		t.Errorf("%d launches, want 2: the commit is under review", e.launches)
	}
}

// handledAt is the commit pr is recorded as handled at.
func (e *reviewNamesEnv) handledAt(t *testing.T, pr *namedPR) string {
	t.Helper()
	handled, err := watch.LoadHandledSet(e.root)
	if err != nil {
		t.Fatal(err)
	}
	return handled[pr.label()]
}

// TestWatchReviewNames_DiscardingAnEarlierReviewStagesNothing: the later
// review's commit stays recorded as handled when the earlier review is
// discarded, whichever goes first and whether a pass runs in between, so no
// pass stages that commit again.
func TestWatchReviewNames_DiscardingAnEarlierReviewStagesNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		order       []int
		passBetween bool
	}{
		"earlier first":               {order: []int{1, 2}},
		"earlier first, pass between": {order: []int{1, 2}, passBetween: true},
		"later first":                 {order: []int{2, 1}},
		"later first, pass between":   {order: []int{2, 1}, passBetween: true},
		"every review of the source":  {},
	} {
		t.Run(name, func(t *testing.T) {
			e, pr, letGo := keptEarlierReview(t)
			letGo()
			e.claude.setState(t, namedSession(2)[:8], "done")
			if tc.order == nil {
				out, errOut, err := runDiscardWith(t, discardOpts{yes: true}, func(r *discardRun) error { return r.source(watch.SourceGitHub) })
				if err != nil || len(e.records()) != 0 {
					t.Fatalf("discard: %v, records left %+v\n%s%s", err, e.records(), out, errOut)
				}
			}
			for i, k := range tc.order {
				if i > 0 && tc.passBetween {
					// The workspace keeps the instance through this pass, or
					// the pass would remove the ended review itself.
					if err := os.Remove(filepath.Join(e.root, "let-go")); err != nil {
						t.Fatal(err)
					}
					e.pass(t)
					letGo()
				}
				e.discard(t, e.recordOfLaunch(t, k).Handle)
				if got := e.handledAt(t, pr); got != namedHead(2) {
					t.Errorf("after discarding review %d the pull request is handled at %s, want %s", k, got, namedHead(2))
				}
			}
			e.pass(t)
			if e.launches != 2 || e.handledAt(t, pr) != namedHead(2) {
				t.Errorf("%d launches, handled at %s; the next pass staged a commit already reviewed", e.launches, e.handledAt(t, pr))
			}
		})
	}
}

// TestWatchReviewNames_AnEarlierReviewOfAnOlderNiwa: an ended review with an
// older list of withheld variables leaves the later review's commit recorded
// too, with a draft and without one, discarded or removed by a pass.
func TestWatchReviewNames_AnEarlierReviewOfAnOlderNiwa(t *testing.T) {
	for _, draft := range []bool{true, false} {
		for _, byPass := range []bool{true, false} {
			t.Run(fmt.Sprintf("draft %v, by a pass %v", draft, byPass), func(t *testing.T) {
				e, pr, letGo := keptEarlierReview(t)
				rec := listedByAnOlderNiwa(t, e.root, e.recordOfLaunch(t, 1))
				if !draft {
					if err := os.Remove(filepath.Join(rec.InstancePath, watch.DefaultDraftRelPath)); err != nil {
						t.Fatal(err)
					}
				}
				letGo()
				if !byPass {
					e.discard(t, rec.Handle)
				}
				e.pass(t)
				if len(e.records()) != 1 || e.launches != 2 || e.handledAt(t, pr) != namedHead(2) {
					t.Errorf("records %+v, %d launches, handled at %s; want the later review alone, at %s", e.records(), e.launches, e.handledAt(t, pr), namedHead(2))
				}
			})
		}
	}
}

// TestWatchReviewNames_AnEndedReviewStillRecordsItsHead: with no commit in
// its record to compare, or with the pull request still recorded at the
// commit it was given or not recorded at all, an ended review's discard
// records its own head. A handled list that can't be read keeps the review
// whole.
func TestWatchReviewNames_AnEndedReviewStillRecordsItsHead(t *testing.T) {
	ended := func(t *testing.T, change func(*watch.StagedRecord)) (*reviewNamesEnv, *namedPR, watch.StagedRecord) {
		pr := &namedPR{"acme", "widget", 7, namedHead(1)}
		e := newReviewNamesEnv(t, "", pr)
		e.pass(t)
		e.endSession(t, 1)
		rec := e.recordOfLaunch(t, 1)
		rec.HeadCommit = namedHead(3)
		if change != nil {
			change(&rec)
		}
		if err := watch.SaveStagedRecord(e.root, rec); err != nil {
			t.Fatal(err)
		}
		return e, pr, rec
	}
	t.Run("recorded at its own commit", func(t *testing.T) {
		e, pr, rec := ended(t, nil)
		e.discard(t, rec.Handle)
		if got := e.handledAt(t, pr); got != namedHead(3) {
			t.Errorf("handled at %s, want %s", got, namedHead(3))
		}
	})
	t.Run("no commit in its record", func(t *testing.T) {
		e, pr, rec := ended(t, func(r *watch.StagedRecord) { r.DispatchedSHA = "" })
		if err := watch.AppendHandled(e.root, pr.owner, pr.repo, pr.number, namedHead(2)); err != nil {
			t.Fatal(err)
		}
		e.discard(t, rec.Handle)
		if got := e.handledAt(t, pr); got != namedHead(3) {
			t.Errorf("handled at %s, want %s", got, namedHead(3))
		}
	})
	t.Run("no commit in the handled list", func(t *testing.T) {
		e, pr, rec := ended(t, nil)
		if err := os.Remove(filepath.Join(e.root, ".niwa", "watch-handled")); err != nil {
			t.Fatal(err)
		}
		e.discard(t, rec.Handle)
		if got := e.handledAt(t, pr); got != namedHead(3) {
			t.Errorf("handled at %s, want %s", got, namedHead(3))
		}
	})
	t.Run("a handled list that can't be read", func(t *testing.T) {
		e, _, rec := ended(t, nil)
		list := filepath.Join(e.root, ".niwa", "watch-handled")
		if err := os.Remove(list); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(list, 0o755); err != nil {
			t.Fatal(err)
		}
		out, errOut, err := runDiscardWith(t, discardOpts{yes: true}, func(r *discardRun) error { return r.named([]string{e.root}, rec.Handle) })
		if err == nil || !strings.Contains(out+errOut, "couldn't be recorded as handled, so nothing was removed") {
			t.Errorf("discard: %v\n%s%s", err, out, errOut)
		}
		if len(e.records()) != 1 || len(*e.destroyed) != 0 {
			t.Errorf("records %+v, destroyed %v; want the review whole", e.records(), *e.destroyed)
		}
	})
}

// TestWatchReviewNames_ALiveReviewRecordsTheHeadItWasLastSeenAt: a review
// whose session is still there records the head the passes last saw, also when
// the pull request is recorded at another commit.
func TestWatchReviewNames_ALiveReviewRecordsTheHeadItWasLastSeenAt(t *testing.T) {
	pr := &namedPR{"acme", "widget", 7, namedHead(1)}
	e := newReviewNamesEnv(t, "", pr)
	e.pass(t)
	rec := e.recordOfLaunch(t, 1)
	rec.HeadCommit = namedHead(3)
	if err := watch.SaveStagedRecord(e.root, rec); err != nil {
		t.Fatal(err)
	}
	if err := watch.AppendHandled(e.root, pr.owner, pr.repo, pr.number, namedHead(2)); err != nil {
		t.Fatal(err)
	}
	e.claude.setState(t, namedSession(1)[:8], "done")
	e.discard(t, rec.Handle)
	if got := e.handledAt(t, pr); got != namedHead(3) {
		t.Errorf("handled at %s, want %s", got, namedHead(3))
	}
}

// TestWatchReviewNames_ARecordWithAnOlderNameWorks: a review recorded as
// watch_<owner>_<repo>_<number>, as niwa named them before, is still opened,
// drafted, retasked, counted as live and discarded by that name.
func TestWatchReviewNames_ARecordWithAnOlderNameWorks(t *testing.T) {
	pr := &namedPR{"acme", "widget", 7, namedHead(1)}
	e := newReviewNamesEnv(t, "", pr)
	e.pass(t)
	rec := e.recordOfLaunch(t, 1)
	if err := watch.DeleteStagedRecord(e.root, rec.Handle); err != nil {
		t.Fatal(err)
	}
	const older = "watch_acme_widget_7"
	rec.Handle = older
	if err := watch.SaveStagedRecord(e.root, rec); err != nil {
		t.Fatal(err)
	}

	if got := e.open(t, older); !slices.Equal(got, []string{namedSession(1)[:8]}) {
		t.Errorf("open attached to %v", got)
	}
	if got := e.draft(t, older); got != namedDraft(1) {
		t.Errorf("draft printed %q", got)
	}
	m, found, err := resolveReview([]string{e.root}, verbRetask, older)
	if err != nil || !found || reviewFollowupView(m).SessionID != namedSession(1) {
		t.Errorf("retask reaches %+v (found %v, %v)", m.Record, found, err)
	}
	pr.head = namedHead(2)
	e.pass(t)
	if e.launches != 1 || len(e.records()) != 1 || e.records()[0].Handle != older {
		t.Errorf("a pass at a new commit: %d launches, records %+v; want the review kept as it is", e.launches, e.records())
	}
	e.claude.setState(t, namedSession(1)[:8], "done")
	if err := os.Remove(filepath.Join(rec.InstancePath, watch.DefaultDraftRelPath)); err != nil {
		t.Fatal(err)
	}
	e.discard(t, older)
	if len(e.records()) != 0 {
		t.Errorf("records after the discard: %+v", e.records())
	}
}
