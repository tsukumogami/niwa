package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// fakeWatchOpenClient is the open path's GitHub seam: the poll inputs on top of
// the prune tests' freshness fake.
type fakeWatchOpenClient struct {
	fakeFreshnessClient
	requested []github.PRRef
	searchErr error
	calls     int
}

func (f *fakeWatchOpenClient) CurrentLogin(context.Context) (string, error) {
	f.calls++
	return "dev", nil
}

func (f *fakeWatchOpenClient) SearchReviewRequestedPRs(context.Context, string) ([]github.PRRef, error) {
	f.calls++
	return f.requested, f.searchErr
}

// watchOpenFixture stages one record and fakes everything open touches outside
// the record store: liveness, the instance lock, destroy and the attach.
type watchOpenFixture struct {
	root    string
	rec     watch.StagedRecord
	live    bool
	lockErr error
	// containedErr is what the settings and saved-options check answers.
	containedErr error
	locks        int
	released     int
	// heldAtAttach is how many locks were still held when the attach ran.
	heldAtAttach int
	attached     []string
	destroyed    []string
}

func newWatchOpenFixture(t *testing.T) *watchOpenFixture {
	t.Helper()
	f := &watchOpenFixture{
		root: t.TempDir(),
		rec: watch.StagedRecord{
			Handle: "rev0001", Owner: "acme", Repo: "api", Number: 7,
			InstancePath: "/inst/rev", DispatchedSHA: "aaaa111", ShortID: "ab12cd34",
		},
		live:         true,
		heldAtAttach: -1,
	}
	// open looks a review up only in a workspace whose configuration exists.
	writeTestFile(t, sessionlist.WorkspaceConfigPath(f.root), "[workspace]\nname = \"test-ws\"\n")
	origLive, origLock, origDestroy, origAttach := stagedInstanceLiveFunc, instancelock.TryFunc, destroyInstanceFunc, watchOpenAttachFunc
	t.Cleanup(func() {
		stagedInstanceLiveFunc, instancelock.TryFunc, destroyInstanceFunc, watchOpenAttachFunc = origLive, origLock, origDestroy, origAttach
	})
	stagedInstanceLiveFunc = func(_, _ string) bool { return f.live }
	instancelock.TryFunc = func(string, string) (func(), error) {
		if f.lockErr != nil {
			return nil, f.lockErr
		}
		f.locks++
		return func() { f.released++ }, nil
	}
	destroyInstanceFunc = func(p string) error { f.destroyed = append(f.destroyed, p); return nil }
	origContained := watchOpenContainedFunc
	t.Cleanup(func() { watchOpenContainedFunc = origContained })
	watchOpenContainedFunc = func(context.Context, watch.StagedRecord, *watch.KotoStore) error { return f.containedErr }
	watchOpenAttachFunc = func(_ context.Context, shortID string) error {
		f.heldAtAttach = f.locks - f.released
		f.attached = append(f.attached, shortID)
		return nil
	}
	return f
}

func (f *watchOpenFixture) open(t *testing.T, client watchOpenClient) (string, error) {
	t.Helper()
	if err := watch.SaveStagedRecord(f.root, f.rec); err != nil {
		t.Fatalf("SaveStagedRecord: %v", err)
	}
	var out bytes.Buffer
	err := openStagedReview(context.Background(), &out, f.root, f.rec.Handle, client)
	return out.String(), err
}

func (f *watchOpenFixture) recordKept(t *testing.T) bool {
	t.Helper()
	handles, err := watch.ListStagedHandles(f.root)
	if err != nil {
		t.Fatalf("ListStagedHandles: %v", err)
	}
	return len(handles) == 1 && handles[0] == f.rec.Handle
}

func requestedPR(n int) []github.PRRef {
	return []github.PRRef{{Owner: "acme", Repo: "api", Number: n}}
}

// TestWatchOpenStaleNotOpened covers a staged review that went stale with no
// watcher pass since: open runs the check itself, reports the review stale with
// the failed condition, keeps record and instance (its session is live, as the
// prune would keep it), and attaches nothing.
func TestWatchOpenStaleNotOpened(t *testing.T) {
	cases := []struct {
		name   string
		client *fakeWatchOpenClient
		reason string
	}{
		{
			name:   "no longer requested",
			client: &fakeWatchOpenClient{},
			reason: "no longer requesting review",
		},
		{
			name: "force-pushed off the dispatched head",
			client: &fakeWatchOpenClient{
				requested: requestedPR(7),
				fakeFreshnessClient: fakeFreshnessClient{
					headByNum: map[int]github.PullHead{7: {SHA: "bbbb222"}},
					ancestry:  map[string]github.Ancestry{"aaaa111..bbbb222": github.AncestryDiverged},
				},
			},
			reason: "force-pushed",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newWatchOpenFixture(t)
			_, err := f.open(t, tc.client)
			if err == nil {
				t.Fatal("open of a stale review succeeded; want a refusal")
			}
			if !strings.Contains(err.Error(), "is stale") || !strings.Contains(err.Error(), tc.reason) {
				t.Errorf("error %q doesn't say stale with reason %q", err, tc.reason)
			}
			if !strings.Contains(err.Error(), dismissReviewHint(f.rec)) {
				t.Errorf("error %q doesn't say how to dismiss the session", err)
			}
			// A continued session stays listed, so no later pass discards
			// the record on its own: the error names the job entry's going
			// as the condition, not a later pass.
			if !strings.Contains(err.Error(), "discarded only once that session's job entry is gone") {
				t.Errorf("error %q doesn't say the record goes once the session's job entry is gone", err)
			}
			if tc.client.calls == 0 {
				t.Error("open didn't query GitHub: the check didn't run")
			}
			if len(f.attached) != 0 {
				t.Errorf("attached to %v; a stale review must not open", f.attached)
			}
			if !f.recordKept(t) || len(f.destroyed) != 0 {
				t.Errorf("stale live review not kept: record kept=%v, destroyed=%v", f.recordKept(t), f.destroyed)
			}
			if f.locks != 1 || f.released != 1 {
				t.Errorf("lock taken %d, released %d; want 1 and 1", f.locks, f.released)
			}
		})
	}
}

// TestWatchOpenFreshAttaches covers a fresh review, unchanged or ordinarily
// advanced: open attaches to its session by short id, after releasing the lock.
func TestWatchOpenFreshAttaches(t *testing.T) {
	cases := []struct {
		name string
		head string
		anc  map[string]github.Ancestry
	}{
		{name: "unchanged head", head: "aaaa111"},
		{name: "advanced head", head: "cccc333", anc: map[string]github.Ancestry{"aaaa111..cccc333": github.AncestryAncestor}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newWatchOpenFixture(t)
			client := &fakeWatchOpenClient{
				requested: requestedPR(7),
				fakeFreshnessClient: fakeFreshnessClient{
					headByNum: map[int]github.PullHead{7: {SHA: tc.head}},
					ancestry:  tc.anc,
				},
			}
			out, err := f.open(t, client)
			if err != nil {
				t.Fatalf("open of a fresh review: %v", err)
			}
			if len(f.attached) != 1 || f.attached[0] != "ab12cd34" {
				t.Fatalf("attached %v; want [ab12cd34]", f.attached)
			}
			if f.heldAtAttach != 0 {
				t.Errorf("%d lock(s) still held during the attach; want the lock released first", f.heldAtAttach)
			}
			if f.released != 1 {
				t.Errorf("lock released %d times; want exactly once", f.released)
			}
			if !strings.Contains(out, "is fresh") {
				t.Errorf("output %q doesn't say the review is fresh", out)
			}
			if !f.recordKept(t) {
				t.Error("a fresh review's record was removed")
			}
		})
	}
}

// TestWatchOpenFreshWithoutShortID covers a fresh review whose session id was
// never captured: nothing to attach by, so open says where to open it.
func TestWatchOpenFreshWithoutShortID(t *testing.T) {
	f := newWatchOpenFixture(t)
	f.rec.ShortID = ""
	client := &fakeWatchOpenClient{
		requested:           requestedPR(7),
		fakeFreshnessClient: fakeFreshnessClient{headByNum: map[int]github.PullHead{7: {SHA: "aaaa111"}}},
	}
	out, err := f.open(t, client)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if len(f.attached) != 0 || !strings.Contains(out, "Claude Code's agent view") {
		t.Errorf("attached %v, output %q; want no attach and a pointer to Claude Code's agent view", f.attached, out)
	}
}

// TestWatchOpenGoneSessionDiscarded covers a review whose session is gone: open
// discards it as the prune's dead branch does, without asking GitHub, and
// attaches nothing.
func TestWatchOpenGoneSessionDiscarded(t *testing.T) {
	f := newWatchOpenFixture(t)
	f.live = false
	client := &fakeWatchOpenClient{}
	out, err := f.open(t, client)
	if err == nil || !strings.Contains(err.Error(), "gone") {
		t.Fatalf("err = %v; want a refusal naming the gone session", err)
	}
	if f.recordKept(t) {
		t.Error("record of a gone session kept; want it discarded as the prune discards it")
	}
	if len(f.destroyed) != 1 || f.destroyed[0] != "/inst/rev" {
		t.Errorf("destroyed %v; want the review instance", f.destroyed)
	}
	if !strings.Contains(out, "discarding staged review for acme/api#7") {
		t.Errorf("output %q lacks the prune's discard line", out)
	}
	if client.calls != 0 || len(f.attached) != 0 {
		t.Errorf("GitHub calls %d, attached %v; want neither", client.calls, f.attached)
	}
}

// TestWatchOpenRefusals covers what open refuses before or instead of the check:
// a held lock, a halted continuation and a GitHub read that fails. None attaches
// and none touches the record.
func TestWatchOpenRefusals(t *testing.T) {
	fresh := func() *fakeWatchOpenClient {
		return &fakeWatchOpenClient{
			requested:           requestedPR(7),
			fakeFreshnessClient: fakeFreshnessClient{headByNum: map[int]github.PullHead{7: {SHA: "aaaa111"}}},
		}
	}
	cases := []struct {
		name   string
		setup  func(*watchOpenFixture, *fakeWatchOpenClient)
		reason string
	}{
		{
			name: "held lock",
			setup: func(f *watchOpenFixture, _ *fakeWatchOpenClient) {
				f.lockErr = fmt.Errorf("%w by niwa watch (pid 1)", workspace.ErrLockHeld)
			},
			reason: "another command or program",
		},
		{
			name:   "halted continuation",
			setup:  func(f *watchOpenFixture, _ *fakeWatchOpenClient) { f.rec.ContinuationHalted = "bbbb222" },
			reason: "continuation is halted",
		},
		{
			name:   "GitHub unreadable",
			setup:  func(_ *watchOpenFixture, c *fakeWatchOpenClient) { c.searchErr = errors.New("no egress") },
			reason: "searching review-requested PRs",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newWatchOpenFixture(t)
			client := fresh()
			tc.setup(f, client)
			_, err := f.open(t, client)
			if err == nil || !strings.Contains(err.Error(), tc.reason) {
				t.Fatalf("err = %v; want a refusal naming %q", err, tc.reason)
			}
			if len(f.attached) != 0 {
				t.Errorf("attached %v; want nothing", f.attached)
			}
			if !f.recordKept(t) || len(f.destroyed) != 0 {
				t.Errorf("record kept=%v, destroyed=%v; want the review untouched", f.recordKept(t), f.destroyed)
			}
		})
	}
}

// TestWatchStagedReviewNamesOpen pins that a newly staged review's line is
// followed by the watch open command, so the developer is pointed at the path
// that checks freshness first; the staged line itself keeps its shape.
func TestWatchStagedReviewNamesOpen(t *testing.T) {
	root, home := setupWatchCharEnv(t)
	installWatchCharFakes(t)
	stubWatchTrust(t, home, false)
	client := newPullHeadServer(t)
	cmd, stdout, _ := newWatchCharCmd()
	stubDispatchRand(t, constByteReader(0xab))

	if err := stageReview(cmd, root, root, "", client, watchCharPR, reviewPlan{}); err != nil {
		t.Fatalf("stageReview: %v", err)
	}
	lines := strings.Split(stdout.String(), "\n")
	staged := "niwa watch: staged review for acme/widget#7 (handle watch_acme_widget_7-abababab)"
	hint := "niwa watch: open it with niwa watch open watch_acme_widget_7-abababab"
	for i, line := range lines {
		if line == staged {
			if i+1 >= len(lines) || lines[i+1] != hint {
				t.Errorf("line after the staged line is not %q; stdout:\n%s", hint, stdout.String())
			}
			return
		}
	}
	t.Errorf("stdout has no line equal to %q; stdout:\n%s", staged, stdout.String())
}

// TestWatchContinuedReviewNamesOpen pins that a pass's continued-review line is
// followed by the watch open command, so the developer is pointed at the path
// that checks freshness first; the continued line itself keeps its shape.
func TestWatchContinuedReviewNamesOpen(t *testing.T) {
	wc := &watchContinuation{
		pr:  github.PRRef{Owner: "acme", Repo: "api", Number: 7},
		rec: watch.StagedRecord{Handle: "watch_acme_api_7"},
	}
	var out bytes.Buffer
	if err := wc.report(&out, retaskResult{}, nil); err != nil {
		t.Fatalf("report: %v", err)
	}
	lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	want := []string{
		"niwa watch: continued review for acme/api#7 (handle watch_acme_api_7)",
		"niwa watch: open it with niwa watch open watch_acme_api_7",
	}
	if len(lines) != len(want) || lines[0] != want[0] || lines[1] != want[1] {
		t.Errorf("report printed %q; want %q", lines, want)
	}
}

// TestWatchCheckFreshnessRemoved pins that the session pre-flight a sandboxed
// review session could never run is gone, and that open is a watch subcommand.
func TestWatchCheckFreshnessRemoved(t *testing.T) {
	for _, c := range rootCmd.Commands() {
		if c.Name() == "watch-check-freshness" {
			t.Error("watch-check-freshness is still registered")
		}
	}
	found := false
	for _, c := range watchCmd.Commands() {
		if c.Name() == "open" {
			found = true
		}
	}
	if !found {
		t.Error("niwa watch open is not registered")
	}
}
