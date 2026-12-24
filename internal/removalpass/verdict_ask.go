package removalpass

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/tsukumogami/niwa/internal/removal"
)

// VerdictPassFunc is the pass Verdicts runs. A test swaps it to hand back
// verdicts of its own.
var VerdictPassFunc = Run

// SettingsInvalidError is Verdicts' error when the workspace's removal
// settings are invalid. The pass has printed why to scope.Out.
type SettingsInvalidError struct{ Err error }

func (e *SettingsInvalidError) Error() string {
	return "the workspace's removal settings are invalid: " + e.Err.Error()
}

func (e *SettingsInvalidError) Unwrap() error { return e.Err }

// Verdicts asks what a reap would do with every instance of the workspace, or
// with the one scope.Instance names, and removes nothing. It is the one way
// to a removal verdict: niwa reap --verdict-only and the library's
// RemovalVerdict both call it.
//
// The pass has no shared deadline here: each instance gets a budget of its
// own, so every instance is judged or named as cut short however many there
// are. An error means there is no answer: the pass couldn't run, the removal
// settings are invalid (*SettingsInvalidError), a named instance has no unit
// to judge, or ctx ended first.
//
// The *LookupStop is why the pass stopped asking GitHub about pull requests
// before it was done, nil when it didn't. Each call counts its own requests.
func Verdicts(ctx context.Context, workspaceRoot string, scope PassScope) ([]UnitVerdict, *LookupStop, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	scope.Now, scope.NoPassDeadline = time.Now(), true
	res, err := VerdictPassFunc(ctx, workspaceRoot, PassVerdictOnly, scope)
	if ctx.Err() != nil {
		// What it cut short reads as a check that couldn't run, which isn't
		// what a caller that gave up asked about.
		return nil, nil, ctx.Err()
	}
	if err != nil {
		return nil, nil, err
	}
	if res.SettingsInvalid {
		return nil, nil, &SettingsInvalidError{Err: res.SettingsErr}
	}
	if scope.Instance != "" && len(res.Verdicts) == 0 {
		// The instance was named and listed, yet the pass found no unit
		// for it (it went away, or has no readable record). An empty
		// document would read as a workspace with nothing to judge.
		return nil, nil, fmt.Errorf("no unit to judge for instance %q: it has no readable instance record or it was removed since", scope.Instance)
	}
	return res.Verdicts, res.LookupStop, nil
}

// JobsRoot resolves a pass's jobs root once, as Claude Code resolves
// it: under CLAUDE_CONFIG_DIR when the variable is set, ~/.claude/jobs
// otherwise. The pass reads liveness and finds each unit's job directory
// under this one root. A home directory that can't be resolved is an
// error whatever the variable says, so the pass keeps every unit with the
// reason named rather than guess where Claude Code keeps its sessions.
func JobsRoot(homeDir func() (string, error)) (string, error) {
	home, err := homeDir()
	if err != nil {
		return "", fmt.Errorf("the home directory can't be resolved: %v", err)
	}
	return removal.ResolveJobsRoot(os.LookupEnv, home)
}
