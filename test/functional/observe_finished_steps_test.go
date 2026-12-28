package functional

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/cucumber/godog"
)

// The steps of session-watcher-finished.feature. A pass runs when the watcher
// starts and then every two minutes, so a scenario that needs the next pass
// restarts the watcher: it kills this scenario's watcher by pid and starts
// `niwa observe run` in the observer directory, as a dispatch does, and the
// new watcher's first pass is the next pass.

func registerObserveFinishedSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^a test run the worker started is still going in the dispatch instance$`, aTestRunIsStillGoingInTheDispatchInstance)
	ctx.Step(`^the test run in the dispatch instance ends$`, theTestRunInTheDispatchInstanceEnds)
	ctx.Step(`^session "([^"]*)" left a transcript whose last turn ended (cleanly|on a tool call)$`, sessionLeftATranscript)
	ctx.Step(`^the session watcher is restarted$`, theSessionWatcherIsRestarted)
	ctx.Step(`^the session watcher is stopped and its markers removed$`, theSessionWatcherIsStopped)
	ctx.Step(`^the session watcher's next pass records session "([^"]*)" as "([^"]*)" with reason "([^"]*)"$`, theNextPassRecords)
	ctx.Step(`^the session watcher's next pass records session "([^"]*)" as "([^"]*)" with reason "([^"]*)", waiting on a person$`, theNextPassRecordsWaitingOnAPerson)
	ctx.Step(`^the session watcher's next pass completes within (\d+) seconds$`, theNextPassCompletesWithin)
	ctx.Step(`^no pass of the session watcher has recorded session "([^"]*)" as finished$`, noPassRecordedFinished)
	ctx.Step(`^the session watcher has no marker for session "([^"]*)"$`, theSessionWatcherHasNoMarker)
	ctx.Step(`^the reap's output is kept as the output with no watcher$`, theReapsOutputIsKept)
	ctx.Step(`^the reap's output is the same as with no watcher$`, theReapsOutputIsTheSame)
}

// aTestRunIsStillGoingInTheDispatchInstance starts a sleep whose working
// directory is the dispatch instance: the test run a worker started and left
// going when its own process ended. The After hook kills it if the scenario
// doesn't.
func aTestRunIsStillGoingInTheDispatchInstance(ctx context.Context) error {
	s, o, err := observeState(ctx)
	if err != nil {
		return err
	}
	inst, err := dispatchInstanceForStep(s)
	if err != nil {
		return err
	}
	cmd := exec.Command("sleep", "600")
	cmd.Dir = inst
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("starting the test run: %w", err)
	}
	o.testRun = cmd
	s.cleanups = append(s.cleanups, func() {
		if o.testRun != nil {
			_ = o.testRun.Process.Kill()
			_ = o.testRun.Wait()
			o.testRun = nil
		}
	})
	return nil
}

func theTestRunInTheDispatchInstanceEnds(ctx context.Context) error {
	_, o, err := observeState(ctx)
	if err != nil {
		return err
	}
	if o.testRun == nil {
		return fmt.Errorf("no test run is going")
	}
	_ = o.testRun.Process.Signal(syscall.SIGTERM)
	_ = o.testRun.Wait()
	o.testRun = nil
	return nil
}

// markerInstance is the instance the session's watcher marker names, the
// path the watcher names the session's transcript from.
func markerInstance(s *testState, sessionID string) (string, error) {
	data, err := os.ReadFile(filepath.Join(s.homeDir, ".niwa", "observer", "watched", sessionID+".json"))
	if err != nil {
		return "", fmt.Errorf("no marker for session %s: %w", sessionID, err)
	}
	var m struct {
		Instance string `json:"instance"`
	}
	if err := json.Unmarshal(data, &m); err != nil || m.Instance == "" {
		return "", fmt.Errorf("the marker for session %s names no instance: %v", sessionID, err)
	}
	return m.Instance, nil
}

// sessionLeftATranscript writes the session's transcript where Claude Code
// keeps it, ending in the runner's reply: one the model ended on its own, or
// one that ended on a tool call.
func sessionLeftATranscript(ctx context.Context, sessionID, how string) error {
	s, _, err := observeState(ctx)
	if err != nil {
		return err
	}
	inst, err := markerInstance(s, sessionID)
	if err != nil {
		return err
	}
	end := `"stop_reason":"end_turn"`
	if how != "cleanly" {
		end = `"stop_reason":"tool_use","content":[{"type":"tool_use","id":"toolu_1","name":"Bash","input":{}}]`
	}
	path := s.transcriptPath(inst, sessionID)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	body := `{"type":"user","message":{"role":"user","content":"run the tests"}}` + "\n" +
		`{"type":"assistant","message":{"role":"assistant",` + end + `}}` + "\n"
	return os.WriteFile(path, []byte(body), 0o600)
}

// waitForNoWatcher waits up to ten seconds for this scenario's watchers to
// be gone.
func waitForNoWatcher(s *testState) error {
	deadline := time.Now().Add(10 * time.Second)
	for len(scenarioWatchers(s)) > 0 {
		if time.Now().After(deadline) {
			return fmt.Errorf("the session watcher in %s didn't exit", observerDir(s))
		}
		time.Sleep(100 * time.Millisecond)
	}
	return nil
}

// theSessionWatcherIsStopped kills this scenario's watcher and removes every
// marker, so the commands that follow run with no watcher: any niwa command
// restarts a killed watcher while a marker is left.
func theSessionWatcherIsStopped(ctx context.Context) error {
	s, _, err := observeState(ctx)
	if err != nil {
		return err
	}
	if err := killSettledWatcher(s); err != nil {
		return err
	}
	watched := filepath.Join(s.homeDir, ".niwa", "observer", "watched")
	names, err := os.ReadDir(watched)
	if err != nil {
		return err
	}
	for _, n := range names {
		if err := os.Remove(filepath.Join(watched, n.Name())); err != nil {
			return err
		}
	}
	return nil
}

// recordedPasses reads `niwa observe log` and returns how many passes it
// holds and, for each session line, the pass it belongs to (1-based: the
// log prints each pass line before its readings).
type loggedReading struct {
	pass   int
	class  string
	reason string
	// line is the whole session line, for a step that checks more of it.
	line map[string]any
}

func recordedPasses(s *testState, sessionID string) (int, []loggedReading, error) {
	if err := runNiwa(s, s.workspaceRoot, "niwa observe log"); err != nil {
		return 0, nil, err
	}
	if s.exitCode != 0 {
		return 0, nil, fmt.Errorf("niwa observe log exited %d: %s", s.exitCode, s.stderr)
	}
	passes := 0
	var readings []loggedReading
	for _, l := range strings.Split(strings.TrimSpace(s.stdout), "\n") {
		if l == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			return 0, nil, fmt.Errorf("niwa observe log printed a line that isn't JSON: %q", l)
		}
		switch m["kind"] {
		case "pass":
			passes++
		case "session":
			if m["session"] == sessionID {
				class, _ := m["class"].(string)
				reason, _ := m["reason"].(string)
				readings = append(readings, loggedReading{pass: passes, class: class, reason: reason, line: m})
			}
		}
	}
	return passes, readings, nil
}

// theSessionWatcherIsRestarted kills this scenario's watcher and runs a niwa
// command, which starts a new one the way any command does, remembering how
// many passes the record held before. The count is read from the record's
// files, not with `niwa observe log`, since that command would itself start
// the new watcher, whose first pass could then land before the count.
func theSessionWatcherIsRestarted(ctx context.Context) error {
	s, o, err := observeState(ctx)
	if err != nil {
		return err
	}
	if err := killSettledWatcher(s); err != nil {
		return err
	}
	passes, err := passesOnDisk(s)
	if err != nil {
		return err
	}
	o.passesBefore = passes
	if err := runNiwa(s, s.workspaceRoot, "niwa observe log"); err != nil {
		return err
	}
	if s.exitCode != 0 {
		return fmt.Errorf("niwa observe log exited %d: %s", s.exitCode, s.stderr)
	}
	return nil
}

// theNextPassRecords waits up to thirty seconds for a pass after the restart
// whose reading of the session has the class and reason.
func theNextPassRecords(ctx context.Context, sessionID, class, reason string) error {
	s, newest, err := nextPassReading(ctx, sessionID)
	if err != nil {
		return err
	}
	if newest.class != class || newest.reason != reason {
		return fmt.Errorf("the pass after the restart recorded session %s as %q with reason %q, want %q with %q:\n%s",
			sessionID, newest.class, newest.reason, class, reason, s.stdout)
	}
	return nil
}

// theNextPassRecordsWaitingOnAPerson is theNextPassRecords for a reading that
// must also carry waiting_on_person true, set by the dialog alone: its
// sources hold no open question and no block record or need from the job
// state.
func theNextPassRecordsWaitingOnAPerson(ctx context.Context, sessionID, class, reason string) error {
	s, newest, err := nextPassReading(ctx, sessionID)
	if err != nil {
		return err
	}
	if newest.class != class || newest.reason != reason || newest.line["waiting_on_person"] != true {
		return fmt.Errorf("the pass after the restart recorded session %s as %q with reason %q and waiting_on_person %v, want %q with %q and true:\n%s",
			sessionID, newest.class, newest.reason, newest.line["waiting_on_person"], class, reason, s.stdout)
	}
	src, _ := newest.line["sources"].(map[string]any)
	if block := src["job_block"]; block == "block" || block == "needs" || src["ask"] == "asked" {
		return fmt.Errorf("the job state, not the dialog, set the flag for session %s: sources %v", sessionID, src)
	}
	return nil
}

// nextPassReading waits up to thirty seconds for a pass after the restart
// that read the session, and returns its reading.
func nextPassReading(ctx context.Context, sessionID string) (*testState, *loggedReading, error) {
	s, o, err := observeState(ctx)
	if err != nil {
		return nil, nil, err
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		_, readings, err := recordedPasses(s, sessionID)
		if err != nil {
			return nil, nil, err
		}
		var newest *loggedReading
		for i := range readings {
			if readings[i].pass > o.passesBefore {
				newest = &readings[i]
			}
		}
		if newest != nil {
			return s, newest, nil
		}
		if time.Now().After(deadline) {
			return nil, nil, fmt.Errorf("no pass after the restart read session %s within thirty seconds:\n%s", sessionID, s.stdout)
		}
		time.Sleep(300 * time.Millisecond)
	}
}

// theNextPassCompletesWithin waits for a pass after the restart to be in the
// record.
func theNextPassCompletesWithin(ctx context.Context, seconds int) error {
	s, o, err := observeState(ctx)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(time.Duration(seconds) * time.Second)
	for {
		passes, _, err := recordedPasses(s, "")
		if err != nil {
			return err
		}
		if passes > o.passesBefore {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("no pass completed within %d seconds of the restart:\n%s", seconds, s.stdout)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func noPassRecordedFinished(ctx context.Context, sessionID string) error {
	s, _, err := observeState(ctx)
	if err != nil {
		return err
	}
	_, readings, err := recordedPasses(s, sessionID)
	if err != nil {
		return err
	}
	for _, r := range readings {
		if r.class == "finished" {
			return fmt.Errorf("pass %d recorded session %s as finished:\n%s", r.pass, sessionID, s.stdout)
		}
	}
	return nil
}

func theSessionWatcherHasNoMarker(ctx context.Context, sessionID string) error {
	s, _, err := observeState(ctx)
	if err != nil {
		return err
	}
	path := filepath.Join(s.homeDir, ".niwa", "observer", "watched", sessionID+".json")
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		return fmt.Errorf("the marker for session %s is still there (%v)", sessionID, err)
	}
	return nil
}

// reapOutputWithoutTheUnit is the last command's output with the dispatch
// instance's path and name taken out, so two reaps of two units compare.
func reapOutputWithoutTheUnit(s *testState) (string, error) {
	inst, err := dispatchInstanceForStep(s)
	if err != nil {
		return "", err
	}
	out := "stdout:\n" + s.stdout + "stderr:\n" + s.stderr
	names := []string{inst}
	if real, err := filepath.EvalSymlinks(filepath.Dir(inst)); err == nil {
		names = append(names, filepath.Join(real, filepath.Base(inst)))
	}
	names = append(names, filepath.Base(inst))
	for _, n := range names {
		out = strings.ReplaceAll(out, n, "<instance>")
	}
	return sessionIDRe.ReplaceAllString(out, "<session>"), nil
}

// sessionIDRe matches a session id, whole or its leading eight characters.
var sessionIDRe = regexp.MustCompile(`[0-9a-f]{8}(-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})?`)

func theReapsOutputIsKept(ctx context.Context) error {
	s, o, err := observeState(ctx)
	if err != nil {
		return err
	}
	out, err := reapOutputWithoutTheUnit(s)
	if err != nil {
		return err
	}
	o.reapOutput = out
	return nil
}

func theReapsOutputIsTheSame(ctx context.Context) error {
	s, o, err := observeState(ctx)
	if err != nil {
		return err
	}
	out, err := reapOutputWithoutTheUnit(s)
	if err != nil {
		return err
	}
	if out != o.reapOutput {
		return fmt.Errorf("with the watcher running the reap printed\n%s\nand with no watcher\n%s", out, o.reapOutput)
	}
	return nil
}
