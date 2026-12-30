package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// retireResult is what reapOneUnit did with its unit: removed, or kept with
// the check or refusal that kept it and the paths the check named, or kept
// by a step after the rule that disagreed with the mark.
type retireResult struct {
	Removed bool
	Outcome removalpass.UnitOutcome
	// MarkedBy is the attribution on the mark niwa retire wrote, nil when
	// the mark carries none.
	MarkedBy *attribution.Attribution
	// Ended is the on-reap run niwa retire made for each session of a kept
	// unit; empty when the unit was removed or no command is declared.
	Ended []retireEnd
}

// oneUnitJobsRoot is the Claude Code jobs root a one-unit command reads: the
// one reapOneUnit and niwa retire check liveness against. A test points it
// at its own directory.
var oneUnitJobsRoot = func() (string, error) {
	return removal.ResolveJobsRoot(os.LookupEnv, enginebase.HomeDir())
}

// reapOneUnit takes one instance through the pass's acting path outside an
// all-unit pass, for a command that names the unit itself. It reads the unit
// as stopped and marked, or as a deleted session's, makes the same
// launch-record check, asks the gate under step, vets each session's job
// directory, and flips the instance to removing and removes it, its
// worktrees first, exactly as the pass does. It has no all-unit deadline:
// each step keeps its own bound (the gate's budget, the vet's ten seconds,
// claude's timeouts). When lockHeld is true the caller holds the instance's
// lock already and it isn't taken again.
func reapOneUnit(ctx context.Context, workspaceRoot, instancePath, step string, lockHeld bool) (retireResult, error) {
	var res retireResult
	cfg, cfgErr := sessionlist.LoadWorkspaceConfig(workspaceRoot)
	var settingsErr *config.RemovalSettingsError
	if errors.As(cfgErr, &settingsErr) {
		return res, fmt.Errorf("the workspace's removal settings are invalid: %s", removal.ScrubEvidence(cfgErr.Error(), 400))
	}
	jobsDir, jobsErr := oneUnitJobsRoot()
	if jobsErr != nil {
		return res, fmt.Errorf("the jobs root can't be resolved: %w", jobsErr)
	}
	mappings, err := workspace.ListSessionMappings(workspaceRoot)
	if err != nil {
		return res, fmt.Errorf("listing session mappings: %w", err)
	}
	m, ok := removalpass.FirstEphemeral(removalpass.MappingsByInstance(mappings)[filepath.Clean(instancePath)])
	if !ok {
		return res, fmt.Errorf("no ephemeral session mapping names %s", filepath.Base(instancePath))
	}
	now := time.Now()
	a := &removalpass.PassActor{Ctx: ctx, Root: workspaceRoot, JobsDir: jobsDir, Now: now, Cfg: cfg, CfgErr: cfgErr, LockHolder: step, LockHeld: lockHeld, Out: reapStderr, Grace: idleGraceWarning, StoreUnread: map[string]bool{}}
	defer a.Close()
	a.Setup(ctx, []string{instancePath})
	gate := removalpass.NewRemovalGate(workspaceRoot, step, reapStderr)
	steps := removalpass.UnitSteps{Gate: gate, OnReap: removalpass.NewOnReapStep(workspaceRoot, reapStderr), TellsEnded: true, ByName: true}
	u := removalpass.PassUnit{ReapTarget: removalpass.ReapTarget{SessionID: m.SessionID, InstancePath: instancePath, Agent: m.Agent, Mapping: m}}
	take := a.TakeUnit(u, steps)
	// A unit kept on the way gets its record, as a pass's would.
	a.RecordUnit(take.Outcome)
	res.Removed = take.Reaped
	res.Outcome = take.Outcome
	if len(a.StoreUnread) > 0 && !take.Reaped {
		// A failed reading says nothing about the unit, so it is no keep.
		return res, errors.New(take.Outcome.Reason)
	}
	return res, nil
}
