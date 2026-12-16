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

// Issue 980: what a refused review launch leaves on disk, and how a pass
// that only waits out a refusal's backoff ends. The tests use the refused-
// launch harness (setupRefusedLaunchPass): a GitHub fake, a faked fetch and
// launch, and no Claude daemon. They mutate package globals and the working
// directory, so none of them runs in parallel.

// TestRefusedLaunch980_RemovesAnInstanceHoldingOnlyThePRClone: the PR clone
// holds a commit no remote holds, as a real fetch leaves it, and nothing else
// in the instance is work. The refused launch's rollback leaves it out, as
// niwa destroy and discard do, so the instance is removed and nothing is
// recorded as kept.
func TestRefusedLaunch980_RemovesAnInstanceHoldingOnlyThePRClone(t *testing.T) {
	root, _ := setupRefusedLaunchPass(t)
	var inst string
	dispatchLaunch = func(_ context.Context, req launchRequest) error { // installWatchCharFakes restores the original
		inst = req.InstanceDir
		return errRefusedLaunch
	}

	_, stderr, err := runRefusedLaunchPass(t)
	if err == nil {
		t.Fatalf("pass returned no error after a refused launch\nstderr:\n%s", stderr)
	}
	if inst == "" {
		t.Fatal("the pass launched nothing")
	}
	if _, serr := os.Stat(inst); !os.IsNotExist(serr) {
		t.Errorf("a refused launch keeps its instance %s with only the PR clone in it (stat err %v)\nstderr:\n%s", inst, serr, stderr)
	}
	for _, line := range []string{"niwa: kept " + filepath.Base(inst), "was kept; run `niwa destroy"} {
		if strings.Contains(stderr, line) {
			t.Errorf("stderr names a kept instance (%q):\n%s", line, stderr)
		}
	}
	fails, ferr := watch.LoadLaunchFailures(root)
	if ferr != nil {
		t.Fatal(ferr)
	}
	if f := fails["acme/widget#7"]; f.Attempts != 1 || len(f.KeptInstances) != 0 {
		t.Errorf("refused-launch record %+v; want one attempt and no kept instance", f)
	}
	assertHandledHead(t, root, "")
}

// TestRefusedLaunch980_KeepsAnInstanceWhosePRCloneTheConfigurationCheckFlags:
// the exclusion leaves the clone's commits out, not its configuration. A
// pr-clone whose configuration the check flags still keeps the instance,
// which is named as before.
func TestRefusedLaunch980_KeepsAnInstanceWhosePRCloneTheConfigurationCheckFlags(t *testing.T) {
	root, _ := setupRefusedLaunchPass(t)
	fetchPRHeadFunc = func(_ context.Context, _, _, checkoutDir, _ string) error { // installWatchCharFakes restores the original
		fakePRClone(t, checkoutDir)
		passGit(t, checkoutDir, "config", "core.fsmonitor", "/bin/true")
		return nil
	}
	var inst string
	dispatchLaunch = func(_ context.Context, req launchRequest) error { // installWatchCharFakes restores the original
		inst = req.InstanceDir
		return errRefusedLaunch
	}

	_, stderr, err := runRefusedLaunchPass(t)
	if err == nil {
		t.Fatalf("pass returned no error after a refused launch\nstderr:\n%s", stderr)
	}
	assertInstanceListed(t, root, inst)
	for _, want := range []string{
		"niwa: kept " + filepath.Base(inst) + ": ",
		watch.DefaultCloneRelDir,
		"niwa watch: the refused launch's instance " + inst + " was kept; run `niwa destroy " + filepath.Base(inst) + "` once you no longer need it\n",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr does not carry %q:\n%s", want, stderr)
		}
	}
	fails, ferr := watch.LoadLaunchFailures(root)
	if ferr != nil {
		t.Fatal(ferr)
	}
	if f := fails["acme/widget#7"]; len(f.KeptInstances) != 1 || f.KeptInstances[0] != inst {
		t.Errorf("refused-launch record %+v; want it to list the kept instance %s", f, inst)
	}
}

// TestRefusedLaunch980_KeepsAnInstanceHoldingOtherWork: only the PR clone is
// left out. Another repository in the instance holding a commit no remote
// holds keeps the instance.
func TestRefusedLaunch980_KeepsAnInstanceHoldingOtherWork(t *testing.T) {
	root, _ := setupRefusedLaunchPass(t)
	var inst string
	dispatchLaunch = func(_ context.Context, req launchRequest) error { // installWatchCharFakes restores the original
		inst = req.InstanceDir
		fakePRClone(t, filepath.Join(req.InstanceDir, "scratch"))
		return errRefusedLaunch
	}

	_, stderr, err := runRefusedLaunchPass(t)
	if err == nil {
		t.Fatalf("pass returned no error after a refused launch\nstderr:\n%s", stderr)
	}
	assertInstanceListed(t, root, inst)
	for _, want := range []string{"niwa: kept " + filepath.Base(inst) + ": ", "scratch"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr does not carry %q:\n%s", want, stderr)
		}
	}
}

// TestRefusedLaunch980_AWaitingPassFailsSoTheNoticeFires: a launch refused
// on every try at the same head. Pass 1 is refused, pass 2 retries and is
// refused, pass 3 waits out the backoff. Pass 3 fails too, naming the PR,
// so the streak reaches the notice's three.
func TestRefusedLaunch980_AWaitingPassFailsSoTheNoticeFires(t *testing.T) {
	root, _ := setupRefusedLaunchPass(t)
	home := os.Getenv("HOME")
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	prevNow := timeNow
	timeNow = func() time.Time { return now }
	t.Cleanup(func() { timeNow = prevNow })
	launches := 0
	dispatchLaunch = func(context.Context, launchRequest) error { // installWatchCharFakes restores the original
		launches++
		return errRefusedLaunch
	}

	for i := 1; i <= 2; i++ {
		if _, stderr, err := runRefusedLaunchPass(t); err == nil {
			t.Fatalf("pass %d returned no error after a refused launch\nstderr:\n%s", i, stderr)
		}
		now = now.Add(time.Minute)
	}
	retryAt := now.Add(-time.Minute).Add(watch.LaunchRetryBase)

	stdout, stderr, err := runRefusedLaunchPass(t)
	if launches != 2 {
		t.Fatalf("pass 3 launched during the backoff: %d launch(es), want 2", launches)
	}
	want := "niwa watch: Claude Code still refuses the review launch for 1 PR(s) at the same head: acme/widget#7 (refused 2 time(s), next retry after " +
		retryAt.Format(time.RFC3339) + ")"
	if err == nil || err.Error() != want {
		t.Fatalf("pass 3 waiting out the backoff returned %v; want %q\nstdout:\n%s\nstderr:\n%s", err, want, stdout, stderr)
	}
	st, serr := watch.LoadPassStatus(home, root)
	if serr != nil || st == nil {
		t.Fatalf("pass outcome record: %v, %v", st, serr)
	}
	if st.Outcome != watch.OutcomeFailed || st.ConsecutiveFailures != 3 || st.LaunchRetryWaiting != 1 || st.Error != want {
		t.Errorf("pass 3 outcome record %+v; want failed, the third in a row, one PR waiting, and the error %q", st, want)
	}
	if line, ok := watchFailureNoticeLine(st); !ok || !strings.Contains(line, "acme/widget#7") {
		t.Errorf("notice after three passes: %q (fires %v); want it to fire naming acme/widget#7", line, ok)
	}
}

// TestRefusedLaunch980_AWaitingPassThatStagesAnotherReviewIsOK: the refused
// PR waits out its backoff while the pass stages another PR's review. That
// pass succeeded for the other PR, so it ends ok with the wait counted.
func TestRefusedLaunch980_AWaitingPassThatStagesAnotherReviewIsOK(t *testing.T) {
	root, _ := setupRefusedLaunchPass(t)
	t.Setenv("NIWA_GITHUB_API_URL", twoPRGitHub(t))
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	prevNow := timeNow
	timeNow = func() time.Time { return now }
	t.Cleanup(func() { timeNow = prevNow })
	// #7 was refused twice at this head a minute ago, so it waits.
	for i := 0; i < 2; i++ {
		if _, err := watch.RecordLaunchFailure(root, "acme/widget#7", watchCharHeadSHA, refusedLaunchReason, "", now.Add(-time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	var launched []string
	dispatchLaunch = func(_ context.Context, req launchRequest) error { // installWatchCharFakes restores the original
		launched = append(launched, filepath.Base(req.InstanceDir))
		return nil
	}

	stdout, stderr, err := runRefusedLaunchPass(t)
	if err != nil {
		t.Fatalf("a pass that staged #8 while #7 waits returned %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
	}
	if len(launched) != 1 || !strings.Contains(launched[0], "widget_8") {
		t.Fatalf("launched %q; want #8 only", launched)
	}
	st, serr := watch.LoadPassStatus(os.Getenv("HOME"), root)
	if serr != nil || st == nil || st.Outcome != watch.OutcomeOK || st.Staged != 1 || st.LaunchRetryWaiting != 1 {
		t.Errorf("pass outcome record %+v (err %v); want ok with one staged and one waiting", st, serr)
	}
}
