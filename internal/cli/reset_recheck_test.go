package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// What reset reads again right before it deletes: work made while it
// refreshed the config, and a session's process Claude Code no longer lists.

// duringRefresh runs change while a reset refreshes the config, for the
// instance held, and leaves the refresh itself out.
func duringRefresh(t *testing.T, change func() error) {
	t.Helper()
	prev := reconcileConfigFunc
	t.Cleanup(func() { reconcileConfigFunc = prev })
	reconcileConfigFunc = func(_ context.Context, _ string, _ workspace.FetchClient, _ *workspace.Reporter, current *config.ParseResult) (*config.ParseResult, error) {
		if err := change(); err != nil {
			return nil, err
		}
		return current, nil
	}
}

func TestReset_WorkMadeDuringTheConfigRefreshKeepsTheInstance(t *testing.T) {
	const wtRel = ".niwa/worktrees/wt"
	addWorktree := func(t *testing.T, held string) {
		passGit(t, filepath.Join(held, "app"), "worktree", "add", "-q", "--detach", filepath.Join(held, wtRel))
	}
	for _, tc := range []struct {
		name   string
		before func(t *testing.T, held string)
		during func(t *testing.T, held string)
		want   string
	}{
		{"a commit in a main clone", nil, func(t *testing.T, held string) {
			commitUnpushed(t, filepath.Join(held, "app"))
		}, "app"},
		{"a file in a main clone", nil, func(t *testing.T, held string) {
			writeTestFile(t, filepath.Join(held, "app", "late.txt"), "late\n")
		}, "late.txt"},
		{"a commit in a linked worktree", addWorktree, func(t *testing.T, held string) {
			commitUnpushed(t, filepath.Join(held, wtRel))
		}, wtRel},
		{"a commit in a worktree added meanwhile", nil, func(t *testing.T, held string) {
			addWorktree(t, held)
			commitUnpushed(t, filepath.Join(held, wtRel))
		}, wtRel},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := resetPair(t)
			held, free := filepath.Join(root, "held"), filepath.Join(root, "free")
			if tc.before != nil {
				tc.before(t, held)
				tc.before(t, free)
			}
			duringRefresh(t, func() error { tc.during(t, held); return nil })
			err, stderr := runResetCheckNamed(t, "held")
			assertResetRefusedNamed(t, root, "held", err, stderr, tc.want)
			if _, err := os.Stat(filepath.Join(held, "app", "README")); err != nil {
				t.Errorf("the refused reset removed part of the instance: %v", err)
			}
			// The same command resets the twin, whose refresh changes nothing.
			duringRefresh(t, func() error { return nil })
			assertResetDeletes(t, root, "free")
		})
	}
}

func TestReset_AFailedConfigRefreshLeavesTheInstance(t *testing.T) {
	root := resetPair(t)
	duringRefresh(t, func() error { return errors.New("source unreachable") })
	err, _ := runResetCheckNamed(t, "held")
	if err == nil || !strings.Contains(err.Error(), "source unreachable") {
		t.Fatalf("err = %v, want the failed refresh", err)
	}
	if _, err := os.Stat(filepath.Join(root, "held", "app", "README")); err != nil {
		t.Errorf("the failed reset removed part of the instance: %v", err)
	}
	duringRefresh(t, func() error { return nil })
	assertResetDeletes(t, root, "held")
}

// TestResetClaudeProcessHelper is not a test: it is the process
// startClaudeProcess starts, which runs until it is killed.
func TestResetClaudeProcessHelper(t *testing.T) {
	if os.Getenv("NIWA_TEST_CLAUDE_PROCESS") != "1" {
		t.Skip("runs only as a helper process")
	}
	time.Sleep(time.Minute)
}

// startClaudeProcess starts a real process named claude working in dir, and
// makes the process listing show that process alone. The returned function
// ends it.
func startClaudeProcess(t *testing.T, dir string) (pid int, end func()) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self)
	cmd.Args = []string{"claude", "-test.run=^TestResetClaudeProcessHelper$"}
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "NIWA_TEST_CLAUDE_PROCESS=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ended := false
	end = func() {
		if !ended {
			ended = true
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}
	t.Cleanup(end)
	prev := listProcessesFunc
	t.Cleanup(func() { listProcessesFunc = prev })
	listProcessesFunc = func(ctx context.Context, env *removal.Env) *removal.Listing {
		l := prev(ctx, env)
		var own []removal.Process
		for _, p := range l.Procs {
			if p.PID == cmd.Process.Pid {
				own = append(own, p)
			}
		}
		return &removal.Listing{Procs: own, Err: l.Err}
	}
	return cmd.Process.Pid, end
}

// A forced reset refuses while the stopped session's process still runs. Run
// again, it must refuse again: Claude Code's listing no longer shows the
// process, but it is still there.
func TestReset_ForceRunAgainKeepsTheInstanceWhileTheProcessRuns(t *testing.T) {
	for _, forced := range []bool{true, false} {
		t.Run(fmt.Sprintf("then force=%v", forced), func(t *testing.T) {
			f := newResetStop(t)
			held := filepath.Join(f.root, "held")
			pid, end := startClaudeProcess(t, held)
			f.alive = true
			if err, _ := runResetCheckNamed(t, "held"); err == nil || errors.Is(err, errResetSeam) {
				t.Fatalf("the first reset: %v, want it refused", err)
			}
			if !f.stopped {
				t.Fatal("the first reset never stopped the session")
			}

			resetForce = forced
			f.assertForcedKeeps(t, fmt.Sprintf("pid %d", pid))
			end()
			assertResetDeletes(t, f.root, "held")
		})
	}
}

// Reset can't say no process is left when it can't list them.
func TestReset_AProcessListingThatFailsKeepsTheInstance(t *testing.T) {
	for _, forced := range []bool{true, false} {
		t.Run(fmt.Sprintf("force=%v", forced), func(t *testing.T) {
			f := newResetStop(t)
			f.stopped = true
			resetForce = forced
			prev := listProcessesFunc
			t.Cleanup(func() { listProcessesFunc = prev })
			listProcessesFunc = func(context.Context, *removal.Env) *removal.Listing {
				return &removal.Listing{Err: errors.New("lsof failed")}
			}
			f.assertForcedKeeps(t, "lsof failed")
			listProcessesFunc = func(context.Context, *removal.Env) *removal.Listing { return &removal.Listing{} }
			assertResetDeletes(t, f.root, "held")
		})
	}
}

// A session's process that is there when the work is judged can commit and
// exit before reset looks again, and nothing would show the commit was made.
// So the processes are read before the work is judged, not only after.
func TestReset_AProcessThatCommitsAndExitsAfterTheCheckKeepsTheInstance(t *testing.T) {
	const wtRel = ".niwa/worktrees/wt"
	f := newResetStop(t)
	f.stopped = true
	resetForce = false
	held := filepath.Join(f.root, "held")
	passGit(t, filepath.Join(held, "app"), "worktree", "add", "-q", "--detach", filepath.Join(held, wtRel))
	var pid int
	end := func() {}
	duringRefresh(t, func() error {
		pid, end = startClaudeProcess(t, held)
		return nil
	})
	prev := atFlipFunc
	t.Cleanup(func() { atFlipFunc = prev })
	atFlipFunc = func(dir string) {
		commitUnpushed(t, filepath.Join(held, wtRel))
		end()
	}
	err, stderr := runResetCheckNamed(t, "held")
	if err == nil || errors.Is(err, errResetSeam) {
		t.Fatalf("the reset passed its check (%v)\nstderr:\n%s", err, stderr)
	}
	if !strings.Contains(err.Error(), fmt.Sprintf("pid %d", pid)) {
		t.Errorf("err = %v, want it to name pid %d", err, pid)
	}
	end()
	atFlipFunc = prev
	duringRefresh(t, func() error { return nil })
	// The same command resets it once the process is gone.
	assertResetDeletes(t, f.root, "held")
}
