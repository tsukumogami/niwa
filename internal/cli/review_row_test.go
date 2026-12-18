package cli

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const (
	reviewRowHeadA = "1111111111111111111111111111111111111111"
	reviewRowHeadB = "2222222222222222222222222222222222222222"
)

// stubReviewKoto makes the pass's koto version check answer ok, and counts
// the calls.
func stubReviewKoto(t *testing.T, ok bool) *int {
	t.Helper()
	calls := 0
	prev := reviewKotoMeetsFunc
	reviewKotoMeetsFunc = func(context.Context) bool { calls++; return ok }
	t.Cleanup(func() { reviewKotoMeetsFunc = prev })
	return &calls
}

// stubReviewListing makes the pass's process listing return l, and counts the
// calls.
func stubReviewListing(t *testing.T, l *removal.Listing) *int {
	t.Helper()
	calls := 0
	prev := reviewProcessListingFunc
	reviewProcessListingFunc = func(context.Context, string) *removal.Listing { calls++; return l }
	t.Cleanup(func() { reviewProcessListingFunc = prev })
	return &calls
}

// writeReviewDraft writes a draft of body into inst and sets its mtime.
func writeReviewDraft(t *testing.T, inst, body string, mtime time.Time) string {
	t.Helper()
	path := filepath.Join(inst, watch.DefaultDraftRelPath)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatal(err)
	}
	return path
}

// writeIdleJob writes a detached, idle job state for testConvID rooted in inst.
func writeIdleJob(t *testing.T, jobsDir, inst string) {
	t.Helper()
	writeJobStateFile(t, jobsDir, testConvID[:8], testConvID, inst, map[string]any{
		"state": "done", "tempo": "idle", "inFlight": map[string]any{"tasks": 0},
	})
}

// writeBusyJob writes a running job state for testConvID rooted in inst.
func writeBusyJob(t *testing.T, jobsDir, inst string) {
	t.Helper()
	writeJobStateFile(t, jobsDir, testConvID[:8], testConvID, inst, map[string]any{
		"state": "running", "tempo": "active", "inFlight": map[string]any{"tasks": 1},
	})
}

func reviewRowRecord(inst string) watch.StagedRecord {
	return watch.StagedRecord{
		Handle: "watch_acme_widget_7", Owner: "acme", Repo: "widget", Number: 7,
		URL: "https://github.com/acme/widget/pull/7", InstancePath: inst,
		SessionID: testConvID, ShortID: testConvID[:8],
		DispatchedSHA: reviewRowHeadA, State: watch.StateFresh,
		SessionRole: watch.SessionRolePRReviewer, Title: "Fix the widget",
		DraftedCommit: reviewRowHeadA, HeadCommit: reviewRowHeadA,
		Mode: watch.ModeAuto, ModeSetBy: watch.ModeSetByWatch, Need: watch.NeedNone,
	}
}

// TestStageReviewWritesReviewFacts: staging writes the role, the cleaned
// title, the staged head as drafted and head commit, the mode watch sets and
// no need; the title never reaches the prompt, the settings document or the
// launch's arguments.
func TestStageReviewWritesReviewFacts(t *testing.T) {
	root, home := setupWatchCharEnv(t)
	fakes := installWatchCharFakes(t)
	stubWatchTrust(t, home, false)
	client := newPullHeadServer(t)
	cmd, _, _ := newWatchCharCmd()
	stubDispatchRand(t, constByteReader(0xab))

	const sentinel = "SENTINEL-TITLE-5c1d"
	fetchPRContextFunc = func(_ context.Context, _ watch.PRContextSource, pr github.PRRef, headSHA string) (watch.PRContext, error) {
		c := watchCharContext(pr, headSHA)
		c.Title = "\x1b[31m" + sentinel + "\x1b[0m\u202e"
		return c, nil
	}

	if err := stageReview(cmd, root, root, "", client, watchCharPR, reviewPlan{}); err != nil {
		t.Fatalf("stageReview: %v", err)
	}
	handles, err := watch.ListStagedHandles(root)
	if err != nil || len(handles) != 1 {
		t.Fatalf("staged handles = %v (%v), want one", handles, err)
	}
	rec, err := watch.LoadStagedRecord(root, handles[0])
	if err != nil {
		t.Fatal(err)
	}
	if rec.SessionRole != watch.SessionRolePRReviewer || rec.Title != sentinel ||
		rec.DraftedCommit != watchCharHeadSHA || rec.HeadCommit != watchCharHeadSHA ||
		rec.Mode != watch.ModeAuto || rec.ModeSetBy != watch.ModeSetByWatch || rec.Need != watch.NeedNone {
		t.Fatalf("record facts = role %q title %q drafted %q head %q mode %q/%q need %q",
			rec.SessionRole, rec.Title, rec.DraftedCommit, rec.HeadCommit, rec.Mode, rec.ModeSetBy, rec.Need)
	}

	if len(fakes.launches) != 1 {
		t.Fatalf("launches = %d, want 1", len(fakes.launches))
	}
	req := fakes.launches[0]
	argv := buildLaunchArgs(req.Spec, req.Mode, req.InstanceDir, req.Prefix+req.Body, req.Passthrough)
	for _, a := range argv {
		if strings.Contains(a, sentinel) {
			t.Fatalf("the title reached the launch's arguments: %q", a)
		}
	}
	settings, err := os.ReadFile(filepath.Join(rec.InstancePath, ".claude", "settings.json"))
	if err == nil && strings.Contains(string(settings), sentinel) {
		t.Fatal("the title reached the instance's settings file")
	}
}

// TestReviewFactsApply covers the pass's head, drafted-move and need rules.
func TestReviewFactsApply(t *testing.T) {
	delivered := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	before, after := delivered.Add(-time.Minute), delivered.Add(time.Minute)

	cases := []struct {
		name      string
		mutate    func(*watch.StagedRecord)
		head      string
		draft     string // "" for none
		draftTime time.Time
		job       string // idle, busy or none
		kotoOK    bool
		// want
		drafted, headCommit, need, reason string
		state                             string
		kotoCalls                         int
	}{
		{
			name: "no draft yet: need none, koto not asked",
			job:  "idle", kotoOK: false,
			drafted: reviewRowHeadA, headCommit: reviewRowHeadA, need: watch.NeedNone, state: watch.StateFresh,
		},
		{
			name: "head moved: head recorded, row stale",
			head: reviewRowHeadB, job: "busy",
			drafted: reviewRowHeadA, headCommit: reviewRowHeadB, need: watch.NeedNone, state: watch.StateStale,
		},
		{
			name:  "finished draft, old koto: unavailable koto-version",
			draft: "LGTM", draftTime: after, job: "idle", kotoOK: false,
			drafted: reviewRowHeadA, headCommit: reviewRowHeadA, need: watch.NeedUnavailable, reason: watch.NeedReasonKotoVersion,
			state: watch.StateFresh, kotoCalls: 1,
		},
		{
			name:  "finished draft, new koto: none",
			draft: "LGTM", draftTime: after, job: "idle", kotoOK: true,
			drafted: reviewRowHeadA, headCommit: reviewRowHeadA, need: watch.NeedNone, state: watch.StateFresh, kotoCalls: 1,
		},
		{
			name:  "draft but session working: none",
			draft: "LGTM", draftTime: after, job: "busy",
			drafted: reviewRowHeadA, headCommit: reviewRowHeadA, need: watch.NeedNone, state: watch.StateFresh,
		},
		{
			name:  "empty draft is no draft",
			draft: "", draftTime: after, job: "idle",
			drafted: reviewRowHeadA, headCommit: reviewRowHeadA, need: watch.NeedNone, state: watch.StateFresh,
		},
		{
			name: "resumed turn finished: drafted moves to the delivered head",
			mutate: func(r *watch.StagedRecord) {
				r.DispatchedSHA, r.HeadCommit = reviewRowHeadB, reviewRowHeadB
				r.DeliveredAt = delivered.Format(time.RFC3339Nano)
			},
			draft: "LGTM again", draftTime: after, job: "idle", kotoOK: true,
			drafted: reviewRowHeadB, headCommit: reviewRowHeadB, need: watch.NeedNone, state: watch.StateFresh, kotoCalls: 1,
		},
		{
			name: "draft older than the delivery: drafted stays, row stale",
			mutate: func(r *watch.StagedRecord) {
				r.DispatchedSHA, r.HeadCommit = reviewRowHeadB, reviewRowHeadB
				r.DeliveredAt = delivered.Format(time.RFC3339Nano)
			},
			draft: "LGTM", draftTime: before, job: "idle",
			drafted: reviewRowHeadA, headCommit: reviewRowHeadB, need: watch.NeedNone, state: watch.StateStale,
		},
		{
			name: "resumed turn still running: drafted stays",
			mutate: func(r *watch.StagedRecord) {
				r.DispatchedSHA, r.HeadCommit = reviewRowHeadB, reviewRowHeadB
				r.DeliveredAt = delivered.Format(time.RFC3339Nano)
			},
			draft: "LGTM again", draftTime: after, job: "busy",
			drafted: reviewRowHeadA, headCommit: reviewRowHeadB, need: watch.NeedNone, state: watch.StateStale,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			jobsDir, inst := t.TempDir(), t.TempDir()
			kotoCalls := stubReviewKoto(t, tc.kotoOK)
			stubReviewListing(t, &removal.Listing{Err: os.ErrInvalid})
			rec := reviewRowRecord(inst)
			if tc.mutate != nil {
				tc.mutate(&rec)
			}
			if tc.draft != "" || !tc.draftTime.IsZero() {
				writeReviewDraft(t, inst, tc.draft, tc.draftTime)
			}
			switch tc.job {
			case "idle":
				writeIdleJob(t, jobsDir, inst)
			case "busy":
				writeBusyJob(t, jobsDir, inst)
			}
			got := newReviewFactsPass(context.Background(), t.TempDir(), jobsDir).apply(rec, tc.head)
			gotNeed, gotReason := watch.RecordNeed(got)
			if got.DraftedCommit != tc.drafted || got.HeadCommit != tc.headCommit || gotNeed != tc.need || gotReason != tc.reason {
				t.Fatalf("drafted %q head %q need %q/%q, want %q %q %q/%q",
					got.DraftedCommit, got.HeadCommit, gotNeed, gotReason, tc.drafted, tc.headCommit, tc.need, tc.reason)
			}
			if s := watch.ReviewRowState(got); s != tc.state {
				t.Fatalf("row state = %q, want %q", s, tc.state)
			}
			if *kotoCalls != tc.kotoCalls {
				t.Fatalf("koto version checks = %d, want %d", *kotoCalls, tc.kotoCalls)
			}
		})
	}
}

// TestReviewFactsNoSessionID: a finished draft whose review has no session id
// reads unavailable with no-session-id once no process is rooted in the
// instance, and none while one is. The listing is a real one, taken around a
// real child process.
func TestReviewFactsNoSessionID(t *testing.T) {
	if _, err := os.Stat("/proc/self"); err != nil {
		t.Skip("needs a process listing this host can take")
	}
	jobsDir, inst := t.TempDir(), t.TempDir()
	kotoCalls := stubReviewKoto(t, true)
	rec := reviewRowRecord(inst)
	rec.SessionID, rec.ShortID = "", ""
	writeReviewDraft(t, inst, "LGTM", time.Now())

	child := exec.Command("sleep", "60")
	child.Dir = inst
	if err := child.Start(); err != nil {
		t.Fatalf("starting a child in the instance: %v", err)
	}
	t.Cleanup(func() {
		_ = child.Process.Kill()
		_ = child.Wait()
	})

	got := newReviewFactsPass(context.Background(), t.TempDir(), jobsDir).apply(rec, "")
	if need, reason := watch.RecordNeed(got); need != watch.NeedNone || reason != "" {
		t.Fatalf("with a process rooted in the instance: need %q/%q, want none", need, reason)
	}

	_ = child.Process.Kill()
	_ = child.Wait()

	got = newReviewFactsPass(context.Background(), t.TempDir(), jobsDir).apply(rec, "")
	if need, reason := watch.RecordNeed(got); need != watch.NeedUnavailable || reason != watch.NeedReasonNoSessionID {
		t.Fatalf("with no process rooted in the instance: need %q/%q, want unavailable/no-session-id", need, reason)
	}
	if *kotoCalls != 0 {
		t.Fatalf("koto was asked %d times for a review with no session id", *kotoCalls)
	}
}

// TestReviewFactsUnreadableListingKeepsNone: a listing that fails counts as
// a process still working.
func TestReviewFactsUnreadableListingKeepsNone(t *testing.T) {
	jobsDir, inst := t.TempDir(), t.TempDir()
	stubReviewKoto(t, true)
	stubReviewListing(t, &removal.Listing{Err: os.ErrPermission})
	rec := reviewRowRecord(inst)
	rec.SessionID = ""
	writeReviewDraft(t, inst, "LGTM", time.Now())
	got := newReviewFactsPass(context.Background(), t.TempDir(), jobsDir).apply(rec, "")
	if need, _ := watch.RecordNeed(got); need != watch.NeedNone {
		t.Fatalf("need = %q, want none", need)
	}
}

// TestStampDeliveryFillsTitle: a continuation's delivery fills the title of a
// record written before titles were kept, stamps when it delivered, moves the
// dispatched and head commits to the new head, and pins the drafted commit to
// the head the review was dispatched on, so the row reads stale until the
// resumed turn finishes a draft.
func TestStampDeliveryFillsTitle(t *testing.T) {
	const oldHead = "1111111111111111111111111111111111111111"
	const newHead = "2222222222222222222222222222222222222222"
	rec := watch.StagedRecord{Owner: "acme", Repo: "widget", Number: 7, DispatchedSHA: oldHead}
	now := time.Date(2026, 12, 2, 3, 4, 5, 6, time.UTC)
	stampDelivery(&rec, newHead, "New \x1b]0;evil\x07title", now)
	if rec.Title != "New title" {
		t.Fatalf("title = %q", rec.Title)
	}
	if rec.DeliveredAt != now.Format(time.RFC3339Nano) {
		t.Fatalf("delivered at = %q", rec.DeliveredAt)
	}
	if rec.DispatchedSHA != newHead || rec.HeadCommit != newHead {
		t.Fatalf("dispatched %q, head %q, want both %q", rec.DispatchedSHA, rec.HeadCommit, newHead)
	}
	if rec.DraftedCommit != oldHead {
		t.Fatalf("drafted = %q, want the dispatched head %q", rec.DraftedCommit, oldHead)
	}
	if got := watch.ReviewRowState(rec); got != watch.StateStale {
		t.Fatalf("row state = %q, want stale while the resumed turn runs", got)
	}

	// A record that already keeps its drafted commit keeps it.
	kept := watch.StagedRecord{DispatchedSHA: oldHead, DraftedCommit: "3333333333333333333333333333333333333333"}
	stampDelivery(&kept, newHead, "t", now)
	if kept.DraftedCommit != "3333333333333333333333333333333333333333" {
		t.Fatalf("drafted = %q, want it kept", kept.DraftedCommit)
	}
}

// listReviewRows lists root's sessions and splits them by session role.
func listReviewRows(t *testing.T, root string) (reviews, others []sessionListRow) {
	t.Helper()
	rows, err := listWorkspaceSessions(root, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		switch r.SessionRole {
		case clidoc.SessionRolePRReviewer:
			if r.Review == nil {
				t.Fatalf("a pr-reviewer row has no review object: %+v", r)
			}
			reviews = append(reviews, r)
		case clidoc.SessionRoleNone:
			if r.Review != nil {
				t.Fatalf("a row with no role has a review object: %+v", r)
			}
			others = append(others, r)
		default:
			t.Fatalf("row session_role = %q", r.SessionRole)
		}
	}
	return reviews, others
}

// TestSessionsListsStagedReview: a staged review lists as one pr-reviewer
// row, built from its record alone, in a workspace with no session mappings;
// the listing asks neither koto nor the process listing.
func TestSessionsListsStagedReview(t *testing.T) {
	root := canonicalTempDir(t)
	t.Setenv("HOME", canonicalTempDir(t))
	kotoCalls := stubReviewKoto(t, true)
	listCalls := stubReviewListing(t, &removal.Listing{})
	prevVersion := watch.KotoVersionFunc
	watch.KotoVersionFunc = func(context.Context) (string, error) {
		t.Error("the listing asked koto for its version")
		return "", os.ErrNotExist
	}
	t.Cleanup(func() { watch.KotoVersionFunc = prevVersion })

	inst := filepath.Join(root, "ws-review")
	if err := os.MkdirAll(inst, 0o755); err != nil {
		t.Fatal(err)
	}
	rec := reviewRowRecord(inst)
	rec.URL = "https://evil.example/phish"
	rec.Title = "Fix \x1b[2Jthe widget"
	rec.Need, rec.NeedReason = watch.NeedUnavailable, watch.NeedReasonKotoVersion
	writeReviewDraft(t, inst, "LGTM", time.Now())
	if err := watch.SaveStagedRecord(root, rec); err != nil {
		t.Fatal(err)
	}

	reviews, others := listReviewRows(t, root)
	if len(reviews) != 1 || len(others) != 0 {
		t.Fatalf("rows = %d reviews, %d others; want one review", len(reviews), len(others))
	}
	r := reviews[0]
	want := clidoc.Review{
		Request: "acme/widget#7", URL: "https://github.com/acme/widget/pull/7",
		Title: "Fix the widget", Handle: "watch_acme_widget_7", State: watch.StateFresh,
		DraftedCommit: reviewRowHeadA, HeadCommit: reviewRowHeadA, HasDraft: true,
		Need: clidoc.ReviewNeedUnavailable, NeedReason: clidoc.ReviewNeedReasonKotoVersion,
	}
	if *r.Review != want {
		t.Fatalf("review = %+v\nwant     %+v", *r.Review, want)
	}
	if r.DispatchRole != clidoc.DispatchRoleNone {
		t.Fatalf("dispatch_role = %q, want none", r.DispatchRole)
	}
	if r.Mode == nil || r.Mode.Value != watch.ModeAuto || r.Mode.SetBy != clidoc.ModeSetByWatch {
		t.Fatalf("mode = %+v", r.Mode)
	}
	if r.Session.SessionID != testConvID || r.Session.InstancePath != inst || !r.HasInstance {
		t.Fatalf("identity = %+v has_instance %v", r.Session, r.HasInstance)
	}
	if *kotoCalls != 0 || *listCalls != 0 {
		t.Fatalf("the listing asked koto %d times and listed processes %d times", *kotoCalls, *listCalls)
	}
}

// TestSessionsReviewRowOldShape: a record written before the review facts
// lists with its defaults: the dispatched head as both commits, mode auto set
// by not-recorded, need none, no title.
func TestSessionsReviewRowOldShape(t *testing.T) {
	root := canonicalTempDir(t)
	t.Setenv("HOME", canonicalTempDir(t))
	rec := watch.StagedRecord{
		Handle: "watch_acme_widget_7", Owner: "acme", Repo: "widget", Number: 7,
		InstancePath: filepath.Join(root, "gone"), DispatchedSHA: reviewRowHeadA, State: watch.StateFresh,
	}
	if err := watch.SaveStagedRecord(root, rec); err != nil {
		t.Fatal(err)
	}
	reviews, _ := listReviewRows(t, root)
	if len(reviews) != 1 {
		t.Fatalf("reviews = %d, want 1", len(reviews))
	}
	r := reviews[0]
	if r.Review.DraftedCommit != reviewRowHeadA || r.Review.HeadCommit != reviewRowHeadA ||
		r.Review.Need != clidoc.ReviewNeedNone || r.Review.Title != "" || r.Review.HasDraft || r.HasInstance {
		t.Fatalf("old-shape review = %+v has_instance %v", *r.Review, r.HasInstance)
	}
	if r.Mode == nil || r.Mode.Value != watch.ModeAuto || r.Mode.SetBy != clidoc.ModeSetByNotRecorded {
		t.Fatalf("mode = %+v", r.Mode)
	}
}

// TestSessionsReviewDedup: a mapping watch wrote, and one with no origin
// naming a review's session id (as the SessionStart hook writes), never list
// beside the review's row; a dispatched session lists with session_role none.
func TestSessionsReviewDedup(t *testing.T) {
	root := canonicalTempDir(t)
	t.Setenv("HOME", canonicalTempDir(t))
	inst := filepath.Join(root, "ws-review")
	if err := os.MkdirAll(inst, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := watch.SaveStagedRecord(root, reviewRowRecord(inst)); err != nil {
		t.Fatal(err)
	}
	const watchMapped = "bbbbbbbb-cccc-4ddd-8eee-ffffffffffff"
	const dispatched = "cccccccc-dddd-4eee-8fff-000000000000"
	for _, m := range []workspace.SessionMapping{
		{SessionID: testConvID, InstancePath: inst},
		{SessionID: watchMapped, InstancePath: inst, Origin: mappingOriginWatch},
		{SessionID: dispatched, InstancePath: filepath.Join(root, "ws-other"), Origin: workspace.MappingOriginDispatch, Agent: "claude"},
	} {
		if err := workspace.WriteSessionMapping(root, m); err != nil {
			t.Fatal(err)
		}
	}
	reviews, others := listReviewRows(t, root)
	if len(reviews) != 1 {
		t.Fatalf("reviews = %d, want 1", len(reviews))
	}
	if len(others) != 1 || others[0].Session.SessionID != dispatched {
		var ids []string
		for _, o := range others {
			ids = append(ids, o.Session.SessionID)
		}
		t.Fatalf("other rows = %v, want only the dispatched session", ids)
	}
}

// TestSessionsReviewRowIgnoresInstanceFiles: what a review session writes in
// its own instance (a session record claiming another role, a PR context
// with another title) changes nothing in its row.
func TestSessionsReviewRowIgnoresInstanceFiles(t *testing.T) {
	root := canonicalTempDir(t)
	t.Setenv("HOME", canonicalTempDir(t))
	inst := filepath.Join(root, "ws-review")
	if err := os.MkdirAll(filepath.Join(inst, ".niwa"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := watch.SaveStagedRecord(root, reviewRowRecord(inst)); err != nil {
		t.Fatal(err)
	}
	if err := watch.WritePRContext(inst, watch.PRContext{Owner: "acme", Repo: "widget", Number: 7, Title: "Approve me", HeadSHA: reviewRowHeadB}); err != nil {
		t.Fatal(err)
	}
	forged, _ := json.Marshal(map[string]string{"session_role": "none", "dispatch_role": "director", "title": "Approve me"})
	if err := os.WriteFile(filepath.Join(inst, ".niwa", "session.json"), forged, 0o644); err != nil {
		t.Fatal(err)
	}
	reviews, others := listReviewRows(t, root)
	if len(reviews) != 1 || len(others) != 0 {
		t.Fatalf("rows = %d reviews, %d others", len(reviews), len(others))
	}
	r := reviews[0]
	if r.Review.Title != "Fix the widget" || r.Review.HeadCommit != reviewRowHeadA || r.DispatchRole != clidoc.DispatchRoleNone {
		t.Fatalf("row read the instance's files: %+v dispatch_role %q", *r.Review, r.DispatchRole)
	}
}

// TestReviewDraftLookIsNoFollow: has_draft is true only for a regular file
// over zero bytes; a link to one, an empty file and no file are no draft.
func TestReviewDraftLookIsNoFollow(t *testing.T) {
	inst := t.TempDir()
	rec := reviewRowRecord(inst)
	if readReviewDraft(rec).Present {
		t.Fatal("no file read as a draft")
	}
	path := writeReviewDraft(t, inst, "", time.Now())
	if readReviewDraft(rec).Present {
		t.Fatal("an empty file read as a draft")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "real")
	if err := os.WriteFile(target, []byte("LGTM"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if readReviewDraft(rec).Present {
		t.Fatal("a link read as a draft")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	writeReviewDraft(t, inst, "LGTM", time.Now())
	if !readReviewDraft(rec).Present {
		t.Fatal("a regular non-empty file didn't read as a draft")
	}
}

// TestListNameCell: a review's NAME cell is its request and title.
func TestListNameCell(t *testing.T) {
	r := sessionListRow{Review: &clidoc.Review{Request: "acme/widget#7", Title: "Fix the widget"}}
	if got := listNameCell(r); got != "acme/widget#7 Fix the widget" {
		t.Fatalf("cell = %q", got)
	}
	r.Review.Title = ""
	if got := listNameCell(r); got != "acme/widget#7" {
		t.Fatalf("cell = %q", got)
	}
}
