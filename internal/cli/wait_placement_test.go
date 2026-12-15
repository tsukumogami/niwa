package cli

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// niwa wait clear places its caller, as niwa mode set does, and niwa wait set
// records the caller's placement and whether its turn was a person's. These
// tests run against the mode fixture's workspace with the coordinator above
// the fixture session (withCoordinator).

func (f *modeFixture) wait(t *testing.T, args ...string) (string, error) {
	t.Helper()
	return runWait(t, append(args, "--workspace", f.root, "--json")...)
}

// holdBy writes a hold on session set by by, recording personTurn when it
// isn't nil.
func (f *modeFixture) holdBy(t *testing.T, session string, by *attribution.Attribution, personTurn *bool) {
	t.Helper()
	var err error
	if personTurn != nil {
		_, err = workspace.WriteHoldInTurn(f.root, session, "needs a decision", by, *personTurn)
	} else {
		_, err = workspace.WriteHoldBy(f.root, session, "needs a decision", by)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func (f *modeFixture) held(t *testing.T, session string) bool {
	t.Helper()
	_, err := workspace.ReadHold(f.root, session)
	if errors.Is(err, fs.ErrNotExist) {
		return false
	}
	if err != nil {
		t.Fatal(err)
	}
	return true
}

func boolPtr(b bool) *bool { return &b }

var (
	workerAgent = attribution.Attribution{Kind: attribution.Agent, Session: modeTestSession, Evidence: "caller key"}
	coordAgent  = attribution.Attribution{Kind: attribution.Agent, Session: modeTestOther, Evidence: "caller key"}
)

// A coordinator lifts, with --session, a hold its worker set in an agent's
// turn, and the clear records the coordinator's attribution. The worker
// lifts its own the same way without --session.
func TestWaitClearAgentLiftsAnAgentsHold(t *testing.T) {
	for _, tc := range []struct {
		name   string
		caller string
		args   []string
	}{
		{"the coordinator, with --session", modeTestOther, []string{"clear", "--session", modeTestSession}},
		{"the worker, on its own", modeTestSession, []string{"clear"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newModeFixture(t, "auto")
			f.withCoordinator(t)
			f.holdBy(t, modeTestSession, &workerAgent, boolPtr(false))
			placeAgent(t, tc.caller)
			out, err := f.wait(t, tc.args...)
			if err != nil {
				t.Fatalf("wait clear: %v (%s)", err, out)
			}
			var doc waitDoc
			if err := json.Unmarshal([]byte(out), &doc); err != nil {
				t.Fatal(err)
			}
			if doc.SessionID != modeTestSession || doc.Cleared == nil || !*doc.Cleared ||
				doc.Attribution == nil || doc.Attribution.Session != tc.caller {
				t.Errorf("document = %s, want the hold cleared by %s", out, tc.caller)
			}
			if f.held(t, modeTestSession) {
				t.Error("the hold is still there")
			}
		})
	}
}

// A hold a person asked for is refused with person-set to an agent, with or
// without --session: one set in a person's turn, one a person set, one with
// no attribution and no record of its turn (every hold from before the
// upgrade), one with an attribution but no record of its turn, one an agent
// no key identified set, and one niwa can't read. A person lifts each.
func TestWaitClearPersonSet(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, f *modeFixture)
	}{
		{"set in a person's turn", func(t *testing.T, f *modeFixture) {
			f.holdBy(t, modeTestSession, &workerAgent, boolPtr(true))
		}},
		{"set by a person", func(t *testing.T, f *modeFixture) {
			f.holdBy(t, modeTestSession, &suitePerson, boolPtr(false))
		}},
		{"no attribution and no record of its turn", func(t *testing.T, f *modeFixture) {
			f.holdBy(t, modeTestSession, nil, nil)
		}},
		{"an attribution but no record of its turn", func(t *testing.T, f *modeFixture) {
			f.holdBy(t, modeTestSession, &workerAgent, nil)
		}},
		{"set by an agent no key identified", func(t *testing.T, f *modeFixture) {
			f.holdBy(t, modeTestSession, &attribution.Attribution{Kind: attribution.Agent, Evidence: "ancestor 4211 is claude"}, boolPtr(false))
		}},
		{"unreadable", func(t *testing.T, f *modeFixture) {
			f.holdBy(t, modeTestSession, nil, nil)
			p := filepath.Join(workspace.HoldDir(f.root), modeTestSession+".json")
			if err := os.WriteFile(p, []byte("{"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
	}
	callers := []struct {
		name, caller string
		args         []string
	}{
		{"coordinator --session", modeTestOther, []string{"clear", "--session", modeTestSession}},
		{"worker --session", modeTestSession, []string{"clear", "--session", modeTestSession}},
		{"worker on its own", modeTestSession, []string{"clear"}},
	}
	for _, tc := range cases {
		for _, c := range callers {
			t.Run(tc.name+", "+c.name, func(t *testing.T) {
				f := newModeFixture(t, "auto")
				f.withCoordinator(t)
				tc.setup(t, f)
				placeAgent(t, c.caller)
				out, err := f.wait(t, c.args...)
				msg := assertWaitRefused(t, err, out, waitClearCommand, clidoc.ReasonPersonSet)
				if !strings.Contains(msg, "ask a person") {
					t.Errorf("refusal %q doesn't tell the agent to ask a person", msg)
				}
				if _, err := workspace.ReadHold(f.root, modeTestSession); errors.Is(err, fs.ErrNotExist) {
					t.Fatal("a refused clear removed the hold")
				}
				placeAs(t, suitePerson)
				if out, err := f.wait(t, "clear", "--session", modeTestSession); err != nil || !strings.Contains(out, `"cleared":true`) {
					t.Errorf("a person's clear: %v (%s)", err, out)
				}
			})
		}
	}
}

// wait clear without --session clears only the session the caller key maps
// to. An agent that sets the session variable to another session's id
// doesn't lift that session's hold.
func TestWaitClearIgnoresTheSessionVariable(t *testing.T) {
	f := newModeFixture(t, "auto")
	f.withCoordinator(t)
	f.holdBy(t, modeTestOther, &coordAgent, boolPtr(false))
	f.holdBy(t, modeTestSession, &workerAgent, boolPtr(false))
	placeForReal(t)
	agentAncestor(t)
	t.Setenv(config.CallerKeyEnv, modeTestWorkerKey)
	t.Setenv(waitSessionEnv(), modeTestOther)
	out, err := f.wait(t, "clear")
	if err != nil {
		t.Fatalf("wait clear: %v (%s)", err, out)
	}
	if !strings.Contains(out, `"session_id":"`+modeTestSession+`"`) {
		t.Errorf("document = %s, want the caller key's session", out)
	}
	if !f.held(t, modeTestOther) {
		t.Error("the session the variable names lost its hold")
	}
	if f.held(t, modeTestSession) {
		t.Error("the caller's own hold is still there")
	}
}

// An unknown caller is refused with caller-unplaced and an agent no key
// identifies with unbound-session, with --session or without.
func TestWaitClearRefusesUnplacedCallers(t *testing.T) {
	for _, tc := range []struct {
		a    attribution.Attribution
		word string
	}{
		{attribution.Attribution{Kind: attribution.Unknown, Evidence: "no controlling terminal"}, clidoc.ReasonCallerUnplaced},
		{attribution.Attribution{Kind: attribution.Agent, Evidence: "ancestor 4211 is claude"}, clidoc.ReasonUnboundSession},
	} {
		for _, args := range [][]string{{"clear"}, {"clear", "--session", modeTestSession}} {
			t.Run(tc.word+" "+strings.Join(args, " "), func(t *testing.T) {
				f := newModeFixture(t, "auto")
				f.holdBy(t, modeTestSession, &workerAgent, boolPtr(false))
				t.Setenv(waitSessionEnv(), modeTestSession)
				placeAs(t, tc.a)
				out, err := f.wait(t, args...)
				msg := assertWaitRefused(t, err, out, waitClearCommand, tc.word)
				if !strings.Contains(msg, "ask a person") {
					t.Errorf("refusal %q doesn't tell the caller to ask a person", msg)
				}
				if !f.held(t, modeTestSession) {
					t.Error("a refused clear removed the hold")
				}
			})
		}
	}
}

// wait set finds its session through the session variable, and records the
// caller's placement, never the session the variable names. With the
// variable set to another session's id, the hold goes on that session and
// names the caller key's session.
func TestWaitSetAttributionComesFromPlacement(t *testing.T) {
	f := newModeFixture(t, "auto")
	f.withCoordinator(t)
	placeForReal(t)
	agentAncestor(t)
	t.Setenv(config.CallerKeyEnv, modeTestWorkerKey)
	t.Setenv(waitSessionEnv(), modeTestOther)
	out, err := f.wait(t, "set", "--reason", "needs a decision")
	if err != nil {
		t.Fatalf("wait set: %v (%s)", err, out)
	}
	hold, err := workspace.ReadHold(f.root, modeTestOther)
	if err != nil {
		t.Fatalf("the looked-up session has no hold: %v", err)
	}
	if hold.Attribution == nil || hold.Attribution.Kind != attribution.Agent || hold.Attribution.Session != modeTestSession {
		t.Errorf("hold attribution = %+v, want the caller key's session %s", hold.Attribution, modeTestSession)
	}
	if !strings.Contains(out, `"attribution":{"kind":"agent","session":"`+modeTestSession+`"`) {
		t.Errorf("document = %s", out)
	}
}

// wait set records whether its turn was a person's: true in a turn a person
// typed that no ledger entry claims, false once one claims it.
func TestWaitSetRecordsThePersonTurn(t *testing.T) {
	f := newModeFixture(t, "auto")
	typed := f.typedTranscript(t)
	placeAgent(t, modeTestSession)
	t.Setenv(waitSessionEnv(), modeTestSession)
	if out, err := f.wait(t, "set", "--reason", "needs a decision"); err != nil {
		t.Fatalf("wait set: %v (%s)", err, out)
	}
	hold, err := workspace.ReadHold(f.root, modeTestSession)
	if err != nil || hold.PersonTurn == nil || !*hold.PersonTurn {
		t.Fatalf("hold = %+v, %v; want person_turn true", hold, err)
	}
	if !hold.PersonAsked() {
		t.Error("a hold set in a person's turn doesn't read as a person's")
	}

	f.appendLedger(t, workspace.LedgerKindRetask, typed.Add(-3*time.Second))
	if out, err := f.wait(t, "set", "--reason", "needs a decision"); err != nil {
		t.Fatalf("wait set: %v (%s)", err, out)
	}
	hold, err = workspace.ReadHold(f.root, modeTestSession)
	if err != nil || hold.PersonTurn == nil || *hold.PersonTurn {
		t.Fatalf("hold = %+v, %v; want person_turn false", hold, err)
	}
	if hold.PersonAsked() {
		t.Error("an identified agent's hold in its own turn reads as a person's")
	}
}
