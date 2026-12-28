package functional

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/cucumber/godog"
)

func registerGateRecordSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^the gate hook decides "([^"]*)" for session "([^"]*)"$`, theGateHookDecides)
	ctx.Step(`^the gate record shows, in this order:$`, theGateRecordShows)
	ctx.Step(`^the output leaves out "([^"]*)"$`, theOutputLeavesOut)
}

// theGateHookDecides gives the hook the payload Claude Code sends before a
// Bash call in the dispatch instance. The command is only decided, never run.
func theGateHookDecides(ctx context.Context, command, sessionID string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	if s.lastDispatchInstancePath == "" {
		return ctx, fmt.Errorf("no dispatch instance")
	}
	payload, err := json.Marshal(map[string]any{
		"hook_event_name": "PreToolUse",
		"session_id":      sessionID,
		"cwd":             s.lastDispatchInstancePath,
		"permission_mode": "default",
		"tool_name":       "Bash",
		"tool_input":      map[string]string{"command": command},
	})
	if err != nil {
		return ctx, err
	}
	return ctx, runNiwaWithStdin(s, s.lastDispatchInstancePath, "niwa gate hook -C "+s.lastDispatchInstancePath, string(payload))
}

// theGateRecordShows checks that the record's lines are the table's, in
// order, each without its time and with its columns' spaces folded.
func theGateRecordShows(ctx context.Context, table *godog.Table) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	entries, _, _ := strings.Cut(s.stdout, "\n\n")
	lines := strings.Split(entries, "\n")
	if len(lines) != len(table.Rows) {
		return fmt.Errorf("%d lines, want %d:\n%s", len(lines), len(table.Rows), s.stdout)
	}
	for i, row := range table.Rows {
		fields := strings.Fields(lines[i])
		if len(fields) < 3 {
			return fmt.Errorf("line %d is %q", i+1, lines[i])
		}
		if got := strings.Join(fields[2:], " "); got != row.Cells[0].Value {
			return fmt.Errorf("line %d is %q, want %q", i+1, got, row.Cells[0].Value)
		}
	}
	return nil
}

func theOutputLeavesOut(ctx context.Context, text string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	if strings.Contains(s.stdout+s.stderr, text) {
		return fmt.Errorf("the output holds %q:\n%s%s", text, s.stdout, s.stderr)
	}
	return nil
}
