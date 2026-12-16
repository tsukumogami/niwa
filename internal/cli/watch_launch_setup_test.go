package cli

import (
	"context"
	"os"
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
}

// setupFailureCases are the stand-ins: no claude at all, a launcher a crash
// kills before the hand-off, and a wrapper whose command is missing.
func setupFailureCases() []setupFailureCase {
	return []setupFailureCase{
		{
			name:   "missing binary",
			binary: func(*testing.T) string { return "niwa-test-no-such-claude" },
			cause:  "niwa-test-no-such-claude binary not found in PATH",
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

// TestRunWatchOnce_ASetupFailureFailsThePassWithoutBackoff pins issue 1029 on
// the review path: three passes at the same head each launch again and fail
// at once naming the cause, none records a refused launch or reports a
// refusal, the instance is removed and the head stays unrecorded.
func TestRunWatchOnce_ASetupFailureFailsThePassWithoutBackoff(t *testing.T) {
	for _, tc := range setupFailureCases() {
		t.Run(tc.name, func(t *testing.T) {
			root, _ := setupRefusedLaunchPass(t)
			now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
			prevNow := timeNow
			timeNow = func() time.Time { return now }
			t.Cleanup(func() { timeNow = prevNow })
			launches := 0
			launch := launchThrough(tc.binary(t), &launches)
			var inst string
			dispatchLaunch = func(ctx context.Context, req launchRequest) error { // installWatchCharFakes restores the original
				inst = req.InstanceDir
				return launch(ctx, req)
			}

			for i := 1; i <= 3; i++ {
				stdout, stderr, err := runRefusedLaunchPass(t)
				if launches != i {
					t.Fatalf("pass %d: %d launch(es), want %d: a launcher that crashes before the session starts, or a missing `claude` binary, was backed off as a refusal\nstdout:\n%s\nstderr:\n%s", i, launches, i, stdout, stderr)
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
				assertInstanceGone(t, inst)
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
// document path: each pass launches again and fails the source naming the
// cause, no failure is recorded, and nothing waits on a backoff.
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
			launches := 0
			dispatchLaunch = launchThrough(tc.binary(t), &launches) // installWatchCharFakes restores the original
			now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
			prevNow := timeNow
			timeNow = func() time.Time { return now }
			t.Cleanup(func() { timeNow = prevNow })

			s, key := newTestDocumentSource(t, root, true)
			for i := 1; i <= 3; i++ {
				out, dr, res := runDocPass(t, s)
				if launches != i {
					t.Fatalf("pass %d: %d launch(es), want %d: a launcher that crashes before the session starts, or a missing `claude` binary, was backed off as a refusal\nout:\n%s", i, launches, i, out)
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
