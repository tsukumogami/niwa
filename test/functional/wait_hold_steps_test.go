package functional

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/cucumber/godog"

	"github.com/tsukumogami/niwa/internal/workspace"
)

// wait_hold_steps_test.go holds the steps for a session's hold, the record
// niwa wait set writes and retask refuses to override. The scenario writes the
// record directly: the command that sets one runs inside the worker, which
// the stub doesn't run.

func holdPath(s *testState, rs *retaskScenario) string {
	return filepath.Join(workspace.HoldDir(s.workspaceRoot), rs.sessionID+".json")
}

func theRetaskWorkerSetsAHoldWithReason(ctx context.Context, reason string) (context.Context, error) {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return ctx, err
	}
	if err := os.MkdirAll(workspace.HoldDir(s.workspaceRoot), 0o700); err != nil {
		return ctx, err
	}
	data, err := json.Marshal(workspace.Hold{
		Schema:    workspace.HoldSchema,
		SessionID: rs.sessionID,
		Reason:    reason,
		SetAt:     time.Now().UTC().Truncate(time.Second),
	})
	if err != nil {
		return ctx, err
	}
	return ctx, os.WriteFile(holdPath(s, rs), data, 0o600)
}

func iClearTheRetaskWorkersHoldFromOutside(ctx context.Context) (context.Context, error) {
	_, rs, err := retaskState(ctx)
	if err != nil {
		return ctx, err
	}
	// niwa wait clear places its caller: a person's clear runs at a terminal.
	return runAtATerminalTypingTheCode(ctx, "niwa wait clear --session "+rs.sessionID, "", nil)
}

func theRetaskWorkersHoldIsGone(ctx context.Context) error {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	if _, err := os.Stat(holdPath(s, rs)); !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("the hold is still there: %v", err)
	}
	return nil
}

func registerWaitHoldSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^the retask worker sets a hold with reason "([^"]*)"$`, theRetaskWorkerSetsAHoldWithReason)
	ctx.Step(`^I clear the retask worker's hold from outside$`, iClearTheRetaskWorkersHoldFromOutside)
	ctx.Step(`^the retask worker's hold is gone$`, theRetaskWorkersHoldIsGone)
}
