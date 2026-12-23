package functional

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/cucumber/godog"
)

// registerReapMarkedSteps wires the steps the reap-on-a-mark scenarios use:
// finding, removing and checking the launch record a dispatch wrote for a
// session.
func registerReapMarkedSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^the launch record of session "([^"]*)" is removed$`, theLaunchRecordOfSessionIsRemoved)
	ctx.Step(`^the launch record of session "([^"]*)" still exists$`, theLaunchRecordOfSessionStillExists)
}

// launchRecordOfSession is the path of the launch record under the
// workspace root's launch store whose session_id is sessionID, or "" when
// none is.
func launchRecordOfSession(s *testState, sessionID string) (string, error) {
	records, err := filepath.Glob(filepath.Join(s.workspaceRoot, ".niwa-launch", "*.json"))
	if err != nil {
		return "", err
	}
	for _, path := range records {
		data, err := os.ReadFile(path)
		if err != nil {
			return "", err
		}
		var rec struct {
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal(data, &rec); err != nil {
			return "", fmt.Errorf("reading the launch record %s: %w", path, err)
		}
		if rec.SessionID == sessionID {
			return path, nil
		}
	}
	return "", nil
}

func theLaunchRecordOfSessionIsRemoved(ctx context.Context, sessionID string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	path, err := launchRecordOfSession(s, sessionID)
	if err != nil {
		return err
	}
	if path == "" {
		return fmt.Errorf("no launch record names session %s", sessionID)
	}
	return os.Remove(path)
}

func theLaunchRecordOfSessionStillExists(ctx context.Context, sessionID string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	path, err := launchRecordOfSession(s, sessionID)
	if err != nil {
		return err
	}
	if path == "" {
		return fmt.Errorf("no launch record names session %s\nstderr:\n%s", sessionID, s.stderr)
	}
	return nil
}
