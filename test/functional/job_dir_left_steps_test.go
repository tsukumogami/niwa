package functional

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/cucumber/godog"
)

// registerJobDirLeftSteps wires the steps for a session whose agent entry is
// gone while its job directory is still on disk.
func registerJobDirLeftSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^the agent entry of session "([^"]*)" is gone and its job directory is left$`, theAgentEntryIsGone)
	ctx.Step(`^the job directory of session "([^"]*)" no longer exists$`, theJobDirectoryNoLongerExists)
}

// theAgentEntryIsGone removes the files the fake claude lists a session from,
// and nothing else, as a removal that broke off leaves a job directory.
func theAgentEntryIsGone(ctx context.Context, sessionID string) error {
	s := getState(ctx)
	if s == nil {
		return errors.New("no test state")
	}
	dir := jobDirOf(s, sessionID)
	if err := os.Remove(filepath.Join(dir, "state.json")); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(dir, "running")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func theJobDirectoryNoLongerExists(ctx context.Context, sessionID string) error {
	s := getState(ctx)
	if s == nil {
		return errors.New("no test state")
	}
	dir := jobDirOf(s, sessionID)
	if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("the command leaves the session's job directory on disk: %s (%v)", dir, err)
	}
	return nil
}
