package cli

import (
	"bytes"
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

// The pass lock and outcome record over whole `niwa watch --once` passes, on
// the launch-floor tests' environment (watch_admission_test.go): one stageable
// PR, acme/widget#7, with provisioning, the head fetch and the launch faked.
// The tests mutate package globals and the working directory, so none runs in
// parallel.

// watchPassHome is the HOME setupWatchCharEnv pointed the test at.
func watchPassHome(t *testing.T) string {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	return home
}

// holdPassLock takes the workspace's pass lock as a pass started at started
// would, and releases it at cleanup.
func holdPassLock(t *testing.T, root string, started time.Time) string {
	t.Helper()
	release, err := watch.TakePassLock(watchPassHome(t), root, 4121, started)
	if err != nil {
		t.Fatalf("taking the pass lock: %v", err)
	}
	t.Cleanup(release)
	return watch.PassLockHolder(4121, started)
}

// plantPassStatus writes a recognizable outcome record and returns its bytes.
func plantPassStatus(t *testing.T, root string) []byte {
	t.Helper()
	home := watchPassHome(t)
	start := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := watch.RecordPass(home, root, watch.PassResult{
		Start: start, End: start.Add(time.Minute), Outcome: watch.OutcomeFailed, Err: errors.New("planted"),
	}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(watch.PassStatusPath(home, root))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func assertPassStatusBytes(t *testing.T, root string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(watch.PassStatusPath(watchPassHome(t), root))
	if err != nil {
		t.Fatalf("reading the outcome record: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("a skipped pass changed watch-status.json:\nbefore:\n%s\nafter:\n%s", want, got)
	}
}

func loadPassStatus(t *testing.T, root string) *watch.PassStatus {
	t.Helper()
	st, err := watch.LoadPassStatus(watchPassHome(t), root)
	if err != nil {
		t.Fatalf("reading the outcome record: %v", err)
	}
	if st == nil {
		t.Fatal("no outcome record was written")
	}
	return st
}

// TestRunWatchOnce_ConcurrentPassesStageOnce runs two passes in one workspace
// at once: the first holds the pass lock while it provisions the review, and
// the second, started then, skips with exit 0. The PR is staged once and the
// live staged count stays within watch_max_staged.
func TestRunWatchOnce_ConcurrentPassesStageOnce(t *testing.T) {
	e := newWatchAdmissionEnv(t, "watch_max_staged = 1\n")
	stubFree(t, 1<<50, nil)

	inProvision := make(chan struct{})
	proceed := make(chan struct{})
	prev := provisionInstanceFunc
	provisionInstanceFunc = func(ctx context.Context, r, cwd, namePrefix, sep string, n int) (provisionResult, error) {
		close(inProvision)
		<-proceed
		return prev(ctx, r, cwd, namePrefix, sep, n)
	}
	t.Cleanup(func() { provisionInstanceFunc = prev })

	type result struct {
		stdout, stderr string
		err            error
	}
	first := make(chan result, 1)
	go func() {
		stdout, stderr, err := e.pass()
		first <- result{stdout, stderr, err}
	}()

	select {
	case <-inProvision:
	case r := <-first:
		t.Fatalf("the first pass ended before staging: %v\nstdout:\n%s\nstderr:\n%s", r.err, r.stdout, r.stderr)
	case <-time.After(30 * time.Second):
		t.Fatal("the first pass never reached provisioning")
	}

	stdout, stderr, err := e.pass()
	if err != nil {
		t.Fatalf("the second pass must skip with exit 0: %v", err)
	}
	if !strings.Contains(stdout, "niwa watch: another pass is running in this workspace (niwa watch --once (pid ") ||
		!strings.HasSuffix(strings.TrimSpace(stdout), "; skipped") {
		t.Errorf("the second pass printed no skip line:\n%s", stdout)
	}
	if strings.Count(strings.TrimSpace(stdout), "\n") != 0 {
		t.Errorf("the skipping pass printed more than the skip line:\n%s", stdout)
	}
	if stderr != "" {
		t.Errorf("the skipping pass wrote to stderr:\n%s", stderr)
	}

	close(proceed)
	r := <-first
	if r.err != nil {
		t.Fatalf("the first pass: %v\nstderr:\n%s", r.err, r.stderr)
	}
	assertStdoutLine(t, r.stdout, watchAdmissionStaged)
	if e.provisions != 1 {
		t.Errorf("provisioned %d instances, want 1", e.provisions)
	}
	if len(*e.saved) != 1 {
		t.Errorf("%d staged record writes, want 1", len(*e.saved))
	}
	handles, err := watch.ListStagedHandles(e.root)
	if err != nil {
		t.Fatal(err)
	}
	if len(handles) > 1 {
		t.Errorf("%d staged records, over watch_max_staged = 1", len(handles))
	}

	st := loadPassStatus(t, e.root)
	if st.Outcome != watch.OutcomeOK || st.Staged != 1 || st.Deferred != 0 || st.ConsecutiveFailures != 0 || st.Scheduled {
		t.Errorf("outcome record after the staging pass = %+v", st)
	}
}

// TestRunWatchOnce_HeldLockSkips: with another pass holding the lock, a pass
// prints the skip line naming the holder on stdout, exits 0, makes no GitHub
// call and leaves watch-status.json as it was.
func TestRunWatchOnce_HeldLockSkips(t *testing.T) {
	e := newWatchAdmissionEnv(t, "")
	before := plantPassStatus(t, e.root)
	holder := holdPassLock(t, e.root, timeNow().Add(-10*time.Minute))

	stdout, stderr, err := e.pass()
	if err != nil {
		t.Fatalf("a skipped pass must exit 0: %v", err)
	}
	want := fmt.Sprintf("niwa watch: another pass is running in this workspace (%s); skipped\n", holder)
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want nothing", stderr)
	}
	if e.provisions != 0 {
		t.Errorf("a skipped pass provisioned %d instance(s)", e.provisions)
	}
	assertPassStatusBytes(t, e.root, before)
}

// TestRunWatchOnce_HungHolderWarns: a holder past the one-hour threshold turns
// the skip into a warning on stderr, still exit 0, record untouched.
func TestRunWatchOnce_HungHolderWarns(t *testing.T) {
	e := newWatchAdmissionEnv(t, "")
	before := plantPassStatus(t, e.root)
	holder := holdPassLock(t, e.root, timeNow().Add(-(3*time.Hour + 12*time.Minute + 5*time.Second)))

	stdout, stderr, err := e.pass()
	if err != nil {
		t.Fatalf("a skipped pass must exit 0: %v", err)
	}
	want := fmt.Sprintf("niwa watch: warning: a pass has held this workspace for 3h12m (%s); skipped\n", holder)
	if stderr != want {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want nothing", stdout)
	}
	assertPassStatusBytes(t, e.root, before)
}

// TestRunWatchOnce_HolderUnderThresholdDoesNotWarn: just under the hour the
// skip stays the plain stdout line.
func TestRunWatchOnce_HolderUnderThresholdDoesNotWarn(t *testing.T) {
	e := newWatchAdmissionEnv(t, "")
	holdPassLock(t, e.root, timeNow().Add(-59*time.Minute))

	stdout, stderr, err := e.pass()
	if err != nil {
		t.Fatalf("a skipped pass must exit 0: %v", err)
	}
	if stderr != "" || !strings.Contains(stdout, "another pass is running in this workspace") {
		t.Errorf("want the plain skip line on stdout only; stdout %q, stderr %q", stdout, stderr)
	}
}

// TestRunWatchOnce_FailedPassRecordsFailure: a pass that fails still exits
// non-zero with its own error, and writes a failed record that raises the
// streak; a later ok pass resets it.
func TestRunWatchOnce_FailedPassRecordsFailure(t *testing.T) {
	e := newWatchAdmissionEnv(t, "")
	stubFree(t, 1<<50, nil)
	working := os.Getenv("NIWA_GITHUB_API_URL")
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "{\"message\":\"Bad credentials\x1b[31m\"}\nsecond line", http.StatusUnauthorized)
	}))
	t.Cleanup(broken.Close)
	t.Setenv("NIWA_GITHUB_API_URL", broken.URL)

	for i := 1; i <= 2; i++ {
		_, stderr, err := e.pass()
		if err == nil {
			t.Fatalf("pass %d: want the login failure, got exit 0", i)
		}
		if !strings.Contains(err.Error(), "resolving GitHub login") {
			t.Errorf("pass %d: error %v, want the pass's own login error", i, err)
		}
		if stderr != "" {
			t.Errorf("pass %d: stderr = %q", i, stderr)
		}
		st := loadPassStatus(t, e.root)
		if st.Outcome != watch.OutcomeFailed || st.ConsecutiveFailures != i || st.FailingSince == nil {
			t.Errorf("pass %d: record = %+v", i, st)
		}
		if !strings.HasPrefix(st.Error, "niwa watch: resolving GitHub login") || strings.ContainsAny(st.Error, "\x1b\n") {
			t.Errorf("pass %d: error recorded as %q, want the first line, sanitized", i, st.Error)
		}
	}

	t.Setenv("NIWA_GITHUB_API_URL", working)
	if _, stderr, err := e.pass(); err != nil {
		t.Fatalf("ok pass: %v\nstderr:\n%s", err, stderr)
	}
	st := loadPassStatus(t, e.root)
	if st.Outcome != watch.OutcomeOK || st.ConsecutiveFailures != 0 || st.FailingSince != nil || st.Error != "" || st.Staged != 1 {
		t.Errorf("record after the ok pass = %+v", st)
	}
}

// TestRunWatchOnce_RecordWriteFailureKeepsPassResult: a record that can't be
// written is reported on stderr and leaves the pass's exit status and output
// as they were.
func TestRunWatchOnce_RecordWriteFailureKeepsPassResult(t *testing.T) {
	e := newWatchAdmissionEnv(t, "")
	stubFree(t, 1<<50, nil)
	prev := recordPassFunc
	recordPassFunc = func(string, string, watch.PassResult) error { return errors.New("planted record failure") }
	t.Cleanup(func() { recordPassFunc = prev })

	stdout, stderr, err := e.pass()
	if err != nil {
		t.Fatalf("a record-write failure turned an ok pass into %v", err)
	}
	assertStdoutLine(t, stdout, watchAdmissionStaged)
	// The stage's report of the variables it kept out of the review depends
	// on the host's environment, so it is set aside; the warning must be the
	// only other line.
	var rest strings.Builder
	for _, line := range strings.SplitAfter(stderr, "\n") {
		if !strings.HasPrefix(line, "niwa watch: kept ") {
			rest.WriteString(line)
		}
	}
	if rest.String() != "niwa watch: warning: planted record failure\n" {
		t.Errorf("stderr = %q", stderr)
	}
}

// TestRunWatchOnce_OutsideWorkspaceWritesNoRecord: a pass refused before the
// lock writes no record, and is refused before any global config is read.
func TestRunWatchOnce_OutsideWorkspaceWritesNoRecord(t *testing.T) {
	_, home := setupWatchCharEnv(t)
	// A global config that can't load would fail the pass first if it were
	// still read before classification.
	writeTestFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "niwa", "config.toml"), "[global\nnot toml")
	chdir(t, canonicalTempDir(t))

	cmd, _, _ := newWatchCharCmd()
	err := runWatchOnce(cmd, nil)
	if err == nil || !strings.Contains(err.Error(), "not inside a niwa workspace") {
		t.Fatalf("want the outside-a-workspace refusal, got %v", err)
	}
	matches, _ := filepath.Glob(filepath.Join(home, ".niwa", "w-*", "watch-status.json"))
	if len(matches) != 0 {
		t.Errorf("a pass refused before the lock wrote %v", matches)
	}
	if _, err := os.Stat(filepath.Join(home, ".niwa", "locks")); err == nil {
		entries, _ := os.ReadDir(filepath.Join(home, ".niwa", "locks"))
		for _, ent := range entries {
			if strings.HasPrefix(ent.Name(), "w-") {
				t.Errorf("a pass refused before the lock created %s", ent.Name())
			}
		}
	}
}
