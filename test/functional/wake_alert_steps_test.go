package functional

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cucumber/godog"
)

// wake_alert_steps_test.go holds the steps for the wake pass's running hold
// and its alerts: a dispatched worker left live and idle, its wake record's
// held_since moved back, the alert the ntfy stand-in got
// (observe_alert_steps_test.go), and the wake log's alerted lines.

func registerWakeAlertSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^the retask worker is live and idle$`, theRetaskWorkerIsLiveAndIdle)
	ctx.Step(`^the worker's wake record's held_since is moved back (\d+) minutes$`, theWorkersHeldSinceIsMovedBack)
	ctx.Step(`^the ntfy stand-in's alert names the worker's short session id and wait "([^"]*)", and holds neither "([^"]*)" nor the worker's session label$`, theAlertNamesTheWorkerAndWait)
	ctx.Step(`^the wake log holds (\d+) "([^"]*)" lines? with outcome "([^"]*)"$`, theWakeLogHoldsWithOutcome)
}

// theRetaskWorkerIsLiveAndIdle gives the worker's row a process with status
// idle, as a dispatched worker between turns reads.
func theRetaskWorkerIsLiveAndIdle(ctx context.Context) (context.Context, error) {
	_, rs, err := retaskState(ctx)
	if err != nil {
		return ctx, err
	}
	return ctx, rs.stub.SetAlive(rs.handle, true, "idle")
}

// theWorkersHeldSinceIsMovedBack rewrites the worker's wake record with its
// held_since minutes earlier, as if the hold had stood that long. Only that
// field changes.
func theWorkersHeldSinceIsMovedBack(ctx context.Context, minutes int) error {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	path := filepath.Join(s.homeDir, ".niwa", "wake", "sessions", rs.sessionID+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var rec map[string]any
	if err := json.Unmarshal(data, &rec); err != nil {
		return fmt.Errorf("parsing the wake record %s: %w", path, err)
	}
	raw, ok := rec["held_since"].(string)
	if !ok {
		return fmt.Errorf("the wake record has no held_since: %s", data)
	}
	since, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return fmt.Errorf("the wake record's held_since %q doesn't parse: %w", raw, err)
	}
	rec["held_since"] = since.Add(-time.Duration(minutes) * time.Minute).UTC().Format(time.RFC3339Nano)
	out, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return os.WriteFile(path, out, 0o600)
}

// theAlertNamesTheWorkerAndWait checks the one alert the stand-in got: it
// names the worker's short session id and the wait id, and holds neither
// text nor the worker's session label: its name when it has one, and the
// working directory a label falls back to, its instance, by path or name.
func theAlertNamesTheWorkerAndWait(ctx context.Context, waitID, text string) error {
	_, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	_, o, err := observeState(ctx)
	if err != nil {
		return err
	}
	if o.ntfy == nil {
		return fmt.Errorf("no ntfy stand-in is listening")
	}
	got := o.ntfy.received()
	if len(got) != 1 {
		return fmt.Errorf("the stand-in got %d alerts, want 1: %+v", len(got), got)
	}
	if rs.instancePath == "" || rs.instanceName == "" {
		return fmt.Errorf("the worker has no instance to look for")
	}
	alert := got[0].Title + "\n" + got[0].Body
	for _, want := range []string{rs.sessionID[:8], waitID} {
		if !strings.Contains(alert, want) {
			return fmt.Errorf("the alert doesn't name %q: %q", want, alert)
		}
	}
	for _, never := range []string{text, rs.sessionName, rs.instancePath, rs.instanceName} {
		if never != "" && strings.Contains(alert, never) {
			return fmt.Errorf("the alert holds %q: %q", never, alert)
		}
	}
	return nil
}

// theWakeLogHoldsWithOutcome counts the wake log's lines of event with the
// given outcome.
func theWakeLogHoldsWithOutcome(ctx context.Context, want int, event, outcome string) error {
	s, _, err := retaskState(ctx)
	if err != nil {
		return err
	}
	stdout, stderr, code := s.stdout, s.stderr, s.exitCode
	defer func() { s.stdout, s.stderr, s.exitCode = stdout, stderr, code }()
	if err := runNiwa(s, s.workspaceRoot, "niwa wake log"); err != nil {
		return err
	}
	if s.exitCode != 0 {
		return fmt.Errorf("niwa wake log exited %d:\n%s", s.exitCode, s.stderr)
	}
	n := 0
	for _, line := range strings.Split(strings.TrimSpace(s.stdout), "\n") {
		if line == "" {
			continue
		}
		var e struct {
			Event   string `json:"event"`
			Outcome string `json:"outcome"`
		}
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			return fmt.Errorf("a wake log line doesn't parse: %q", line)
		}
		if e.Event == event {
			if e.Outcome != outcome {
				return fmt.Errorf("a %q line has outcome %q, want %q:\n%s", event, e.Outcome, outcome, s.stdout)
			}
			n++
		}
	}
	if n != want {
		return fmt.Errorf("the wake log holds %d %q lines with outcome %q, want %d:\n%s", n, event, outcome, want, s.stdout)
	}
	return nil
}
