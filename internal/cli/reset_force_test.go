package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// What --force does to a session running in the instance, and what an
// unforced reset reads and records past the shared check. The two instances
// and the seam are resetPair's.

// resetStop is resetPair with a session running in held, and Claude Code's
// listing and stop faked. A stop appends "stop <short id>" to log and the
// deletion of held is seen at the seam, as "deleted".
type resetStop struct {
	root    string
	log     []string
	stopped bool
	stopErr error
	// alive says the session's process outlives its stop.
	alive bool
	// listErr fails every listing from the first on.
	listErr error
}

func newResetStop(t *testing.T) *resetStop {
	t.Helper()
	// The stop fixture comes first: its cleanup puts back what it replaces.
	sf := newStopFixture(t)
	f := &resetStop{root: resetPair(t)}
	held := filepath.Join(f.root, "held")
	mapNamedSession(t, f.root, ownerSID, held, "fix-thing")
	sf.job(t, ownerSID, stopJob(ownerSID, `,"state":"working"`))

	prevPlace := resetPlace
	t.Cleanup(func() { resetPlace = prevPlace })
	resetPlace = func(string) attribution.Attribution { return testPerson }

	removalpass.ListClaudeSessionsFunc = func(context.Context) ([]removalpass.ClaudeSessionRow, error) {
		if f.listErr != nil {
			return nil, f.listErr
		}
		row := runningRow(ownerSID)
		row.Cwd = held
		// A pid with a process behind it, so its exit is waited for. Nothing
		// signals it: the stop is faked.
		row.PID = os.Getpid()
		if f.stopped {
			row.PID, row.Status = 0, ""
		}
		return []removalpass.ClaudeSessionRow{row}, nil
	}
	stopSessionFunc = func(_ context.Context, shortID string) error {
		if _, err := os.Stat(filepath.Join(held, "app", "README")); err != nil {
			t.Errorf("the instance was already being deleted when its session was stopped: %v", err)
		}
		f.log = append(f.log, "stop "+shortID)
		if f.stopErr != nil {
			return f.stopErr
		}
		f.stopped = true
		return nil
	}
	workerProcessAlive = func(int, int64) bool {
		if f.alive || !f.stopped {
			return true
		}
		if !slices.Contains(f.log, "exited") {
			if _, err := os.Stat(filepath.Join(held, "app", "README")); err != nil {
				t.Errorf("the instance was already being deleted when its session's process exited: %v", err)
			}
			f.log = append(f.log, "exited")
		}
		return false
	}
	retaskSettleBound = 50 * time.Millisecond
	resetBetweenDestroyAndCreate = func(dir string) error {
		if filepath.Base(dir) == "held" {
			f.log = append(f.log, "deleted")
		}
		return errResetSeam
	}
	resetForce = true
	return f
}

// assertForcedKeeps checks a forced reset of held that couldn't end its
// session deleted nothing and says each of want, then that the same command
// resets free.
func (f *resetStop) assertForcedKeeps(t *testing.T, want ...string) {
	t.Helper()
	err, stderr := runResetCheckNamed(t, "held")
	if err == nil || errors.Is(err, errResetSeam) {
		t.Fatalf("a forced reset deleted the instance (%v)\nstderr:\n%s", err, stderr)
	}
	for _, w := range append(want, "nothing was reset") {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("the refusal doesn't say %q: %v", w, err)
		}
	}
	if _, err := os.Stat(filepath.Join(f.root, "held", "app", "README")); err != nil {
		t.Errorf("the refused reset removed part of the instance: %v", err)
	}
	assertInstancesExist(t, f.root, "held")
	assertResetDeletes(t, f.root, "free")
}

func TestReset_ForceEndsTheRunningSessionBeforeItDeletes(t *testing.T) {
	f := newResetStop(t)
	commitUnpushed(t, filepath.Join(f.root, "held", "app"))

	stderr := assertResetDeletes(t, f.root, "held")
	if want := []string{"stop " + ownerSID[:8], "exited", "deleted"}; !slices.Equal(f.log, want) {
		t.Errorf("order = %v, want %v", f.log, want)
	}
	if !strings.Contains(stderr, "--force ended session "+ownerSID) {
		t.Errorf("reset doesn't say which session it ended:\n%s", stderr)
	}
}

func TestReset_ForceDeletesNothingWhenTheSessionCantBeEnded(t *testing.T) {
	t.Run("the stop fails", func(t *testing.T) {
		f := newResetStop(t)
		f.stopErr = errors.New("daemon unreachable")
		f.assertForcedKeeps(t, "daemon unreachable")
	})
	t.Run("the process outlives the stop", func(t *testing.T) {
		f := newResetStop(t)
		f.alive = true
		f.assertForcedKeeps(t, "was still running")
	})
	t.Run("the sessions can't be listed", func(t *testing.T) {
		f := newResetStop(t)
		f.listErr = errors.New("claude agents failed")
		f.assertForcedKeeps(t, "claude agents failed")
	})
}

// A session that resets its own instance would be ended by the reset it runs.
func TestReset_ForceRefusesInTheInstancesOwnSession(t *testing.T) {
	f := newResetStop(t)
	own, err := resetCallerInside(f.root, filepath.Join(f.root, "held"), nil,
		attribution.Attribution{Kind: attribution.Agent, Session: ownerSID})
	if err != nil || !own {
		t.Fatalf("the mapped session isn't read as the instance's own: %v, %v", own, err)
	}
	err = endResetSessions(context.Background(), os.Stderr, f.root, filepath.Join(f.root, "held"),
		attribution.Attribution{Kind: attribution.Agent, Session: ownerSID})
	if err == nil || !strings.Contains(err.Error(), "run it from outside") {
		t.Fatalf("err = %v, want a refusal", err)
	}
	if len(f.log) != 0 {
		t.Errorf("the session was stopped anyway: %v", f.log)
	}
	assertInstancesExist(t, f.root, "held")
	assertResetDeletes(t, f.root, "free")
	// The same call from another session ends it.
	if err := endResetSessions(context.Background(), os.Stderr, f.root, filepath.Join(f.root, "held"),
		attribution.Attribution{Kind: attribution.Agent, Session: otherSID}); err != nil {
		t.Fatalf("from another session: %v", err)
	}
	if !f.stopped {
		t.Error("the session wasn't stopped")
	}
}

func TestReset_ACheckThatCantRunKeepsTheInstance(t *testing.T) {
	root := resetPair(t)
	mapNamedSession(t, root, ownerSID, filepath.Join(root, "held"), "fix-thing")
	installFakeClaudeSessions(t, &fakeClaudeSessions{listErr: errors.New("claude agents failed")})

	err, stderr := runResetCheckNamed(t, "held")
	if err == nil || errors.Is(err, errResetSeam) {
		t.Fatalf("reset went ahead: %v", err)
	}
	out := err.Error() + "\n" + stderr
	for _, want := range []string{"claude agents failed", "nothing was reset", "niwa reset --force held"} {
		if !strings.Contains(out, want) {
			t.Errorf("the refusal doesn't say %q:\n%s", want, out)
		}
	}
	assertInstancesExist(t, root, "held")
	assertResetDeletes(t, root, "free")
}

// The pre-removal command is asked under destroy's step, so a command that
// keeps an instance from niwa destroy keeps it from niwa reset.
func TestReset_ThePreRemovalCommandKeepsTheInstance(t *testing.T) {
	root := resetPair(t)
	log := declareLoggingGate(t, root, "/held")

	err, stderr := runResetCheckNamed(t, "held")
	if err == nil || errors.Is(err, errResetSeam) {
		t.Fatalf("reset went ahead: %v", err)
	}
	if out := err.Error() + stderr; !strings.Contains(out, "kept by test") || !strings.Contains(out, "nothing was reset") {
		t.Errorf("the refusal doesn't give the command's reason:\n%s", out)
	}
	assertInstancesExist(t, root, "held")
	assertResetDeletes(t, root, "free")
	raw, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	// Once for each reset, though the work is judged again after the refresh.
	want := "destroy " + filepath.Join(root, "held") + "\ndestroy " + filepath.Join(root, "free") + "\n"
	if string(raw) != want {
		t.Errorf("the command was asked %q, want %q", raw, want)
	}
}

// A session that starts while reset reconciles the config is found by the
// read right before the deletion.
func TestReset_ASessionThatStartsAfterTheCheckKeepsTheInstance(t *testing.T) {
	root := resetPair(t)
	held := filepath.Join(root, "held")
	mapNamedSession(t, root, ownerSID, held, "fix-thing")
	fake := &fakeClaudeSessions{}
	installFakeClaudeSessions(t, fake)
	prev := removalpass.AtFlipFunc
	t.Cleanup(func() { removalpass.AtFlipFunc = prev })
	removalpass.AtFlipFunc = func(dir string) {
		if dir == held {
			fake.rows = []removalpass.ClaudeSessionRow{runningRow(ownerSID)}
		}
	}

	err, stderr := runResetCheckNamed(t, "held")
	if err == nil || errors.Is(err, errResetSeam) || !strings.Contains(err.Error(), "is still running") {
		t.Fatalf("err = %v, want the session named\nstderr:\n%s", err, stderr)
	}
	assertInstancesExist(t, root, "held")
	if _, err := os.Stat(filepath.Join(held, "app", "README")); err != nil {
		t.Errorf("the refused reset removed part of the instance: %v", err)
	}
	fake.rows = nil
	removalpass.AtFlipFunc = prev
	assertResetDeletes(t, root, "free")
	assertResetDeletes(t, root, "held")
}

// A linked worktree that changes after the check is found by the read right
// before the deletion.
func TestReset_AWorktreeThatChangesAfterTheCheckKeepsTheInstance(t *testing.T) {
	root := resetPair(t)
	held := filepath.Join(root, "held")
	wt := filepath.Join(held, ".niwa", "worktrees", "wt")
	passGit(t, filepath.Join(held, "app"), "worktree", "add", "-q", "--detach", wt)
	prev := removalpass.AtFlipFunc
	t.Cleanup(func() { removalpass.AtFlipFunc = prev })
	removalpass.AtFlipFunc = func(dir string) {
		if dir == held {
			writeTestFile(t, filepath.Join(wt, "late.txt"), "written after the check\n")
		}
	}

	err, stderr := runResetCheckNamed(t, "held")
	if err == nil || errors.Is(err, errResetSeam) || !strings.Contains(err.Error(), "nothing was reset: reset stopped before worktree") {
		t.Fatalf("err = %v, want the reset refused\nstderr:\n%s", err, stderr)
	}
	if _, err := os.Stat(filepath.Join(wt, "late.txt")); err != nil {
		t.Errorf("the refused reset removed the worktree's new file: %v", err)
	}
	removalpass.AtFlipFunc = prev
	assertResetDeletes(t, root, "free")
	// The new file is all that kept it.
	if err := os.Remove(filepath.Join(wt, "late.txt")); err != nil {
		t.Fatal(err)
	}
	assertResetDeletes(t, root, "held")
}

// Released work an unforced reset lets go is recorded, as destroy records it,
// and a record that can't be written keeps the instance.
func TestReset_ReleasedWorkIsRecordedBeforeItIsDeleted(t *testing.T) {
	root, home, _ := destroyReleaseFixture(t)
	if err := os.MkdirAll(filepath.Join(root, ".niwa", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	prevForce, prevSeam, prevWrite := resetForce, resetBetweenDestroyAndCreate, removalpass.WriteRemovalRecordFunc
	t.Cleanup(func() {
		resetForce, resetBetweenDestroyAndCreate, removalpass.WriteRemovalRecordFunc = prevForce, prevSeam, prevWrite
	})
	resetForce = false
	resetBetweenDestroyAndCreate = func(string) error { return errResetSeam }

	removalpass.WriteRemovalRecordFunc = func(string, release.Removal) (string, error) { return "", os.ErrPermission }
	err, _ := runResetCheckNamed(t, "alpha")
	var rr refusalReasoner
	if !errors.As(err, &rr) || rr.RefusalReason() != removalpass.RemovalRecordUnwritten {
		t.Fatalf("reset = %v; want %s", err, removalpass.RemovalRecordUnwritten)
	}
	if !strings.Contains(err.Error(), "niwa reset --force alpha") {
		t.Errorf("the refusal doesn't name the way to force: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "alpha", "app", "work.txt")); err != nil {
		t.Fatalf("the instance wasn't kept whole: %v", err)
	}

	removalpass.WriteRemovalRecordFunc = prevWrite
	stderr := assertResetDeletes(t, root, "alpha")
	if !strings.Contains(stderr, "lets go") {
		t.Errorf("reset doesn't say what the release let go:\n%s", stderr)
	}
	recs, err := release.Removals(home, root, time.Now(), "")
	if err != nil || len(recs) != 1 || recs[0].Instance != "alpha" || len(recs[0].Released) != 1 {
		t.Fatalf("removal records %+v, %v; want one for alpha naming the release", recs, err)
	}
}
