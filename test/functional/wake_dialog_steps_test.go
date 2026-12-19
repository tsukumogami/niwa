package functional

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/cucumber/godog"

	"github.com/tsukumogami/niwa/internal/testutil/claudestub"
)

// wake_dialog_steps_test.go holds the steps for the wake pass clearing a
// live worker's question dialog once the need it asks is settled.

func registerWakeDialogSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^the retask worker stands on a question dialog asking need "([^"]*)"$`, theRetaskWorkerStandsOnATaggedQuestionDialog)
	ctx.Step(`^the retask worker was stopped (\d+) times?$`, theRetaskWorkerWasStoppedTimes)
	ctx.Step(`^the worker's transcript ends with a wake turn for wait "([^"]*)" saying need "([^"]*)" is settled$`, theTranscriptEndsWithANeedWakeTurn)
	ctx.Step(`^the worker's ledger holds (\d+) "([^"]*)" entr(?:y|ies)$`, theWorkersLedgerHoldsEntries)
}

// theRetaskWorkerStandsOnATaggedQuestionDialog puts the worker on a question
// dialog: its row reads waiting, and its transcript ends on an open
// AskUserQuestion call whose question carries need's tag.
func theRetaskWorkerStandsOnATaggedQuestionDialog(ctx context.Context, need string) error {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	if err := rs.stub.SetWaitingOn(rs.handle, "input needed"); err != nil {
		return err
	}
	line, err := json.Marshal(map[string]any{
		"type": "assistant", "uuid": "turn-question",
		"message": map[string]any{"role": "assistant", "stop_reason": "tool_use", "content": []any{map[string]any{
			"type": "tool_use", "id": "toolu_q", "name": "AskUserQuestion",
			"input": map[string]any{"questions": []any{map[string]any{"question": "Which way? [need " + need + "]", "header": "Way", "options": []any{map[string]any{"label": "left"}, map[string]any{"label": "right"}}}}},
		}}},
	})
	if err != nil {
		return err
	}
	f, err := os.OpenFile(s.transcriptPath(rs.instancePath, rs.sessionID), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(line, '\n'))
	return err
}

func theRetaskWorkerWasStoppedTimes(ctx context.Context, want int) error {
	_, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	calls, err := rs.stub.Calls()
	if err != nil {
		return err
	}
	if n := claudestub.Count(calls, "stop", rs.handle); n != want {
		return fmt.Errorf("the stub saw %d stops of %s, want %d:\n%s", n, rs.handle, want, claudestub.Quote(calls))
	}
	return nil
}

func theTranscriptEndsWithANeedWakeTurn(ctx context.Context, waitID, need string) error {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	prompts, err := rs.transcriptPrompts(s)
	if err != nil {
		return err
	}
	head := "niwa wake: wait " + waitID + " has a met item."
	settled := "Need " + need + " is settled."
	if len(prompts) == 0 {
		return fmt.Errorf("session %s's transcript holds no prompt", rs.sessionID)
	}
	last := prompts[len(prompts)-1]
	if !strings.Contains(last, head) || !strings.Contains(last, settled) {
		return fmt.Errorf("session %s's transcript ends with %q, want a wake turn holding %q and %q", rs.sessionID, last, head, settled)
	}
	return nil
}

// theWorkersLedgerHoldsEntries counts the worker's session-state ledger
// entries of kind.
func theWorkersLedgerHoldsEntries(ctx context.Context, want int, kind string) error {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(filepath.Join(s.workspaceRoot, ".niwa-launch", "session-state", rs.sessionID+".json"))
	if err != nil {
		if want == 0 && os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("no session-state file for the worker: %w", err)
	}
	var st struct {
		Ledger []struct {
			Kind string `json:"kind"`
		} `json:"ledger"`
	}
	if err := json.Unmarshal(data, &st); err != nil {
		return fmt.Errorf("the session-state file doesn't parse: %w", err)
	}
	n := 0
	for _, e := range st.Ledger {
		if e.Kind == kind {
			n++
		}
	}
	if n != want {
		return fmt.Errorf("the worker's ledger holds %d %q entries, want %d: %s", n, kind, want, data)
	}
	return nil
}
