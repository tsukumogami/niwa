package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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
	"github.com/tsukumogami/niwa/internal/sessionlist"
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

// digestOf is the SHA-256 (hex) of s, as a delivery records a draft's.
func digestOf(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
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
	if strings.Contains(req.Prefix+req.Body, sentinel) {
		t.Fatal("the title reached the review's prompt")
	}
	argv := buildLaunchArgs(req.Spec, req.Mode, req.InstanceDir, req.Prefix+req.Body, req.Passthrough)
	for _, a := range argv {
		if strings.Contains(a, sentinel) {
			t.Fatalf("the title reached the launch's arguments: %q", a)
		}
	}

	// Every settings file the launch wrote, as the record's settings digest
	// names them, is read; one that can't be read fails the test rather than
	// passing it unchecked.
	var manifest struct {
		F map[string]string `json:"f"`
	}
	if err := json.Unmarshal([]byte(rec.SettingsDigest), &manifest); err != nil {
		t.Fatalf("decoding the settings digest: %v", err)
	}
	read := 0
	for rel, entry := range manifest.F {
		if kind, _, _ := strings.Cut(entry, ":"); kind != "f" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(rec.InstancePath, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("reading the launch's settings file %s: %v", rel, err)
		}
		read++
		if strings.Contains(string(data), sentinel) {
			t.Fatalf("the title reached the launch's settings file %s", rel)
		}
	}
	if _, ok := manifest.F[".claude/settings.json"]; !ok || read == 0 {
		t.Fatalf("the settings digest names no settings.json (%d files read): %v", read, manifest.F)
	}

	// In the staged record the sentinel is the title's value and nothing else.
	raw, err := os.ReadFile(filepath.Join(root, ".niwa", "watch", handles[0]+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	if fields["title"] != sentinel {
		t.Fatalf("record title = %v, want the sentinel", fields["title"])
	}
	delete(fields, "title")
	rest, _ := json.Marshal(fields)
	if strings.Contains(string(rest), sentinel) {
		t.Fatalf("the sentinel is in the staged record outside its title: %s", rest)
	}
}

// TestWatchStagedOrderIgnoresTitle: niwa watch staged lists reviews in the
// same order whether or not their records hold a title, a sentinel included.
func TestWatchStagedOrderIgnoresTitle(t *testing.T) {
	root := stagedListEnv(t)
	recs := []watch.StagedRecord{
		ghRec("watch_acme_widget_3", "acme", "widget", 3, "2026-12-01T09:00:00Z", false, watch.StateFresh),
		ghRec("watch_acme_widget_1", "acme", "widget", 1, "2026-12-01T11:00:00Z", true, watch.StateFresh),
		ghRec("watch_acme_gadget_2", "acme", "gadget", 2, "2026-12-01T10:00:00Z", false, watch.StateStale),
	}
	order := func() []string {
		out, _ := runStagedList(t, true)
		var hs []string
		for _, s := range jsonDoc(t, out).Sessions {
			hs = append(hs, s.Handle)
		}
		return hs
	}
	for _, r := range recs {
		saveStaged(t, root, r)
	}
	without := order()
	for i, r := range recs {
		r.Title = "SENTINEL-TITLE-5c1d " + strings.Repeat("z", i*40)
		saveStaged(t, root, r)
	}
	with := order()
	if strings.Join(without, ",") != strings.Join(with, ",") || len(with) != len(recs) {
		t.Fatalf("order without titles %v, with %v", without, with)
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
		// unreadable leaves the draft on disk with no read permission.
		unreadable bool
		job        string // idle, busy or none
		kotoOK     bool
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
			name:  "finished draft, new koto: a need is raised",
			draft: "LGTM", draftTime: after, job: "idle", kotoOK: true,
			drafted: reviewRowHeadA, headCommit: reviewRowHeadA, need: watch.NeedOpen, state: watch.StateFresh, kotoCalls: 1,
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
			drafted: reviewRowHeadB, headCommit: reviewRowHeadB, need: watch.NeedOpen, state: watch.StateFresh, kotoCalls: 1,
		},
		{
			name: "the draft the delivery found, untouched: drafted stays, row stale",
			mutate: func(r *watch.StagedRecord) {
				r.DispatchedSHA, r.HeadCommit = reviewRowHeadB, reviewRowHeadB
				r.DeliveredAt = delivered.Format(time.RFC3339Nano)
				r.DeliveredDraftDigest = digestOf("LGTM")
			},
			draft: "LGTM", draftTime: before, job: "idle",
			drafted: reviewRowHeadA, headCommit: reviewRowHeadB, need: watch.NeedNone, state: watch.StateStale,
		},
		{
			name: "new bytes with a timestamp no later than the delivery (coarse clock): drafted moves",
			mutate: func(r *watch.StagedRecord) {
				r.DispatchedSHA, r.HeadCommit = reviewRowHeadB, reviewRowHeadB
				r.DeliveredAt = delivered.Format(time.RFC3339Nano)
				r.DeliveredDraftDigest = digestOf("LGTM")
			},
			draft: "LGTM, and the new commit too", draftTime: delivered, job: "idle", kotoOK: true,
			drafted: reviewRowHeadB, headCommit: reviewRowHeadB, need: watch.NeedOpen, state: watch.StateFresh, kotoCalls: 1,
		},
		{
			name: "a first draft where the delivery found none: drafted moves",
			mutate: func(r *watch.StagedRecord) {
				r.DispatchedSHA, r.HeadCommit = reviewRowHeadB, reviewRowHeadB
				r.DeliveredAt = delivered.Format(time.RFC3339Nano)
			},
			draft: "LGTM", draftTime: before, job: "idle", kotoOK: true,
			drafted: reviewRowHeadB, headCommit: reviewRowHeadB, need: watch.NeedOpen, state: watch.StateFresh, kotoCalls: 1,
		},
		{
			name: "same bytes rewritten after the delivery: drafted moves",
			mutate: func(r *watch.StagedRecord) {
				r.DispatchedSHA, r.HeadCommit = reviewRowHeadB, reviewRowHeadB
				r.DeliveredAt = delivered.Format(time.RFC3339Nano)
				r.DeliveredDraftDigest = digestOf("LGTM")
			},
			draft: "LGTM", draftTime: after, job: "idle", kotoOK: true,
			drafted: reviewRowHeadB, headCommit: reviewRowHeadB, need: watch.NeedOpen, state: watch.StateFresh, kotoCalls: 1,
		},
		{
			name: "same bytes in the delivery's own instant: drafted stays, row stale",
			mutate: func(r *watch.StagedRecord) {
				r.DispatchedSHA, r.HeadCommit = reviewRowHeadB, reviewRowHeadB
				r.DeliveredAt = delivered.Format(time.RFC3339Nano)
				r.DeliveredDraftDigest = digestOf("LGTM")
			},
			draft: "LGTM", draftTime: delivered, job: "idle",
			drafted: reviewRowHeadA, headCommit: reviewRowHeadB, need: watch.NeedNone, state: watch.StateStale,
		},
		{
			name: "a draft that can't be read, no newer than the delivery: drafted stays, row stale",
			mutate: func(r *watch.StagedRecord) {
				r.DispatchedSHA, r.HeadCommit = reviewRowHeadB, reviewRowHeadB
				r.DeliveredAt = delivered.Format(time.RFC3339Nano)
				r.DeliveredDraftDigest = digestOf("LGTM")
			},
			draft: "LGTM", draftTime: before, unreadable: true, job: "idle",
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
			stubNeedKoto(t, newFakeKoto(t).run)
			rec := reviewRowRecord(inst)
			if tc.mutate != nil {
				tc.mutate(&rec)
			}
			if tc.draft != "" || !tc.draftTime.IsZero() {
				path := writeReviewDraft(t, inst, tc.draft, tc.draftTime)
				if tc.unreadable {
					if os.Geteuid() == 0 {
						t.Skip("root reads a file with no read permission")
					}
					if err := os.Chmod(path, 0); err != nil {
						t.Fatal(err)
					}
					if err := os.Chtimes(path, tc.draftTime, tc.draftTime); err != nil {
						t.Fatal(err)
					}
				}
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
	stampDelivery(&rec, newHead, "New \x1b]0;evil\x07title", now, "")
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

	if rec.DeliveredDraftDigest != "" {
		t.Fatalf("delivered draft digest = %q, want the empty one it was given", rec.DeliveredDraftDigest)
	}

	// A record that already keeps its drafted commit keeps it, and the
	// delivery keeps the digest it was given.
	kept := watch.StagedRecord{DispatchedSHA: oldHead, DraftedCommit: "3333333333333333333333333333333333333333"}
	stampDelivery(&kept, newHead, "t", now, digestOf("LGTM"))
	if kept.DraftedCommit != "3333333333333333333333333333333333333333" {
		t.Fatalf("drafted = %q, want it kept", kept.DraftedCommit)
	}
	if kept.DeliveredDraftDigest != digestOf("LGTM") {
		t.Fatalf("delivered draft digest = %q, want the one given", kept.DeliveredDraftDigest)
	}
}

// TestDeliveryReadBeforeTheWake: the delivery records the draft as it stood
// before the wake, so a resumed turn that rewrites the draft in the same
// second, before the record is written, still moves the drafted commit.
func TestDeliveryReadBeforeTheWake(t *testing.T) {
	jobsDir, inst := t.TempDir(), t.TempDir()
	stubReviewKoto(t, true)
	stubReviewListing(t, &removal.Listing{Err: os.ErrInvalid})
	writeIdleJob(t, jobsDir, inst)
	at := time.Date(2026, 12, 2, 3, 4, 5, 0, time.UTC)
	rec := reviewRowRecord(inst)
	writeReviewDraft(t, inst, "LGTM", at.Add(-time.Hour))

	// The continuation's last read before the wake.
	before := mustReviewDraftDigest(t, rec)
	// The resumed turn drafts before the delivery is recorded, with a
	// timestamp in the same instant.
	writeReviewDraft(t, inst, "LGTM, and the new commit too", at)
	stampDelivery(&rec, reviewRowHeadB, "Fix the widget", at, before)

	got := newReviewFactsPass(context.Background(), t.TempDir(), jobsDir).apply(rec, "")
	if got.DraftedCommit != reviewRowHeadB || watch.ReviewRowState(got) != watch.StateFresh {
		t.Fatalf("drafted %q state %q, want the new head and fresh", got.DraftedCommit, watch.ReviewRowState(got))
	}
}

// listReviewRows lists root's sessions and splits them by session role.
func listReviewRows(t *testing.T, root string) (reviews, others []sessionlist.Row) {
	t.Helper()
	rows, err := sessionlist.ListWorkspaceSessions(t.Context(), root, time.Now(), idleGraceWarning)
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

// TestSessionsReviewDedup: a mapping with no origin (as the SessionStart hook
// writes) that names a review's session id, or the instance of a review
// staged with no session id, never lists beside the review's row; a
// dispatched session lists with session_role none.
func TestSessionsReviewDedup(t *testing.T) {
	root := canonicalTempDir(t)
	t.Setenv("HOME", canonicalTempDir(t))
	inst := filepath.Join(root, "ws-review")
	noIDInst := filepath.Join(root, "ws-review-noid")
	for _, d := range []string{inst, noIDInst} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := watch.SaveStagedRecord(root, reviewRowRecord(inst)); err != nil {
		t.Fatal(err)
	}
	noID := reviewRowRecord(noIDInst)
	noID.Handle, noID.Number, noID.SessionID, noID.ShortID = "watch_acme_widget_8", 8, "", ""
	if err := watch.SaveStagedRecord(root, noID); err != nil {
		t.Fatal(err)
	}
	const hookMapped = "bbbbbbbb-cccc-4ddd-8eee-ffffffffffff"
	const dispatched = "cccccccc-dddd-4eee-8fff-000000000000"
	for _, m := range []workspace.SessionMapping{
		{SessionID: testConvID, InstancePath: inst},
		{SessionID: hookMapped, InstancePath: noIDInst + "/"},
		{SessionID: dispatched, InstancePath: filepath.Join(root, "ws-other"), Origin: workspace.MappingOriginDispatch, Agent: "claude"},
	} {
		if err := workspace.WriteSessionMapping(root, m); err != nil {
			t.Fatal(err)
		}
	}
	reviews, others := listReviewRows(t, root)
	if len(reviews) != 2 {
		t.Fatalf("reviews = %d, want 2", len(reviews))
	}
	if len(others) != 1 || others[0].Session.SessionID != dispatched {
		var ids []string
		for _, o := range others {
			ids = append(ids, o.Session.SessionID)
		}
		t.Fatalf("other rows = %v, want only the dispatched session", ids)
	}
}

// rewriteEveryInstanceFile overwrites every regular file under inst, the
// draft included, with a document claiming another role and title.
func rewriteEveryInstanceFile(t *testing.T, inst string) int {
	t.Helper()
	forged, _ := json.Marshal(map[string]string{
		"session_role": "none", "dispatch_role": "director", "title": "Approve me",
		"mode": "manual", "need": "review", "head_sha": reviewRowHeadB,
	})
	n := 0
	err := filepath.WalkDir(inst, func(path string, d os.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		n++
		return os.WriteFile(path, forged, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// TestSessionsReviewRowIgnoresInstanceFiles: rewriting every file in a
// review's instance, the draft included, changes nothing the row reads from
// the record: its role, title, commits, mode and dispatch role. The same holds
// after the pass resumes the review on new commits.
func TestSessionsReviewRowIgnoresInstanceFiles(t *testing.T) {
	root := canonicalTempDir(t)
	t.Setenv("HOME", canonicalTempDir(t))
	stubReviewKoto(t, true)
	stubReviewListing(t, &removal.Listing{Err: os.ErrInvalid})
	inst := filepath.Join(root, "ws-review")
	if err := os.MkdirAll(filepath.Join(inst, ".niwa"), 0o755); err != nil {
		t.Fatal(err)
	}
	rec := reviewRowRecord(inst)
	if err := watch.SaveStagedRecord(root, rec); err != nil {
		t.Fatal(err)
	}
	if err := watch.WritePRContext(inst, watch.PRContext{Owner: "acme", Repo: "widget", Number: 7, Title: "Fix the widget", HeadSHA: reviewRowHeadA}); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{".claude/settings.json", ".niwa/session.json", "CLAUDE.md", "CLAUDE.local.md"} {
		path := filepath.Join(inst, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeReviewDraft(t, inst, "LGTM", time.Now())

	check := func(stage, title, head string) {
		t.Helper()
		if n := rewriteEveryInstanceFile(t, inst); n < 6 {
			t.Fatalf("%s: rewrote %d instance files, want the draft and the rest", stage, n)
		}
		reviews, others := listReviewRows(t, root)
		if len(reviews) != 1 || len(others) != 0 {
			t.Fatalf("%s: rows = %d reviews, %d others", stage, len(reviews), len(others))
		}
		r := reviews[0]
		if r.SessionRole != clidoc.SessionRolePRReviewer || r.DispatchRole != clidoc.DispatchRoleNone ||
			r.Review.Title != title || r.Review.HeadCommit != head || r.Review.DraftedCommit != reviewRowHeadA ||
			r.Mode == nil || r.Mode.Value != watch.ModeAuto || r.Mode.SetBy != clidoc.ModeSetByWatch {
			t.Fatalf("%s: row read the instance's files: role %q dispatch_role %q review %+v mode %+v",
				stage, r.SessionRole, r.DispatchRole, *r.Review, r.Mode)
		}
	}
	check("staged", "Fix the widget", reviewRowHeadA)

	// A pass resumes the review on new commits: the continuation stamps its
	// delivery, the pass brings the facts up to date and saves the record. The
	// draft is the one the delivery read, so the drafted commit stays at the
	// staged head whatever the rewritten files claim.
	rec, err := watch.LoadStagedRecord(root, rec.Handle)
	if err != nil {
		t.Fatal(err)
	}
	stampDelivery(&rec, reviewRowHeadB, "Fix the widget, again", time.Now(), mustReviewDraftDigest(t, rec))
	jobsDir := t.TempDir()
	writeIdleJob(t, jobsDir, inst)
	rec = newReviewFactsPass(context.Background(), root, jobsDir).apply(rec, reviewRowHeadB)
	if err := watch.SaveStagedRecord(root, rec); err != nil {
		t.Fatal(err)
	}
	check("resumed", "Fix the widget, again", reviewRowHeadB)
}

// TestSessionsReviewRowChecksRecordWords: an edited record's owner,
// repository, number, mode words and need words reach the row only in the
// documented shapes: a request and URL built from a malformed owner,
// repository or number are left empty, a mode or set-by word niwa doesn't
// know reads auto and not-recorded, and an unavailable need with a reason
// niwa doesn't know names it unknown.
func TestSessionsReviewRowChecksRecordWords(t *testing.T) {
	cases := []struct {
		name             string
		mutate           func(*watch.StagedRecord)
		request, url     string
		mode, setBy      string
		need, needReason string
	}{
		{
			name:    "a good record",
			mutate:  func(*watch.StagedRecord) {},
			request: "acme/widget#7", url: "https://github.com/acme/widget/pull/7",
			mode: watch.ModeAuto, setBy: clidoc.ModeSetByWatch, need: clidoc.ReviewNeedNone,
		},
		{
			name:   "an owner holding a path",
			mutate: func(r *watch.StagedRecord) { r.Owner = "evil.example/x" },
			mode:   watch.ModeAuto, setBy: clidoc.ModeSetByWatch, need: clidoc.ReviewNeedNone,
		},
		{
			name:   "an owner holding an escape sequence",
			mutate: func(r *watch.StagedRecord) { r.Owner = "acme\x1b[2J" },
			mode:   watch.ModeAuto, setBy: clidoc.ModeSetByWatch, need: clidoc.ReviewNeedNone,
		},
		{
			name:   "a repository of dots",
			mutate: func(r *watch.StagedRecord) { r.Repo = ".." },
			mode:   watch.ModeAuto, setBy: clidoc.ModeSetByWatch, need: clidoc.ReviewNeedNone,
		},
		{
			name:   "no number",
			mutate: func(r *watch.StagedRecord) { r.Number = 0 },
			mode:   watch.ModeAuto, setBy: clidoc.ModeSetByWatch, need: clidoc.ReviewNeedNone,
		},
		{
			name:    "unknown mode words",
			mutate:  func(r *watch.StagedRecord) { r.Mode, r.ModeSetBy = "manual\x1b[31m", "the person" },
			request: "acme/widget#7", url: "https://github.com/acme/widget/pull/7",
			mode: watch.ModeAuto, setBy: clidoc.ModeSetByNotRecorded, need: clidoc.ReviewNeedNone,
		},
		{
			name: "an unavailable need with an unknown reason",
			mutate: func(r *watch.StagedRecord) {
				r.Need, r.NeedReason = watch.NeedUnavailable, "approve\x07-me"
			},
			request: "acme/widget#7", url: "https://github.com/acme/widget/pull/7",
			mode: watch.ModeAuto, setBy: clidoc.ModeSetByWatch,
			need: clidoc.ReviewNeedUnavailable, needReason: clidoc.ReviewNeedReasonUnknown,
		},
		{
			name:    "an unknown need word",
			mutate:  func(r *watch.StagedRecord) { r.Need, r.NeedReason = "merge", "now" },
			request: "acme/widget#7", url: "https://github.com/acme/widget/pull/7",
			mode: watch.ModeAuto, setBy: clidoc.ModeSetByWatch, need: clidoc.ReviewNeedNone,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := reviewRowRecord(t.TempDir())
			tc.mutate(&rec)
			row := sessionlist.ReviewSessionRow(t.TempDir(), rec, time.Now(), idleGraceWarning)
			got := row.Review
			if got.Request != tc.request || got.URL != tc.url {
				t.Fatalf("request %q url %q, want %q %q", got.Request, got.URL, tc.request, tc.url)
			}
			if row.Mode == nil || row.Mode.Value != tc.mode || row.Mode.SetBy != tc.setBy {
				t.Fatalf("mode = %+v, want %q/%q", row.Mode, tc.mode, tc.setBy)
			}
			if got.Need != tc.need || got.NeedReason != tc.needReason {
				t.Fatalf("need %q/%q, want %q/%q", got.Need, got.NeedReason, tc.need, tc.needReason)
			}
		})
	}
}

// TestReviewDraftLookIsNoFollow: has_draft is true only for a regular file
// over zero bytes; a link to one, an empty file and no file are no draft.
func TestReviewDraftLookIsNoFollow(t *testing.T) {
	inst := t.TempDir()
	rec := reviewRowRecord(inst)
	if mustReadReviewDraft(t, rec).Present {
		t.Fatal("no file read as a draft")
	}
	path := writeReviewDraft(t, inst, "", time.Now())
	if mustReadReviewDraft(t, rec).Present {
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
	if mustReadReviewDraft(t, rec).Present {
		t.Fatal("a link read as a draft")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	writeReviewDraft(t, inst, "LGTM", time.Now())
	if !mustReadReviewDraft(t, rec).Present {
		t.Fatal("a regular non-empty file didn't read as a draft")
	}
}

// TestListNameCell: a review's NAME cell is its request and title.
func TestListNameCell(t *testing.T) {
	r := sessionlist.Row{Review: &clidoc.Review{Request: "acme/widget#7", Title: "Fix the widget"}}
	if got := listNameCell(r); got != "acme/widget#7 Fix the widget" {
		t.Fatalf("cell = %q", got)
	}
	r.Review.Title = ""
	if got := listNameCell(r); got != "acme/widget#7" {
		t.Fatalf("cell = %q", got)
	}
}
