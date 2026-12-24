package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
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
	// The caller didn't run in the named session's turn, so the hold records
	// no turn and reads as a person's.
	if hold.PersonTurn != nil {
		t.Errorf("person_turn = %v, want none for a hold set in another session's name", *hold.PersonTurn)
	}
	if !hold.PersonAsked() {
		t.Error("a hold set in another session's name doesn't read as a person's")
	}
}

// wait set reads the person's turn from the caller's own session only. A
// coordinator holding its worker, through the variable, in a turn a person
// typed in the worker's transcript records no turn, and a person's hold
// records none either.
func TestWaitSetRecordsNoTurnForAnotherCaller(t *testing.T) {
	for _, tc := range []struct {
		name string
		by   attribution.Attribution
	}{
		{"a coordinator", coordAgent},
		{"a person", suitePerson},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newModeFixture(t, "auto")
			f.withCoordinator(t)
			f.typedTranscript(t)
			placeAs(t, tc.by)
			t.Setenv(waitSessionEnv(), modeTestSession)
			if out, err := f.wait(t, "set", "--reason", "needs a decision"); err != nil {
				t.Fatalf("wait set: %v (%s)", err, out)
			}
			hold, err := workspace.ReadHold(f.root, modeTestSession)
			if err != nil {
				t.Fatal(err)
			}
			if hold.PersonTurn != nil {
				t.Errorf("person_turn = %v, want none", *hold.PersonTurn)
			}
			if !hold.PersonAsked() {
				t.Error("the hold doesn't read as a person's")
			}
		})
	}
}

// waitTries is how many refused tries at a hold's lock a test waits to see
// before it calls the other side waiting. At a try every 50 ms that takes at
// least 250 ms, so a side that tries once and goes on without the lock is
// caught, and so is one that gives up early.
const waitTries = 6

// triesContext counts the refused tries of a filelock wait: the wait asks for
// Done only after the lock was refused, once each time.
type triesContext struct {
	context.Context
	tries   atomic.Int32
	waiting chan struct{} // closed at the waitTries-th refusal
}

func newTriesContext() *triesContext {
	return &triesContext{Context: context.Background(), waiting: make(chan struct{})}
}

func (c *triesContext) Done() <-chan struct{} {
	if c.tries.Add(1) == waitTries {
		close(c.waiting)
	}
	return c.Context.Done()
}

// contendAfterHoldCheck starts write once wait clear has checked the hold, and
// lets the clear go on to its removal when write is seen waiting for the
// hold's lock. A write that ends instead never competed for the lock, which
// fails the test. The returned channel carries write's error.
func contendAfterHoldCheck(t *testing.T, write func(ctx context.Context) error) <-chan error {
	t.Helper()
	result := make(chan error, 1)
	old := afterHoldCheck
	t.Cleanup(func() { afterHoldCheck = old })
	afterHoldCheck = func() {
		ctx := newTriesContext()
		ended := make(chan struct{})
		go func() {
			defer close(ended)
			result <- write(ctx)
		}()
		select {
		case <-ctx.waiting:
		case <-ended:
			t.Error("the write ended before the clear's removal: it didn't wait for the clear")
		case <-time.After(30 * time.Second):
			t.Error("the write neither waited for the clear nor ended")
		}
	}
	return result
}

// An agent's wait clear reads, checks and removes the hold under the lock
// wait set takes. A person's hold set after the agent's check, in place of
// the agent's own, waits for the clear and is kept.
func TestWaitClearKeepsAHoldSetAfterItsCheck(t *testing.T) {
	f := newModeFixture(t, "auto")
	f.holdBy(t, modeTestSession, &workerAgent, boolPtr(false))
	placeAgent(t, modeTestSession)

	written := contendAfterHoldCheck(t, func(ctx context.Context) error {
		release, err := workspace.LockHold(ctx, f.root, modeTestSession, "test")
		if err != nil {
			return err
		}
		defer release()
		_, err = workspace.WriteHoldBy(f.root, modeTestSession, "a person's question", &suitePerson)
		return err
	})
	out, err := f.wait(t, "clear")
	if err != nil {
		t.Fatalf("wait clear: %v (%s)", err, out)
	}
	if !strings.Contains(out, `"cleared":true`) {
		t.Errorf("document = %s, want the agent's own hold cleared", out)
	}
	if err := <-written; err != nil {
		t.Fatal(err)
	}
	hold, err := workspace.ReadHold(f.root, modeTestSession)
	if err != nil {
		t.Fatalf("the person's hold set after the check is gone: %v", err)
	}
	if hold.Reason != "a person's question" || !hold.PersonAsked() {
		t.Errorf("hold = %+v, want the person's", hold)
	}
}

// The same holds for a resume's move. An agent clearing a session with no
// hold, its check passed, doesn't remove a person's hold that a resume moves
// onto that id before the removal: the move waits for the clear, and the
// person's hold is there after both.
func TestWaitClearKeepsAHoldMovedInAfterItsCheck(t *testing.T) {
	f := newModeFixture(t, "auto")
	const newID = "f1111111-1111-4111-8111-111111111111"
	if _, err := workspace.WriteHoldBy(f.root, modeTestSession, "a person's question", &suitePerson); err != nil {
		t.Fatal(err)
	}
	agent := attribution.Attribution{Kind: attribution.Agent, Session: newID, Evidence: "caller key"}
	placeAs(t, agent)

	moved := contendAfterHoldCheck(t, func(ctx context.Context) error {
		_, err := workspace.MoveHoldLocked(ctx, f.root, modeTestSession, newID, "test")
		return err
	})
	out, err := f.wait(t, "clear")
	if err != nil {
		t.Fatalf("wait clear: %v (%s)", err, out)
	}
	if !strings.Contains(out, `"cleared":false`) {
		t.Errorf("document = %s, want nothing cleared", out)
	}
	if err := <-moved; err != nil {
		t.Fatal(err)
	}
	hold, err := workspace.ReadHold(f.root, newID)
	if err != nil {
		t.Fatalf("the person's hold moved in after the check is gone: %v", err)
	}
	if hold.Reason != "a person's question" || hold.Attribution == nil || !hold.Attribution.IsPerson() {
		t.Errorf("hold = %+v, want the person's", hold)
	}
	if f.held(t, modeTestSession) {
		t.Error("the hold is still under the old id")
	}
}

// A subtree that can't be read refuses an agent's --session with
// state-unknown, for mode set and wait clear, and changes nothing.
func TestSubtreeUnreadableIsStateUnknown(t *testing.T) {
	f := newModeFixture(t, "auto")
	f.withCoordinator(t)
	f.holdBy(t, modeTestSession, &workerAgent, boolPtr(false))
	placeAgent(t, modeTestOther)
	old := callerSubtree
	t.Cleanup(func() { callerSubtree = old })
	callerSubtree = func(string, string) (map[string]bool, error) {
		return nil, errors.New("the session mappings can't be read")
	}
	out, err := f.set(t, "interactive", "--session", modeTestSession, "--json")
	assertModeRefused(t, err, out, retaskStateUnknown)
	out, err = f.wait(t, "clear", "--session", modeTestSession)
	assertWaitRefused(t, err, out, waitClearCommand, retaskStateUnknown)
	if !f.held(t, modeTestSession) {
		t.Error("a refused clear removed the hold")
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
