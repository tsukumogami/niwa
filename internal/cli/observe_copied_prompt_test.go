package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/observe/runner"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A session that has gone on under a new id after a turn in doubt. Its new
// transcript can begin with a copy of the old one, and only the old id's ledger
// has niwa's prompts from before the change. So nothing in either ends the doubt.

// newContinued is a session under a new id, its two transcripts as given.
func newContinued(t *testing.T, alive bool, mods ...func(*retaskFixture, *retaskSetup)) *cutSession {
	t.Helper()
	c := newCutSession(t, alive, append(mods, func(_ *retaskFixture, s *retaskSetup) {
		s.Session.SessionID, s.Session.StartedAs = retaskResumedSID, resumeTestSessionID
	})...)
	c.rowID, c.marker = retaskResumedSID, continuedMarker(c.rf)
	return c
}

// laterPrompts write what followed the doubt, which is all niwa's, and the call
// the session stands or stopped on.
var laterPrompts = map[string]func(t *testing.T, c *cutSession){
	"a wake, copied": func(t *testing.T, c *cutSession) {
		wake := c.at(cutLaterAgo)
		doubtfulLedger(t, c.rf.root, resumeTestSessionID, wake)
		old := c.doubt() + labelledTurn(wake.Add(3*time.Second), "human")
		c.write(t, resumeTestSessionID, old)
		c.write(t, retaskResumedSID, old+c.stoppedCall())
	},
	"a retask noted under the old id alone": func(t *testing.T, c *cutSession) {
		at := c.at(cutLaterAgo)
		ledgerEntry(t, c.rf.root, resumeTestSessionID, workspace.LedgerKindRetask, at)
		c.write(t, resumeTestSessionID, c.doubt())
		c.write(t, retaskResumedSID, labelledTurn(at.Add(3*time.Second), "human")+c.stoppedCall())
	},
}

func TestNiwasOwnPromptDoesntEndADoubt(t *testing.T) {
	for name, write := range laterPrompts {
		t.Run(name+", on a dialog", func(t *testing.T) {
			c := newContinued(t, true, permissionPrompt)
			write(t, c)
			c.rf.standOn(t, c.marker, observe.UnstickRequest{Class: observe.ClassPermissionPrompt})
			c.start(t, observe.UnstickState{})
			c.show(runner.Row{ID: retaskTestShort, SessionID: retaskResumedSID, PID: stubPID, Status: "waiting", State: "working", WaitingFor: "permission prompt"})
			c.passes(t, 15)
			c.leftStanding(t, c.words(t), "class "+string(observe.ClassPermissionPrompt), unreadablePerson)
		})
		t.Run(name+", a wake owed", func(t *testing.T) {
			c := newContinued(t, false)
			write(t, c)
			c.leftStanding(t, c.watch(t, c.owes()), diedClass, unreadablePerson)
		})
	}
}

// A turn in doubt in either transcript keeps an owed wake from being sent,
// whatever came later in the other one.
func TestALaterTurnInTheOtherTranscriptDoesntFreeAnOwedWake(t *testing.T) {
	for name, tc := range map[string]struct {
		setup func(t *testing.T, c *cutSession) (old, next string)
		want  string
	}{
		"a later unattributed turn": {func(t *testing.T, c *cutSession) (string, string) {
			at := c.at(cutLaterAgo - 5*time.Minute)
			if err := workspace.AppendOutsideResume(t.Context(), c.rf.root, retaskResumedSID, "test", at, nil); err != nil {
				t.Fatal(err)
			}
			return c.upToTheDoubt(true), labelledTurn(at.Add(3*time.Second), "human") + labelledTurn(at.Add(4*time.Minute), "human")
		}, inDoubt},
		"no resume entry for the wake": {func(t *testing.T, c *cutSession) (string, string) {
			if err := os.Remove(filepath.Join(workspace.SessionStateDir(c.rf.root), resumeTestSessionID+".json")); err != nil {
				t.Fatal(err)
			}
			ledgerEntry(t, c.rf.root, resumeTestSessionID, workspace.LedgerKindObserve, c.at(cutDoubtAgo))
			return c.doubt(), labelledTurn(c.at(cutLaterAgo), "human")
		}, unreadablePerson},
	} {
		t.Run(name, func(t *testing.T) {
			c := newContinued(t, false)
			old, next := tc.setup(t, c)
			c.write(t, resumeTestSessionID, old)
			c.write(t, retaskResumedSID, next+c.stoppedCall())
			c.leftStanding(t, c.watch(t, c.owes()), diedClass, tc.want)
		})
	}
}

// After a changed id a turn in doubt never ends, so none of these sessions is
// helped on its dialog: what looks like something the person did later can be a
// prompt of niwa's that the ledgers don't show as one, or can't be told from it.
func TestATurnInDoubtNeverEndsAfterAChangedID(t *testing.T) {
	later := func(c *cutSession) time.Time { return c.at(cutLaterAgo) }
	prompt := func(at time.Time) string { return labelledTurn(at.Add(3*time.Second), "human") }
	resume := func(t *testing.T, c *cutSession, id string, at time.Time) {
		t.Helper()
		if err := workspace.AppendOutsideResume(t.Context(), c.rf.root, id, "test", at, nil); err != nil {
			t.Fatal(err)
		}
	}
	first := func(c *cutSession) string { return labelledTurn(c.at(6*time.Hour), "human") }
	for name, tc := range map[string]struct {
		setup func(t *testing.T, c *cutSession) (old, next string)
		want  observe.DecisionReason
	}{
		"a person's turn in the copy": {func(t *testing.T, c *cutSession) (string, string) {
			return c.doubt(), c.doubt() + labelledTurn(later(c), "human")
		}, observe.WhyActivityUnreadable},
		"an answer in the copy": {func(t *testing.T, c *cutSession) (string, string) {
			return c.doubt(), c.doubt() + personAnswerLine(later(c))
		}, observe.WhyActivityUnreadable},
		"a person's turn in both": {func(t *testing.T, c *cutSession) (string, string) {
			return c.upToTheDoubt(true), c.upToTheDoubt(true)
		}, observe.WhyUnattributedUnreadable},
		"in the new transcript alone": {func(t *testing.T, c *cutSession) (string, string) {
			doubtfulLedger(t, c.rf.root, retaskResumedSID, later(c))
			ledgerEntry(t, c.rf.root, resumeTestSessionID, workspace.LedgerKindRetask, later(c).Add(20*time.Minute))
			return first(c), doubtfulTurns(later(c)) + prompt(later(c).Add(20*time.Minute))
		}, observe.WhyUnattributedUnreadable},
		"a resume that pairs with an older retask": {func(t *testing.T, c *cutSession) (string, string) {
			ledgerEntry(t, c.rf.root, resumeTestSessionID, workspace.LedgerKindRetask, later(c))
			resume(t, c, retaskResumedSID, later(c).Add(110*time.Second))
			old := c.doubt() + prompt(later(c))
			return old, old + labelledTurn(later(c).Add(125*time.Second), "human")
		}, observe.WhyActivityUnreadable},
		"no state file for the new id": {func(t *testing.T, c *cutSession) (string, string) {
			if _, err := os.Lstat(filepath.Join(workspace.SessionStateDir(c.rf.root), retaskResumedSID+".json")); !os.IsNotExist(err) {
				t.Fatalf("the new id has a state file (%v)", err)
			}
			return c.doubt(), c.doubt() + prompt(later(c))
		}, observe.WhyActivityUnreadable},
		"a retask right after a wake under the new id": {func(t *testing.T, c *cutSession) (string, string) {
			doubtfulLedger(t, c.rf.root, retaskResumedSID, later(c))
			ledgerEntry(t, c.rf.root, resumeTestSessionID, workspace.LedgerKindRetask, later(c).Add(time.Minute))
			ledgerEntry(t, c.rf.root, resumeTestSessionID, workspace.LedgerKindRetask, later(c).Add(20*time.Minute))
			return first(c), doubtfulTurns(later(c)) + prompt(later(c).Add(20*time.Minute))
		}, observe.WhyUnattributedUnreadable},
	} {
		for _, left := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, an id left %v", name, left), func(t *testing.T) {
				c := newContinued(t, true, permissionPrompt)
				old, next := tc.setup(t, c)
				c.write(t, resumeTestSessionID, old)
				c.write(t, retaskResumedSID, next+c.stoppedCall())
				if left {
					c.marker.IDLeftAt = c.at(cutDoubtAgo + 30*time.Minute)
				}
				c.rf.standOn(t, c.marker, observe.UnstickRequest{Class: observe.ClassPermissionPrompt})
				c.start(t, observe.UnstickState{})
				c.show(runner.Row{ID: retaskTestShort, SessionID: retaskResumedSID, PID: stubPID, Status: "waiting", State: "working", WaitingFor: "permission prompt"})
				c.passes(t, 15)
				c.leftStanding(t, c.words(t), "class "+string(observe.ClassPermissionPrompt), "cant-tell/"+string(tc.want))
			})
		}
	}
}
