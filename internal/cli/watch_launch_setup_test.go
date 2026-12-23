package cli

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/watch"
)

// A watch launch the host's own setup stops before Claude Code can hand off
// or refuse a session: no claude binary, or a launcher that exits before the
// session starts. Each must fail the pass at once naming its cause, write no
// refused-launch record and no backoff, and leave the item to be staged again
// by the pass after the host is fixed (issue 1029). A real refusal still backs
// off as before. The tests run the real launcher against stand-ins and mutate
// package globals, so none of them runs in parallel.

// setupFailureCase is one host whose launch can't start a session.
type setupFailureCase struct {
	name string
	// binary is what the launch runs in place of claude.
	binary func(t *testing.T) string
	// cause is the text the pass's error must carry.
	cause string
	// preflight is a host the stage's preflight catches: nothing is
	// provisioned and nothing is launched (issue 1053).
	preflight bool
	// goneByLaunch is a binary the preflight finds that is gone by the
	// launch, so the launcher's own check is the one that fails.
	goneByLaunch bool
}

// setupFailureCases are the stand-ins: no claude at all, a claude that goes
// missing between the preflight and the launch, a launcher a crash kills
// before the hand-off, and a wrapper whose command is missing.
func setupFailureCases() []setupFailureCase {
	return []setupFailureCase{
		{
			name:      "missing binary",
			binary:    func(*testing.T) string { return "niwa-test-no-such-claude" },
			cause:     "dispatch: claude binary not found in PATH",
			preflight: true,
		},
		{
			name:         "binary gone by the launch",
			binary:       func(*testing.T) string { return "niwa-test-no-such-claude" },
			cause:        "niwa-test-no-such-claude binary not found in PATH",
			goneByLaunch: true,
		},
		{
			name: "launcher killed by a crash",
			binary: func(t *testing.T) string {
				return standInLauncher(t, "#!/bin/sh\nkill -KILL $$\n")
			},
			cause: "signal: killed",
		},
		{
			name: "wrapper whose command is missing",
			binary: func(t *testing.T) string {
				return standInLauncher(t, "#!/bin/sh\necho \"env: 'node': No such file or directory\" >&2\nexit 127\n")
			},
			cause: "exit status 127",
		},
	}
}

// standInLauncher writes an executable stand-in for claude and returns its
// absolute path.
func standInLauncher(t *testing.T, script string) string {
	t.Helper()
	path := filepath.Join(canonicalTempDir(t), "claude")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// launchThrough is a launcher seam that runs the real launcher with binary in
// place of claude, counting each launch in *n.
func launchThrough(binary string, n *int) func(context.Context, launchRequest) error {
	return func(ctx context.Context, req launchRequest) error {
		*n++
		req.Spec.Binary = binary
		return realDispatchLaunch(ctx, req)
	}
}

// lookUpAs makes the stages' preflight look binary up on PATH in place of
// claude. installWatchCharFakes restores the lookup.
func lookUpAs(binary string) {
	lookLaunchBinary = func(string) (string, error) { return exec.LookPath(binary) }
}

// standInHost sets the launch binary for tc: the preflight looks the stand-in
// up, unless tc's binary is one the preflight finds and the launch doesn't,
// and the launcher runs it, counting each launch in *n.
func standInHost(t *testing.T, tc setupFailureCase, n *int) func(context.Context, launchRequest) error {
	t.Helper()
	binary := tc.binary(t)
	if !tc.goneByLaunch {
		lookUpAs(binary)
	}
	return launchThrough(binary, n)
}

// countProvisions counts the instances the stages provision from here on.
func countProvisions(t *testing.T) *int {
	t.Helper()
	n := new(int)
	prev := provisionInstanceFunc
	provisionInstanceFunc = func(ctx context.Context, root, cwd, namePrefix, sep string, workers int) (provisionResult, error) {
		*n++
		return prev(ctx, root, cwd, namePrefix, sep, workers)
	}
	t.Cleanup(func() { provisionInstanceFunc = prev })
	return n
}

// wantLaunches is how many launches, and provisioned instances, tc's host
// makes over pass passes: none when the preflight catches it, one a pass
// otherwise.
func (tc setupFailureCase) wantLaunches(pass int) int {
	if tc.preflight {
		return 0
	}
	return pass
}

// TestRunWatchOnce_ASetupFailureFailsThePassWithoutBackoff pins issue 1029 on
// the review path: three passes at the same head each fail at once naming the
// cause, none records a refused launch or reports a refusal, the instance is
// removed and the head stays unrecorded. A host without claude provisions
// and launches nothing (issue 1053); every other host launches again on
// each pass.
func TestRunWatchOnce_ASetupFailureFailsThePassWithoutBackoff(t *testing.T) {
	for _, tc := range setupFailureCases() {
		t.Run(tc.name, func(t *testing.T) {
			root, _ := setupRefusedLaunchPass(t)
			now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
			prevNow := timeNow
			timeNow = func() time.Time { return now }
			t.Cleanup(func() { timeNow = prevNow })
			provisions := countProvisions(t)
			launches := 0
			launch := standInHost(t, tc, &launches)
			var inst string
			dispatchLaunch = func(ctx context.Context, req launchRequest) error { // installWatchCharFakes restores the original
				inst = req.InstanceDir
				return launch(ctx, req)
			}

			for i := 1; i <= 3; i++ {
				stdout, stderr, err := runRefusedLaunchPass(t)
				if want := tc.wantLaunches(i); launches != want || *provisions != want {
					t.Fatalf("pass %d: %d launch(es) and %d provisioned instance(s), want %d of each: a host without `claude` must provision nothing, and a launcher that crashes before the session starts must not be backed off as a refusal\nstdout:\n%s\nstderr:\n%s", i, launches, *provisions, want, stdout, stderr)
				}
				if err == nil || !strings.Contains(err.Error(), tc.cause) {
					t.Fatalf("pass %d returned %v; want a failure naming %q\nstderr:\n%s", i, err, tc.cause, stderr)
				}
				if msg := err.Error(); !strings.HasPrefix(msg, "niwa watch: staging acme/widget#7: the host can't launch Claude Code: dispatch: ") ||
					!strings.HasSuffix(msg, "; fix the host's setup, and a later pass stages it again") {
					t.Errorf("pass %d error %q doesn't say the host can't launch Claude Code and what to do", i, msg)
				}
				if strings.Contains(err.Error(), "refused") || strings.Contains(stderr, "refused") || strings.Contains(stdout, "refused") {
					t.Errorf("pass %d reports a setup failure as a refusal: a launcher that crashes before the session starts is not Claude Code refusing\nerr: %v\nstdout:\n%s\nstderr:\n%s", i, err, stdout, stderr)
				}
				if fails, ferr := watch.LoadLaunchFailures(root); ferr != nil || len(fails) != 0 {
					t.Errorf("pass %d wrote a refused-launch record %+v (err %v): a launcher that crashes before the session starts was recorded as a refusal", i, fails, ferr)
				}
				if inst != "" {
					assertInstanceGone(t, inst)
				}
				assertHandledHead(t, root, "")
				st, serr := watch.LoadPassStatus(os.Getenv("HOME"), root)
				if serr != nil || st == nil || st.Outcome != watch.OutcomeFailed || st.LaunchRefused != 0 || st.LaunchRetryWaiting != 0 {
					t.Errorf("pass %d outcome record %+v (err %v); want failed with no refused or waiting launch", i, st, serr)
				}
				now = now.Add(time.Minute)
			}
		})
	}
}

// TestRunWatchOnce_ARealRefusalThroughTheLauncherStillBacksOff: a launcher
// that exits 1 saying why, as Claude Code does when it refuses, is still a
// refusal: recorded, and held by the backoff from the second refusal on.
func TestRunWatchOnce_ARealRefusalThroughTheLauncherStillBacksOff(t *testing.T) {
	root, _ := setupRefusedLaunchPass(t)
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	prevNow := timeNow
	timeNow = func() time.Time { return now }
	t.Cleanup(func() { timeNow = prevNow })
	launches := 0
	dispatchLaunch = launchThrough(standInLauncher(t, "#!/bin/sh\necho '"+refusedLaunchReason+"' >&2\nexit 1\n"), &launches) // installWatchCharFakes restores the original

	for i := 1; i <= 3; i++ {
		if _, stderr, err := runRefusedLaunchPass(t); err == nil {
			t.Fatalf("pass %d returned no error\nstderr:\n%s", i, stderr)
		}
		now = now.Add(time.Minute)
	}
	if launches != 2 {
		t.Errorf("%d launch(es) over three passes; want 2, the third held by the backoff", launches)
	}
	fails, err := watch.LoadLaunchFailures(root)
	if err != nil {
		t.Fatal(err)
	}
	if f := fails["acme/widget#7"]; f.Attempts != 2 || !strings.Contains(f.Error, refusedLaunchReason) {
		t.Errorf("refused-launch record %+v; want two refusals naming %q", f, refusedLaunchReason)
	}
}

// TestDocumentStaging_ASetupFailureFailsWithoutBackoff pins issue 1029 on the
// document path: each pass fails the source naming the cause, no failure is
// recorded, and nothing waits on a backoff. A host without claude provisions
// and launches nothing (issue 1053); every other host launches again on each
// pass.
func TestDocumentStaging_ASetupFailureFailsWithoutBackoff(t *testing.T) {
	for _, tc := range setupFailureCases() {
		t.Run(tc.name, func(t *testing.T) {
			root, home := setupWatchCharEnv(t)
			installWatchCharFakes(t)
			stubWatchTrust(t, home, false)
			stubKotoVersion(t, "koto 0.49.0 (b37fa68 2026-12-13T19:20:57Z)")
			setReviewCallerEnv(t)
			provisionWithDocPlugin(t)
			destroyInstanceFunc = func(string) error { return nil } // installWatchCharFakes restores the original
			provisions := countProvisions(t)
			launches := 0
			dispatchLaunch = standInHost(t, tc, &launches) // installWatchCharFakes restores the original
			now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
			prevNow := timeNow
			timeNow = func() time.Time { return now }
			t.Cleanup(func() { timeNow = prevNow })

			s, key := newTestDocumentSource(t, root, true)
			for i := 1; i <= 3; i++ {
				out, dr, res := runDocPass(t, s)
				if want := tc.wantLaunches(i); launches != want || *provisions != want {
					t.Fatalf("pass %d: %d launch(es) and %d provisioned instance(s), want %d of each: a host without `claude` must provision nothing, and a launcher that crashes before the session starts must not be backed off as a refusal\nout:\n%s", i, launches, *provisions, want, out)
				}
				if !dr.failed || res.launchRetryWaiting != 0 || len(dr.waits) != 0 {
					t.Errorf("pass %d: failed %v, waiting %d; want the source failed and nothing waiting\nout:\n%s", i, dr.failed, res.launchRetryWaiting, out)
				}
				if !strings.Contains(out, tc.cause) {
					t.Errorf("pass %d output doesn't name the cause %q:\n%s", i, tc.cause, out)
				}
				if !strings.Contains(out, "niwa watch: documents: staging acme/app:docs/briefs/BRIEF-alpha.md failed: the host can't launch Claude Code: dispatch: ") ||
					!strings.Contains(out, "; fix the host's setup, and a later pass stages it again\n") {
					t.Errorf("pass %d output doesn't say the host can't launch Claude Code and what to do:\n%s", i, out)
				}
				if strings.Contains(out, "refused") || strings.Contains(out, "retry is after") {
					t.Errorf("pass %d reports the setup failure as a refusal:\n%s", i, out)
				}
				if docs, err := watch.DocumentLaunchFailures.Load(root); err != nil || len(docs) != 0 {
					t.Errorf("pass %d recorded the setup failure %+v (err %v): a launcher that crashes before the session starts was recorded as a refusal", i, docs, err)
				}
				if e := s.state.Documents[key]; e.State != watch.DocPending {
					t.Errorf("pass %d left the entry %s; want pending", i, e.State)
				}
				now = now.Add(time.Minute)
			}
		})
	}
}

// crashBeforeHandOff is a launcher a crash kills before the hand-off, run in
// place of claude, that first leaves work in its instance: a repository
// holding a commit no remote holds, which the removal rule keeps. inst gets
// the instance's path.
func crashBeforeHandOff(t *testing.T, inst *string) func(context.Context, launchRequest) error {
	t.Helper()
	binary := standInLauncher(t, "#!/bin/sh\nkill -KILL $$\n")
	lookUpAs(binary)
	launches := 0
	launch := launchThrough(binary, &launches)
	return func(ctx context.Context, req launchRequest) error {
		*inst = req.InstanceDir
		fakePRClone(t, filepath.Join(req.InstanceDir, "scratch"))
		return launch(ctx, req)
	}
}

// TestRunWatchOnce_ASetupFailureKeepsAnInstanceHoldingWork covers the
// setup-failure rollback the removal rule keeps (issue 1053): the instance
// stays, the pass's error names it with the command that removes it, nothing
// is recorded as a refusal, and the head stays unrecorded, so the pass after
// the host is fixed stages the PR again.
func TestRunWatchOnce_ASetupFailureKeepsAnInstanceHoldingWork(t *testing.T) {
	root, _ := setupRefusedLaunchPass(t)
	var inst string
	dispatchLaunch = crashBeforeHandOff(t, &inst) // installWatchCharFakes restores the original

	stdout, stderr, err := runRefusedLaunchPass(t)
	if err == nil {
		t.Fatalf("pass returned no error after a launcher crashed before the hand-off\nstderr:\n%s", stderr)
	}
	if inst == "" {
		t.Fatal("the pass launched nothing")
	}
	assertInstanceListed(t, root, inst)
	msg := err.Error()
	if !strings.HasPrefix(msg, "niwa watch: staging acme/widget#7: the host can't launch Claude Code: dispatch: ") ||
		!strings.Contains(msg, "signal: killed; fix the host's setup, and a later pass stages it again") {
		t.Errorf("error %q doesn't say the host can't launch Claude Code, why, and what to do", msg)
	}
	if want := "; the failed launch's instance " + inst + " was kept, run `niwa destroy " + filepath.Base(inst) + "` once you no longer need it"; !strings.HasSuffix(msg, want) {
		t.Errorf("error %q doesn't name the kept instance and how to remove it (want suffix %q)", msg, want)
	}
	for _, want := range []string{"niwa: kept " + filepath.Base(inst) + ": ", "scratch"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr does not carry %q:\n%s", want, stderr)
		}
	}
	if strings.Contains(msg, "refused") || strings.Contains(stderr, "refused") || strings.Contains(stdout, "refused") {
		t.Errorf("the kept setup failure is reported as a refusal\nerr: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
	}
	if fails, ferr := watch.LoadLaunchFailures(root); ferr != nil || len(fails) != 0 {
		t.Errorf("wrote a refused-launch record %+v (err %v) for a setup failure", fails, ferr)
	}
	assertHandledHead(t, root, "")
}

// TestDocumentStaging_ASetupFailureKeepsAnInstanceHoldingWork is the same on
// the document path: the instance stays, the entry is left observed so no
// later pass stages a second instance beside it, the source fails naming the
// cause, and nothing is recorded as a failed staging.
func TestDocumentStaging_ASetupFailureKeepsAnInstanceHoldingWork(t *testing.T) {
	root, home := setupWatchCharEnv(t)
	installWatchCharFakes(t)
	stubWatchTrust(t, home, false)
	stubKotoVersion(t, "koto 0.49.0 (b37fa68 2026-12-13T19:20:57Z)")
	setReviewCallerEnv(t)
	provisionWithDocPlugin(t)
	destroyInstanceFunc = realDestroyInstance // installWatchCharFakes restores the original
	claudeListingOnPath(t)
	var inst string
	dispatchLaunch = crashBeforeHandOff(t, &inst) // installWatchCharFakes restores the original

	s, key := newTestDocumentSource(t, root, true)
	out, dr, res := runDocPass(t, s)
	stderr := s.cmd.ErrOrStderr().(*bytes.Buffer).String()
	if inst == "" {
		t.Fatalf("the pass launched nothing\nout:\n%s\nstderr:\n%s", out, stderr)
	}
	assertInstanceListed(t, root, inst)
	if !dr.failed || res.launchRetryWaiting != 0 || len(dr.waits) != 0 {
		t.Errorf("failed %v, waiting %d; want the source failed and nothing waiting\nout:\n%s", dr.failed, res.launchRetryWaiting, out)
	}
	if !strings.Contains(out, "niwa watch: documents: staging acme/app:docs/briefs/BRIEF-alpha.md failed: the host can't launch Claude Code: dispatch: ") ||
		!strings.Contains(out, "signal: killed; fix the host's setup, and a later pass stages it again\n") {
		t.Errorf("output doesn't say the host can't launch Claude Code, why, and what to do:\n%s", out)
	}
	for _, want := range []string{
		"niwa: kept " + filepath.Base(inst) + ": ",
		"niwa watch: kept the failed stage's instance for acme/app:docs/briefs/BRIEF-alpha.md; the document won't be staged again until it is accepted again\n",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr does not carry %q:\n%s", want, stderr)
		}
	}
	if strings.Contains(out, "refused") || strings.Contains(out, "retry is after") {
		t.Errorf("the kept setup failure is reported as a refusal:\n%s", out)
	}
	if docs, err := watch.DocumentLaunchFailures.Load(root); err != nil || len(docs) != 0 {
		t.Errorf("recorded the setup failure %+v (err %v)", docs, err)
	}
	if e := s.state.Documents[key]; e.State != watch.DocObserved {
		t.Errorf("left the entry %s; want observed, so no later pass stages a second instance beside the kept one", e.State)
	}
}
