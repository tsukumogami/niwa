package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/watch"
)

// A watch pass whose Claude Code launch is refused, followed through the
// passes after it. The tests mutate package globals and the working
// directory, so none of them runs in parallel.

// refusedLaunchReason is the line Claude Code prints when it refuses a launch.
const refusedLaunchReason = "Workspace not trusted"

// errRefusedLaunch is the error the real launcher returns when Claude Code
// refuses the hand-off: the exit status and the refusal's own line.
var errRefusedLaunch = errors.New("dispatch: launching claude: exit status 1: " + refusedLaunchReason)

// setupRefusedLaunchPass is a workspace with one requested PR, acme/widget#7,
// a GitHub fake serving it at watchCharHeadSHA, and the stage's seams faked so
// the pr-clone holds a commit no remote holds, as a real fetch leaves it.
func setupRefusedLaunchPass(t *testing.T) (root string, gh *keptRestageGitHub) {
	t.Helper()
	root, _ = setupWatchCharEnv(t)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	installWatchCharFakes(t)
	destroyInstanceFunc = realDestroyInstance // installWatchCharFakes restores the original
	claudeListingOnPath(t)

	appendWorkspaceConfig(t, root, "\n[[sources]]\norg = \"acme\"\n")
	writeTestFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "niwa", "config.toml"),
		"[global]\nwatch_sandbox = \"off\"\n")
	gh = newKeptRestageGitHub(t, watchCharHeadSHA)
	t.Setenv("NIWA_GITHUB_API_URL", gh.url)
	t.Setenv("GITHUB_TOKEN", "test-token")
	fetchPRHeadFunc = func(_ context.Context, _, _, checkoutDir, _ string) error { // installWatchCharFakes restores the original
		fakePRClone(t, checkoutDir)
		return nil
	}
	chdir(t, root)
	return root, gh
}

func runRefusedLaunchPass(t *testing.T) (stdout, stderr string, err error) {
	t.Helper()
	cmd, out, errOut := newWatchCharCmd()
	err = runWatchOnce(cmd, nil)
	return out.String(), errOut.String(), err
}

// TestRunWatchOnce_ARefusedLaunchIsRetriedOnTheNextPass pins issue 927: a
// launch Claude Code refuses never produced a session, so the PR's head stays
// unrecorded and the next pass at the same head stages the review.
func TestRunWatchOnce_ARefusedLaunchIsRetriedOnTheNextPass(t *testing.T) {
	root, _ := setupRefusedLaunchPass(t)
	refuse := true
	launches := 0
	dispatchLaunch = func(context.Context, launchRequest) error { // installWatchCharFakes restores the original
		launches++
		if refuse {
			return errRefusedLaunch
		}
		return nil
	}

	_, stderr1, err1 := runRefusedLaunchPass(t)

	refuse = false
	stdout2, stderr2, err2 := runRefusedLaunchPass(t)
	if launches != 2 {
		t.Fatalf("after pass 1's launch was refused (%v), pass 2 at the same head launched nothing: %d launch(es) in all, want 2\npass 1 stderr:\n%s\npass 2 returned %v\npass 2 stdout:\n%s\npass 2 stderr:\n%s",
			err1, launches, stderr1, err2, stdout2, stderr2)
	}
	if err2 != nil {
		t.Fatalf("pass 2: %v\nstderr:\n%s", err2, stderr2)
	}
	assertStdoutLine(t, stdout2, "niwa watch: staged review for acme/widget#7 (handle watch_acme_widget_7)")
	if _, err := watch.LoadStagedRecord(root, "watch_acme_widget_7"); err != nil {
		t.Errorf("pass 2 saved no staged record: %v", err)
	}
	// The successful stage records the head and clears the refusal.
	if got := readHandledFile(t, root); !strings.Contains(got, "acme/widget#7@"+watchCharHeadSHA) {
		t.Errorf("handled set after pass 2:\n%s\nwant acme/widget#7 at %s", got, watchCharHeadSHA)
	}
	if fails, err := watch.LoadLaunchFailures(root); err != nil || len(fails) != 0 {
		t.Errorf("refused-launch record after the successful stage: %v (err %v); want none", fails, err)
	}
}

// TestRunWatchOnce_ARefusedLaunchIsReportedAndLeavesTheHeadUnrecorded pins
// what a refused launch leaves behind: no handled entry and no staged
// record; a refused-launch record at the head with the refusal; no instance,
// since the rollback leaves the pull-request clone out and nothing else in
// the instance is work (issue 980); a pass that fails naming the PR; and a
// pass outcome record counting the refusal, which `niwa watch schedule
// status` reads.
func TestRunWatchOnce_ARefusedLaunchIsReportedAndLeavesTheHeadUnrecorded(t *testing.T) {
	root, _ := setupRefusedLaunchPass(t)
	home := os.Getenv("HOME")
	var inst string
	dispatchLaunch = func(_ context.Context, req launchRequest) error { // installWatchCharFakes restores the original
		inst = req.InstanceDir
		return errRefusedLaunch
	}

	stdout, stderr, err := runRefusedLaunchPass(t)
	want := "niwa watch: Claude Code refused 1 review launch(es): acme/widget#7; a later pass retries them"
	if err == nil || err.Error() != want {
		t.Fatalf("pass returned %v; want %q\nstdout:\n%s\nstderr:\n%s", err, want, stdout, stderr)
	}
	line := "niwa watch: Claude Code refused the review launch for acme/widget#7 at head " + watchCharHeadSHA +
		": dispatch: launching claude: exit status 1: Workspace not trusted; the head stays unrecorded and the next pass retries it\n"
	if !strings.Contains(stderr, line) {
		t.Errorf("stderr does not carry %q:\n%s", line, stderr)
	}
	for _, kept := range []string{"niwa: kept " + filepath.Base(inst), "was kept; run `niwa destroy"} {
		if strings.Contains(stderr, kept) {
			t.Errorf("stderr names a kept instance (%q):\n%s", kept, stderr)
		}
	}
	if strings.Contains(stderr, "won't be staged again") {
		t.Errorf("stderr says the head won't be staged again:\n%s", stderr)
	}
	if strings.Contains(stdout, "nothing to stage") {
		t.Errorf("stdout claims nothing to stage after a refused launch:\n%s", stdout)
	}
	assertInstanceGone(t, inst)
	assertHandledHead(t, root, "")
	if _, err := watch.LoadStagedRecord(root, "watch_acme_widget_7"); err == nil {
		t.Error("a refused launch left a staged record")
	}

	fails, err := watch.LoadLaunchFailures(root)
	if err != nil {
		t.Fatal(err)
	}
	f, ok := fails["acme/widget#7"]
	if !ok || f.Head != watchCharHeadSHA || f.Attempts != 1 ||
		f.Error != "dispatch: launching claude: exit status 1: Workspace not trusted" ||
		len(f.KeptInstances) != 0 {
		t.Errorf("refused-launch record %+v (present %v); want one attempt at %s keeping no instance", f, ok, watchCharHeadSHA)
	}

	st, err := watch.LoadPassStatus(home, root)
	if err != nil || st == nil {
		t.Fatalf("pass outcome record: %v, %v", st, err)
	}
	if st.Outcome != watch.OutcomeFailed || st.LaunchRefused != 1 || st.LaunchRetryWaiting != 0 || st.Staged != 0 || st.Error != want {
		t.Errorf("pass outcome record %+v; want failed with one refused launch and the error %q", st, want)
	}
	if got := passSummary(schedulePassRow(st)); !strings.HasSuffix(got, "(staged 0, deferred 0, launch refused 1)") {
		t.Errorf("schedule status summary %q; want it to count the refused launch", got)
	}
}

// TestRunWatchOnce_ARefusedLaunchBacksOffAtTheSameHead pins the backoff: the
// first refusal is retried by the next pass, the second at the same head
// holds the PR for LaunchRetryBase, the pass during the wait provisions and
// launches nothing and says when the retry is due, and a pass after the wait
// launches again. A new head starts over.
func TestRunWatchOnce_ARefusedLaunchBacksOffAtTheSameHead(t *testing.T) {
	root, gh := setupRefusedLaunchPass(t)
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	prevNow := timeNow
	timeNow = func() time.Time { return now }
	t.Cleanup(func() { timeNow = prevNow })
	launches := 0
	dispatchLaunch = func(context.Context, launchRequest) error { // installWatchCharFakes restores the original
		launches++
		return errRefusedLaunch
	}

	// Pass 1 refused; pass 2, one minute later, retries and is refused again.
	for i := 1; i <= 2; i++ {
		if _, stderr, err := runRefusedLaunchPass(t); err == nil {
			t.Fatalf("pass %d returned no error after a refused launch\nstderr:\n%s", i, stderr)
		}
		if launches != i {
			t.Fatalf("after pass %d: %d launch(es), want %d", i, launches, i)
		}
		now = now.Add(time.Minute)
	}
	retryAt := now.Add(-time.Minute).Add(watch.LaunchRetryBase)

	// Pass 3, inside the wait: nothing launched, and the pass says why. It
	// staged nothing else, so it fails while the refusal lasts (issue 980).
	stdout, stderr, err := runRefusedLaunchPass(t)
	if err == nil {
		t.Fatalf("pass 3 during the backoff returned no error\nstderr:\n%s", stderr)
	}
	if launches != 2 {
		t.Fatalf("pass 3 launched during the backoff: %d launch(es), want 2", launches)
	}
	assertStdoutLine(t, stdout, "niwa watch: acme/widget#7: Claude Code refused its launch 2 time(s) at head "+watchCharHeadSHA+
		" (last: dispatch: launching claude: exit status 1: Workspace not trusted); the next retry is after "+retryAt.Format(time.RFC3339))
	st, err := watch.LoadPassStatus(os.Getenv("HOME"), root)
	if err != nil || st == nil || st.Outcome != watch.OutcomeFailed || st.LaunchRetryWaiting != 1 || st.LaunchRefused != 0 {
		t.Errorf("pass 3 outcome record %+v (err %v); want failed with one PR waiting to retry", st, err)
	}

	// Pass 4, once the wait ran out: launched again.
	now = retryAt
	if _, stderr, err := runRefusedLaunchPass(t); err == nil || launches != 3 {
		t.Fatalf("pass 4 after the backoff: err %v, %d launch(es); want a third refused launch\nstderr:\n%s", err, launches, stderr)
	}

	// A new head starts over: launched at once, counted from one.
	gh.setHead(watchPassHeadB)
	now = now.Add(time.Minute)
	if _, _, err := runRefusedLaunchPass(t); err == nil || launches != 4 {
		t.Fatalf("pass at a new head: err %v, %d launch(es); want a fourth launch", err, launches)
	}
	fails, err := watch.LoadLaunchFailures(root)
	if err != nil {
		t.Fatal(err)
	}
	if f := fails["acme/widget#7"]; f.Head != watchPassHeadB || f.Attempts != 1 {
		t.Errorf("refused-launch record after the head moved: %+v; want one attempt at %s", f, watchPassHeadB)
	}
}

// twoPRGitHub serves the login, a review-requested search naming acme/widget
// #7 and #8, and each PR's pull lookup at watchCharHeadSHA.
func twoPRGitHub(t *testing.T) string {
	t.Helper()
	var base string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		repoURL := base + "/repos/acme/widget"
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/user":
			fmt.Fprint(w, `{"login":"reviewer"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/search/issues":
			fmt.Fprintf(w, `{"total_count":2,"items":[`+
				`{"number":7,"html_url":"https://github.com/acme/widget/pull/7","created_at":"2026-01-01T00:00:00Z","repository_url":%q,"pull_request":{"url":%q}},`+
				`{"number":8,"html_url":"https://github.com/acme/widget/pull/8","created_at":"2026-01-02T00:00:00Z","repository_url":%q,"pull_request":{"url":%q}}]}`,
				repoURL, repoURL+"/pulls/7", repoURL, repoURL+"/pulls/8")
		case r.Method == http.MethodGet && (r.URL.Path == "/repos/acme/widget/pulls/7" || r.URL.Path == "/repos/acme/widget/pulls/8"):
			fmt.Fprintf(w, `{"head":{"sha":%q,"repo":{"clone_url":%q}}}`, watchCharHeadSHA, watchCharCloneURL)
		default:
			t.Errorf("unexpected GitHub request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	base = srv.URL
	return srv.URL
}

// TestRunWatchOnce_APassCarriesOnPastARefusedLaunch pins the issue's comment:
// the older PR's launch is refused, and the pass still stages the newer one
// before it fails naming the refused PR.
func TestRunWatchOnce_APassCarriesOnPastARefusedLaunch(t *testing.T) {
	root, _ := setupRefusedLaunchPass(t)
	t.Setenv("NIWA_GITHUB_API_URL", twoPRGitHub(t))
	var launched []string
	dispatchLaunch = func(_ context.Context, req launchRequest) error { // installWatchCharFakes restores the original
		launched = append(launched, filepath.Base(req.InstanceDir))
		if strings.Contains(filepath.Base(req.InstanceDir), "widget_7") {
			return errRefusedLaunch
		}
		return nil
	}

	stdout, stderr, err := runRefusedLaunchPass(t)
	want := "niwa watch: Claude Code refused 1 review launch(es): acme/widget#7; a later pass retries them"
	if err == nil || err.Error() != want {
		t.Fatalf("pass returned %v; want %q\nstdout:\n%s\nstderr:\n%s", err, want, stdout, stderr)
	}
	if len(launched) != 2 {
		t.Fatalf("launched %q; want both PRs tried", launched)
	}
	assertStdoutLine(t, stdout, "niwa watch: staged review for acme/widget#8 (handle watch_acme_widget_8)")
	if _, err := watch.LoadStagedRecord(root, "watch_acme_widget_8"); err != nil {
		t.Errorf("the PR after the refused one has no staged record: %v", err)
	}
	handled := readHandledFile(t, root)
	if !strings.Contains(handled, "acme/widget#8@"+watchCharHeadSHA) || strings.Contains(handled, "acme/widget#7") {
		t.Errorf("handled set:\n%s\nwant #8 recorded and #7 not", handled)
	}
	st, err := watch.LoadPassStatus(os.Getenv("HOME"), root)
	if err != nil || st == nil || st.Staged != 1 || st.LaunchRefused != 1 || st.Outcome != watch.OutcomeFailed {
		t.Errorf("pass outcome record %+v (err %v); want failed with one staged and one refused", st, err)
	}
}
