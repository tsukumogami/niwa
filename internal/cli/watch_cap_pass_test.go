package cli

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/watch"
)

// Whole `niwa watch --once` passes over a listing of several requested PRs:
// the per-run bound and the watch_max_staged cap across passes, and a repeat
// pass at an unchanged head. Each pass runs against a fake GitHub server
// (NIWA_GITHUB_API_URL); provisioning, the head fetch and the launch are
// fakes. A launch writes a job entry rooted in the review's instance, so a
// staged review counts as live on the next pass the way a running session
// does. The tests mutate package globals and the working directory, so none
// runs in parallel.

// capPassHead is the head of acme/widget#n in the fake listing.
func capPassHead(n int) string {
	return fmt.Sprintf("%040x", 0xc0ffee00+n)
}

// newCapPassGitHub serves a review-requested search naming acme/widget#1..n,
// created oldest first in that order, and each PR's pull lookup at
// capPassHead. Any other request fails the test.
func newCapPassGitHub(t *testing.T, n int) string {
	t.Helper()
	var url string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != http.MethodGet {
			t.Errorf("unexpected GitHub request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		repoURL := url + "/repos/acme/widget"
		switch {
		case r.URL.Path == "/user":
			fmt.Fprint(w, `{"login":"reviewer"}`)
		case r.URL.Path == "/search/issues":
			items := make([]string, 0, n)
			for i := 1; i <= n; i++ {
				items = append(items, fmt.Sprintf(`{"number":%d,"html_url":"https://github.com/acme/widget/pull/%d","created_at":"2026-01-%02dT00:00:00Z","repository_url":%q,"pull_request":{"url":"%s/pulls/%d"}}`,
					i, i, i, repoURL, repoURL, i))
			}
			fmt.Fprintf(w, `{"total_count":%d,"items":[%s]}`, n, strings.Join(items, ","))
		case strings.HasPrefix(r.URL.Path, "/repos/acme/widget/pulls/"):
			var num int
			if _, err := fmt.Sscanf(strings.TrimPrefix(r.URL.Path, "/repos/acme/widget/pulls/"), "%d", &num); err != nil || num < 1 || num > n {
				t.Errorf("pull lookup for an unlisted PR: %s", r.URL.Path)
				http.NotFound(w, r)
				return
			}
			fmt.Fprintf(w, `{"head":{"sha":%q,"repo":{"clone_url":%q}}}`, capPassHead(num), watchCharCloneURL)
		case strings.HasPrefix(r.URL.Path, "/repos/acme/widget/compare/"):
			fmt.Fprint(w, `{"status":"identical"}`)
		default:
			t.Errorf("unexpected GitHub request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	url = srv.URL
	return url
}

type capPassEnv struct {
	root       string
	jobsDir    string
	provisions int
	launches   int
}

// jobDir is the job entry the k-th launch wrote (1-based).
func (e *capPassEnv) jobDir(k int) string {
	return filepath.Join(e.jobsDir, fmt.Sprintf("job%05d", k))
}

// sessionID is the id of the session the k-th launch started.
func (e *capPassEnv) sessionID(k int) string {
	return fmt.Sprintf("00000000-0000-0000-0000-%012d", k)
}

// captureLaunches makes each stage capture the session its launch wrote, so the
// staged record gives its id. A pass doesn't discard an ended review without
// one. newCapPassEnv's fakes restore the original.
func (e *capPassEnv) captureLaunches() {
	watchCapture = func(_ agentplan.SessionRecords, _, _ string, _ time.Duration, _ func() time.Time, _ time.Duration) (string, string, error) {
		return e.sessionID(e.launches), filepath.Base(e.jobDir(e.launches)), nil
	}
}

// endSession removes the k-th launch's job entry, as dismissing that review
// session does, so the next pass reads it as gone.
func (e *capPassEnv) endSession(t *testing.T, k int) {
	t.Helper()
	if err := os.RemoveAll(e.jobDir(k)); err != nil {
		t.Fatal(err)
	}
}

// newCapPassEnv builds a workspace watching acme with n requested PRs and a
// machine config holding globalBody after watch_sandbox = "required".
func newCapPassEnv(t *testing.T, n int, globalBody string) *capPassEnv {
	t.Helper()
	e := &capPassEnv{}
	root, home := setupWatchCharEnv(t)
	e.root = root
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	installWatchCharFakes(t)
	claudeListingOnPath(t)

	appendWorkspaceConfig(t, root, "\n[[sources]]\norg = \"acme\"\n")
	writeTestFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "niwa", "config.toml"),
		"[global]\nwatch_sandbox = \"required\"\n"+globalBody)
	t.Setenv("NIWA_GITHUB_API_URL", newCapPassGitHub(t, n))
	t.Setenv("GITHUB_TOKEN", "test-token")

	prevProvision := provisionInstanceFunc
	provisionInstanceFunc = func(ctx context.Context, r, cwd, namePrefix, sep string, k int) (provisionResult, error) {
		e.provisions++
		return prevProvision(ctx, r, cwd, namePrefix, sep, k)
	}
	t.Cleanup(func() { provisionInstanceFunc = prevProvision })
	// installWatchCharFakes above registered the restore of the head fetch and
	// the launch, so these two overrides need no cleanup of their own.
	fetchPRHeadFunc = func(_ context.Context, _, _, checkoutDir, _ string) error {
		fakePRClone(t, checkoutDir)
		return nil
	}
	e.jobsDir = jobsDirFor(home)
	dispatchLaunch = func(_ context.Context, req launchRequest) error {
		e.launches++
		writeTestFile(t, filepath.Join(req.InstanceDir, watch.DefaultDraftRelPath), keptRestageDraft)
		// A running session rooted in the instance: the next pass reads it live.
		writeJobStateFile(t, e.jobsDir, filepath.Base(e.jobDir(e.launches)), e.sessionID(e.launches), req.InstanceDir,
			map[string]any{"state": "running"})
		return nil
	}
	chdir(t, root)
	return e
}

func (e *capPassEnv) pass(t *testing.T) string {
	t.Helper()
	cmd, out, errOut := newWatchCharCmd()
	if err := runWatchOnce(cmd, nil); err != nil {
		t.Fatalf("pass failed: %v\nstdout:\n%s\nstderr:\n%s", err, out.String(), errOut.String())
	}
	return out.String()
}

// stagedNumbers returns the PR numbers with a staged record, ascending.
func (e *capPassEnv) stagedNumbers(t *testing.T) []int {
	t.Helper()
	handles, err := watch.ListStagedHandles(e.root)
	if err != nil {
		t.Fatalf("listing staged records: %v", err)
	}
	var nums []int
	for _, h := range handles {
		rec, err := watch.LoadStagedRecord(e.root, h)
		if err != nil {
			t.Fatalf("loading staged record %s: %v", h, err)
		}
		nums = append(nums, rec.Number)
	}
	sort.Ints(nums)
	return nums
}

// stagedInPass returns the PR numbers out says were staged, in order. A stage
// prints "niwa watch: staged review for acme/widget#N (handle ...)" and then
// the review's write posture.
func stagedInPass(out string) []int {
	var nums []int
	for _, line := range strings.Split(out, "\n") {
		var n int
		if _, err := fmt.Sscanf(line, "niwa watch: staged review for acme/widget#%d ", &n); err == nil {
			nums = append(nums, n)
		}
	}
	return nums
}

// handledNumbers returns the PR numbers the handled set records, ascending.
func (e *capPassEnv) handledNumbers(t *testing.T) []int {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(e.root, ".niwa", "watch-handled"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatalf("reading the handled set: %v", err)
	}
	var nums []int
	for _, line := range strings.Split(string(b), "\n") {
		var n int
		if _, err := fmt.Sscanf(line, "acme/widget#%d@", &n); err == nil {
			nums = append(nums, n)
		}
	}
	sort.Ints(nums)
	return nums
}

// TestRunWatchOnce_StagesAtMostTheBoundPerPassAndNeverMoreThanTheCapLive
// pins four passes over seven requested PRs with watch_max_staged = 4 and the
// per-run bound of 3. Pass 1 stages the three oldest (the bound binds, not the
// cap). Pass 2, with those three live, stages one more and says the cap leaves
// the rest pending. Pass 3, at the cap, stages nothing and says so. After
// PR 1's review session is dismissed, pass 4 discards its record and stages
// the oldest pending PR, 5, in the freed slot. No more than four reviews are
// ever staged, and after every pass the handled set records exactly the PRs
// staged so far, so the pending ones stay unrecorded for a later pass.
func TestRunWatchOnce_StagesAtMostTheBoundPerPassAndNeverMoreThanTheCapLive(t *testing.T) {
	const prs, maxStaged = 7, 4
	if watch.DefaultPerRunBound != 3 {
		t.Fatalf("DefaultPerRunBound = %d; this test's passes assume 3", watch.DefaultPerRunBound)
	}
	e := newCapPassEnv(t, prs, fmt.Sprintf("watch_max_staged = %d\n", maxStaged))
	e.captureLaunches()

	// The cap lines' "N eligible" counts the fresh reviews Decide returned,
	// which the per-run bound of 3 limits: four PRs are pending in pass 2 but
	// Decide returns three; three (5-7) are pending in pass 3; three of 5-7
	// again in pass 4.
	steps := []struct {
		name        string
		before      func()
		wantStaged  []int // staged in this pass, in order
		wantRecords []int // staged records after the pass
		wantHandled []int // handled set after the pass
		wantLine    string
		launches    int
	}{
		{name: "pass 1", wantStaged: []int{1, 2, 3}, wantRecords: []int{1, 2, 3}, wantHandled: []int{1, 2, 3}, launches: 3},
		{
			name: "pass 2", wantStaged: []int{4}, wantRecords: []int{1, 2, 3, 4}, wantHandled: []int{1, 2, 3, 4}, launches: 4,
			wantLine: "niwa watch: staged-agent cap: staging 1 of 3 eligible fresh review(s) this pass (3 live staged, cap 4); the rest stay pending for a later pass",
		},
		{
			name: "pass 3", wantRecords: []int{1, 2, 3, 4}, wantHandled: []int{1, 2, 3, 4}, launches: 4,
			wantLine: "niwa watch: staged-agent cap reached (4 live staged, cap 4); 3 eligible fresh review(s) stay pending (unrecorded) for a later pass",
		},
		{
			name: "pass 4", before: func() { e.endSession(t, 1) },
			wantStaged: []int{5}, wantRecords: []int{2, 3, 4, 5}, wantHandled: []int{1, 2, 3, 4, 5}, launches: 5,
			wantLine: "niwa watch: staged-agent cap: staging 1 of 3 eligible fresh review(s) this pass (3 live staged, cap 4); the rest stay pending for a later pass",
		},
	}
	for _, s := range steps {
		if s.before != nil {
			s.before()
		}
		out := e.pass(t)
		if s.wantLine != "" {
			assertStdoutLine(t, out, s.wantLine)
		} else if strings.Contains(out, "staged-agent cap") {
			t.Errorf("%s: printed a cap line with the cap not binding:\n%s", s.name, out)
		}
		if got := stagedInPass(out); fmt.Sprint(got) != fmt.Sprint(s.wantStaged) {
			t.Errorf("%s: staged %v, want %v\nstdout:\n%s", s.name, got, s.wantStaged, out)
		}
		got := e.stagedNumbers(t)
		if fmt.Sprint(got) != fmt.Sprint(s.wantRecords) {
			t.Errorf("%s: staged records for %v, want %v", s.name, got, s.wantRecords)
		}
		if len(got) > maxStaged {
			t.Errorf("%s: %d reviews staged, over the cap of %d", s.name, len(got), maxStaged)
		}
		if e.provisions != s.launches || e.launches != s.launches {
			t.Errorf("%s: %d provisions and %d launches, want %d of each", s.name, e.provisions, e.launches, s.launches)
		}
		if h := e.handledNumbers(t); fmt.Sprint(h) != fmt.Sprint(s.wantHandled) {
			t.Errorf("%s: handled set records %v, want %v", s.name, h, s.wantHandled)
		}
	}
}

// TestRunWatchOnce_ARepeatPassAtAnUnchangedHeadStagesNothing pins the plain
// repeat: a pass stages a review for the one requested PR, and a second pass
// with the PR at the same head stages nothing, provisions and launches
// nothing, and leaves the handled set byte for byte as it was. A third pass,
// after the review session is dismissed, discards the record and still stages
// nothing: the handled entry at that head is what holds the PR, not only the
// live session.
func TestRunWatchOnce_ARepeatPassAtAnUnchangedHeadStagesNothing(t *testing.T) {
	e := newCapPassEnv(t, 1, "")
	e.captureLaunches()

	out := e.pass(t)
	if got := stagedInPass(out); fmt.Sprint(got) != "[1]" {
		t.Fatalf("pass 1 staged %v, want [1]:\n%s", got, out)
	}
	if e.provisions != 1 || e.launches != 1 {
		t.Fatalf("pass 1: %d provisions and %d launches, want 1 of each", e.provisions, e.launches)
	}
	handled := readHandledFile(t, e.root)
	if !strings.Contains(handled, "acme/widget#1@"+capPassHead(1)+"\n") {
		t.Fatalf("pass 1 didn't record acme/widget#1 at its head:\n%s", handled)
	}

	out = e.pass(t)
	assertStdoutLine(t, out, "niwa watch: nothing to stage")
	if got := stagedInPass(out); len(got) != 0 {
		t.Errorf("the repeat pass staged %v:\n%s", got, out)
	}
	if e.provisions != 1 || e.launches != 1 {
		t.Errorf("the repeat pass provisioned or launched: %d provisions, %d launches; want 1 of each", e.provisions, e.launches)
	}
	if got := e.stagedNumbers(t); fmt.Sprint(got) != "[1]" {
		t.Errorf("staged records after the repeat pass = %v, want [1]", got)
	}
	if after := readHandledFile(t, e.root); after != handled {
		t.Errorf("the repeat pass changed the handled set:\nbefore:\n%s\nafter:\n%s", handled, after)
	}

	handle := e.recordFor(t, 1).Handle
	e.endSession(t, 1)
	out = e.pass(t)
	if !strings.Contains(out, "niwa watch: discarding staged review for acme/widget#1 (handle "+handle+"): session no longer live") {
		t.Errorf("the pass after the session ended didn't discard its record:\n%s", out)
	}
	if got := stagedInPass(out); len(got) != 0 {
		t.Errorf("the pass after the session ended staged %v at the same head:\n%s", got, out)
	}
	if e.provisions != 1 || e.launches != 1 {
		t.Errorf("the pass after the session ended provisioned or launched: %d provisions, %d launches; want 1 of each", e.provisions, e.launches)
	}
	if got := e.stagedNumbers(t); len(got) != 0 {
		t.Errorf("staged records after the discard = %v, want none", got)
	}
	if after := readHandledFile(t, e.root); after != handled {
		t.Errorf("the pass after the session ended changed the handled set:\nbefore:\n%s\nafter:\n%s", handled, after)
	}
}
