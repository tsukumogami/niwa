package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/testutil/ownargs"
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
		{"a worktree whose .git is stored as .GIT", nil, func(t *testing.T, held string) {
			plantWorktreeInAnotherCase(t, filepath.Join(held, "app"))
		}, "git entry not spelled .git: app/late/wt/.GIT"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := resetPair(t)
			held, free := filepath.Join(root, "held"), filepath.Join(root, "free")
			if tc.before != nil {
				tc.before(t, held)
				tc.before(t, free)
			}
			var before map[string]string
			duringRefresh(t, func() error {
				tc.during(t, held)
				before = snapshotTree(t, []string{held})
				return nil
			})
			err, stderr := runResetCheckNamed(t, "held")
			assertResetRefusedNamed(t, root, "held", err, stderr, tc.want)
			// The first check passed: only then does the refresh run.
			if before == nil {
				t.Fatal("the config refresh never ran, so the refusal isn't the second check's")
			}
			if diff := diffSnapshots(before, snapshotTree(t, []string{held})); len(diff) != 0 {
				t.Errorf("the refused reset changed the instance: %q", diff)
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
	time.Sleep(time.Hour) // far past any test; the test that started it ends it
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
	return startProcessAs(t, self, "claude", dir)
}

// startProcessAs is startClaudeProcess for the program exe, a copy of this
// test binary, started under the name argv0.
func startProcessAs(t *testing.T, exe, argv0, dir string) (pid int, end func()) {
	t.Helper()
	cmd := exec.Command(exe)
	cmd.Args = []string{argv0, "-test.run=^TestResetClaudeProcessHelper$"}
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
	ownargs.Wait(t, cmd)
	prev := removalpass.ListProcessesFunc
	t.Cleanup(func() { removalpass.ListProcessesFunc = prev })
	removalpass.ListProcessesFunc = func(ctx context.Context, env *removal.Env) *removal.Listing {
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

// writeSessionRecord writes the record Claude Code keeps for process pid, in
// the home the stop fixture set, naming session.
func writeSessionRecord(t *testing.T, pid int, session string) {
	t.Helper()
	info, err := callerplace.ReadProc(pid)
	if err != nil {
		t.Fatal(err)
	}
	start := strconv.FormatUint(info.Start, 10)
	if runtime.GOOS == "darwin" {
		start = time.UnixMicro(int64(info.Start)).UTC().Format("Mon Jan _2 15:04:05 2006")
	}
	dir := statusRecordsDirFor(enginebase.HomeDir())
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(dir, fmt.Sprintf("%d.json", pid)),
		fmt.Sprintf(`{"pid":%d,"sessionId":%q,"procStart":%q}`, pid, session, start))
}

// A session the SessionStart hook gave an instance runs from the workspace
// root, so its working directory never says which instance it belongs to. Its
// Claude Code record does.
func TestReset_ForceRunAgainSeesASessionProcessOutsideTheInstance(t *testing.T) {
	for _, forced := range []bool{true, false} {
		t.Run(fmt.Sprintf("then force=%v", forced), func(t *testing.T) {
			f := newResetStop(t)
			pid, end := startClaudeProcess(t, f.root)
			writeSessionRecord(t, pid, ownerSID)
			f.alive = true
			if err, _ := runResetCheckNamed(t, "held"); err == nil || errors.Is(err, errResetSeam) {
				t.Fatalf("the first reset: %v, want it refused", err)
			}

			resetForce = forced
			f.assertForcedKeeps(t, fmt.Sprintf("pid %d", pid))
			end()
			assertResetDeletes(t, f.root, "held")
		})
	}
}

// Another session's process at the workspace root holds nothing.
func TestReset_AnotherSessionsProcessOutsideTheInstanceDoesNotKeepIt(t *testing.T) {
	for _, forced := range []bool{true, false} {
		t.Run(fmt.Sprintf("force=%v", forced), func(t *testing.T) {
			f := newResetStop(t)
			f.stopped = true
			resetForce = forced
			pid, _ := startClaudeProcess(t, f.root)
			writeSessionRecord(t, pid, "99999999-9999-4999-8999-999999999999")
			assertResetDeletes(t, f.root, "held")
		})
	}
}

// Claude Code runs its search tools from its own binary, under the tool's
// name. One a session's background shell left behind isn't the session.
func TestReset_ASearchToolRunFromTheClaudeBinaryDoesNotKeepTheInstance(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, forced := range []bool{true, false} {
		t.Run(fmt.Sprintf("force=%v", forced), func(t *testing.T) {
			f := newResetStop(t)
			f.stopped = true
			resetForce = forced
			held := filepath.Join(f.root, "held")
			exe := filepath.Join(t.TempDir(), "claude", "versions", "2.1.347")
			copyExecutable(t, self, exe)

			listing := removalpass.ListProcessesFunc
			// The same binary under its own name is the session's.
			pid, end := startProcessAs(t, exe, "claude", held)
			f.assertForcedKeeps(t, fmt.Sprintf("pid %d", pid))
			end()
			removalpass.ListProcessesFunc = listing

			startProcessAs(t, exe, "ugrep", held)
			assertResetDeletes(t, f.root, "held")
		})
	}
}

func copyExecutable(t *testing.T, from, to string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		t.Fatal(err)
	}
	if os.Link(from, to) == nil {
		return
	}
	data, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to, data, 0o755); err != nil {
		t.Fatal(err)
	}
}

// Reset can't say no process is left when it can't list them.
func TestReset_AProcessListingThatFailsKeepsTheInstance(t *testing.T) {
	for _, forced := range []bool{true, false} {
		t.Run(fmt.Sprintf("force=%v", forced), func(t *testing.T) {
			f := newResetStop(t)
			f.stopped = true
			resetForce = forced
			prev := removalpass.ListProcessesFunc
			t.Cleanup(func() { removalpass.ListProcessesFunc = prev })
			removalpass.ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing {
				return &removal.Listing{Err: errors.New("lsof failed")}
			}
			f.assertForcedKeeps(t, "lsof failed")
			removalpass.ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing { return &removal.Listing{} }
			assertResetDeletes(t, f.root, "held")
		})
	}
}

// A process that starts once the work was judged is seen by the last read
// before the delete, though Claude Code's listing doesn't show it running.
func TestReset_AProcessThatStartsAfterTheCheckKeepsTheInstance(t *testing.T) {
	f := newResetStop(t)
	f.stopped = true
	resetForce = false
	held := filepath.Join(f.root, "held")
	var pid int
	end := func() {}
	prev := removalpass.AtFlipFunc
	t.Cleanup(func() { removalpass.AtFlipFunc = prev })
	removalpass.AtFlipFunc = func(dir string) {
		if pid == 0 && filepath.Base(dir) == "held" {
			pid, end = startClaudeProcess(t, held)
		}
	}
	err, stderr := runResetCheckNamed(t, "held")
	if err == nil || errors.Is(err, errResetSeam) {
		t.Fatalf("the reset passed its last read (%v)\nstderr:\n%s", err, stderr)
	}
	if pid == 0 {
		t.Fatalf("no process was started, so the refusal isn't the last read's: %v", err)
	}
	f.assertForcedKeeps(t, fmt.Sprintf("pid %d", pid))
	end()
	assertResetDeletes(t, f.root, "held")
}

// Ending the listed session isn't enough when another process of the
// instance's sessions is still there.
func TestReset_ForceKeepsTheInstanceWhenASecondProcessOutlivesTheStop(t *testing.T) {
	f := newResetStop(t)
	pid, end := startClaudeProcess(t, filepath.Join(f.root, "held"))
	f.assertForcedKeeps(t, fmt.Sprintf("pid %d", pid))
	if want := []string{"stop " + ownerSID[:8], "exited"}; !slices.Equal(f.log, want) {
		t.Errorf("log = %v, want %v: the listed session stopped and exited first", f.log, want)
	}
	end()
	assertResetDeletes(t, f.root, "held")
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
	prev := removalpass.AtFlipFunc
	t.Cleanup(func() { removalpass.AtFlipFunc = prev })
	removalpass.AtFlipFunc = func(dir string) {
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
	removalpass.AtFlipFunc = prev
	duringRefresh(t, func() error { return nil })
	// The same command resets it once the process is gone.
	assertResetDeletes(t, f.root, "held")
}
