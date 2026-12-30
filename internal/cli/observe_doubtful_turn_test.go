package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/observe/runner"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A person who types within two minutes of a wake leaves niwa unable to tell
// which of the two turns was its own. Once they have been active again, the
// watcher goes by the latest of the turns in doubt. Every transcript is made
// up, in a temporary home.

// doubtfulTurns are niwa's prompt three seconds after a wake at wake and the
// turn a person typed 113 seconds after it.
func doubtfulTurns(wake time.Time) string {
	return labelledTurn(wake.Add(3*time.Second), "human") + labelledTurn(wake.Add(113*time.Second), "human")
}

// doubtfulLedger records the wake at wake and the resume hook's entry for its
// relaunch, for the session id under root.
func doubtfulLedger(t *testing.T, root, id string, wake time.Time) {
	t.Helper()
	ledgerEntry(t, root, id, workspace.LedgerKindObserve, wake)
	if err := workspace.AppendOutsideResume(t.Context(), root, id, "test", wake.Add(2*time.Second), nil); err != nil {
		t.Fatal(err)
	}
}

// personAnswerLine is a permission prompt a person answered at at.
func personAnswerLine(at time.Time) string {
	return fmt.Sprintf(`{"type":"user","isSidechain":false,"timestamp":%q,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t","content":"x"}]},"permissionDecision":{"decision":"accept","source":"user_temporary"}}`+"\n",
		at.UTC().Format(time.RFC3339Nano))
}

// laterActs are the two ways a person is active again after the doubt.
var laterActs = map[string]func(time.Time) string{
	"a typed turn":       func(at time.Time) string { return labelledTurn(at, "human") },
	"an answered prompt": personAnswerLine,
}

// wantDialogReason checks the table's word for a dialog on m's session at each
// place that reads the facts.
func wantDialogReason(t *testing.T, m observe.Marker, now time.Time, want observe.DecisionReason) {
	t.Helper()
	for place, facts := range presenceReads(m, now) {
		if d, why := decideDialog(facts, now); why != want {
			t.Errorf("%s: Decide = %s, %s; want %s", place, d, why, want)
		}
	}
}

// The person was active again more than 30 minutes ago, 46 minutes after the
// wake: a dialog is decided about as any other. A second before the 30 minutes
// are over they are still taken to be there.
func TestADoubtfulTurnEndsForADialog(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	for name, act := range laterActs {
		for age, want := range map[time.Duration]observe.DecisionReason{
			observe.PersonWindow - 5*time.Second: observe.WhyPersonActive,
			observe.PersonWindow:                 observe.WhyNobodyThere,
		} {
			t.Run(fmt.Sprintf("%s, %v ago", name, age), func(t *testing.T) {
				later := now.Add(-age)
				wake := later.Add(-46 * time.Minute)
				f := newModeFixture(t, "auto")
				setConfigDir(t, false)
				f.writeTranscript(t, labelledTurn(wake.Add(-time.Hour), "human")+doubtfulTurns(wake)+act(later))
				doubtfulLedger(t, f.root, modeTestSession, wake)
				wantDialogReason(t, observe.Marker{SessionID: modeTestSession, WorkspaceRoot: f.root, Instance: filepath.Join(f.root, "inst-mode")}, now, want)
			})
		}
	}
}

// The same for a session that stopped on a usage limit an hour ago, over a
// whole pass. It is decided as far as the holder read, which nothing supplies.
func TestADoubtfulTurnEndsForAStoppedSession(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	wake := now.Add(-3 * time.Hour)
	limit := now.Add(-time.Hour)
	ended := fmt.Sprintf(`{"type":"assistant","isApiErrorMessage":true,"error":"rate_limit","timestamp":%q,"quotaLimits":{"resetsAt":%d,"rateLimitType":"five_hour"},"message":{"role":"assistant","stop_reason":"stop_sequence"}}`,
		limit.Format(time.RFC3339Nano), limit.Add(10*time.Minute).Unix()) + "\n"
	for name, act := range laterActs {
		t.Run(name, func(t *testing.T) {
			f := newModeFixture(t, "auto")
			setConfigDir(t, false)
			sessionsJob(t, f.jobs, modeTestSession, fmt.Sprintf(`{"sessionId":%q,"state":"failed"}`, modeTestSession))
			f.writeTranscript(t, labelledTurn(wake.Add(-time.Hour), "human")+doubtfulTurns(wake)+act(wake.Add(46*time.Minute))+ended)
			doubtfulLedger(t, f.root, modeTestSession, wake)
			got := passDecisions(t, f, now, runner.Row{ID: modeTestSession[:8], SessionID: modeTestSession, State: "failed"})
			if len(got) != 1 || got[0].Cause != observe.CauseUsageLimit || got[0].Reason != observe.WhyHolderUnreadable {
				t.Fatalf("decision lines = %+v; want one, usage-limit, holder-unreadable", got)
			}
		})
	}
}

// After a changed id no later turn or answer ends the doubt, whichever of the
// two transcripts it is in. The doubtful turn here is in the old one, and the
// person was active again under the old id or the new one.
func TestADoubtfulTurnInTheOldTranscriptStays(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	wake := now.Add(-3 * time.Hour)
	later := wake.Add(46 * time.Minute)
	for name, act := range laterActs {
		for place, under := range map[string]string{"under the old id": resumeTestSessionID, "under the new id": retaskResumedSID} {
			t.Run(name+" "+place, func(t *testing.T) {
				resumed := resumedRetaskSetup(t)
				rf := newRetaskFixture(t, func(rf *retaskFixture, s *retaskSetup) {
					resumed(rf, s)
					withRecordedMode(t, config.DispatchModeAuto)(rf, s)
				})
				body := map[string]string{
					resumeTestSessionID: labelledTurn(wake.Add(-time.Hour), "human") + doubtfulTurns(wake),
					retaskResumedSID:    "{}\n",
				}
				body[under] += act(later)
				for id, lines := range body {
					writeTestFile(t, sessionattach.TranscriptPath(enginebase.HomeDir(), rf.instancePath(), id), lines)
				}
				doubtfulLedger(t, rf.root, resumeTestSessionID, wake)
				want := observe.WhyUnattributedUnreadable
				if under == retaskResumedSID {
					want = observe.WhyActivityUnreadable
				}
				wantDialogReason(t, continuedMarker(rf), now, want)
			})
		}
	}
}

// A session that is back under the id niwa's records name, after one the watcher
// saw it leave, has changed its id too: what a person did there isn't read.
func TestADoubtfulTurnStaysAfterAnIDLeft(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	wake := now.Add(-3 * time.Hour)
	for name, act := range laterActs {
		t.Run(name, func(t *testing.T) {
			f := newModeFixture(t, "auto")
			setConfigDir(t, false)
			f.writeTranscript(t, labelledTurn(wake.Add(-time.Hour), "human")+doubtfulTurns(wake)+act(wake.Add(46*time.Minute)))
			doubtfulLedger(t, f.root, modeTestSession, wake)
			wantDialogReason(t, observe.Marker{SessionID: modeTestSession, WorkspaceRoot: f.root, Instance: filepath.Join(f.root, "inst-mode"),
				IDLeftAt: wake.Add(-30 * time.Minute)}, now, observe.WhyUnattributedUnreadable)
		})
	}
}

// The opposite case: nobody has been active since the doubtful turn, so when a
// person was last there isn't known, however long ago the turn was.
func TestADoubtfulTurnAloneStaysUnreadable(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	for _, ago := range []time.Duration{3 * time.Minute, time.Hour, 60 * time.Hour} {
		t.Run(ago.String(), func(t *testing.T) {
			wake := now.Add(-ago)
			f := newModeFixture(t, "auto")
			setConfigDir(t, false)
			f.writeTranscript(t, labelledTurn(wake.Add(-time.Hour), "human")+doubtfulTurns(wake))
			doubtfulLedger(t, f.root, modeTestSession, wake)
			wantDialogReason(t, observe.Marker{SessionID: modeTestSession, WorkspaceRoot: f.root, Instance: filepath.Join(f.root, "inst-mode")}, now, observe.WhyActivityUnreadable)
		})
	}
}

// One more turn that has no time to read, beside two dated ones in doubt.
//
// Such a turn is no turn in doubt: it is an entry niwa can't count, and holds
// the session for 30 minutes from the latest time it may have been written. That
// is the next dated line, since a transcript only grows at its end. So a
// person's dated turn after it covers it: it was written no later than that turn,
// and the 30 minutes after that turn are over no earlier than its own. With no
// dated line after it, the time is that of the file's last change. It never says
// that a person was active, so it ends no doubt itself.
func TestATurnWithoutATimeBesideADoubt(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	reply := func(at time.Time) string {
		return fmt.Sprintf(`{"type":"assistant","timestamp":%q,"message":{"role":"assistant","content":[]}}`+"\n", at.Format(time.RFC3339Nano))
	}
	for name, tc := range map[string]struct {
		later   time.Duration // how long ago the person was active again
		changed time.Duration // how long ago the file was last changed
		lines   func(doubt, bad, act string, wake time.Time) string
		want    observe.DecisionReason
	}{
		"then a person, 5 minutes ago": {5 * time.Minute, 0,
			func(doubt, bad, act string, _ time.Time) string { return doubt + bad + act }, observe.WhyPersonActive},
		"then a person, just under 30 minutes ago": {observe.PersonWindow - 5*time.Second, 0,
			func(doubt, bad, act string, _ time.Time) string { return doubt + bad + act }, observe.WhyPersonActive},
		"then a person, 30 minutes ago": {observe.PersonWindow, 0,
			func(doubt, bad, act string, _ time.Time) string { return doubt + bad + act }, observe.WhyNobodyThere},
		"then a person, 31 minutes ago": {31 * time.Minute, 0,
			func(doubt, bad, act string, _ time.Time) string { return doubt + bad + act }, observe.WhyNobodyThere},

		"after the person, the file changed just under 30 minutes ago": {time.Hour, observe.PersonWindow - 5*time.Second,
			func(doubt, bad, act string, _ time.Time) string { return doubt + act + bad }, observe.WhyUnattributedActive},
		"after the person, the file changed 30 minutes ago": {time.Hour, observe.PersonWindow,
			func(doubt, bad, act string, _ time.Time) string { return doubt + act + bad }, observe.WhyNobodyThere},

		"and no person later": {time.Hour, 0, func(doubt, bad, _ string, wake time.Time) string { return doubt + bad + reply(wake.Add(3*time.Minute)) }, observe.WhyActivityUnreadable},

		"which is the person's later one, the file changed 5 minutes ago": {time.Hour, 5 * time.Minute,
			func(doubt, bad, _ string, wake time.Time) string { return doubt + reply(wake.Add(3*time.Minute)) + bad }, observe.WhyActivityUnreadable},
		"which is the person's later one, the file changed 31 minutes ago": {time.Hour, 31 * time.Minute,
			func(doubt, bad, _ string, wake time.Time) string { return doubt + reply(wake.Add(3*time.Minute)) + bad }, observe.WhyActivityUnreadable},
	} {
		for actName, act := range laterActs {
			for badName, bad := range map[string]string{
				"no time":      undated(act(now)),
				"garbled time": strings.Replace(act(now), now.Format(time.RFC3339Nano), "not a time", 1),
			} {
				t.Run(name+", "+actName+", "+badName, func(t *testing.T) {
					later := now.Add(-tc.later)
					wake := later.Add(-46 * time.Minute)
					f := newModeFixture(t, "auto")
					setConfigDir(t, false)
					path := f.writeTranscript(t, labelledTurn(wake.Add(-time.Hour), "human")+tc.lines(doubtfulTurns(wake), bad, act(later), wake))
					changed := now.Add(-tc.changed)
					if err := os.Chtimes(path, changed, changed); err != nil {
						t.Fatal(err)
					}
					doubtfulLedger(t, f.root, modeTestSession, wake)
					wantDialogReason(t, observe.Marker{SessionID: modeTestSession, WorkspaceRoot: f.root, Instance: filepath.Join(f.root, "inst-mode")}, now, tc.want)
				})
			}
		}
	}
}
