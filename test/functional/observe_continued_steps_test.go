package functional

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/cucumber/godog"
)

// The steps for a watched session that goes on under a new id: one the runner
// continued, whose job entry keeps the first id and names the second, and one
// niwa resume brought back, whose fresh entry has only the second.

func registerObserveContinuedSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^the runner continues session "([^"]*)" as "([^"]*)"$`, theRunnerContinuesSession)
	ctx.Step(`^the next launch of the fake claude runs as session "([^"]*)"$`, theNextLaunchRunsAs)
	ctx.Step(`^the session watcher's next pass records session "([^"]*)" as "([^"]*)", known before as "([^"]*)"$`, theNextPassRecordsTheMove)
	ctx.Step(`^the session watcher's next pass records session "([^"]*)" as "([^"]*)" and names no earlier id$`, theNextPassNamesNoEarlierID)
	ctx.Step(`^no pass recorded session "([^"]*)" as gone$`, noPassRecordedGone)
}

func jobRecordPath(s *testState, sessionID string) string {
	return filepath.Join(s.homeDir, ".claude", "jobs", sessionID[:8], "state.json")
}

// theRunnerContinuesSession leaves what a continuation is assumed to leave:
// the job entry stays in the folder named by the first id, keeps that id in
// sessionId and names the second in resumeSessionId, and the listing shows a
// live process under the second.
func theRunnerContinuesSession(ctx context.Context, first, second string) error {
	s, _, err := observeState(ctx)
	if err != nil {
		return err
	}
	path := jobRecordPath(s, first)
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var job map[string]any
	if err := json.Unmarshal(data, &job); err != nil {
		return fmt.Errorf("the job record at %s: %w", path, err)
	}
	job["resumeSessionId"] = second
	if data, err = json.Marshal(job); err != nil {
		return err
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return err
	}
	return listRow(ctx, first, map[string]any{"state": "working", "pid": 4242, "status": "busy"})
}

// listedSessionID is the id the listing gives the job filed under sessionID:
// the one its record says it goes on under, when it names one.
func listedSessionID(s *testState, sessionID string) string {
	data, err := os.ReadFile(jobRecordPath(s, sessionID))
	if err != nil {
		return sessionID
	}
	var job struct {
		ResumeSessionID string `json:"resumeSessionId"`
	}
	if json.Unmarshal(data, &job) != nil || job.ResumeSessionID == "" {
		return sessionID
	}
	return job.ResumeSessionID
}

// theNextLaunchRunsAs pins the id the installed dispatch fake gives its next
// launch, a resume's included, and leaves the fake itself as it is.
func theNextLaunchRunsAs(ctx context.Context, sessionID string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	s.envOverrides["FAKE_CLAUDE_SESSION_ID"] = sessionID
	return nil
}

func theNextPassRecordsTheMove(ctx context.Context, sessionID, class, before string) error {
	return nextPassNames(ctx, sessionID, class, before)
}

func theNextPassNamesNoEarlierID(ctx context.Context, sessionID, class string) error {
	return nextPassNames(ctx, sessionID, class, "")
}

// nextPassNames checks the class and the previous_session of the session's
// line in the pass after the restart. An empty before wants no such field.
func nextPassNames(ctx context.Context, sessionID, class, before string) error {
	s, newest, err := nextPassReading(ctx, sessionID)
	if err != nil {
		return err
	}
	got, _ := newest.line["previous_session"].(string)
	if _, there := newest.line["previous_session"]; newest.class != class || got != before || there != (before != "") {
		return fmt.Errorf("the pass after the restart recorded session %s as %q with previous_session %v, want %q with %q:\n%s",
			sessionID, newest.class, newest.line["previous_session"], class, before, s.stdout)
	}
	return nil
}

func noPassRecordedGone(ctx context.Context, sessionID string) error {
	s, _, err := observeState(ctx)
	if err != nil {
		return err
	}
	_, readings, err := recordedPasses(s, sessionID)
	if err != nil {
		return err
	}
	if len(readings) == 0 {
		return fmt.Errorf("no pass recorded session %s at all:\n%s", sessionID, s.stdout)
	}
	for _, r := range readings {
		if r.class == "gone" {
			return fmt.Errorf("a pass recorded session %s as gone, though it goes on under another id:\n%s", sessionID, s.stdout)
		}
	}
	return nil
}
