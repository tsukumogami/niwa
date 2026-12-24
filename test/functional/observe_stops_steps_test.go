package functional

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/cucumber/godog"
)

// The steps of session-watcher-stops.feature: a session that died, stalled on
// an error or was stopped, and the decision line that names its cause.

func registerObserveStopsSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^the runner lists session "([^"]*)" as failed with no process$`, theRunnerListsSessionAsFailed)
	ctx.Step(`^session "([^"]*)" left a transcript whose last turn is a usage limit that resets in an hour$`, sessionHitALimitResettingInAnHour)
	ctx.Step(`^session "([^"]*)" left a transcript whose last turn is a usage limit that reset an hour ago$`, sessionHitALimitResetAnHourAgo)
	ctx.Step(`^session "([^"]*)" left a transcript whose last turn is a server error$`, sessionHitAServerError)
	ctx.Step(`^session "([^"]*)" left a transcript whose last turn ended normally$`, sessionEndedItsTurn)
	ctx.Step(`^session "([^"]*)" has a question open in its job record$`, sessionHasAnOpenQuestion)
	ctx.Step(`^the runner lists session "([^"]*)" as idle with a live process$`, theRunnerListsSessionAsIdle)
	ctx.Step(`^the daemon log shows session "([^"]*)" being given a process$`, theDaemonLogStartsSession)
	ctx.Step(`^the runner's own stop is run on session "([^"]*)"$`, theRunnersOwnStopIsRun)
	ctx.Step(`^the session watcher's next pass decides "([^"]*)" with reason "([^"]*)" for session "([^"]*)", stopped by "([^"]*)"$`, theNextPassDecidesAboutTheStop)
	ctx.Step(`^that line about session "([^"]*)" carries limit type "([^"]*)" and its reset time$`, theLineCarriesTheLimit)
	ctx.Step(`^that line about session "([^"]*)" carries the settle word "([^"]*)"$`, theLineCarriesTheSettle)
	ctx.Step(`^the fake runner was asked for (\d+) stops? and no wake or resume$`, theFakeRunnerWasAskedForStops)
}

func theRunnerListsSessionAsFailed(ctx context.Context, sessionID string) error {
	return listRow(ctx, sessionID, map[string]any{"state": "failed"})
}

// theRunnerListsSessionAsIdle is a session whose turn is over and whose
// process is still there, as one that stalled on an error is listed.
func theRunnerListsSessionAsIdle(ctx context.Context, sessionID string) error {
	return listRow(ctx, sessionID, map[string]any{"state": "blocked", "pid": 4242, "status": "idle"})
}

// oldTranscript writes the session's transcript: a task three hours ago and
// the assistant line that ended it, whose fields after its type and timestamp
// are last. The task is old enough that nobody counts as active.
func oldTranscript(ctx context.Context, sessionID, last string) error {
	s, _, err := observeState(ctx)
	if err != nil {
		return err
	}
	inst, err := markerInstance(s, sessionID)
	if err != nil {
		return err
	}
	path := s.transcriptPath(inst, sessionID)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	at := time.Now().UTC().Add(-3 * time.Hour)
	body := fmt.Sprintf(`{"type":"user","timestamp":%q,"message":{"role":"user","content":"run the tests"}}`+"\n"+
		`{"type":"assistant","timestamp":%q,%s}`+"\n",
		at.Format(time.RFC3339Nano), at.Add(time.Minute).Format(time.RFC3339Nano), last)
	return os.WriteFile(path, []byte(body), 0o600)
}

// runnerErrorMessage is the message of a line the runner writes in a reply's
// place.
const runnerErrorMessage = `"message":{"role":"assistant","model":"<synthetic>","stop_reason":"stop_sequence","content":[{"type":"text","text":"request failed"}]}`

func limitTranscript(ctx context.Context, sessionID string, resets time.Time) error {
	return oldTranscript(ctx, sessionID, fmt.Sprintf(`"isApiErrorMessage":true,"error":"rate_limit","quotaLimits":{"resetsAt":%d,"rateLimitType":"five_hour"},%s`, resets.Unix(), runnerErrorMessage))
}

func sessionHitAServerError(ctx context.Context, sessionID string) error {
	return oldTranscript(ctx, sessionID, `"isApiErrorMessage":true,"error":"server_error",`+runnerErrorMessage)
}

func sessionEndedItsTurn(ctx context.Context, sessionID string) error {
	return oldTranscript(ctx, sessionID, `"message":{"role":"assistant","model":"claude-opus-5-5","stop_reason":"end_turn","content":[{"type":"text","text":"Which branch?"}]}`)
}

// sessionHasAnOpenQuestion adds an open question to the job record the
// dispatch fake wrote, and leaves the rest of it as it was.
func sessionHasAnOpenQuestion(ctx context.Context, sessionID string) error {
	s, _, err := observeState(ctx)
	if err != nil {
		return err
	}
	path := filepath.Join(s.homeDir, ".claude", "jobs", sessionID[:8], "state.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var job map[string]any
	if err := json.Unmarshal(data, &job); err != nil {
		return fmt.Errorf("the job record at %s: %w", path, err)
	}
	job["needsAsk"] = map[string]any{"question": "Which branch?"}
	if data, err = json.Marshal(job); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

func sessionHitALimitResettingInAnHour(ctx context.Context, sessionID string) error {
	return limitTranscript(ctx, sessionID, time.Now().Add(time.Hour))
}

func sessionHitALimitResetAnHourAgo(ctx context.Context, sessionID string) error {
	return limitTranscript(ctx, sessionID, time.Now().Add(-time.Hour))
}

// theDaemonLogStartsSession appends the line the runner writes when it gives
// the session's job a process, which the fake doesn't write. Without one a
// stop can't be ruled out, whatever the settle after it says. The time is
// now, so the start is never before the machine's own.
func theDaemonLogStartsSession(ctx context.Context, sessionID string) error {
	s, _, err := observeState(ctx)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(daemonLogPath(s), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = fmt.Fprintf(f, "[%s] [bg] bg claimed-spare %s (shell)\n", time.Now().UTC().Format("2006-01-02T15:04:05.000Z"), sessionID[:8])
	return err
}

// theRunnersOwnStopIsRun runs the fake's `claude stop` on the session, as a
// person or a manager would, and leaves what the runner leaves behind: a row
// that says stopped and a settle that says killed. No niwa command is in it,
// so there is no stop note.
func theRunnersOwnStopIsRun(ctx context.Context, sessionID string) error {
	s, _, err := observeState(ctx)
	if err != nil {
		return err
	}
	cmd := exec.Command(filepath.Join(s.pathPrefix, "claude"), "stop", sessionID)
	// The suite's gh first: a machine can have a real one in /usr/bin.
	cmd.Env = []string{"HOME=" + s.homeDir, "PATH=" + ghStubDir + ":/usr/local/bin:/usr/bin:/bin"}
	noteStrayGh(cmd.Env)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("the fake's stop failed: %w: %s", err, out)
	}
	if err := theRunnerListsSessionAsStopped(ctx, sessionID); err != nil {
		return err
	}
	return theDaemonLogSettlesSession(ctx, sessionID, "killed")
}

// theNextPassDecidesAboutTheStop waits up to thirty seconds for a pass after
// the restart to print a decision line for the session, and checks its
// decision, reason and cause.
func theNextPassDecidesAboutTheStop(ctx context.Context, decision, reason, sessionID, cause string) error {
	s, o, err := observeState(ctx)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		d, _, out, err := sessionDecisions(s, o, sessionID)
		if err != nil {
			return err
		}
		if d != nil {
			if d["decision"] != decision || d["reason"] != reason || d["cause"] != cause {
				return fmt.Errorf("the pass after the restart decided %v for session %s, want %q, %q for %q:\n%s", d, sessionID, decision, reason, cause, out)
			}
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("no pass after the restart decided for session %s within thirty seconds:\n%s", sessionID, out)
		}
		time.Sleep(300 * time.Millisecond)
	}
}

// newestStopLine is the newest decision line since the restart about the
// session.
func newestStopLine(ctx context.Context, sessionID string) (map[string]any, error) {
	s, o, err := observeState(ctx)
	if err != nil {
		return nil, err
	}
	d, _, out, err := sessionDecisions(s, o, sessionID)
	if err != nil {
		return nil, err
	}
	if d == nil {
		return nil, fmt.Errorf("no decision line about session %s:\n%s", sessionID, out)
	}
	return d, nil
}

func theLineCarriesTheLimit(ctx context.Context, sessionID, limitType string) error {
	d, err := newestStopLine(ctx, sessionID)
	if err != nil {
		return err
	}
	resets, _ := d["resets"].(string)
	if _, err := time.Parse(time.RFC3339Nano, resets); err != nil || d["limit_type"] != limitType {
		return fmt.Errorf("the line %v doesn't carry limit type %q and a reset time", d, limitType)
	}
	return nil
}

func theLineCarriesTheSettle(ctx context.Context, sessionID, settle string) error {
	d, err := newestStopLine(ctx, sessionID)
	if err != nil {
		return err
	}
	if d["settle"] != settle {
		return fmt.Errorf("the line %v doesn't carry the settle word %q", d, settle)
	}
	return nil
}

// theFakeRunnerWasAskedForStops reads every call the fake got since its
// listing was first set, listings aside: only version reads and the stops the
// scenario made itself.
func theFakeRunnerWasAskedForStops(ctx context.Context, want int) error {
	s, _, err := observeState(ctx)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(filepath.Join(s.homeDir, "claude-runner-calls"))
	if err != nil {
		return fmt.Errorf("the fake logged no call: %w", err)
	}
	stops := 0
	for _, call := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		switch verb, _, _ := strings.Cut(call, " "); verb {
		case "--version":
		case "stop":
			stops++
		default:
			return fmt.Errorf("the fake was asked for %q:\n%s", call, data)
		}
	}
	if stops != want {
		return fmt.Errorf("the fake was asked for %d stops, want %d:\n%s", stops, want, data)
	}
	return nil
}
