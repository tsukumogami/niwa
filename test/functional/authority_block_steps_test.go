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

// authority_block_steps_test.go holds the steps for the authority block a
// dispatch puts at the head of the worker's first prompt. They read the
// prompt the dispatch fake claude recorded as its last argv element, so like
// every launch-argv step they see the last launch only: a scenario that
// dispatches twice asserts between the dispatches.

// blockHeader is the block's first line, copied from internal/authority so a
// change to it is a visible change to this suite too.
const blockHeader = "niwa authority (read again with: niwa authority check)"

func registerAuthorityBlockSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^I dispatch with no prompt text and "([^"]*)" from the workspace root$`, iDispatchWithNoPromptText)
	ctx.Step(`^the launched claude prompt is the authority block alone$`, theLaunchedPromptIsTheBlockAlone)
	ctx.Step(`^the launched claude prompt starts with the authority block$`, theLaunchedPromptStartsWithTheBlock)
	ctx.Step(`^the launched claude prompt has the line "([^"]*)"$`, theLaunchedPromptHasTheLine)
	ctx.Step(`^the launched claude prompt names "([^"]*)" as its parent by its address$`, theLaunchedPromptNamesItsParentByAddress)
	ctx.Step(`^the launched claude prompt's Parent line is the one the own check of "([^"]*)" gives$`, theParentLineMatchesTheCheck)
	ctx.Step(`^the session of "([^"]*)" starts with source "([^"]*)" at its instance root$`, theSessionStartsWithSource)
	ctx.Step(`^the session context holds the layout and no authority block$`, theSessionContextHoldsNoBlock)
	ctx.Step(`^the session context ends with the launched claude prompt's authority block, once$`, theSessionContextEndsWithTheLaunchBlock)
}

// theSessionStartsWithSource pipes the SessionStart payload Claude Code
// hands the instance-root hook into `niwa instance context`, run from the
// kept dispatch's instance root, for its session and the given source. No
// agent runs: the payload is what a resumed, cleared or compacted worker's
// hook would read.
func theSessionStartsWithSource(ctx context.Context, name, source string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	k, err := kept(s, name)
	if err != nil {
		return ctx, err
	}
	payload, err := json.Marshal(map[string]string{
		"hook_event_name": "SessionStart",
		"session_id":      k.session,
		"cwd":             k.instance,
		"transcript_path": filepath.Join(s.tmpDir, k.session+".jsonl"),
		"source":          source,
	})
	if err != nil {
		return ctx, err
	}
	return ctx, runNiwaWithStdin(s, k.instance, "niwa instance context", string(payload))
}

// sessionContext is the additionalContext the last `niwa instance context`
// printed, after checking it exited 0 with the instance's layout first.
func sessionContext(ctx context.Context) (string, error) {
	s := getState(ctx)
	if s == nil {
		return "", fmt.Errorf("no test state")
	}
	if s.exitCode != 0 {
		return "", fmt.Errorf("niwa instance context exited %d\n%s%s", s.exitCode, s.stdout, s.stderr)
	}
	var doc struct {
		HookSpecificOutput struct {
			HookEventName     string `json:"hookEventName"`
			AdditionalContext string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(s.stdout), &doc); err != nil || doc.HookSpecificOutput.HookEventName != "SessionStart" {
		return "", fmt.Errorf("the hook printed no SessionStart document (%v):\n%s", err, s.stdout)
	}
	text := doc.HookSpecificOutput.AdditionalContext
	if !strings.HasPrefix(text, "This directory is a niwa instance root.") {
		return "", fmt.Errorf("the context doesn't start with the instance layout:\n%s", text)
	}
	return text, nil
}

func theSessionContextHoldsNoBlock(ctx context.Context) error {
	text, err := sessionContext(ctx)
	if err != nil {
		return err
	}
	if strings.Contains(text, blockHeader) {
		return fmt.Errorf("the context holds an authority block:\n%s", text)
	}
	return nil
}

// theSessionContextEndsWithTheLaunchBlock wants the context to end with the
// block the launch prompt carried, set off by a blank line, and to hold its
// header once.
func theSessionContextEndsWithTheLaunchBlock(ctx context.Context) error {
	text, err := sessionContext(ctx)
	if err != nil {
		return err
	}
	_, p, err := promptLines(ctx)
	if err != nil {
		return err
	}
	block, _, _ := strings.Cut(p, "\n\n")
	block += "\n"
	if n := strings.Count(text, blockHeader); n != 1 {
		return fmt.Errorf("the context holds the block header %d times, want once:\n%s", n, text)
	}
	if !strings.HasSuffix(text, "\n\n"+block) {
		return fmt.Errorf("the context doesn't end with the launch's block:\n%s\nwant it to end with:\n%s", text, block)
	}
	return nil
}

// iDispatchWithNoPromptText runs `niwa dispatch "" --detach <flags>` from the
// workspace root. The empty argument can't be written through the
// whitespace-split command steps, so it is passed here as its own element.
func iDispatchWithNoPromptText(ctx context.Context, flags string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	args := append([]string{"dispatch", "", "--detach"}, strings.Fields(flags)...)
	if err := runNiwaElements(s, s.workspaceRoot, args); err != nil {
		return ctx, err
	}
	recordDispatchInstance(s, "dispatch")
	return ctx, nil
}

// launchedPrompt is the prompt the last launch carried: the argv element
// after the `--` separator.
func launchedPrompt(s *testState) (string, error) {
	elems, err := launchedClaudeArgvElements(s)
	if err != nil {
		return "", err
	}
	for i, e := range elems {
		if e == "--" && i+1 < len(elems) {
			return elems[len(elems)-1], nil
		}
	}
	return "", fmt.Errorf("the launch carried no prompt after --: %q", elems)
}

func promptLines(ctx context.Context) (*testState, string, error) {
	s := getState(ctx)
	if s == nil {
		return nil, "", fmt.Errorf("no test state")
	}
	p, err := launchedPrompt(s)
	if err != nil {
		return s, "", err
	}
	if !strings.HasPrefix(p, blockHeader+"\n") {
		return s, p, fmt.Errorf("the prompt doesn't start with the authority block:\n%s", p)
	}
	return s, p, nil
}

func theLaunchedPromptStartsWithTheBlock(ctx context.Context) error {
	_, _, err := promptLines(ctx)
	return err
}

// theLaunchedPromptIsTheBlockAlone: with no prompt text the worker gets the
// block, its last statement and the blank line that ends it, and nothing
// after.
func theLaunchedPromptIsTheBlockAlone(ctx context.Context) error {
	_, p, err := promptLines(ctx)
	if err != nil {
		return err
	}
	if !strings.HasSuffix(p, "\n\n") || strings.Count(p, "\n\n") != 1 {
		return fmt.Errorf("the prompt holds more than the block:\n%s", p)
	}
	if !strings.Contains(p, "\nAuthority: ") {
		return fmt.Errorf("the block has no Authority line:\n%s", p)
	}
	return nil
}

func hasPromptLine(p, line string) bool {
	for _, l := range strings.Split(p, "\n") {
		if l == line {
			return true
		}
	}
	return false
}

func promptLine(p, label string) string {
	for _, l := range strings.Split(p, "\n") {
		if strings.HasPrefix(l, label) {
			return l
		}
	}
	return ""
}

func theLaunchedPromptHasTheLine(ctx context.Context, line string) error {
	_, p, err := promptLines(ctx)
	if err != nil {
		return err
	}
	if !hasPromptLine(p, line) {
		return fmt.Errorf("the block has no line %q:\n%s", line, p)
	}
	return nil
}

// theLaunchedPromptNamesItsParentByAddress reads the session name the kept
// dispatch's mapping recorded and wants the Parent and Escalation target lines
// to give it, with its session id and an observed link.
func theLaunchedPromptNamesItsParentByAddress(ctx context.Context, name string) error {
	s, p, err := promptLines(ctx)
	if err != nil {
		return err
	}
	k, err := kept(s, name)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(filepath.Join(s.workspaceRoot, ".niwa", "sessions", k.session+".json"))
	if err != nil {
		return fmt.Errorf("reading the mapping of %q: %w", name, err)
	}
	var m struct {
		SessionName string `json:"session_name"`
	}
	if err := json.Unmarshal(data, &m); err != nil || m.SessionName == "" {
		return fmt.Errorf("the mapping of %q records no session name (%v):\n%s", name, err, data)
	}
	for _, want := range []string{
		fmt.Sprintf(`Parent: "%s" (session "%s", link observed)`, m.SessionName, k.session),
		fmt.Sprintf(`Escalation target: "%s"`, m.SessionName),
	} {
		if !hasPromptLine(p, want) {
			return fmt.Errorf("the block has no line %q:\n%s", want, p)
		}
	}
	return nil
}

// theParentLineMatchesTheCheck runs the kept dispatch's own
// `niwa authority check --json` and wants the launch's Parent line to say
// what its parent object says.
func theParentLineMatchesTheCheck(ctx context.Context, name string) error {
	s, p, err := promptLines(ctx)
	if err != nil {
		return err
	}
	k, err := kept(s, name)
	if err != nil {
		return err
	}
	if err := runNiwaElements(s, s.workspaceRoot, []string{"authority", "check", "--json", "--session", k.session, "-C", k.instance}); err != nil {
		return err
	}
	if s.exitCode != 0 {
		return fmt.Errorf("the check exited %d\n%s%s", s.exitCode, s.stdout, s.stderr)
	}
	var doc struct {
		State  string `json:"state"`
		Parent struct {
			SessionID     string `json:"session_id"`
			SessionSource string `json:"session_source"`
			SessionName   string `json:"session_name"`
		} `json:"parent"`
	}
	if err := json.Unmarshal([]byte(s.stdout), &doc); err != nil || doc.State != "bound" || doc.Parent.SessionName == "" {
		return fmt.Errorf("the check names no bound parent with an address (%v):\n%s", err, s.stdout)
	}
	want := fmt.Sprintf(`Parent: "%s" (session "%s", link %s)`, doc.Parent.SessionName, doc.Parent.SessionID, doc.Parent.SessionSource)
	if got := promptLine(p, "Parent: "); got != want {
		return fmt.Errorf("the launch's Parent line is %q, the worker's check gives %q", got, want)
	}
	return nil
}
