package functional

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/cucumber/godog"
)

// The alert scenarios: `niwa observe alert set` keeps a route, and the
// session watcher sends a message to it when a session the listing shows
// waits on a person. The route always points at the scenario's ntfyFake, a
// local TLS server, never a real ntfy server.

func registerObserveAlertSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^an ntfy stand-in is listening$`, anNtfyStandInIsListening)
	ctx.Step(`^a session niwa didn't dispatch, "([^"]*)", waits on a question dialog in "([^"]*)" asking "([^"]*)"$`, aSessionNiwaDidntDispatchAsks)
	ctx.Step(`^I set the alert route to the ntfy stand-in with "([^"]*)"$`, iSetTheAlertRouteToTheStandIn)
	ctx.Step(`^the ntfy stand-in gets an alert containing "([^"]*)" and "([^"]*)"$`, theNtfyStandInGetsAnAlertContaining)
	ctx.Step(`^the alert route file is readable by its owner only$`, theAlertRouteFileIsPrivate)
	ctx.Step(`^the output does not contain the ntfy stand-in's topic$`, theOutputDoesNotContainTheTopic)
	ctx.Step(`^the session watcher's log records session "([^"]*)" with watched false$`, theLogRecordsUnwatched)
	ctx.Step(`^the session watcher is restarted by a niwa command and makes a pass$`, theWatcherIsRestartedAndPasses)
	ctx.Step(`^the ntfy stand-in has received exactly (\d+) alerts?$`, theNtfyStandInHasReceivedExactly)
	ctx.Step(`^the fake claude stops listing session "([^"]*)"$`, theFakeClaudeStopsListing)
	ctx.Step(`^the ntfy stand-in's last alert says the wait cleared$`, theLastAlertSaysCleared)
	ctx.Step(`^the ntfy stand-in answers (\d+)$`, theNtfyStandInAnswers)
	ctx.Step(`^every alert the ntfy stand-in got has priority "([^"]*)" and contains none of "([^"]*)" and "([^"]*)"$`, everyAlertHasPriorityAndLacks)
}

func everyAlertHasPriorityAndLacks(ctx context.Context, priority, a, b string) error {
	_, o, err := observeState(ctx)
	if err != nil {
		return err
	}
	got := o.ntfy.received()
	if len(got) == 0 {
		return fmt.Errorf("the stand-in got no alert")
	}
	for _, p := range got {
		text := p.Title + "\n" + p.Body
		if p.Priority != priority || strings.Contains(text, a) || strings.Contains(text, b) {
			return fmt.Errorf("alert %+v: want priority %q and neither %q nor %q", p, priority, a, b)
		}
	}
	return nil
}

func theNtfyStandInAnswers(ctx context.Context, status int) error {
	_, o, err := observeState(ctx)
	if err != nil {
		return err
	}
	if o.ntfy == nil {
		return fmt.Errorf("no ntfy stand-in is listening")
	}
	o.ntfy.mu.Lock()
	o.ntfy.status = status
	o.ntfy.mu.Unlock()
	return nil
}

// theWatcherIsRestartedAndPasses kills the scenario's watcher, runs a niwa
// command (which starts one, since the alert route needs it), and waits for
// the new watcher's first pass; the count steps wait for the sends after it.
func theWatcherIsRestartedAndPasses(ctx context.Context) error {
	s, _, err := observeState(ctx)
	if err != nil {
		return err
	}
	if err := killSettledWatcher(s); err != nil {
		return err
	}
	before, err := passesOnDisk(s)
	if err != nil {
		return err
	}
	restart := watcherRestart{passesBefore: before, at: time.Now()}
	if err := runNiwa(s, s.homeDir, "niwa observe log"); err != nil {
		return err
	}
	if s.exitCode != 0 {
		return fmt.Errorf("niwa observe log exited %d: %s", s.exitCode, s.stderr)
	}
	restart.stderr = s.stderr
	const wait = 30 * time.Second
	deadline := time.Now().Add(wait)
	for {
		n, err := passesOnDisk(s)
		if err != nil {
			return err
		}
		if n > before {
			break
		}
		if time.Now().After(deadline) {
			return noPassError(s, restart, wait, os.Stdout)
		}
		time.Sleep(200 * time.Millisecond)
	}
	return nil
}

// theNtfyStandInHasReceivedExactly waits for the stand-in's count to reach n
// and hold there for a second, since the sends follow the pass's record
// write, and fails if it settles anywhere else within ten seconds.
func theNtfyStandInHasReceivedExactly(ctx context.Context, n int) error {
	_, o, err := observeState(ctx)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(10 * time.Second)
	last, since := -1, time.Now()
	for {
		got := o.ntfy.received()
		if len(got) != last {
			last, since = len(got), time.Now()
		}
		if last == n && time.Since(since) >= time.Second {
			return nil
		}
		if last > n || time.Now().After(deadline) {
			return fmt.Errorf("the stand-in received %d alerts, want %d: %+v", last, n, got)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// theFakeClaudeStopsListing removes the session's job entry, so the next
// listing doesn't show it.
func theFakeClaudeStopsListing(ctx context.Context, sessionID string) error {
	s, _, err := observeState(ctx)
	if err != nil {
		return err
	}
	return os.RemoveAll(filepath.Join(s.homeDir, ".claude", "jobs", sessionID[:8]))
}

func theLastAlertSaysCleared(ctx context.Context) error {
	_, o, err := observeState(ctx)
	if err != nil {
		return err
	}
	got := o.ntfy.received()
	if len(got) == 0 || !strings.Contains(got[len(got)-1].Body, "no longer waiting") {
		return fmt.Errorf("the last alert isn't a cleared message: %+v", got)
	}
	return nil
}

func anNtfyStandInIsListening(ctx context.Context) error {
	s, o, err := observeState(ctx)
	if err != nil {
		return err
	}
	f, err := newNtfyFake(s.tmpDir)
	if err != nil {
		return err
	}
	o.ntfy = f
	s.cleanups = append(s.cleanups, f.close)
	return nil
}

// aSessionNiwaDidntDispatchAsks writes a job entry the fake claude lists as
// a live row in cwd waiting on a question dialog, and its transcript, where
// Claude Code would keep it for that cwd, with a pending question.
func aSessionNiwaDidntDispatchAsks(ctx context.Context, sessionID, cwd, question string) error {
	s, _, err := observeState(ctx)
	if err != nil {
		return err
	}
	dir := filepath.Join(s.homeDir, ".claude", "jobs", sessionID[:8])
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	state := fmt.Sprintf(`{"sessionId":%q,"template":"bg","state":"working","cwd":%q}`+"\n", sessionID, cwd)
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(state), 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "waiting-for"), []byte("input needed"), 0o600); err != nil {
		return err
	}
	transcript := s.transcriptPath(cwd, sessionID)
	if err := os.MkdirAll(filepath.Dir(transcript), 0o700); err != nil {
		return err
	}
	body := `{"type":"user","message":{"role":"user","content":"start"}}` + "\n" +
		fmt.Sprintf(`{"type":"assistant","message":{"stop_reason":"tool_use","content":[{"type":"tool_use","id":"call-q1","name":"AskUserQuestion","input":{"questions":[{"question":%q}]}}]}}`, question) + "\n"
	return os.WriteFile(transcript, []byte(body), 0o600)
}

// iSetTheAlertRouteToTheStandIn runs niwa observe alert set with the given
// flags and the stand-in's topic on standard input, trusting the stand-in's
// certificate through SSL_CERT_FILE and with no proxy.
func iSetTheAlertRouteToTheStandIn(ctx context.Context, flags string) error {
	s, o, err := observeState(ctx)
	if err != nil {
		return err
	}
	if o.ntfy == nil {
		return fmt.Errorf("no ntfy stand-in is listening")
	}
	args := append([]string{"observe", "alert", "set"}, strings.Fields(flags)...)
	cmd := exec.Command(s.binPath, args...)
	cmd.Dir = s.homeDir
	env := s.buildEnv()
	for _, k := range []string{"SSL_CERT_FILE", "SSL_CERT_DIR", "HTTPS_PROXY", "https_proxy", "NO_PROXY", "no_proxy"} {
		env = append(env, k+"=")
	}
	env = append(env, "SSL_CERT_FILE="+o.ntfy.caFile)
	cmd.Env = env
	cmd.Stdin = strings.NewReader(o.ntfy.topic() + "\n")
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	s.stdout, s.stderr = stdout.String(), stderr.String()
	s.exitCode = 0
	if err != nil {
		exitErr, ok := err.(*exec.ExitError)
		if !ok {
			return err
		}
		s.exitCode = exitErr.ExitCode()
	}
	return nil
}

func theNtfyStandInGetsAnAlertContaining(ctx context.Context, a, b string) error {
	_, o, err := observeState(ctx)
	if err != nil {
		return err
	}
	if o.ntfy == nil {
		return fmt.Errorf("no ntfy stand-in is listening")
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		for _, p := range o.ntfy.received() {
			text := p.Title + "\n" + p.Body
			if strings.Contains(text, a) && strings.Contains(text, b) {
				return nil
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("no alert containing %q and %q; got %+v", a, b, o.ntfy.received())
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func theAlertRouteFileIsPrivate(ctx context.Context) error {
	s, _, err := observeState(ctx)
	if err != nil {
		return err
	}
	info, err := os.Lstat(filepath.Join(s.homeDir, ".niwa", "observer", "watched", "alert-route"))
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
		return fmt.Errorf("the alert route has mode %v, want a regular file with 0600", info.Mode())
	}
	return nil
}

func theOutputDoesNotContainTheTopic(ctx context.Context) error {
	s, o, err := observeState(ctx)
	if err != nil {
		return err
	}
	if strings.Contains(s.stdout+s.stderr, o.ntfy.topic()) {
		return fmt.Errorf("the output names the topic:\n%s\n%s", s.stdout, s.stderr)
	}
	return nil
}

// theLogRecordsUnwatched waits for a session line for sessionID with
// watched false in niwa observe log.
func theLogRecordsUnwatched(ctx context.Context, sessionID string) error {
	s, _, err := observeState(ctx)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		if err := runNiwa(s, s.homeDir, "niwa observe log --session "+sessionID); err != nil {
			return err
		}
		for _, l := range strings.Split(s.stdout, "\n") {
			if strings.Contains(l, `"kind":"session"`) && strings.Contains(l, `"watched":false`) {
				return nil
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("no watched-false line for %s:\n%s", sessionID, s.stdout)
		}
		time.Sleep(200 * time.Millisecond)
	}
}
