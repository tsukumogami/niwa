package cli

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
	provisions int
	launches   int
}

// newCapPassEnv builds a workspace watching acme with n requested PRs and a
// machine config holding globalBody after watch_sandbox = "off".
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
		"[global]\nwatch_sandbox = \"off\"\n"+globalBody)
	t.Setenv("NIWA_GITHUB_API_URL", newCapPassGitHub(t, n))
	t.Setenv("GITHUB_TOKEN", "test-token")

	prevProvision := provisionInstanceFunc
	provisionInstanceFunc = func(ctx context.Context, r, cwd, namePrefix, sep string, k int) (provisionResult, error) {
		e.provisions++
		return prevProvision(ctx, r, cwd, namePrefix, sep, k)
	}
	t.Cleanup(func() { provisionInstanceFunc = prevProvision })
	fetchPRHeadFunc = func(_ context.Context, _, _, checkoutDir, _ string) error { // installWatchCharFakes restores the original
		fakePRClone(t, checkoutDir)
		return nil
	}
	jobsDir := jobsDirUnder(home)
	dispatchLaunch = func(_ context.Context, req launchRequest) error { // installWatchCharFakes restores the original
		e.launches++
		writeTestFile(t, filepath.Join(req.InstanceDir, watch.DefaultDraftRelPath), keptRestageDraft)
		// A running session rooted in the instance: the next pass reads it live.
		short := fmt.Sprintf("job%05d", e.launches)
		writeJobStateFile(t, jobsDir, short, fmt.Sprintf("00000000-0000-0000-0000-%012d", e.launches), req.InstanceDir,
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
	for i := 1; i < len(nums); i++ {
		for j := i; j > 0 && nums[j] < nums[j-1]; j-- {
			nums[j], nums[j-1] = nums[j-1], nums[j]
		}
	}
	return nums
}

func capPassStagedLine(n int) string {
	return fmt.Sprintf("niwa watch: staged review for acme/widget#%d (handle watch_acme_widget_%d)", n, n)
}

// TestRunWatchOnce_StagesAtMostTheBoundPerPassAndNeverMoreThanTheCapLive
// pins three passes over seven requested PRs with watch_max_staged = 4 and
// the per-run bound of 3. Pass 1 stages the three oldest (the bound binds,
// not the cap). Pass 2, with those three live, stages one more and says the
// cap leaves the rest pending. Pass 3, at the cap, stages nothing and says
// so. At no point are more than four reviews staged, and the PRs left over
// stay out of the handled set, so a later pass can still stage them.
func TestRunWatchOnce_StagesAtMostTheBoundPerPassAndNeverMoreThanTheCapLive(t *testing.T) {
	const prs, maxStaged = 7, 4
	if watch.DefaultPerRunBound != 3 {
		t.Fatalf("DefaultPerRunBound = %d; this test's passes assume 3", watch.DefaultPerRunBound)
	}
	e := newCapPassEnv(t, prs, fmt.Sprintf("watch_max_staged = %d\n", maxStaged))

	type step struct {
		name       string
		wantStaged []int
		wantLines  []string
		absent     []string
	}
	steps := []step{
		{
			name:       "pass 1",
			wantStaged: []int{1, 2, 3},
			wantLines:  []string{capPassStagedLine(1), capPassStagedLine(2), capPassStagedLine(3)},
			absent:     []string{"staged-agent cap", capPassStagedLine(4)},
		},
		{
			name:       "pass 2",
			wantStaged: []int{1, 2, 3, 4},
			wantLines: []string{
				"niwa watch: staged-agent cap: staging 1 of 3 eligible fresh review(s) this pass (3 live staged, cap 4); the rest stay pending for a later pass",
				capPassStagedLine(4),
			},
			absent: []string{capPassStagedLine(5)},
		},
		{
			name:       "pass 3",
			wantStaged: []int{1, 2, 3, 4},
			wantLines: []string{
				"niwa watch: staged-agent cap reached (4 live staged, cap 4); 3 eligible fresh review(s) stay pending (unrecorded) for a later pass",
			},
			absent: []string{"staged review for acme/widget#5", "staged review for acme/widget#6", "staged review for acme/widget#7"},
		},
	}
	for _, s := range steps {
		out := e.pass(t)
		for _, line := range s.wantLines {
			if !strings.Contains(out, line+"\n") && !strings.Contains(out, line+" ") {
				t.Errorf("%s: stdout has no line starting %q\nstdout:\n%s", s.name, line, out)
			}
		}
		for _, bad := range s.absent {
			if strings.Contains(out, bad) {
				t.Errorf("%s: stdout carries %q\nstdout:\n%s", s.name, bad, out)
			}
		}
		got := e.stagedNumbers(t)
		if fmt.Sprint(got) != fmt.Sprint(s.wantStaged) {
			t.Errorf("%s: staged PRs = %v, want %v", s.name, got, s.wantStaged)
		}
		if len(got) > maxStaged {
			t.Errorf("%s: %d reviews staged, over the cap of %d", s.name, len(got), maxStaged)
		}
		if e.provisions != len(s.wantStaged) || e.launches != len(s.wantStaged) {
			t.Errorf("%s: %d provisions and %d launches, want %d of each", s.name, e.provisions, e.launches, len(s.wantStaged))
		}
	}

	handled := readHandledFile(t, e.root)
	for n := 1; n <= prs; n++ {
		recorded := strings.Contains(handled, fmt.Sprintf("acme/widget#%d@", n))
		if want := n <= maxStaged; recorded != want {
			t.Errorf("handled set records acme/widget#%d = %v, want %v:\n%s", n, recorded, want, handled)
		}
	}
}

// TestRunWatchOnce_ARepeatPassAtAnUnchangedHeadStagesNothing pins the plain
// repeat: a pass stages a review for the one requested PR, and a second pass
// with the PR at the same head stages nothing, provisions and launches
// nothing, and leaves the handled set byte for byte as it was.
func TestRunWatchOnce_ARepeatPassAtAnUnchangedHeadStagesNothing(t *testing.T) {
	e := newCapPassEnv(t, 1, "")

	out := e.pass(t)
	if !strings.Contains(out, capPassStagedLine(1)) {
		t.Fatalf("pass 1 didn't stage acme/widget#1:\n%s", out)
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
	if strings.Contains(out, "staged review for") {
		t.Errorf("the repeat pass staged a review:\n%s", out)
	}
	if e.provisions != 1 || e.launches != 1 {
		t.Errorf("the repeat pass provisioned or launched: %d provisions, %d launches; want 1 of each", e.provisions, e.launches)
	}
	if got := e.stagedNumbers(t); fmt.Sprint(got) != "[1]" {
		t.Errorf("staged PRs after the repeat pass = %v, want [1]", got)
	}
	if after := readHandledFile(t, e.root); after != handled {
		t.Errorf("the repeat pass changed the handled set:\nbefore:\n%s\nafter:\n%s", handled, after)
	}
}
