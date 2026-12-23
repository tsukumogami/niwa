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

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// registerReapSessionWaitSteps wires the steps the wait-record keep scenario
// uses: a wait record written for a dispatched session with a set time in
// the past, and the verdict, verdicts document and kept-unit line read for
// the keep it gives.
func registerReapSessionWaitSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^session "([^"]*)" holds a wait record with reason "([^"]*)" set "([^"]*)" ago$`, sessionHoldsAWaitRecord)
	ctx.Step(`^the output keeps the unit of session "([^"]*)" for its wait record, looking again 14 days after it was set(, due)?$`, theTextOutputKeepsForTheWait)
	ctx.Step(`^the verdicts document keeps the unit of session "([^"]*)" with a hold check for its wait record, review 14 days after it was set and (not due|due)$`, theVerdictsDocumentKeepsForTheWait)
	ctx.Step(`^the error output has a kept-unit line for the unit of session "([^"]*)" naming its wait record and look-again date$`, theErrorOutputHasAWaitKeptUnitLine)
}

// waitRecordKey keys the wait record a step wrote for one session: its
// reason and its set time, so a later step can build the evidence it
// expects.
type waitRecordKey struct{ session string }

type waitRecord struct {
	reason string
	setAt  time.Time
}

// sessionHoldsAWaitRecord writes sessionID's wait record as niwa wait set
// does, then moves its set time back by ago. Writing the existing file keeps
// its 0600 mode, which the record's read requires.
func sessionHoldsAWaitRecord(ctx context.Context, sessionID, reason, ago string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	d, err := time.ParseDuration(ago)
	if err != nil {
		return ctx, fmt.Errorf("parsing %q as a duration: %w", ago, err)
	}
	if _, err := workspace.WriteHold(s.workspaceRoot, sessionID, reason); err != nil {
		return ctx, fmt.Errorf("writing the wait record of session %s: %w", sessionID, err)
	}
	path := filepath.Join(workspace.HoldDir(s.workspaceRoot), sessionID+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		return ctx, err
	}
	var h workspace.Hold
	if err := json.Unmarshal(data, &h); err != nil {
		return ctx, fmt.Errorf("parsing %s: %w", path, err)
	}
	h.SetAt = time.Now().Add(-d).UTC().Truncate(time.Second)
	out, err := json.Marshal(h)
	if err != nil {
		return ctx, err
	}
	if err := os.WriteFile(path, out, 0o600); err != nil {
		return ctx, err
	}
	return context.WithValue(ctx, waitRecordKey{sessionID}, waitRecord{reason: reason, setAt: h.SetAt}), nil
}

// waitKeepEvidence is the evidence and the review date a wait keep for
// sessionID carries, from the record the step wrote.
func waitKeepEvidence(ctx context.Context, sessionID string) (evidence, review string, err error) {
	w, ok := ctx.Value(waitRecordKey{sessionID}).(waitRecord)
	if !ok {
		return "", "", fmt.Errorf("no wait record was written for session %s", sessionID)
	}
	review = w.setAt.Add(removal.KeepReview).UTC().Format(time.RFC3339)
	return fmt.Sprintf("held by session %s: waiting on a person: %q; look again %s", sessionID, w.reason, review), review, nil
}

func theTextOutputKeepsForTheWait(ctx context.Context, sessionID, due string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	name, err := sessionUnitName(s, sessionID)
	if err != nil {
		return err
	}
	evidence, _, err := waitKeepEvidence(ctx, sessionID)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(s.stdout, name+": keep\n") && !strings.Contains(s.stdout, "\n"+name+": keep\n") {
		return fmt.Errorf("output does not keep %s:\n%s", name, s.stdout)
	}
	want := "hold check: " + evidence + due + "\n"
	if !strings.Contains(s.stdout, want) {
		return fmt.Errorf("output lacks %q:\n%s", want, s.stdout)
	}
	return nil
}

func theVerdictsDocumentKeepsForTheWait(ctx context.Context, sessionID, due string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	name, i, doc, err := verdictsUnit(s, sessionID)
	if err != nil {
		return err
	}
	evidence, review, err := waitKeepEvidence(ctx, sessionID)
	if err != nil {
		return err
	}
	wantDue := due == "due"
	if wantDue {
		evidence += ", due"
	}
	u := doc.Units[i]
	if !u.Reached || u.Verdict != "keep" {
		return fmt.Errorf("unit %s: verdict %q, reached %v; want keep, reached", name, u.Verdict, u.Reached)
	}
	for _, c := range u.Checks {
		if c.Check != "hold" || !strings.Contains(c.Evidence, "held by session "+sessionID+": waiting on a person") {
			continue
		}
		if c.Evidence != evidence || c.Review != review || c.Due != wantDue {
			return fmt.Errorf("unit %s's hold: evidence %q, review %q, due %v; want %q, %q, due %v", name, c.Evidence, c.Review, c.Due, evidence, review, wantDue)
		}
		return nil
	}
	return fmt.Errorf("unit %s has no hold check for session %s's wait record: %+v", name, sessionID, u.Checks)
}

func theErrorOutputHasAWaitKeptUnitLine(ctx context.Context, sessionID string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	name, err := sessionUnitName(s, sessionID)
	if err != nil {
		return err
	}
	evidence, _, err := waitKeepEvidence(ctx, sessionID)
	if err != nil {
		return err
	}
	want := "niwa: kept " + name + ": held: hold check: " + evidence + "\n"
	if !strings.Contains(s.stderr, want) {
		return fmt.Errorf("error output lacks %q:\n%s", want, s.stderr)
	}
	return nil
}
