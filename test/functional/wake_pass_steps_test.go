package functional

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/tsukumogami/niwa/internal/testutil/claudestub"
)

// wake_pass_steps_test.go holds the steps for `niwa wake run`, run against
// the copy-rule claude stub and a dispatched retask worker (retask_steps_test.go)
// with a stand-in waits command in the workspace in place of koto.

func registerWakePassSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^I run niwa wake run from the workspace root$`, iRunNiwaWakeRun)
	ctx.Step(`^the last wake run woke the worker (\d+) times?$`, theLastWakeRunWokeTheWorker)
	ctx.Step(`^the worker's transcript ends with the wake turn for wait "([^"]*)" met at "([^"]*)"$`, theTranscriptEndsWithTheWakeTurn)
	ctx.Step(`^the worker's transcript holds (\d+) wake turns?$`, theTranscriptHoldsWakeTurns)
	ctx.Step(`^niwa sessions --json shows the worker's wake state "([^"]*)" for wait "([^"]*)"$`, sessionsShowsTheWorkersWake)
	ctx.Step(`^niwa sessions --json shows the worker's wake state "([^"]*)" with reason "([^"]*)" for wait "([^"]*)"$`, sessionsShowsTheWorkersWakeWithReason)
	ctx.Step(`^the wake log holds (\d+) "([^"]*)" lines? for wait "([^"]*)"$`, theWakeLogHolds)
	ctx.Step(`^the worker has no wake record$`, theWorkerHasNoWakeRecord)
	ctx.Step(`^no koto is on PATH from here on$`, noKotoIsOnPathFromHereOn)
	ctx.Step(`^a task notification lands in the worker's transcript$`, aTaskNotificationLands)
	ctx.Step(`^the worker's turns are dated and labelled as Claude Code writes them$`, theWorkersTurnsAreDatedAndLabelled)
}

// theWorkersTurnsAreDatedAndLabelled gives each prompt in the worker's
// transcript a time a minute ago and a person's label. The stub writes
// neither, and niwa can't tell who sent such a prompt, or when, so it would
// hold a stopped worker as release-unknown.
func theWorkersTurnsAreDatedAndLabelled(ctx context.Context) (context.Context, error) {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return ctx, err
	}
	path := s.transcriptPath(rs.instancePath, rs.sessionID)
	data, err := os.ReadFile(path)
	if err != nil {
		return ctx, err
	}
	at := time.Now().Add(-time.Minute).UTC().Format(time.RFC3339Nano)
	var out strings.Builder
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var turn map[string]any
		if err := json.Unmarshal([]byte(line), &turn); err != nil {
			return ctx, fmt.Errorf("transcript line %q: %w", line, err)
		}
		turn["timestamp"], turn["turnOrigin"] = at, "human"
		b, err := json.Marshal(turn)
		if err != nil {
			return ctx, err
		}
		out.Write(b)
		out.WriteByte('\n')
	}
	return ctx, os.WriteFile(path, []byte(out.String()), 0o600)
}

// aTaskNotificationLands adds the turn Claude Code gives a session when a
// background task of its ends, dated now.
func aTaskNotificationLands(ctx context.Context) (context.Context, error) {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return ctx, err
	}
	f, err := os.OpenFile(s.transcriptPath(rs.instancePath, rs.sessionID), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		return ctx, err
	}
	_, err = f.WriteString(claudeTranscriptTurn(time.Now(), "task_notification", "a background task ended"))
	return ctx, errors.Join(err, f.Close())
}

// noKotoIsOnPathFromHereOn takes koto off the PATH niwa runs with once the
// worker is dispatched (dispatch itself checks koto's version): the copy-rule
// stub's koto and the shared one, and any on the inherited PATH.
func noKotoIsOnPathFromHereOn(ctx context.Context) (context.Context, error) {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return ctx, err
	}
	if err := os.Remove(filepath.Join(rs.stub.BinDir, "koto")); err != nil && !os.IsNotExist(err) {
		return ctx, err
	}
	if s.pathPrefix != rs.stub.BinDir {
		return ctx, fmt.Errorf("the PATH prefix is %s, not the stub's bin directory", s.pathPrefix)
	}
	return noWorkflowEngineIsOnPath(ctx)
}

func iRunNiwaWakeRun(ctx context.Context) (context.Context, error) {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return ctx, err
	}
	calls, err := rs.stub.Calls()
	if err != nil {
		return ctx, err
	}
	rs.mark = len(calls)
	if err := runNiwa(s, s.workspaceRoot, "niwa wake run"); err != nil {
		return ctx, err
	}
	if s.exitCode != 0 {
		return ctx, fmt.Errorf("niwa wake run exited %d:\nstdout:\n%s\nstderr:\n%s", s.exitCode, s.stdout, s.stderr)
	}
	return ctx, nil
}

// theLastWakeRunWokeTheWorker counts the resumes of the worker's session the
// last wake run made.
func theLastWakeRunWokeTheWorker(ctx context.Context, want int) error {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	calls, err := rs.stub.Calls()
	if err != nil {
		return err
	}
	n := 0
	for _, c := range calls[rs.mark:] {
		if claudestub.HasPrefix(c, "--bg", "--resume") && len(c) > 2 && c[2] == rs.sessionID {
			n++
		}
	}
	if n != want {
		return fmt.Errorf("the last wake run resumed session %s %d times, want %d\nstdout:\n%s\nstderr:\n%s\ncalls:\n%s",
			rs.sessionID, n, want, s.stdout, s.stderr, claudestub.Quote(calls[rs.mark:]))
	}
	return nil
}

func wakeTurn(waitID, at string) string {
	return "niwa wake: wait " + waitID + " has a met item.\nMet: time " + at
}

func theTranscriptEndsWithTheWakeTurn(ctx context.Context, waitID, at string) error {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	prompts, err := rs.transcriptPrompts(s)
	if err != nil {
		return err
	}
	want := wakeTurn(waitID, at)
	if len(prompts) == 0 || wakeTask(prompts[len(prompts)-1]) != want {
		return fmt.Errorf("session %s's transcript holds %q, want it to end with %q", rs.sessionID, prompts, want)
	}
	return nil
}

func theTranscriptHoldsWakeTurns(ctx context.Context, want int) error {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	prompts, err := rs.transcriptPrompts(s)
	if err != nil {
		return err
	}
	n := 0
	for _, p := range prompts {
		if t := wakeTask(p); strings.HasPrefix(t, "niwa wake: wait ") || strings.Contains(t, "\n\nniwa wake: wait ") {
			n++
		}
	}
	if n != want {
		return fmt.Errorf("session %s's transcript holds %d wake turns, want %d: %q", rs.sessionID, n, want, prompts)
	}
	return nil
}

func sessionsShowsTheWorkersWake(ctx context.Context, state, waitID string) error {
	return sessionsShowsTheWorkersWakeWithReason(ctx, state, "", waitID)
}

// sessionsShowsTheWorkersWakeWithReason checks the worker's wake object, its
// reason included when reason is set.
func sessionsShowsTheWorkersWakeWithReason(ctx context.Context, state, reason, waitID string) error {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	stdout, stderr, code := s.stdout, s.stderr, s.exitCode
	defer func() { s.stdout, s.stderr, s.exitCode = stdout, stderr, code }()
	if err := runNiwa(s, s.workspaceRoot, "niwa sessions --json"); err != nil {
		return err
	}
	if s.exitCode != 0 {
		return fmt.Errorf("niwa sessions --json exited %d:\n%s", s.exitCode, s.stderr)
	}
	var doc struct {
		Sessions []struct {
			Session struct {
				SessionID string `json:"session_id"`
			} `json:"session"`
			Wake *struct {
				State  string `json:"state"`
				Reason string `json:"reason"`
				WaitID string `json:"wait_id"`
				Since  string `json:"since"`
			} `json:"wake"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal([]byte(s.stdout), &doc); err != nil {
		return fmt.Errorf("parsing niwa sessions --json: %w\n%s", err, s.stdout)
	}
	for _, row := range doc.Sessions {
		if row.Session.SessionID != rs.sessionID {
			continue
		}
		if row.Wake == nil || row.Wake.State != state || row.Wake.WaitID != waitID || row.Wake.Since == "" || (reason != "" && row.Wake.Reason != reason) {
			return fmt.Errorf("session %s's row has wake %+v, want state %q (reason %q) for wait %q with a since:\n%s", rs.sessionID, row.Wake, state, reason, waitID, s.stdout)
		}
		return nil
	}
	return fmt.Errorf("niwa sessions --json has no row for session %s:\n%s", rs.sessionID, s.stdout)
}

func theWakeLogHolds(ctx context.Context, want int, event, waitID string) error {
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
			Schema string `json:"schema"`
			Event  string `json:"event"`
			WaitID string `json:"wait_id"`
		}
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			return fmt.Errorf("a wake log line doesn't parse: %q", line)
		}
		if e.Schema != "niwa.wake.log/v1" {
			return fmt.Errorf("a wake log line has schema %q: %q", e.Schema, line)
		}
		if e.Event == event && e.WaitID == waitID {
			n++
		}
	}
	if n != want {
		return fmt.Errorf("the wake log holds %d %q lines for wait %s, want %d:\n%s", n, event, waitID, want, s.stdout)
	}
	return nil
}

func theWorkerHasNoWakeRecord(ctx context.Context) error {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	path := filepath.Join(s.homeDir, ".niwa", "wake", "sessions", rs.sessionID+".json")
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		return fmt.Errorf("session %s has a wake record at %s (%v)", rs.sessionID, path, err)
	}
	return nil
}
