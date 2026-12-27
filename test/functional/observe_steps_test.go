package functional

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/cucumber/godog"
)

// The session watcher scenarios. A dispatch of a Claude session writes a
// marker for it under $HOME/.niwa/observer/watched and starts one detached
// `niwa observe run` per host, which reads the fake claude's listing and
// records what it sees. HOME is per scenario, so each scenario's watcher has
// its own lock and its own record, and is found by its working directory,
// the scenario's observer directory.

// observeScenario is what the session watcher steps remember.
type observeScenario struct {
	concurrent []observeRun

	// testRun is the process standing for a test run a stopped worker left
	// going in its instance; see observe_finished_steps_test.go.
	testRun *exec.Cmd
	// passesBefore is how many passes the record held when the watcher was
	// last restarted.
	passesBefore int
	// reapOutput is the output of the reap that ran with no watcher, with
	// the unit's own names taken out.
	reapOutput string
	// decisionAt is the t of the last decision line a step read; see
	// observe_decision_steps_test.go.
	decisionAt string
	// ntfy is the scenario's stand-in ntfy server; see
	// observe_alert_steps_test.go.
	ntfy *ntfyFake
	// rememberedWatcher is the pid of the watcher a step remembered; see
	// observe_folders_steps_test.go.
	rememberedWatcher int
	// madeFolders are the temporary folders the scenario made for its
	// commands, by variable; see observe_folders_steps_test.go.
	madeFolders map[string]string
}

type observeRun struct {
	command  string
	exitCode int
	stderr   string
}

func observeState(ctx context.Context) (*testState, *observeScenario, error) {
	s := getState(ctx)
	if s == nil {
		return nil, nil, fmt.Errorf("no test state")
	}
	if s.observe == nil {
		s.observe = &observeScenario{}
	}
	return s, s.observe, nil
}

func registerObserveSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^exactly (\d+) session watchers? (?:is|are) running$`, exactlyNSessionWatchersAreRunning)
	ctx.Step(`^the session watcher has a marker for session "([^"]*)"$`, theSessionWatcherHasAMarkerForSession)
	ctx.Step(`^the session watcher's log for session "([^"]*)" shows class "([^"]*)" and runner "([^"]*)"$`, theSessionWatchersLogShows)
	ctx.Step(`^the session watcher runs in its observer directory and holds nothing open in the workspace, the instance or the jobs directory$`, theSessionWatcherHoldsNothingOpenInTheWorkspace)
	ctx.Step(`^I run "([^"]*)" from the workspace root (\d+) times at once$`, iRunFromTheWorkspaceRootTimesAtOnce)
	ctx.Step(`^every command that ran at once exited 0$`, everyCommandThatRanAtOnceExitedZero)
	ctx.Step(`^a regular file stands where the session watcher's directory goes$`, aRegularFileStandsWhereTheObserverDirectoryGoes)
	ctx.Step(`^the session watcher read the listing once per recorded pass$`, theSessionWatcherReadTheListingOncePerPass)
	ctx.Step(`^a session niwa didn't dispatch, "([^"]*)", waits on a permission prompt$`, aSessionNiwaDidntDispatchWaits)
	ctx.Step(`^the session watcher's log has no line for session "([^"]*)" and none with watched false$`, theSessionWatchersLogHasNoLineFor)
	ctx.Step(`^the session watcher is started by hand$`, theSessionWatcherIsStartedByHand)
}

// theSessionWatcherIsStartedByHand starts `niwa observe run` detached, the
// way a command starts it: in the observer directory, in its own session,
// with standard input on /dev/null and its output in a file there. No
// command would start one on a host with no marker, so this is how a
// scenario starts a watcher over sessions dispatched before it. It records
// how many passes the record held, so the next-pass steps read only the
// passes this watcher writes.
func theSessionWatcherIsStartedByHand(ctx context.Context) error {
	s, o, err := observeState(ctx)
	if err != nil {
		return err
	}
	passes, err := passesOnDisk(s)
	if err != nil {
		return err
	}
	o.passesBefore = passes
	dir := filepath.Join(s.homeDir, ".niwa", "observer")
	devNull, err := os.Open(os.DevNull)
	if err != nil {
		return err
	}
	defer devNull.Close()
	out, err := os.OpenFile(filepath.Join(dir, "by-hand.log"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer out.Close()
	cmd := exec.Command(s.binPath, "observe", "run")
	cmd.Dir = dir
	cmd.Env = s.buildEnv()
	cmd.Stdin = devNull
	cmd.Stdout = out
	cmd.Stderr = out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

// aSessionNiwaDidntDispatchWaits writes a job entry the fake claude lists as
// a live row waiting on a permission prompt. Its cwd is outside the
// workspace, so dispatch's capture never takes it for the session it
// launched, and niwa writes no marker for it.
func aSessionNiwaDidntDispatchWaits(ctx context.Context, sessionID string) error {
	s, _, err := observeState(ctx)
	if err != nil {
		return err
	}
	dir := filepath.Join(s.homeDir, ".claude", "jobs", sessionID[:8])
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	state := fmt.Sprintf(`{"sessionId":%q,"template":"bg","state":"working","cwd":"/not-a-workspace"}`+"\n", sessionID)
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(state), 0o600); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "waiting-for"), []byte("permission prompt"), 0o600)
}

// theSessionWatchersLogHasNoLineFor reads the whole record through niwa
// observe log, once a pass has recorded the dispatched session, and fails on
// any session line for the session niwa didn't dispatch or any line with
// watched false: the observer records dispatched sessions only.
func theSessionWatchersLogHasNoLineFor(ctx context.Context, sessionID string) error {
	s, _, err := observeState(ctx)
	if err != nil {
		return err
	}
	if err := runNiwa(s, s.workspaceRoot, "niwa observe log"); err != nil {
		return err
	}
	if s.exitCode != 0 {
		return fmt.Errorf("niwa observe log exited %d: %s", s.exitCode, s.stderr)
	}
	passes := 0
	for _, l := range strings.Split(strings.TrimSpace(s.stdout), "\n") {
		var m map[string]any
		if l == "" || json.Unmarshal([]byte(l), &m) != nil {
			continue
		}
		if m["kind"] == "pass" {
			passes++
		}
		if m["session"] == sessionID {
			return fmt.Errorf("the log holds a line for session %s, which niwa didn't dispatch:\n%s", sessionID, s.stdout)
		}
		if m["watched"] == false {
			return fmt.Errorf("the log holds a line with watched false:\n%s", s.stdout)
		}
	}
	if passes == 0 {
		return fmt.Errorf("the log holds no pass:\n%s", s.stdout)
	}
	return nil
}

// theSessionWatcherReadTheListingOncePerPass compares the fake claude's call
// log with the record: every `agents` call made from the observer directory
// is the watcher's, and there is one per recorded pass, plus one for each
// watcher's start-up fill-in, never one per watched session (the unit tests pin that down for a pass over two sessions; here
// how many markers the first pass saw depends on the race). A dispatch's own
// reap reads the listing too, from elsewhere, so
// those calls are left out. A pass can be caught between its listing and its
// record, so the counts get a few seconds to agree.
func theSessionWatcherReadTheListingOncePerPass(ctx context.Context) error {
	s, _, err := observeState(ctx)
	if err != nil {
		return err
	}
	dir := observerDir(s)
	deadline := time.Now().Add(10 * time.Second)
	for {
		data, _ := os.ReadFile(filepath.Join(s.homeDir, "claude-agents-calls"))
		calls := 0
		for _, l := range strings.Split(string(data), "\n") {
			i := strings.LastIndex(l, " (cwd ")
			if i < 0 || !strings.HasSuffix(l, ")") {
				continue
			}
			cwd := l[i+len(" (cwd ") : len(l)-1]
			if real, err := filepath.EvalSymlinks(cwd); err == nil {
				cwd = real
			}
			if cwd == dir {
				if args := l[:i]; args != "agents --json --all" {
					return fmt.Errorf("the watcher ran claude %q", args)
				}
				calls++
			}
		}
		if err := runNiwa(s, s.workspaceRoot, "niwa observe log"); err != nil {
			return err
		}
		passes, watchers := 0, map[float64]bool{}
		for _, l := range strings.Split(s.stdout, "\n") {
			var line map[string]any
			if json.Unmarshal([]byte(l), &line) != nil || line["kind"] != "pass" {
				continue
			}
			passes++
			if pid, ok := line["pid"].(float64); ok {
				watchers[pid] = true
			}
		}
		// Each watcher that took the lock read the listing once more, at
		// its start, for the fill-in.
		if passes > 0 && calls == passes+len(watchers) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the watcher read the listing %d times for %d recorded passes by %d watchers:\n%s", calls, passes, len(watchers), s.stdout)
		}
		time.Sleep(300 * time.Millisecond)
	}
}

// observerDir is the scenario's observer directory, with symlinks resolved
// when it exists, since a process's working directory is reported resolved.
func observerDir(s *testState) string {
	dir := filepath.Join(s.homeDir, ".niwa", "observer")
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		return real
	}
	return dir
}

// processCwd is pid's working directory, or "" when it can't be read (the
// process has gone, or isn't the user's).
func processCwd(pid int) string {
	if runtime.GOOS == "linux" {
		cwd, err := os.Readlink(fmt.Sprintf("/proc/%d/cwd", pid))
		if err != nil {
			return ""
		}
		return cwd
	}
	out, err := exec.Command("lsof", "-a", "-p", strconv.Itoa(pid), "-d", "cwd", "-Fn").Output()
	if err != nil {
		return ""
	}
	for _, l := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(l, "n") {
			return l[1:]
		}
	}
	return ""
}

// processOpenFiles lists the paths pid holds open, its working directory
// among them.
func processOpenFiles(pid int) ([]string, error) {
	if runtime.GOOS == "linux" {
		dir := fmt.Sprintf("/proc/%d/fd", pid)
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil, err
		}
		paths := []string{processCwd(pid)}
		for _, e := range entries {
			if p, err := os.Readlink(filepath.Join(dir, e.Name())); err == nil {
				paths = append(paths, p)
			}
		}
		return paths, nil
	}
	out, err := exec.Command("lsof", "-a", "-p", strconv.Itoa(pid), "-Fn").Output()
	if err != nil {
		return nil, fmt.Errorf("lsof -p %d: %w", pid, err)
	}
	var paths []string
	for _, l := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(l, "n") {
			paths = append(paths, l[1:])
		}
	}
	return paths, nil
}

// scenarioWatchers are the `niwa observe run` processes whose working
// directory is exactly this scenario's observer directory. The pgrep pattern
// only lists candidates; a pid is kept, and so may be killed, only when its
// working directory equals that path. The path must sit inside this test
// process's own sandbox, so a watcher running in a real ~/.niwa/observer is
// never counted or killed, even if the scenario's home were set wrong.
func scenarioWatchers(s *testState) []int {
	dir := observerDir(s)
	if processSandboxRoot == "" || !strings.HasPrefix(dir, processSandboxRoot+string(filepath.Separator)) {
		return nil
	}
	out, err := exec.Command("pgrep", "-f", "observe run").Output()
	if err != nil {
		// pgrep exits 1 when nothing matches.
		return nil
	}
	var pids []int
	sc := bufio.NewScanner(strings.NewReader(string(out)))
	for sc.Scan() {
		pid, err := strconv.Atoi(strings.TrimSpace(sc.Text()))
		if err != nil || pid == os.Getpid() {
			continue
		}
		if processCwd(pid) == dir {
			pids = append(pids, pid)
		}
	}
	return pids
}

// killScenarioWatchers SIGKILLs this scenario's watchers, by pid.
func killScenarioWatchers(s *testState) {
	for _, pid := range scenarioWatchers(s) {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
}

// exactlyNSessionWatchersAreRunning waits up to twenty seconds for the
// scenario to have n watchers. A watcher that lost the race for the lock
// waits up to five seconds for it before exiting, so a count taken just after
// a burst of dispatches can be high for that long.
func exactlyNSessionWatchersAreRunning(ctx context.Context, n int) error {
	s, _, err := observeState(ctx)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		pids := scenarioWatchers(s)
		if len(pids) == n {
			// Hold the count for a moment, so a watcher still starting
			// doesn't make the count right only in passing.
			time.Sleep(500 * time.Millisecond)
			if again := scenarioWatchers(s); len(again) == n {
				return nil
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%d session watchers run in %s (pids %v), want %d", len(pids), observerDir(s), pids, n)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func theSessionWatcherHasAMarkerForSession(ctx context.Context, sessionID string) error {
	s, _, err := observeState(ctx)
	if err != nil {
		return err
	}
	path := filepath.Join(s.homeDir, ".niwa", "observer", "watched", sessionID+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("no marker for session %s: %w", sessionID, err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		return fmt.Errorf("marker %s: %w", path, err)
	}
	if m["session_id"] != sessionID {
		return fmt.Errorf("marker %s names session %v", path, m["session_id"])
	}
	for _, k := range []string{"dispatch_id", "workspace_root", "instance", "dispatched_at"} {
		if v, _ := m[k].(string); v == "" {
			return fmt.Errorf("marker %s has no %s: %s", path, k, data)
		}
	}
	return nil
}

// theSessionWatchersLogShows polls `niwa observe log --session` for up to
// fifteen seconds for a session line with the class and a pass line with the
// runner version.
func theSessionWatchersLogShows(ctx context.Context, sessionID, class, runnerVersion string) error {
	s, _, err := observeState(ctx)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(15 * time.Second)
	for {
		if err := runNiwa(s, s.workspaceRoot, "niwa observe log --session "+sessionID); err != nil {
			return err
		}
		if s.exitCode != 0 {
			return fmt.Errorf("niwa observe log exited %d: %s", s.exitCode, s.stderr)
		}
		var sawSession, sawPass bool
		for _, l := range strings.Split(strings.TrimSpace(s.stdout), "\n") {
			if l == "" {
				continue
			}
			var m map[string]any
			if err := json.Unmarshal([]byte(l), &m); err != nil {
				return fmt.Errorf("niwa observe log printed a line that isn't JSON: %q", l)
			}
			switch m["kind"] {
			case "session":
				if m["session"] == sessionID && m["class"] == class {
					sawSession = true
				}
			case "pass":
				if m["runner"] == runnerVersion {
					sawPass = true
				}
			}
		}
		if sawSession && sawPass {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the log for session %s shows no %q session line with a %q pass line:\n%s", sessionID, class, runnerVersion, s.stdout)
		}
		time.Sleep(300 * time.Millisecond)
	}
}

// theSessionWatcherHoldsNothingOpenInTheWorkspace checks the one watcher's
// working directory and every path it holds open: a watcher holding a
// workspace, instance or session directory open would keep it from being
// removed, or show up as a process in the instance to the reap.
func theSessionWatcherHoldsNothingOpenInTheWorkspace(ctx context.Context) error {
	s, _, err := observeState(ctx)
	if err != nil {
		return err
	}
	pids := scenarioWatchers(s)
	if len(pids) != 1 {
		return fmt.Errorf("want one watcher in %s, found %v", observerDir(s), pids)
	}
	pid := pids[0]
	if cwd := processCwd(pid); cwd != observerDir(s) {
		return fmt.Errorf("the watcher's working directory is %q, want %q", cwd, observerDir(s))
	}
	var forbidden []string
	for _, p := range []string{s.workspaceRoot, s.lastDispatchInstancePath, filepath.Join(s.homeDir, ".claude", "jobs")} {
		if p == "" {
			continue
		}
		forbidden = append(forbidden, p)
		if real, err := filepath.EvalSymlinks(p); err == nil && real != p {
			forbidden = append(forbidden, real)
		}
	}
	files, err := processOpenFiles(pid)
	if err != nil {
		return err
	}
	for _, f := range files {
		for _, bad := range forbidden {
			if f == bad || strings.HasPrefix(f, bad+string(filepath.Separator)) {
				return fmt.Errorf("the watcher (pid %d) holds %s open, inside %s", pid, f, bad)
			}
		}
	}
	return nil
}

// iRunFromTheWorkspaceRootTimesAtOnce starts n copies of command from the
// workspace root at the same moment and waits for all of them, each bounded
// by a minute so a copy that never exits fails the step instead of hanging
// the suite.
func iRunFromTheWorkspaceRootTimesAtOnce(ctx context.Context, command string, n int) (context.Context, error) {
	s, o, err := observeState(ctx)
	if err != nil {
		return ctx, err
	}
	o.concurrent = make([]observeRun, n)
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := range n {
		args := strings.Fields(command)
		if args[0] == "niwa" {
			args[0] = s.binPath
		}
		runCtx, cancel := context.WithTimeout(context.Background(), time.Minute)
		cmd := exec.CommandContext(runCtx, args[0], args[1:]...)
		cmd.Dir = s.workspaceRoot
		cmd.Env = s.buildEnv()
		var stderr strings.Builder
		cmd.Stderr = &stderr
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer cancel()
			<-start
			err := cmd.Run()
			o.concurrent[i] = observeRun{command: command, stderr: stderr.String()}
			var exitErr *exec.ExitError
			switch {
			case runCtx.Err() != nil:
				errs[i] = fmt.Errorf("%q didn't exit within a minute", command)
			case errors.As(err, &exitErr):
				o.concurrent[i].exitCode = exitErr.ExitCode()
			case err != nil:
				errs[i] = err
			}
		}()
	}
	close(start)
	wg.Wait()
	recordDispatchInstance(s, command)
	return ctx, errors.Join(errs...)
}

func everyCommandThatRanAtOnceExitedZero(ctx context.Context) error {
	_, o, err := observeState(ctx)
	if err != nil {
		return err
	}
	if len(o.concurrent) == 0 {
		return fmt.Errorf("no commands ran at once")
	}
	for i, r := range o.concurrent {
		if r.exitCode != 0 {
			return fmt.Errorf("run %d of %q exited %d:\n%s", i+1, r.command, r.exitCode, r.stderr)
		}
	}
	return nil
}

func aRegularFileStandsWhereTheObserverDirectoryGoes(ctx context.Context) error {
	s, _, err := observeState(ctx)
	if err != nil {
		return err
	}
	niwaDir := filepath.Join(s.homeDir, ".niwa")
	if err := os.MkdirAll(niwaDir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(niwaDir, "observer"), []byte("not a directory\n"), 0o600)
}
