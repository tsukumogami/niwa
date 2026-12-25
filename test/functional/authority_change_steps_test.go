package functional

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cucumber/godog"
	"github.com/tsukumogami/niwa/internal/testutil/claudestub"
)

// The niwa authority change steps: a person at a terminal, or an agent
// process, changes the retask worker's authority, and the steps read what
// reached its transcript and its two record copies.

func registerAuthorityChangeSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^I run the change "([^"]*)" at a terminal$`, iRunTheChangeAtATerminal)
	ctx.Step(`^I run the change "([^"]*)" at a terminal under an agent process with its variables removed$`, iRunTheChangeUnderAnAgentProcess)
	ctx.Step(`^I run the change "([^"]*)" with no controlling terminal$`, iRunTheChangeWithNoControllingTerminal)
	ctx.Step(`^the worker's authority record holds (\d+) changes by a person with no terminal$`, theRecordHoldsChangesWithNoTerminal)
	ctx.Step(`^the worker's last prompt contains "([^"]*)"$`, theWorkersLastPromptContains)
	ctx.Step(`^the worker's authority record holds one change by a person adding "([^"]*)"$`, theRecordHoldsOneChangeByAPerson)
	ctx.Step(`^the worker's authority record has noticed equal to its history length$`, theRecordHasNoticedEqualToItsHistory)
	ctx.Step(`^I note the worker's authority records$`, iNoteTheWorkersAuthorityRecords)
	ctx.Step(`^the worker's authority records are unchanged$`, theWorkersAuthorityRecordsAreUnchanged)
	ctx.Step(`^the last command woke nothing$`, theLastCommandWokeNothing)
}

// changeCommand fills the placeholders and marks the stub log, so a later
// step can read the calls this command made.
func changeCommand(ctx context.Context, command string) (string, error) {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return "", err
	}
	command, err = checkPlaceholders(s, command)
	if err != nil {
		return "", err
	}
	calls, err := rs.stub.Calls()
	if err != nil {
		return "", err
	}
	rs.mark = len(calls)
	return command, nil
}

func iRunTheChangeAtATerminal(ctx context.Context, command string) (context.Context, error) {
	command, err := changeCommand(ctx, command)
	if err != nil {
		return ctx, err
	}
	return runAtATerminalTypingTheCode(ctx, command, "", nil)
}

func iRunTheChangeWithNoControllingTerminal(ctx context.Context, command string) (context.Context, error) {
	command, err := changeCommand(ctx, command)
	if err != nil {
		return ctx, err
	}
	return iRunWithNoControllingTerminal(ctx, command)
}

func iRunTheChangeUnderAnAgentProcess(ctx context.Context, command string) (context.Context, error) {
	command, err := changeCommand(ctx, command)
	if err != nil {
		return ctx, err
	}
	return iRunAtATerminalUnderAnAgentProcess(ctx, command)
}

func theWorkersLastPromptContains(ctx context.Context, want string) error {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	prompts, err := rs.transcriptPrompts(s)
	if err != nil {
		return err
	}
	if len(prompts) == 0 {
		return fmt.Errorf("the worker's transcript holds no prompt")
	}
	if last := prompts[len(prompts)-1]; !strings.Contains(last, want) {
		return fmt.Errorf("the worker's last prompt lacks %q:\n%s", want, last)
	}
	return nil
}

// authorityRecordPaths are the worker's two record copies: the instance's
// and the workspace root's.
func authorityRecordPaths(s *testState, rs *retaskScenario) []string {
	return []string{
		filepath.Join(rs.instancePath, ".niwa", "authority.json"),
		filepath.Join(s.workspaceRoot, ".niwa-lineage-authority", rs.dispatchID+".json"),
	}
}

// recordChange is the part of a record's change member the steps read.
type recordChange struct {
	History []struct {
		At string `json:"at"`
		By struct {
			Kind string `json:"kind"`
		} `json:"by"`
		Via      string   `json:"via"`
		Evidence string   `json:"evidence"`
		Added    []string `json:"added"`
	} `json:"history"`
	Dropped int `json:"dropped"`
	Noticed int `json:"noticed"`
}

func readRecordChange(data []byte) (*recordChange, error) {
	var doc struct {
		Change *recordChange `json:"change"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	if doc.Change == nil {
		return nil, fmt.Errorf("the record holds no change member:\n%s", data)
	}
	return doc.Change, nil
}

func theRecordHoldsChangesWithNoTerminal(ctx context.Context, want int) error {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	shown, err := runNiwaArgs(s, "authority", "show", "--json", "-C", rs.instancePath)
	if err != nil {
		return err
	}
	c, err := readRecordChange([]byte(shown))
	if err != nil {
		return err
	}
	if len(c.History) != want {
		return fmt.Errorf("the record holds %d history entries, want %d:\n%s", len(c.History), want, shown)
	}
	for _, e := range c.History {
		if e.By.Kind != "person" || e.Via != "no-terminal" || !strings.Contains(e.Evidence, "no controlling terminal, no agent detected; asked by ") {
			return fmt.Errorf("a history entry isn't a person's with no terminal:\n%s", shown)
		}
	}
	return nil
}

func theRecordHoldsOneChangeByAPerson(ctx context.Context, added string) error {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	// The record as niwa authority show prints it.
	shown, err := runNiwaArgs(s, "authority", "show", "--json", "-C", rs.instancePath)
	if err != nil {
		return err
	}
	c, err := readRecordChange([]byte(shown))
	if err != nil {
		return err
	}
	if len(c.History) != 1 {
		return fmt.Errorf("the record holds %d history entries, want 1:\n%s", len(c.History), shown)
	}
	e := c.History[0]
	if e.By.Kind != "person" || e.Via != "terminal" || len(e.Added) != 1 || e.Added[0] != added {
		return fmt.Errorf("the history entry isn't a person's adding %s:\n%s", added, shown)
	}
	at, err := time.Parse(time.RFC3339, e.At)
	if err != nil || at.Location() != time.UTC || !strings.HasSuffix(e.At, "Z") {
		return fmt.Errorf("the entry's at %q isn't RFC 3339 in UTC", e.At)
	}
	// Both copies hold the same bytes.
	paths := authorityRecordPaths(s, rs)
	inst, err := os.ReadFile(paths[0])
	if err != nil {
		return err
	}
	root, err := os.ReadFile(paths[1])
	if err != nil {
		return err
	}
	if !bytes.Equal(inst, root) {
		return fmt.Errorf("the instance's copy and the root's differ:\n%s\n%s", inst, root)
	}
	return nil
}

func theRecordHasNoticedEqualToItsHistory(ctx context.Context) error {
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
		if c.Noticed != len(c.History)+c.Dropped {
			return fmt.Errorf("%s: noticed %d, want %d (history %d, dropped %d)", p, c.Noticed, len(c.History)+c.Dropped, len(c.History), c.Dropped)
		}
	}
	return nil
}

func iNoteTheWorkersAuthorityRecords(ctx context.Context) error {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	s.authorityChangeNoted = map[string][]byte{}
	for _, p := range authorityRecordPaths(s, rs) {
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		s.authorityChangeNoted[p] = data
	}
	return nil
}

func theWorkersAuthorityRecordsAreUnchanged(ctx context.Context) error {
	s, _, err := retaskState(ctx)
	if err != nil {
		return err
	}
	if len(s.authorityChangeNoted) == 0 {
		return fmt.Errorf("no records were noted")
	}
	for p, before := range s.authorityChangeNoted {
		after, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if !bytes.Equal(before, after) {
			return fmt.Errorf("%s changed:\nbefore %s\nafter  %s", p, before, after)
		}
	}
	return nil
}

func theLastCommandWokeNothing(ctx context.Context) error {
	_, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	calls, err := rs.stub.Calls()
	if err != nil {
		return err
	}
	since := calls[rs.mark:]
	if n := claudestub.Count(since, "stop"); n != 0 {
		return fmt.Errorf("the command stopped the worker %d times:\n%s", n, claudestub.Quote(since))
	}
	if n := claudestub.Count(since, "--bg"); n != 0 {
		return fmt.Errorf("the command woke the worker %d times:\n%s", n, claudestub.Quote(since))
	}
	return nil
}
