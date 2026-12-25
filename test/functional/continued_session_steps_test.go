package functional

import (
	"context"
	"fmt"
	"os"

	"github.com/cucumber/godog"

	"github.com/tsukumogami/niwa/internal/testutil/claudestub"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// continued_session_steps_test.go holds the steps for a dispatched session
// Claude Code goes on with under a new id. They run on the worker the retask
// steps dispatch, against the copy-rule claude stub.

// callerRecordsHomeVar names the home the test build looks for the agent's
// session records under (testhook.CallerRecordsHome). niwa takes that home
// from the user database, so a scenario that has niwa follow a session to its
// new id sets it before its dispatch: otherwise niwa reads the real records.
const callerRecordsHomeVar = "NIWA_TEST_CALLER_RECORDS_HOME"

func niwaLooksForSessionRecordsUnderTheScenariosHome(ctx context.Context) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	s.envOverrides[callerRecordsHomeVar] = s.homeDir
	return ctx, nil
}

// claudeCodeContinuesTheWorkerUnder makes the stub run the worker's job under
// the new id: the row lists it, the job record keeps the dispatched id and
// names the new one as its resume id, and the transcript goes on under it.
func claudeCodeContinuesTheWorkerUnder(ctx context.Context, running string) (context.Context, error) {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return ctx, err
	}
	if s.envOverrides[callerRecordsHomeVar] != s.homeDir {
		return ctx, fmt.Errorf("the scenario hasn't pointed niwa at its own session records, so niwa would read the real ones")
	}
	if err := rs.stub.AddSession(claudestub.Session{
		Short:     rs.handle,
		SessionID: running,
		StartedAs: rs.sessionID,
		Cwd:       rs.instancePath,
		Alive:     true,
		Status:    "idle",
	}); err != nil {
		return ctx, err
	}
	data, err := os.ReadFile(s.transcriptPath(rs.instancePath, rs.sessionID))
	if err != nil {
		return ctx, err
	}
	return ctx, os.WriteFile(s.transcriptPath(rs.instancePath, running), data, 0o600)
}

func niwasStopNoteIsUnderTheWorkersSessionIDAndNotUnder(ctx context.Context, running string) error {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	root := rootRealPath(s)
	note, err := workspace.ReadStopNote(root, rs.sessionID)
	if err != nil {
		return fmt.Errorf("no stop note under %s: %w", rs.sessionID, err)
	}
	if !note.StoppedOnPurpose() {
		return fmt.Errorf("the stop note under %s doesn't say niwa stop made it: %+v", rs.sessionID, note)
	}
	if note, err := workspace.ReadStopNote(root, running); err == nil {
		return fmt.Errorf("there is a stop note under %s too: %+v", running, note)
	}
	return nil
}

// registerContinuedSessionSteps wires the steps above. Called from
// initializeScenario.
func registerContinuedSessionSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^niwa looks for Claude Code's session records under the scenario's home$`, niwaLooksForSessionRecordsUnderTheScenariosHome)
	ctx.Step(`^Claude Code continues the worker under session "([^"]*)"$`, claudeCodeContinuesTheWorkerUnder)
	ctx.Step(`^niwa's stop note is under the worker's session id and not under "([^"]*)"$`, niwasStopNoteIsUnderTheWorkersSessionIDAndNotUnder)
}
