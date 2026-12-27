package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/workspace"
	"github.com/tsukumogami/niwa/internal/worktree"
)

// interruptHelperEnv holds the interruptHelperRun, as JSON, that
// TestWorkspaceInterruptHelperProcess runs.
const interruptHelperEnv = "NIWA_TEST_INTERRUPT_RUN"

// interruptHelperRun is a niwa command line and the variables it runs under
// that the package's TestMain replaces in every test process.
type interruptHelperRun struct {
	Args []string
	Env  map[string]string
}

// TestWorkspaceInterruptHelperProcess isn't a test: started by
// startInterruptible, it is a niwa process running the arguments it is given,
// so a test can signal it and read how it ended.
func TestWorkspaceInterruptHelperProcess(t *testing.T) {
	raw := os.Getenv(interruptHelperEnv)
	if raw == "" {
		t.Skip("run by the workspace interrupt tests")
	}
	var run interruptHelperRun
	if err := json.Unmarshal([]byte(raw), &run); err != nil {
		t.Fatal(err)
	}
	for k, v := range run.Env {
		if err := os.Setenv(k, v); err != nil {
			t.Fatal(err)
		}
	}
	os.Args = append([]string{"niwa"}, run.Args...)
	Execute()
	os.Exit(0)
}

// The helper processes a hangingGit starts, as the shell commands that set one
// up before it sleeps. One ends on SIGTERM and holds git's output open, as
// git's own https helper does. The other ignores SIGTERM and holds nothing, so
// git's end says nothing about it.
const (
	helperEndsOnTerm  = ":"
	helperIgnoresTerm = "trap '' TERM; exec </dev/null >/dev/null 2>&1"
)

// interruptCases are the stops every interrupted clone is tried with: each
// signal, with each kind of helper.
var interruptCases = []struct {
	name   string
	sig    syscall.Signal
	helper string
}{
	{"SIGTERM", syscall.SIGTERM, helperEndsOnTerm},
	{"SIGINT", syscall.SIGINT, helperEndsOnTerm},
	{"SIGTERM with a helper that ignores it", syscall.SIGTERM, helperIgnoresTerm},
	{"SIGINT with a helper that ignores SIGTERM", syscall.SIGINT, helperIgnoresTerm},
}

// hangingGit puts a stand-in git first on PATH. A clone naming a URL that
// holds hang writes part of a clone into its target, starts a helper process
// of its own, set up by the shell commands in helper, and waits for it; every
// other command is the real git's. The helper ends by itself after a minute.
// The stand-in and its helper write their process ids to the returned file
// once both run and the helper is set up. restore puts the real git back on
// PATH.
func hangingGit(t *testing.T, hang, helper string) (pids string, restore func()) {
	t.Helper()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not on PATH")
	}
	dir := canonicalTempDir(t)
	pids = filepath.Join(dir, "pids")
	script := `#!/bin/sh
clone= hang= last=
for a in "$@"; do
	case "$a" in
	clone) clone=1 ;;
	*` + hang + `*.git) hang=1 ;;
	esac
	last=$a
done
if [ -n "$clone" ] && [ -n "$hang" ]; then
	mkdir -p "$last/.git"
	echo partial > "$last/.git/partial"
	( ` + helper + `; : > '` + pids + `.ready'; exec sleep 60 ) &
	while [ ! -e '` + pids + `.ready' ]; do sleep 0.05; done
	echo "$$ $!" > '` + pids + `.tmp'
	mv '` + pids + `.tmp' '` + pids + `'
	wait
	exit 1
fi
exec '` + real + `' "$@"
`
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	path := os.Getenv("PATH")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+path)
	return pids, func() { t.Setenv("PATH", path) }
}

// interruptible is a niwa process started by startInterruptible, stopped in
// the middle of a clone, with the process ids of that clone's git and of the
// helper it started.
type interruptible struct {
	cmd            *exec.Cmd
	stdout, stderr *bytes.Buffer
	git, helper    int
}

// startInterruptible runs niwa with args in a process of its own and returns
// once the stand-in git that writes to pids, and its helper, are running.
func startInterruptible(t *testing.T, pids string, args ...string) *interruptible {
	t.Helper()
	run := interruptHelperRun{Args: args, Env: map[string]string{}}
	for _, k := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "GIT_CONFIG_GLOBAL"} {
		run.Env[k] = os.Getenv(k)
	}
	raw, err := json.Marshal(run)
	if err != nil {
		t.Fatal(err)
	}
	p := &interruptible{stdout: &bytes.Buffer{}, stderr: &bytes.Buffer{}}
	p.cmd = exec.Command(os.Args[0], "-test.run=^TestWorkspaceInterruptHelperProcess$", "-test.count=1")
	p.cmd.Env = append(os.Environ(), interruptHelperEnv+"="+string(raw), "TMPDIR="+t.TempDir())
	p.cmd.Stdout, p.cmd.Stderr = p.stdout, p.stderr
	// The stand-in's helper must not be able to hold Wait open.
	p.cmd.WaitDelay = time.Second
	if err := p.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if p.cmd.ProcessState == nil {
			_ = p.cmd.Process.Kill()
			_ = p.cmd.Wait()
		}
	})
	deadline := time.Now().Add(time.Minute)
	for {
		if data, err := os.ReadFile(pids); err == nil {
			fields := strings.Fields(string(data))
			if len(fields) != 2 {
				t.Fatalf("the stand-in git wrote %q, want two process ids", data)
			}
			p.git, _ = strconv.Atoi(fields[0])
			p.helper, _ = strconv.Atoi(fields[1])
			break
		}
		if time.Now().After(deadline) {
			// Ending niwa first makes its output safe to read.
			_ = p.cmd.Process.Kill()
			err := p.cmd.Wait()
			t.Fatalf("the stand-in git didn't start within a minute; niwa ended with %v\n%s%s", err, p.stdout, p.stderr)
		}
		time.Sleep(20 * time.Millisecond)
	}
	// Whatever the test finds, the two processes it started don't outlive it.
	t.Cleanup(func() {
		for _, pid := range []int{p.git, p.helper} {
			if pid > 0 && worktree.IsProcessAlive(pid) {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
		}
	})
	if !worktree.IsProcessAlive(p.git) || !worktree.IsProcessAlive(p.helper) {
		t.Fatalf("the stand-in git (%d) and its helper (%d) aren't both running before the signal", p.git, p.helper)
	}
	return p
}

// isRunning reports whether the process with id pid is running. One that has
// ended and that its parent hasn't waited for yet isn't, though a signal can
// still be sent to it: that parent is the system's first process here, and when
// it gets to it isn't niwa's doing.
func isRunning(t *testing.T, pid int) bool {
	t.Helper()
	if !worktree.IsProcessAlive(pid) {
		return false
	}
	// ps exits non-zero when the process went in the meantime.
	out, err := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatalf("running ps: %v", err)
	}
	state := strings.TrimSpace(string(out))
	return state != "" && !strings.HasPrefix(state, "Z")
}

// interrupt sends sig to niwa and checks what every stopped run owes: niwa
// ended by that signal within a bound, neither the clone's git nor its helper
// is still running when it does, and standard output is valid up to where it stops, holds
// no result, and reports no repository as one that failed to clone.
func (p *interruptible) interrupt(t *testing.T, sig syscall.Signal, result string) {
	t.Helper()
	if err := p.cmd.Process.Signal(sig); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- p.cmd.Wait() }()
	select {
	case <-ended:
	case <-time.After(dispatchInterruptGrace + 10*time.Second):
		t.Fatalf("niwa didn't end after %v", sig)
	}
	status, _ := p.cmd.ProcessState.Sys().(syscall.WaitStatus)
	// Where the test run itself was started with sig ignored, as a shell does
	// with SIGINT for a background command, niwa can't end by it and exits
	// with the status a shell would report.
	if (!status.Signaled() || status.Signal() != sig) && status.ExitStatus() != 128+int(sig) {
		t.Errorf("niwa ended with %v, want it ended by %v\n%s", p.cmd.ProcessState, sig, p.stderr)
	}

	// No grace here: niwa may not end before they have. One that is gone may
	// have its id given to another process, so the cleanup must not signal it.
	if isRunning(t, p.git) {
		t.Errorf("niwa ended and git (%d) keeps running", p.git)
	} else {
		p.git = 0
	}
	if isRunning(t, p.helper) {
		t.Errorf("niwa ended and the helper keeps running (%d)", p.helper)
	} else {
		p.helper = 0
	}

	docs := schemaLines(t, p.stdout.String())
	if last := docs[len(docs)-1]; last["schema"] != clidoc.KindRefusal || last["reason"] != clidoc.ReasonFailed {
		t.Errorf("the last line isn't a %s refusal: %v", clidoc.ReasonFailed, last)
	}
	for _, d := range docs {
		if d["schema"] == result {
			t.Errorf("a stopped run printed its result: %v", d)
		}
		if d["outcome"] == clidoc.OutcomeFailed {
			t.Errorf("a stopped run counts a repository as failed to clone: %v", d)
		}
	}
	if !strings.Contains(p.stderr.String(), "interrupted by SIG") {
		t.Errorf("standard error doesn't say a signal stopped the run:\n%s", p.stderr)
	}
}

// A signal in the middle of a make's clone ends the clone's git and the
// helper git started, takes back everything the run made, and lets the same
// command run again.
func TestWorkspaceMakeStopsItsCloneOnASignal(t *testing.T) {
	for _, c := range interruptCases {
		t.Run(c.name, func(t *testing.T) {
			needGit(t)
			makeEnv(t)
			fixture := authFixtureRepo(t)
			slow := filepath.Join(canonicalTempDir(t), "slow.git")
			bareCloneFor(t, fixture, slow)
			folder := filepath.Join(canonicalTempDir(t), "ws")
			args := []string{"--json", "--repo", "file://" + fixture, "--repo", "file://" + slow, "acme", folder}

			pids, restore := hangingGit(t, "slow", c.helper)
			p := startInterruptible(t, pids, append([]string{"workspace", "make"}, args...)...)
			p.interrupt(t, c.sig, clidoc.KindWorkspaceMake)

			if _, err := os.Lstat(folder); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("%s is still there, holding %v", folder, entriesOf(t, folder))
			}
			global, err := config.LoadGlobalConfig()
			if err != nil {
				t.Fatal(err)
			}
			if e := global.LookupWorkspace("acme"); e != nil {
				t.Errorf("the registry still names the workspace: %+v", e)
			}

			restore()
			if out, errOut, err := runMakeCapturing(t, args...); err != nil {
				t.Errorf("the same make after the stopped one: %v\n%s%s", err, out, errOut)
			}
		})
	}
}

// A signal in the middle of a retry's clone ends the clone's git and the
// helper git started, leaves the repository recorded as not cloned with no
// directory, as a failed clone does, and a later retry clones it.
func TestWorkspaceRetryStopsItsCloneOnASignal(t *testing.T) {
	for _, c := range interruptCases {
		t.Run(c.name, func(t *testing.T) {
			folder, fixture, absent := madeForRetry(t, "missing")
			bareCloneFor(t, fixture, absent["missing"])
			args := []string{"--json", "--workspace", folder, "acme", "missing"}

			pids, restore := hangingGit(t, "missing", c.helper)
			p := startInterruptible(t, pids, append([]string{"workspace", "retry"}, args...)...)
			p.interrupt(t, c.sig, clidoc.KindWorkspaceRetry)

			assertRetryUndone(t, folder, "missing")

			restore()
			if out, errOut, err := runRetryCapturing(t, args...); err != nil {
				t.Errorf("the same retry after the stopped one: %v\n%s%s", err, out, errOut)
			}
		})
	}
}

// assertRetryUndone checks that the instance acme in folder records repo as
// not cloned and holds no directory for it.
func assertRetryUndone(t *testing.T, folder, repo string) {
	t.Helper()
	instance := filepath.Join(folder, "acme")
	state, err := workspace.LoadState(instance)
	if err != nil {
		t.Fatal(err)
	}
	if rs, ok := state.Repos[repo]; !ok || rs.Cloned {
		t.Errorf("the state records %s as %+v (listed %t), want it listed and not cloned", repo, rs, ok)
	}
	if _, err := os.Lstat(filepath.Join(instance, defaultListGroup, repo)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the directory of %s is still there: %v", repo, err)
	}
}

// signalAtStepSink is a text sink that sends this process SIGTERM when step
// starts, and records in done the steps reported finished without a failure.
type signalAtStepSink struct {
	*textSink
	t    *testing.T
	step string
	seen chan os.Signal
	done []string
	// before, when set, runs just before the signal is sent.
	before func()
}

func newSignalAtStepSink(t *testing.T, step string) *signalAtStepSink {
	t.Helper()
	// Listening here too keeps a run that doesn't handle the signal from
	// taking the test binary down.
	seen := make(chan os.Signal, 1)
	signal.Notify(seen, syscall.SIGTERM)
	t.Cleanup(func() { signal.Stop(seen) })
	return &signalAtStepSink{textSink: newTextSink(&bytes.Buffer{}), t: t, step: step, seen: seen}
}

func (s *signalAtStepSink) StepFinished(step string, ok bool) {
	s.textSink.StepFinished(step, ok)
	if ok {
		s.done = append(s.done, step)
	}
}

func (s *signalAtStepSink) StepStarted(step string) {
	s.textSink.StepStarted(step)
	if step != s.step {
		return
	}
	if s.before != nil {
		s.before()
	}
	signalSelf(s.t, syscall.SIGTERM)
	<-s.seen
	// The run's own handler gets the signal at the same moment as seen; this
	// is room for its goroutine to cancel the context.
	time.Sleep(200 * time.Millisecond)
}

// A signal that comes once every repository is cloned still stops a make: it
// reports no success, and takes back the instance it had finished.
func TestWorkspaceMakeSignalledAfterItsClonesTakesEverythingBack(t *testing.T) {
	needGit(t)
	makeEnv(t)
	fixture := authFixtureRepo(t)
	folder := filepath.Join(canonicalTempDir(t), "ws")
	cmd := newWorkspaceMakeCmd()
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)

	sink := newSignalAtStepSink(t, clidoc.StepContent)
	err := makeWorkspace(cmd, sink, &out, true, "acme", folder, []string{"file://" + fixture})
	if !errors.As(err, new(*dispatchInterruptedError)) {
		t.Errorf("err = %v, want a *dispatchInterruptedError", err)
	}
	if out.Len() != 0 {
		t.Errorf("a stopped make printed a result: %s", out.String())
	}
	if slices.Contains(sink.done, clidoc.StepContent) {
		t.Error("a make stopped in its content step reported the step as done")
	}
	if _, err := os.Lstat(folder); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%s is still there, holding %v", folder, entriesOf(t, folder))
	}
}

// A failure of the make's own that comes with the signal is shown beside it.
func TestWorkspaceMakeSignalledShowsItsOwnFailureToo(t *testing.T) {
	needGit(t)
	makeEnv(t)
	fixture := authFixtureRepo(t)
	failContentStep(t, fixture)
	folder := filepath.Join(canonicalTempDir(t), "ws")
	cmd := newWorkspaceMakeCmd()
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)

	sink := newSignalAtStepSink(t, clidoc.StepContent)
	err := makeWorkspace(cmd, sink, &out, true, "acme", folder, []string{"file://" + fixture})
	if !errors.As(err, new(*dispatchInterruptedError)) {
		t.Fatalf("err = %v, want a *dispatchInterruptedError", err)
	}
	if !strings.Contains(err.Error(), "not a directory") {
		t.Errorf("the error doesn't show the content step's failure: %v", err)
	}
}

// plantAtCloneSink puts a file in the instance directory when the clone step
// starts, after the run made that directory and before the create opens it.
type plantAtCloneSink struct {
	*signalAtStepSink
	file string
}

func (s *plantAtCloneSink) StepStarted(step string) {
	if step == clidoc.StepClone {
		probeWriteFile(s.t, s.file, "mine")
	}
	s.signalAtStepSink.StepStarted(step)
}

// A stopped make keeps an instance directory that something else put a file in
// before the create opened it, as a failed make does, and says so. The marker
// that would make niwa list the directory as an instance goes. That holds for a
// signal as the clone step starts and for one after the clones.
func TestWorkspaceMakeSignalledKeepsAnInstanceDirectorySomethingElseUses(t *testing.T) {
	needGit(t)
	for _, step := range []string{clidoc.StepClone, clidoc.StepContent} {
		t.Run(step, func(t *testing.T) {
			makeEnv(t)
			fixture := authFixtureRepo(t)
			folder := filepath.Join(canonicalTempDir(t), "ws")
			instance := filepath.Join(folder, "acme")
			cmd := newWorkspaceMakeCmd()
			var out, errOut bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&errOut)

			sink := &plantAtCloneSink{newSignalAtStepSink(t, step), filepath.Join(instance, "notes.txt")}
			err := makeWorkspace(cmd, sink, &out, true, "acme", folder, []string{"file://" + fixture})
			if !errors.As(err, new(*dispatchInterruptedError)) {
				t.Fatalf("err = %v, want a *dispatchInterruptedError", err)
			}
			if data, err := os.ReadFile(sink.file); err != nil || string(data) != "mine" {
				t.Errorf("the file something else put there reads %q, %v", data, err)
			}
			if !strings.Contains(err.Error(), "niwa kept it") || !strings.Contains(err.Error(), instance) {
				t.Errorf("the error doesn't say %s was kept: %v", instance, err)
			}
			for _, gone := range []string{filepath.Join(instance, workspace.StateDir, workspace.StateFile), filepath.Join(folder, ".niwa")} {
				if _, err := os.Lstat(gone); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("%s is still there: %v", gone, err)
				}
			}
		})
	}
}

// A signal that comes after a retry's clone finished, but before the retry
// recorded it, stops the retry: the clone goes, the repository stays recorded
// as not cloned, and the files niwa wrote in the instance are taken back. A
// file something else added meanwhile stays, and the error names it.
func TestWorkspaceRetrySignalledAfterItsCloneRecordsNothing(t *testing.T) {
	folder, fixture, absent := madeForRetry(t, "missing")
	bareCloneFor(t, fixture, absent["missing"])
	cmd := newWorkspaceRetryCmd()
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	// The content step writes this file again, so there is a write to undo.
	instance := filepath.Join(folder, "acme")
	if err := os.Remove(filepath.Join(instance, "workspace-context.md")); err != nil {
		t.Fatal(err)
	}
	before := retryFolderTree(t, instance)
	sink := newSignalAtStepSink(t, clidoc.StepContent)
	sink.before = func() {
		if err := os.WriteFile(filepath.Join(instance, "notes.txt"), []byte("mine\n"), 0o644); err != nil {
			t.Error(err)
		}
	}

	err := retryRepository(cmd, sink, &out, true, true, folder, "acme", "missing")
	if !errors.As(err, new(*dispatchInterruptedError)) {
		t.Errorf("err = %v, want a *dispatchInterruptedError", err)
	}
	if out.Len() != 0 {
		t.Errorf("a stopped retry printed a result: %s", out.String())
	}
	assertRetryUndone(t, folder, "missing")
	after := retryFolderTree(t, instance)
	if _, ok := after["notes.txt"]; !ok {
		t.Error("the file added during the retry is gone")
	}
	delete(after, "notes.txt")
	if !maps.Equal(before, after) {
		t.Errorf("the stopped retry left the instance changed\nbefore %v\nafter  %v", before, after)
	}
	if err != nil && !strings.Contains(err.Error(), "notes.txt") {
		t.Errorf("the error doesn't name the file added during the retry: %v", err)
	}
}

// A signal that comes once the state step has begun is too late to stop a
// retry: the clone is recorded and the retry prints its result.
func TestWorkspaceRetrySignalledAsItRecordsItsCloneFinishes(t *testing.T) {
	folder, fixture, absent := madeForRetry(t, "missing")
	bareCloneFor(t, fixture, absent["missing"])
	cmd := newWorkspaceRetryCmd()
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)

	if err := retryRepository(cmd, newSignalAtStepSink(t, clidoc.StepState), &out, true, true, folder, "acme", "missing"); err != nil {
		t.Errorf("err = %v, want the retry to finish", err)
	}
	if !strings.Contains(out.String(), clidoc.KindWorkspaceRetry) {
		t.Errorf("the retry printed no result: %s", out.String())
	}
	state, err := workspace.LoadState(filepath.Join(folder, "acme"))
	if err != nil {
		t.Fatal(err)
	}
	if !state.Repos["missing"].Cloned {
		t.Error("the state still records the repository as not cloned")
	}
}
