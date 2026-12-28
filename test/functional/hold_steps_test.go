package functional

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"time"

	"github.com/cucumber/godog"

	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// registerHoldSteps wires the steps of the hold scenarios: the record a program
// that hosts Claude Code leaves when it registers a session, and niwa hold end
// at a terminal.
func registerHoldSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^the program "([^"]*)" holds session "([^"]*)" in the dispatch instance$`, theProgramHoldsTheDispatchInstance)
	ctx.Step(`^the holder record of session "([^"]*)" can't be read$`, theHolderRecordCantBeRead)
	ctx.Step(`^I end the hold on session "([^"]*)" at a terminal, typing the code shown$`, func(ctx context.Context, session string) error {
		return iEndTheHoldAtATerminal(ctx, session, "")
	})
	ctx.Step(`^I end the hold on session "([^"]*)" at a terminal, typing "([^"]*)"$`, iEndTheHoldAtATerminal)
}

// writeHolder writes data as the holder record of a session. No niwa command
// makes one: a program does, through the library.
func writeHolder(ctx context.Context, session string, data []byte) error {
	s := getState(ctx)
	if s == nil {
		return errors.New("no test state")
	}
	if err := workspace.PrepareStoreDirs(s.workspaceRoot, launchreg.HolderDirName); err != nil {
		return err
	}
	return workspace.WriteStoreFile(filepath.Join(workspace.LaunchDir(s.workspaceRoot), launchreg.HolderDirName, session+".json"), data)
}

func theProgramHoldsTheDispatchInstance(ctx context.Context, program, session string) error {
	s := getState(ctx)
	if s == nil {
		return errors.New("no test state")
	}
	inst, err := lastDispatchInstance(ctx)
	if err != nil {
		return err
	}
	m, err := workspace.ReadSessionMapping(s.workspaceRoot, session)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	data, err := json.Marshal(launchreg.HolderRecord{
		Schema: launchreg.HolderSchema, Program: program, CopyID: "copy-1", SessionID: session,
		DispatchID: m.DispatchID, Instance: workspace.CanonicalPath(inst), PreparedAt: now, RegisteredAt: &now,
	})
	if err != nil {
		return err
	}
	return writeHolder(ctx, session, data)
}

func theHolderRecordCantBeRead(ctx context.Context, session string) error {
	return writeHolder(ctx, session, []byte("{"))
}

func iEndTheHoldAtATerminal(ctx context.Context, session, typed string) error {
	s := getState(ctx)
	if s == nil {
		return errors.New("no test state")
	}
	return answerAtATerminal(ctx, s, []string{s.binPath, "hold", "end", session}, typed, s.workspaceRoot)
}
