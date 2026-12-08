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
	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/testutil/claudestub"
)

// The steps of session-watcher-act.feature: an armed host's watcher getting
// a dispatched worker that stands on a permission prompt moving, through
// retask's path, against the copy-rule stub of Claude Code.

func registerObserveActSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^the copy-rule claude stub serves the session watcher too$`, theStubServesTheWatcher)
	ctx.Step(`^the retask worker stands on a permission prompt$`, theRetaskWorkerStandsOnAPermissionPrompt)
	ctx.Step(`^the worker's ledger holds an observe entry$`, theWorkersLedgerHoldsAnObserveEntry)
	ctx.Step(`^the worker was stopped and woken in place with the observer's message$`, theWorkerWasWokenWithTheObserversMessage)
	ctx.Step(`^the session watcher's next pass decides "([^"]*)" with reason "([^"]*)" for the retask worker on "([^"]*)"$`, theNextPassDecidesForTheWorker)
	ctx.Step(`^the session watcher is restarted with (\d+) minutes passed since the retask worker's dialog was first seen$`, theWatcherRestartsLaterForTheWorker)
}

func theNextPassDecidesForTheWorker(ctx context.Context, decision, reason, class string) error {
	_, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	return theNextPassDecides(ctx, decision, reason, rs.sessionID, class)
}

func theWatcherRestartsLaterForTheWorker(ctx context.Context, minutes int) error {
	_, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	return theWatcherRestartsLater(ctx, minutes, rs.sessionID)
}

// observerMessageStart is how the observer's fixed wake message begins.
const observerMessageStart = "niwa's observer stopped this session because a dialog stood with nobody there to answer it."

// theStubServesTheWatcher puts wrappers in front of the stub's claude and
// koto that carry the stub's state and log paths themselves. The watcher
// runs with an environment of its own that drops FAKE_CLAUDE_STATE and
// FAKE_CLAUDE_LOG, and its acting runs both programs.
func theStubServesTheWatcher(ctx context.Context) (context.Context, error) {
	_, rs, err := retaskState(ctx)
	if err != nil {
		return ctx, err
	}
	for _, name := range []string{"claude", "koto"} {
		path := filepath.Join(rs.stub.BinDir, name)
		real := path + "-stub.sh"
		if err := os.Rename(path, real); err != nil {
			return ctx, err
		}
		wrapper := fmt.Sprintf("#!/bin/sh\nFAKE_CLAUDE_STATE=%s\nFAKE_CLAUDE_LOG=%s\nexport FAKE_CLAUDE_STATE FAKE_CLAUDE_LOG\nexec /bin/sh %s \"$@\"\n",
			shellQuote(rs.stub.State), shellQuote(rs.stub.Log), shellQuote(real))
		if err := os.WriteFile(path, []byte(wrapper), 0o755); err != nil {
			return ctx, err
		}
	}
	return ctx, nil
}

// theRetaskWorkerStandsOnAPermissionPrompt makes the dispatched worker stand
// on a sandbox request, and ends its transcript on the tool call the request
// is for.
func theRetaskWorkerStandsOnAPermissionPrompt(ctx context.Context) error {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	if err := rs.stub.SetWaitingOn(rs.handle, "sandbox request"); err != nil {
		return err
	}
	path := sessionattach.TranscriptPath(s.homeDir, rs.instancePath, rs.sessionID)
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString(`{"type":"assistant","uuid":"turn-tool","message":{"role":"assistant","stop_reason":"tool_use","content":[{"type":"tool_use","id":"toolu_1","name":"Bash","input":{}}]}}` + "\n")
	return err
}

// theWorkersLedgerHoldsAnObserveEntry reads the worker's session-state file
// for an observe entry, the record of the watcher's wake.
func theWorkersLedgerHoldsAnObserveEntry(ctx context.Context) error {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	path := filepath.Join(s.workspaceRoot, ".niwa-launch", "session-state", rs.sessionID+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("no session-state file for the worker: %w", err)
	}
	var st struct {
		Ledger []struct {
			At   time.Time `json:"at"`
			Kind string    `json:"kind"`
		} `json:"ledger"`
	}
	if err := json.Unmarshal(data, &st); err != nil {
		return fmt.Errorf("the session-state file doesn't parse: %w", err)
	}
	for _, e := range st.Ledger {
		if e.Kind == "observe" {
			return nil
		}
	}
	return fmt.Errorf("the worker's ledger holds no observe entry: %s", data)
}

// theWorkerWasWokenWithTheObserversMessage checks the stub saw one stop and
// one wake of the worker's own session, and that the wake's prompt, the
// transcript's last, carries the observer's fixed message.
func theWorkerWasWokenWithTheObserversMessage(ctx context.Context) error {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	calls, err := rs.stub.Calls()
	if err != nil {
		return err
	}
	if n := claudestub.Count(calls, "stop", rs.handle); n != 1 {
		return fmt.Errorf("the stub saw %d stops of %s, want 1:\n%s", n, rs.handle, claudestub.Quote(calls))
	}
	if n := claudestub.Count(calls, "--bg", "--resume", rs.sessionID); n != 1 {
		return fmt.Errorf("the stub saw %d wakes of %s, want 1:\n%s", n, rs.sessionID, claudestub.Quote(calls))
	}
	prompts, err := rs.transcriptPrompts(s)
	if err != nil {
		return err
	}
	if len(prompts) == 0 || !strings.Contains(prompts[len(prompts)-1], observerMessageStart) {
		return fmt.Errorf("the worker's transcript holds %q, want it to end with the observer's message", prompts)
	}
	return nil
}
