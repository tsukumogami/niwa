package cli

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/activity"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/observe/runner"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The decision line of a session left alone over a turn in doubt says so in its
// detail, and says whether the turn is from before the session changed its id.
const (
	doubtText = "a turn in doubt"
	oldIDText = "a turn in doubt from before the session changed its id"
)

// details are the decision lines about the session, once each, as
// decision/reason and, after a space, the detail.
func (c *cutSession) details(t *testing.T) []string {
	t.Helper()
	entries, err := observe.ReadLog(c.rf.home, observe.LogFilter{})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		for _, d := range e.Decisions {
			line := strings.TrimSpace(string(d.Decision) + "/" + string(d.Reason) + " " + d.Detail)
			if !slices.Contains(out, line) {
				out = append(out, line)
			}
		}
	}
	return out
}

// doubtCases are sessions with their transcripts and what a line about them
// has to say: text is the detail, "" for none. person and turn are the reasons
// while no wake is owed and while one is.
var doubtCases = map[string]struct {
	changed     bool
	setup       func(t *testing.T, c *cutSession) (old, next string)
	person, own observe.DecisionReason
	text        string
}{
	"one id": {false, func(_ *testing.T, c *cutSession) (string, string) {
		return "", c.doubt()
	}, observe.WhyActivityUnreadable, observe.WhyActivityUnreadable, doubtText},
	"one id, claimed by a second resume": {false, func(t *testing.T, c *cutSession) (string, string) {
		if err := workspace.AppendOutsideResume(t.Context(), c.rf.root, resumeTestSessionID, "test", c.at(cutDoubtAgo-105*time.Second), nil); err != nil {
			t.Fatal(err)
		}
		return "", c.doubt()
	}, observe.WhyUnattributedUnreadable, observe.WhyTurnInDoubt, doubtText},
	"an id left": {false, func(_ *testing.T, c *cutSession) (string, string) {
		c.marker.IDLeftAt = c.at(cutDoubtAgo + time.Hour)
		return "", c.upToTheDoubt(true)
	}, observe.WhyUnattributedUnreadable, observe.WhyTurnInDoubt, doubtText},
	"under the old id": {true, func(_ *testing.T, c *cutSession) (string, string) {
		return c.doubt(), c.newOpening()
	}, observe.WhyActivityUnreadable, observe.WhyActivityUnreadable, oldIDText},
	"under the old id, active later": {true, func(_ *testing.T, c *cutSession) (string, string) {
		return c.upToTheDoubt(true), c.newOpening()
	}, observe.WhyUnattributedUnreadable, observe.WhyTurnInDoubt, oldIDText},
	"under the new id": {true, func(t *testing.T, c *cutSession) (string, string) {
		doubtfulLedger(t, c.rf.root, retaskResumedSID, c.at(cutLaterAgo))
		return labelledTurn(c.at(cutDoubtAgo+time.Hour), "human"), doubtfulTurns(c.at(cutLaterAgo))
	}, observe.WhyActivityUnreadable, observe.WhyActivityUnreadable, doubtText},
	"under both": {true, func(t *testing.T, c *cutSession) (string, string) {
		doubtfulLedger(t, c.rf.root, retaskResumedSID, c.at(cutLaterAgo))
		return c.doubt(), doubtfulTurns(c.at(cutLaterAgo))
	}, observe.WhyActivityUnreadable, observe.WhyActivityUnreadable, oldIDText},
	"under both, active later": {true, func(t *testing.T, c *cutSession) (string, string) {
		doubtfulLedger(t, c.rf.root, retaskResumedSID, c.at(cutLaterAgo))
		return c.upToTheDoubt(true), doubtfulTurns(c.at(cutLaterAgo)) + labelledTurn(c.at(4*time.Hour), "human")
	}, observe.WhyUnattributedUnreadable, observe.WhyTurnInDoubt, oldIDText},
	"a state file that can't be read": {true, func(t *testing.T, c *cutSession) (string, string) {
		breakLedgerFile(t, c.rf.root, retaskResumedSID)
		return labelledTurn(c.at(cutDoubtAgo+time.Hour), "human"), labelledTurn(c.at(cutLaterAgo), "human")
	}, observe.WhyActivityUnreadable, observe.WhyActivityUnreadable, ""},
	"a turn in doubt and a state file that can't be read": {true, func(t *testing.T, c *cutSession) (string, string) {
		breakLedgerFile(t, c.rf.root, retaskResumedSID)
		return c.doubt(), labelledTurn(c.at(cutLaterAgo), "human")
	}, observe.WhyActivityUnreadable, observe.WhyActivityUnreadable, ""},
}

func TestALineSaysWhenATurnInDoubtIsBehindIt(t *testing.T) {
	for name, tc := range doubtCases {
		for _, place := range []string{"on a dialog", "stopped", "a wake owed"} {
			t.Run(name+", "+place, func(t *testing.T) {
				var mods []func(*retaskFixture, *retaskSetup)
				if place == "on a dialog" {
					mods = append(mods, permissionPrompt)
				}
				var c *cutSession
				id := resumeTestSessionID
				if tc.changed {
					c, id = newContinued(t, place == "on a dialog", mods...), retaskResumedSID
				} else {
					c = newCutSession(t, place == "on a dialog", mods...)
				}
				old, next := tc.setup(t, c)
				if old != "" {
					c.write(t, resumeTestSessionID, old)
				}
				c.write(t, id, next+c.stoppedCall())
				st, want := observe.UnstickState{}, tc.person
				switch place {
				case "on a dialog":
					c.rf.standOn(t, c.marker, observe.UnstickRequest{Class: observe.ClassPermissionPrompt})
				case "a wake owed":
					st, want = c.owes(), tc.own
				}
				c.start(t, st)
				if place == "on a dialog" {
					c.show(runner.Row{ID: retaskTestShort, SessionID: id, PID: stubPID, Status: "waiting", State: "working", WaitingFor: "permission prompt"})
				}
				c.passes(t, 3)
				c.rf.assertNoAction(t)
				line := strings.TrimSpace("cant-tell/" + string(want) + " " + tc.text)
				got := c.details(t)
				t.Logf("%q", got)
				if !slices.Equal(got, []string{line}) {
					t.Errorf("the lines say %q, want %q alone", got, line)
				}
			})
		}
	}
}

// A transcript that isn't there is no turn in doubt.
func TestALineAboutAMissingTranscriptNamesNoTurn(t *testing.T) {
	c := newCutSession(t, false)
	if err := os.RemoveAll(sessionTranscriptOf(c, resumeTestSessionID)); err != nil {
		t.Fatal(err)
	}
	for place, facts := range presenceReads(c.marker, c.now) {
		_, why := decideDialog(facts, c.now)
		if why != observe.WhyActivityUnreadable || facts.DoubtFor(why) != "" {
			t.Errorf("%s: %s with %q, want activity-unreadable with nothing", place, why, facts.DoubtFor(why))
		}
	}
}

func sessionTranscriptOf(c *cutSession, id string) string {
	return sessionlist.TranscriptPath(c.rf.home, c.rf.instancePath(), id, "")
}

// Which of a session's two transcripts a line goes by when both leave the
// activity unknown. A read that didn't reach far enough back hides no turn in
// doubt; one that failed does.
func TestTheTurnInDoubtBehindAnActivity(t *testing.T) {
	unknown := func(reason string) activity.Activity {
		return activity.Activity{State: activity.StateUnknown, Reason: reason}
	}
	doubt, beyond, missing := unknown(activity.ReasonAmbiguousClaim), unknown(activity.ReasonBeyondRead), unknown("no-transcript")
	unread := doubt
	unread.LedgerUnread = true
	at := activity.Activity{State: activity.StateAt, At: time.Now()}
	for name, tc := range map[string]struct {
		now  activity.Activity
		old  *activity.Activity
		want observe.Doubt
	}{
		"a time":                           {at, nil, ""},
		"beyond the read":                  {beyond, nil, ""},
		"missing":                          {missing, nil, ""},
		"no state file":                    {unread, nil, ""},
		"in doubt":                         {doubt, nil, observe.DoubtTurn},
		"in doubt, a time before":          {doubt, &at, observe.DoubtTurn},
		"in doubt, beyond the read before": {doubt, &beyond, observe.DoubtTurn},
		"in doubt, unreadable before":      {doubt, &unread, ""},
		"a time, in doubt before":          {at, &doubt, observe.DoubtOldID},
		"beyond the read, in doubt before": {beyond, &doubt, observe.DoubtOldID},
		"missing, in doubt before":         {missing, &doubt, ""},
		"no state file, in doubt before":   {unread, &doubt, ""},
		"in doubt in both":                 {doubt, &doubt, observe.DoubtOldID},
	} {
		if got := doubtBehind(tc.now, tc.old); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

// An act refused on its second look at the facts names the turn as the pass
// does.
func TestARefusedActNamesTheTurnInDoubt(t *testing.T) {
	for place, want := range map[string]string{"same id": doubtText, "old transcript": oldIDText, "new transcript": doubtText} {
		t.Run(place, func(t *testing.T) {
			c, _, _ := newDoubtAt(t, place, true)
			c.start(t, c.owes())
			res := observerUnstick(context.Background(), c.marker, finishingRequest(stoppedTurn))
			if res.Reason != string(observe.WhyTurnInDoubt) || res.Detail != want || res.Question != "" || res.Command != "" {
				t.Errorf("the act says %+v, want turn-in-doubt with %q", res, want)
			}
			c.rf.assertNoAction(t)
		})
	}
}

// The first text ends once a person has been active and niwa retask has run, in
// either order, in a session that changed its id too. The second one stays.
func TestRetaskEndsTheFirstTextAndNotTheSecond(t *testing.T) {
	for place, want := range map[string]string{"same id": doubtText, "an id left": doubtText, "new transcript": doubtText, "old transcript": oldIDText} {
		for _, typed := range []string{"before", "after"} {
			t.Run(place+", typed "+typed+" the retask", func(t *testing.T) {
				from := place
				if place == "an id left" {
					from = "same id"
				}
				c, id, lines := newDoubtAt(t, from, typed == "before")
				if place == "an id left" {
					c.marker.IDLeftAt = c.at(cutDoubtAgo + time.Hour)
				}
				says := func(at time.Time) (observe.DecisionReason, string) {
					facts := observerFacts(c.marker, at)
					_, why := decideDialog(facts, at)
					return why, string(facts.DoubtFor(why))
				}
				c.start(t, c.owes())
				if why, text := says(c.now); text != want {
					t.Fatalf("before the retask: %s with %q, want %q", why, text, want)
				}
				lines, at := c.retasked(t, id, lines)
				c.list(true)
				c.setClock(at.Add(2 * time.Minute))
				c.passes(t, 2)
				if c.kept(t).PendingWake != nil {
					t.Fatal("the wake is still owed after the retask")
				}
				last := at
				if typed == "after" {
					if why, text := says(last.Add(31 * time.Minute)); text != want {
						t.Errorf("after the retask alone: %s with %q, want %q until somebody types", why, text, want)
					}
					last = at.Add(10 * time.Minute)
					c.write(t, id, lines+labelledTurn(last, "human"))
				}
				why, text := says(last.Add(31 * time.Minute))
				if place == "old transcript" {
					if text != oldIDText {
						t.Errorf("after both: %s with %q, want %q", why, text, oldIDText)
					}
				} else if why != observe.WhyNobodyThere || text != "" {
					t.Errorf("after both: %s with %q, want the watcher to decide as usual", why, text)
				}
			})
		}
	}
}

// What niwa sessions and the session-facts document say of an activity doesn't
// show whether the state file could be read.
func TestTheDocumentsDontShowAnUnreadStateFile(t *testing.T) {
	doubt := activity.Activity{State: activity.StateUnknown, Reason: activity.ReasonAmbiguousClaim}
	unread := doubt
	unread.LedgerUnread = true
	if got, want := sessionlist.ActivityDoc(unread, unread), sessionlist.ActivityDoc(doubt, doubt); got != want {
		t.Errorf("the document says %+v, want %+v", got, want)
	}
}
