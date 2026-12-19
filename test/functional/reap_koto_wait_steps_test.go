package functional

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/cucumber/godog"

	"github.com/tsukumogami/niwa/internal/wake"
)

// registerReapKotoWaitSteps wires the steps the koto-wait keep scenario uses:
// a wake record written for a dispatched session, the verdict and kept-unit
// line read for the keep its koto wait gives, and the record's removal with
// the unit.
func registerReapKotoWaitSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^session "([^"]*)" has a held wake record for wait "([^"]*)"$`, sessionHasAHeldWakeRecord)
	ctx.Step(`^the output keeps the unit of session "([^"]*)" for its koto wait "([^"]*)", looking again "([^"]*)"$`, theTextOutputKeepsForTheKotoWait)
	ctx.Step(`^the error output has a kept-unit line for the unit of session "([^"]*)" naming its koto wait "([^"]*)" and look-again "([^"]*)"$`, theErrorOutputHasAKotoWaitKeptUnitLine)
	ctx.Step(`^session "([^"]*)" has no wake record$`, sessionHasNoWakeRecord)
	ctx.Step(`^session "([^"]*)" has a wake record$`, sessionHasAWakeRecord)
}

func sessionHasAWakeRecord(ctx context.Context, sessionID string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	path, err := wake.RecordPath(s.homeDir, sessionID)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(path); err != nil {
		return fmt.Errorf("session %s has no wake record at %s: %v", sessionID, path, err)
	}
	return nil
}

// sessionHasAHeldWakeRecord writes the wake record the wake pass would hold
// for sessionID's wait while the switch is off. The step stands in for the
// pass, which writes it under the instance's lock.
func sessionHasAHeldWakeRecord(ctx context.Context, sessionID, waitID string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	inst, _, err := sessionMappingFile(s, sessionID)
	if err != nil {
		return err
	}
	return wake.WriteRecord(s.homeDir, wake.HeldInstanceLock(inst), wake.Record{
		SessionID: sessionID, WaitID: waitID, Instance: inst, State: wake.StateHeld, Reason: "switch-off",
	})
}

func kotoWaitEvidence(sessionID, waitID, review string) string {
	return "held by session " + sessionID + ": waits on koto (" + waitID + "); look again " + review
}

func theTextOutputKeepsForTheKotoWait(ctx context.Context, sessionID, waitID, review string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	name, err := sessionUnitName(s, sessionID)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(s.stdout, name+": keep\n") && !strings.Contains(s.stdout, "\n"+name+": keep\n") {
		return fmt.Errorf("output does not keep %s:\n%s", name, s.stdout)
	}
	want := "hold check: " + kotoWaitEvidence(sessionID, waitID, review) + "\n"
	if !strings.Contains(s.stdout, want) {
		return fmt.Errorf("output lacks %q:\n%s", want, s.stdout)
	}
	return nil
}

func theErrorOutputHasAKotoWaitKeptUnitLine(ctx context.Context, sessionID, waitID, review string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	name, err := sessionUnitName(s, sessionID)
	if err != nil {
		return err
	}
	want := "niwa: kept " + name + ": held: hold check: " + kotoWaitEvidence(sessionID, waitID, review) + "\n"
	if !strings.Contains(s.stderr, want) {
		return fmt.Errorf("error output lacks %q:\n%s", want, s.stderr)
	}
	return nil
}

func sessionHasNoWakeRecord(ctx context.Context, sessionID string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	path, err := wake.RecordPath(s.homeDir, sessionID)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		return fmt.Errorf("session %s still has a wake record at %s (%v)", sessionID, path, err)
	}
	return nil
}
