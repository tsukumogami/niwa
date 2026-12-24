package functional

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/cucumber/godog"
)

// The pending-notice steps: the retask worker is made busy, released, or
// given another model the way Claude Code would leave it, and the steps read
// how many changes its record still owes it a notice of.

func registerAuthorityChangeNoticeSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^the retask worker is busy mid-turn$`, theRetaskWorkerIsBusyMidTurn)
	ctx.Step(`^the retask worker ends its turn and its job entry is gone$`, theRetaskWorkerEndsItsTurnAndItsJobEntryIsGone)
	ctx.Step(`^the retask worker's saved model is switched to "([^"]*)"$`, theRetaskWorkersSavedModelIsSwitchedTo)
	ctx.Step(`^I resume the worker by instance name with "([^"]*)"$`, iResumeTheWorkerByInstanceNameWith)
	ctx.Step(`^the worker's authority record owes (\d+) notices?$`, theWorkersAuthorityRecordOwes)
	ctx.Step(`^the worker's last prompt holds "([^"]*)" before "([^"]*)"$`, theWorkersLastPromptHoldsBefore)
	ctx.Step(`^the worker's last prompt holds one notice$`, theWorkersLastPromptHoldsOneNotice)
}

// theRetaskWorkerIsBusyMidTurn gives the worker's row a process with status
// busy, as Claude Code lists a session in the middle of a turn.
func theRetaskWorkerIsBusyMidTurn(ctx context.Context) error {
	_, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	return rs.stub.SetAlive(rs.handle, true, "busy")
}

// theRetaskWorkerEndsItsTurnAndItsJobEntryIsGone takes the worker's process
// away and removes its job entry, as claude rm would, so the session is
// niwa resume's.
func theRetaskWorkerEndsItsTurnAndItsJobEntryIsGone(ctx context.Context) error {
	_, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	if err := rs.stub.SetAlive(rs.handle, false, ""); err != nil {
		return err
	}
	for _, d := range []string{
		filepath.Join(rs.stub.State, "sessions", rs.handle),
		filepath.Join(rs.stub.Home, ".claude", "jobs", rs.handle),
	} {
		if err := os.RemoveAll(d); err != nil {
			return err
		}
	}
	return nil
}

// theRetaskWorkersSavedModelIsSwitchedTo rewrites the options Claude Code
// saved for the worker so they carry --model model, the way a model switch
// inside the session can leave them, in the stub's state and the job state niwa
// reads.
func theRetaskWorkersSavedModelIsSwitchedTo(ctx context.Context, model string) error {
	_, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	respawn := filepath.Join(rs.stub.State, "sessions", rs.handle, "respawn")
	data, err := os.ReadFile(respawn)
	if err != nil {
		return err
	}
	var flags []string
	if len(strings.TrimSpace(string(data))) > 0 {
		if err := json.Unmarshal(data, &flags); err != nil {
			return fmt.Errorf("the stub's saved options don't parse: %w", err)
		}
	}
	switched := []string{}
	for i := 0; i < len(flags); i++ {
		switch {
		case flags[i] == "--model" && i+1 < len(flags):
			i++
		case strings.HasPrefix(flags[i], "--model="):
		default:
			switched = append(switched, flags[i])
		}
	}
	switched = append(switched, "--model", model)
	out, err := json.Marshal(switched)
	if err != nil {
		return err
	}
	if err := os.WriteFile(respawn, out, 0o644); err != nil {
		return err
	}
	jobState := filepath.Join(rs.stub.Home, ".claude", "jobs", rs.handle, "state.json")
	data, err = os.ReadFile(jobState)
	if err != nil {
		return err
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		return err
	}
	doc["respawnFlags"] = switched
	return rs.stub.WriteJobState(rs.handle, doc)
}

// iResumeTheWorkerByInstanceNameWith runs `niwa resume <instance> <prompt>`.
func iResumeTheWorkerByInstanceNameWith(ctx context.Context, prompt string) (context.Context, error) {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return ctx, err
	}
	calls, err := rs.stub.Calls()
	if err != nil {
		return ctx, err
	}
	rs.mark = len(calls)
	return ctx, runNiwa(s, s.workspaceRoot, "niwa resume "+rs.instanceName+" "+prompt)
}

// theWorkersAuthorityRecordOwes checks, in both record copies, how many
// changes the session hasn't been told of.
func theWorkersAuthorityRecordOwes(ctx context.Context, want int) error {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	for _, p := range authorityRecordPaths(s, rs) {
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		c, err := readRecordChange(data)
		if err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		if got := len(c.History) + c.Dropped - c.Noticed; got != want {
			return fmt.Errorf("%s: %d changes pending (history %d, dropped %d, noticed %d), want %d", p, got, len(c.History), c.Dropped, c.Noticed, want)
		}
	}
	return nil
}

func lastWorkerPrompt(ctx context.Context) (string, error) {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return "", err
	}
	prompts, err := rs.transcriptPrompts(s)
	if err != nil {
		return "", err
	}
	if len(prompts) == 0 {
		return "", fmt.Errorf("the worker's transcript holds no prompt")
	}
	return prompts[len(prompts)-1], nil
}

func theWorkersLastPromptHoldsBefore(ctx context.Context, first, second string) error {
	last, err := lastWorkerPrompt(ctx)
	if err != nil {
		return err
	}
	i, j := strings.Index(last, first), strings.Index(last, second)
	if i < 0 || j < 0 || i >= j {
		return fmt.Errorf("the worker's last prompt doesn't hold %q before %q:\n%s", first, second, last)
	}
	return nil
}

// theWorkersLastPromptHoldsOneNotice checks the changes were folded into one
// notice rather than told one after another.
func theWorkersLastPromptHoldsOneNotice(ctx context.Context) error {
	last, err := lastWorkerPrompt(ctx)
	if err != nil {
		return err
	}
	if n := strings.Count(last, "niwa changed the authority this session holds."); n != 1 {
		return fmt.Errorf("the worker's last prompt holds %d notices, want 1:\n%s", n, last)
	}
	return nil
}
