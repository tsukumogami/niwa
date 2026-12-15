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

	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// registerReapClaudeKeepSteps wires the steps the stopped Claude unit
// scenarios use: a person's turn written into a session's transcript, a
// person-set mode moved back in time, and the preview, the pass and niwa
// list each read for the one hold a session fact gives its unit.
//
// The fact a step names is one of "mode" (interactive, set by a person),
// "wait record" or "person's turn". The evidence, review date and due flag
// each step expects are worked out from the fact as it is on disk (the mode)
// or as an earlier step wrote it (the wait record and the turn), with the
// constants the rule uses.
func registerReapClaudeKeepSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^session "([^"]*)" has a person's turn "([^"]*)" ago in its transcript$`, sessionHasAPersonsTurn)
	ctx.Step(`^the mode of session "([^"]*)" was set "([^"]*)" ago$`, theModeOfSessionWasSetAgo)
	ctx.Step(`^the verdicts document keeps the unit of session "([^"]*)" with one hold check, for its (mode|wait record|person's turn), (not due|due)$`, theVerdictsDocumentKeepsForOneFact)
	ctx.Step(`^the output keeps the unit of session "([^"]*)" with one hold check, for its (mode|wait record|person's turn), (not due|due)$`, theTextOutputKeepsForOneFact)
	ctx.Step(`^the error output has one kept-unit line for the unit of session "([^"]*)", for its (mode|wait record|person's turn)$`, theErrorOutputHasOneKeptLineForTheFact)
	ctx.Step(`^the listing keeps the unit of session "([^"]*)" with one hold check, for its (mode|wait record|person's turn), not due$`, theListingKeepsForOneFact)
	ctx.Step(`^the listing text keeps the unit of session "([^"]*)" for its (mode|wait record|person's turn)$`, theListingTextKeepsForTheFact)
}

// personTurnKey keys the time of the person's turn a step wrote into one
// session's transcript.
type personTurnKey struct{ session string }

// claudeTranscriptTurn is one user entry of a Claude Code transcript, the
// labels saying who sent it.
func claudeTranscriptTurn(at time.Time, turnOrigin, text string) string {
	return fmt.Sprintf(`{"type":"user","isSidechain":false,"timestamp":%q,"turnOrigin":%q,"promptSource":"typed","origin":{"kind":%q,"body":%q},"message":{"role":"user","content":%q}}`+"\n",
		at.UTC().Format(time.RFC3339Nano), turnOrigin, turnOrigin, text, text)
}

// sessionHasAPersonsTurn writes sessionID's transcript where Claude Code
// keeps it: the dispatch prompt, then one turn a person typed ago before now.
// The transcript's modification time is set to the turn's, as Claude Code
// leaves it, so the file isn't read as activity newer than the turn: a retire
// mark written after the turn stays valid.
func sessionHasAPersonsTurn(ctx context.Context, sessionID, ago string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	d, err := time.ParseDuration(ago)
	if err != nil {
		return ctx, fmt.Errorf("parsing %q as a duration: %w", ago, err)
	}
	inst, _, err := sessionMappingFile(s, sessionID)
	if err != nil {
		return ctx, err
	}
	turn := time.Now().Add(-d).UTC().Truncate(time.Second)
	body := claudeTranscriptTurn(turn.Add(-10*time.Minute), "human", "do the task") +
		claudeTranscriptTurn(turn, "human", "carry on")
	path := sessionattach.TranscriptPath(s.homeDir, inst, sessionID)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return ctx, err
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		return ctx, err
	}
	if err := os.Chtimes(path, turn, turn); err != nil {
		return ctx, err
	}
	return context.WithValue(ctx, personTurnKey{sessionID}, turn), nil
}

// theModeOfSessionWasSetAgo moves the set time of the mode niwa mode set
// recorded for sessionID back to ago before now, every other field kept.
func theModeOfSessionWasSetAgo(ctx context.Context, sessionID, ago string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	d, err := time.ParseDuration(ago)
	if err != nil {
		return fmt.Errorf("parsing %q as a duration: %w", ago, err)
	}
	at := time.Now().Add(-d).UTC().Truncate(time.Second)
	_, err = workspace.UpdateSessionState(ctx, s.workspaceRoot, sessionID, "functional test", func(st *workspace.SessionState) error {
		if st.Mode == nil {
			return fmt.Errorf("session %s has no recorded mode", sessionID)
		}
		st.Mode.SetAt = at
		return nil
	})
	return err
}

// factKeep is the evidence and review date the hold check for fact in
// sessionID's unit carries when due says whether its date has passed.
func factKeep(ctx context.Context, s *testState, sessionID, fact string, due bool) (evidence, review string, err error) {
	held := "held by session " + sessionID + ": "
	switch fact {
	case "mode":
		st, err := workspace.ReadSessionState(s.workspaceRoot, sessionID)
		if err != nil {
			return "", "", fmt.Errorf("reading the state of session %s: %w", sessionID, err)
		}
		if st.Mode == nil || st.Mode.Value != "interactive" || st.Mode.SetBy != "person" {
			return "", "", fmt.Errorf("session %s's recorded mode is %+v, want interactive set by a person", sessionID, st.Mode)
		}
		review = st.Mode.SetAt.Add(removal.KeepReview).UTC().Format(time.RFC3339)
		setter := "set by person"
		if st.Mode.Unverified() {
			// A person's mode recorded with no attribution reads as unverified.
			setter += ", unverified"
		}
		evidence = held + "mode interactive, " + setter + "; look again " + review
	case "wait record":
		w, ok := ctx.Value(waitRecordKey{sessionID}).(waitRecord)
		if !ok {
			return "", "", fmt.Errorf("no wait record was written for session %s", sessionID)
		}
		review = w.setAt.Add(removal.KeepReview).UTC().Format(time.RFC3339)
		evidence = fmt.Sprintf("%swaiting on a person: %q; look again %s", held, w.reason, review)
	case "person's turn":
		turn, ok := ctx.Value(personTurnKey{sessionID}).(time.Time)
		if !ok {
			return "", "", fmt.Errorf("no person's turn was written for session %s", sessionID)
		}
		review = turn.Add(removal.ActivityWindow).UTC().Format(time.RFC3339)
		evidence = held + "a person was active at " + turn.UTC().Format(time.RFC3339) + "; look again " + review
	default:
		return "", "", fmt.Errorf("unknown fact %q", fact)
	}
	if due {
		evidence += ", due"
	}
	return evidence, review, nil
}

func theVerdictsDocumentKeepsForOneFact(ctx context.Context, sessionID, fact, due string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	name, i, doc, err := verdictsUnit(s, sessionID)
	if err != nil {
		return err
	}
	evidence, review, err := factKeep(ctx, s, sessionID, fact, due == "due")
	if err != nil {
		return err
	}
	u := doc.Units[i]
	if !u.Reached || u.Verdict != "keep" {
		return fmt.Errorf("unit %s: verdict %q, reached %v; want keep, reached\n%s", name, u.Verdict, u.Reached, s.stdout)
	}
	if len(u.Checks) != 1 {
		return fmt.Errorf("unit %s has %d keeping checks, want one hold: %+v", name, len(u.Checks), u.Checks)
	}
	c := u.Checks[0]
	if c.Check != "hold" || c.Evidence != evidence || c.Review != review || c.Due != (due == "due") {
		return fmt.Errorf("unit %s's check is %s %q, review %q, due %v; want hold %q, review %q, %s", name, c.Check, c.Evidence, c.Review, c.Due, evidence, review, due)
	}
	return nil
}

func theTextOutputKeepsForOneFact(ctx context.Context, sessionID, fact, due string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	name, err := sessionUnitName(s, sessionID)
	if err != nil {
		return err
	}
	evidence, _, err := factKeep(ctx, s, sessionID, fact, due == "due")
	if err != nil {
		return err
	}
	if !strings.HasPrefix(s.stdout, name+": keep\n") && !strings.Contains(s.stdout, "\n"+name+": keep\n") {
		return fmt.Errorf("output does not keep %s:\n%s", name, s.stdout)
	}
	if want := "hold check: " + evidence + "\n"; strings.Count(s.stdout, want) != 1 {
		return fmt.Errorf("output doesn't have %q exactly once:\n%s", want, s.stdout)
	}
	if n := strings.Count(s.stdout, "held by session "+sessionID+":"); n != 1 {
		return fmt.Errorf("output names a hold for session %s %d times, want once:\n%s", sessionID, n, s.stdout)
	}
	return nil
}

func theErrorOutputHasOneKeptLineForTheFact(ctx context.Context, sessionID, fact string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	name, err := sessionUnitName(s, sessionID)
	if err != nil {
		return err
	}
	evidence, _, err := factKeep(ctx, s, sessionID, fact, false)
	if err != nil {
		return err
	}
	want := "niwa: kept " + name + ": hold check: " + evidence + "\n"
	if !strings.Contains(s.stderr, want) {
		return fmt.Errorf("error output lacks %q:\n%s", want, s.stderr)
	}
	if n := strings.Count(s.stderr, "niwa: kept "+name+":"); n != 1 {
		return fmt.Errorf("error output has %d kept lines for %s, want one:\n%s", n, name, s.stderr)
	}
	return nil
}

// listedUnit is the unit object niwa list --json gives the instance of
// sessionID.
type listedUnit struct {
	State   string `json:"state"`
	Retired bool   `json:"retired"`
	Verdict string `json:"verdict"`
	KeptBy  []struct {
		Check    string   `json:"check"`
		Paths    []string `json:"paths"`
		Evidence string   `json:"evidence"`
		Review   string   `json:"review"`
		Due      bool     `json:"due"`
	} `json:"kept_by"`
}

func theListingKeepsForOneFact(ctx context.Context, sessionID, fact string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	inst, _, err := sessionMappingFile(s, sessionID)
	if err != nil {
		return err
	}
	evidence, review, err := factKeep(ctx, s, sessionID, fact, false)
	if err != nil {
		return err
	}
	var records []struct {
		Path string          `json:"path"`
		Unit json.RawMessage `json:"unit"`
	}
	if err := json.Unmarshal([]byte(s.stdout), &records); err != nil {
		return fmt.Errorf("the output is not niwa list --json's array: %v\n%s", err, s.stdout)
	}
	for _, r := range records {
		if workspace.CanonicalPath(r.Path) != workspace.CanonicalPath(inst) {
			continue
		}
		if len(r.Unit) == 0 {
			return fmt.Errorf("instance %s has no unit object:\n%s", inst, s.stdout)
		}
		var u listedUnit
		if err := json.Unmarshal(r.Unit, &u); err != nil {
			return fmt.Errorf("instance %s's unit object: %v", inst, err)
		}
		if u.State != removal.UnitRetired || !u.Retired || u.Verdict != "keep" {
			return fmt.Errorf("instance %s's unit: state %q, retired %v, verdict %q; want retired, keep", inst, u.State, u.Retired, u.Verdict)
		}
		if len(u.KeptBy) != 1 {
			return fmt.Errorf("instance %s's unit is kept by %d checks, want one hold: %+v", inst, len(u.KeptBy), u.KeptBy)
		}
		k := u.KeptBy[0]
		if k.Check != "hold" || k.Evidence != evidence || k.Review != review || k.Due {
			return fmt.Errorf("instance %s's keep is %s %q, review %q, due %v; want hold %q, review %q, not due", inst, k.Check, k.Evidence, k.Review, k.Due, evidence, review)
		}
		return nil
	}
	return fmt.Errorf("niwa list --json has no instance %s:\n%s", inst, s.stdout)
}

func theListingTextKeepsForTheFact(ctx context.Context, sessionID, fact string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	name, err := sessionUnitName(s, sessionID)
	if err != nil {
		return err
	}
	evidence, _, err := factKeep(ctx, s, sessionID, fact, false)
	if err != nil {
		return err
	}
	lines := strings.Split(s.stdout, "\n")
	for i, l := range lines {
		if l != name && !strings.HasPrefix(l, name+" ") {
			continue
		}
		want := "  retired, kept by hold: " + evidence
		for _, under := range lines[i+1:] {
			if !strings.HasPrefix(under, "  ") {
				break
			}
			if under == want {
				return nil
			}
		}
		return fmt.Errorf("niwa list doesn't print %q under %s:\n%s", want, name, s.stdout)
	}
	return fmt.Errorf("niwa list doesn't name %s:\n%s", name, s.stdout)
}
