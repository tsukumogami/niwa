package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/observe/runner"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// What niwa's files say about a turn in doubt, and what they leave alone.

// A person who resumes the session by hand within two minutes of the wake and
// types there leaves a second resume entry, which claims their turn. A retask
// whose prompt never arrived claims it too. No turn is a person's then, but one
// may be, so only a later turn of theirs ends the doubt, and no prompt of niwa's.
func TestAClaimedTurnInDoubtStays(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	wake := now.Add(-5 * time.Hour)
	for name, claim := range map[string]func(t *testing.T, root string){
		"a second resume": func(t *testing.T, root string) {
			if err := workspace.AppendOutsideResume(t.Context(), root, modeTestSession, "test", wake.Add(105*time.Second), nil); err != nil {
				t.Fatal(err)
			}
		},
		"a retask without its prompt": func(t *testing.T, root string) {
			ledgerEntry(t, root, modeTestSession, workspace.LedgerKindRetask, wake.Add(time.Minute))
		},
	} {
		for what, want := range map[string]observe.DecisionReason{
			"nothing later":      observe.WhyUnattributedUnreadable,
			"a later retask":     observe.WhyUnattributedUnreadable,
			"a person's turn":    observe.WhyNobodyThere,
			"an answered prompt": observe.WhyNobodyThere,
		} {
			t.Run(name+", "+what, func(t *testing.T) {
				f := newModeFixture(t, "auto")
				setConfigDir(t, false)
				lines, later := labelledTurn(wake.Add(-time.Hour), "human")+doubtfulTurns(wake), wake.Add(46*time.Minute)
				doubtfulLedger(t, f.root, modeTestSession, wake)
				claim(t, f.root)
				switch what {
				case "a later retask":
					ledgerEntry(t, f.root, modeTestSession, workspace.LedgerKindRetask, later)
					lines += labelledTurn(later.Add(3*time.Second), "human")
				case "a person's turn":
					lines += labelledTurn(later, "human")
				case "an answered prompt":
					lines += personAnswerLine(later)
				}
				f.writeTranscript(t, lines)
				wantDialogReason(t, observe.Marker{SessionID: modeTestSession, WorkspaceRoot: f.root, Instance: filepath.Join(f.root, "inst-mode")}, now, want)
			})
		}
	}
}

// A session state file that can't be read says nothing about which turns are
// niwa's, so no later turn ends the doubt: the session is left alone on a
// dialog, stopped, and right before an act, whichever of its ids the file is
// for. The recorded id's file has the session's mode too, which is read first.
func TestADoubtWithAnUnreadableSessionState(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	wake := now.Add(-3 * time.Hour)
	later := labelledTurn(wake.Add(46*time.Minute), "human")
	for name, tc := range map[string]struct {
		id string
		// changed has the session gone on under a new id.
		changed bool
		// want and read are the words while the file is broken and not.
		want, read observe.DecisionReason
	}{
		"the only id's file": {resumeTestSessionID, false, observe.WhyModeUnreadable, observe.WhyNobodyThere},
		"the old id's file":  {resumeTestSessionID, true, observe.WhyModeUnreadable, observe.WhyActivityUnreadable},
		"the new id's file":  {retaskResumedSID, true, observe.WhyActivityUnreadable, observe.WhyUnattributedUnreadable},
	} {
		id, want := tc.id, tc.want
		for _, broken := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, broken %v", name, broken), func(t *testing.T) {
				resumed := resumedRetaskSetup(t)
				rf := newRetaskFixture(t, func(rf *retaskFixture, s *retaskSetup) {
					if tc.changed {
						resumed(rf, s)
					}
					withRecordedMode(t, config.DispatchModeAuto)(rf, s)
				})
				marker, runs := unstickMarker(rf), resumeTestSessionID
				body := map[string]string{resumeTestSessionID: labelledTurn(wake.Add(-time.Hour), "human")}
				if tc.changed {
					marker, runs = continuedMarker(rf), retaskResumedSID
					body[runs] = "{}\n"
				}
				body[id] += doubtfulTurns(wake)
				body[runs] += later
				for id, lines := range body {
					writeTestFile(t, sessionattach.TranscriptPath(enginebase.HomeDir(), rf.instancePath(), id), lines)
				}
				doubtfulLedger(t, rf.root, id, wake)
				if broken {
					breakLedgerFile(t, rf.root, id)
				}
				for place, facts := range presenceReads(marker, now) {
					d, why := decideDialog(facts, now)
					refused := refusedFor(t, facts, now)
					if !broken {
						if why != tc.read {
							t.Errorf("%s: %s, %s; want %s while the file can be read", place, d, why, tc.read)
						}
						continue
					}
					if d != observe.DecisionCantTell || why != want || refused != want {
						t.Errorf("%s: %s, %s, and an act is refused with %q; want cant-tell, %s and the same refusal", place, d, why, refused, want)
					}
					if facts.LastUnattributedActivity.OK {
						t.Errorf("%s: the last unattributed turn is at %s, want no time without the file", place, facts.LastUnattributedActivity.Value)
					}
				}
			})
		}
	}
}

// What niwa sessions prints about the session stays what it was: the person's
// later turn, and no time for the unattributed one.
func TestSessionsPrintsATurnInDoubtAsBefore(t *testing.T) {
	wake := time.Now().UTC().Truncate(time.Second).Add(-3 * time.Hour)
	later := wake.Add(46 * time.Minute)
	for name, tc := range map[string]struct {
		lines string
		want  clidoc.Activity
	}{
		"nobody since": {"", clidoc.Activity{State: clidoc.ActivityUnknown, Reason: clidoc.ActivityReasonAmbiguousClaim, UnattributedReason: clidoc.ActivityReasonAmbiguousClaim}},
		"a turn since": {labelledTurn(later, "human"), clidoc.Activity{State: clidoc.ActivityAt, At: later.Format(time.RFC3339), UnattributedReason: clidoc.ActivityReasonAmbiguousClaim}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newModeFixture(t, "auto")
			f.writeTranscript(t, labelledTurn(wake.Add(-time.Hour), "human")+doubtfulTurns(wake)+tc.lines)
			doubtfulLedger(t, f.root, modeTestSession, wake)
			if doc, _ := f.facts(t, modeTestSession); doc.Activity != tc.want {
				t.Errorf("activity = %+v, want %+v", doc.Activity, tc.want)
			}
		})
	}
}

// A removal still keeps the session's instance for a turn in doubt, also once
// the person's later turn is too old to keep it.
func TestARemovalKeepsATurnInDoubtAsBefore(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	setConfigDir(t, false)
	wake := time.Now().UTC().Truncate(time.Second).Add(-100 * time.Hour)
	later := wake.Add(46 * time.Minute)
	writePassTranscript(t, f, labelledTurn(wake.Add(-time.Hour), "human")+doubtfulTurns(wake)+labelledTurn(later, "human"), later)
	doubtfulLedger(t, f.root, passSessionID, wake)
	facts, read := removalpass.UnitSessionFacts(context.Background(), f.root, f.inst, f.jobsDir, time.Now(), io.Discard)
	if !read || len(facts) != 1 || !facts[0].Activity.Equal(later) || !facts[0].UnattributedUnreadable {
		t.Fatalf("facts %+v, read %v; want the person's turn and an unattributed one with no time", facts, read)
	}
	f.kept(t, f.run(t), "niwa: kept test-ws-pass: could not check: hold check: session "+passSessionID+
		": its unattributed turn can't be read; no date to look again, due\n")
}

// writtenSessionState and writtenWatcherState are the two state files as niwa
// 0.74.0 writes them, with the times left open.
const (
	writtenSessionState = `{"schema":"niwa.session-state/v2","session_id":%q,"ledger":[{"at":%q,"kind":"observe","by":{"watcher":"1/host/start","armed_by_user":"someone"}},{"at":%q,"kind":"outside-resume"}]}`
	writtenWatcherState = `{"schema":"niwa.observe.unstick/v1","class":"waiting on a permission prompt","first_seen":%q,"last_dialog":%[1]q,"attempts":0,"updated":%[1]q%s}`
)

// Files written before niwa went by the latest of the turns in doubt are read
// as they are. The session is helped, once, when no wake is owed, and left alone
// when one is. Nothing the watcher writes then has a member those files don't
// know.
func TestTheStateFilesOfATurnInDoubtStayAsTheyWere(t *testing.T) {
	for _, owed := range []bool{false, true} {
		t.Run(fmt.Sprintf("a wake owed %v", owed), func(t *testing.T) {
			c := newCutSession(t, !owed, permissionPrompt)
			c.write(t, resumeTestSessionID, c.before())
			if !owed {
				c.rf.standOn(t, c.marker, observe.UnstickRequest{Class: observe.ClassPermissionPrompt})
			}
			c.start(t, observe.UnstickState{})
			stamp := func(at time.Time) string { return at.Format(time.RFC3339Nano) }
			wake := c.at(cutDoubtAgo)
			sessionPath := filepath.Join(workspace.SessionStateDir(c.rf.root), resumeTestSessionID+".json")
			writeTestFile(t, sessionPath, fmt.Sprintf(writtenSessionState, resumeTestSessionID, stamp(wake), stamp(wake.Add(2*time.Second))))
			pending := ""
			if owed {
				pending = fmt.Sprintf(`,"pending_wake":{"stopped_at":%q,"turn_id":%q,"class":"waiting on a permission prompt"}`, stamp(c.at(cutStopAgo)), stoppedTurn)
			}
			watcherPath := filepath.Join(observe.UnstickDir(c.rf.home), resumeTestSessionID+".json")
			writeTestFile(t, watcherPath, fmt.Sprintf(writtenWatcherState, stamp(c.at(time.Hour)), pending))
			if !owed {
				c.show(runner.Row{ID: retaskTestShort, SessionID: resumeTestSessionID, PID: stubPID, Status: "waiting", State: "working", WaitingFor: "permission prompt"})
				// The listing shows the session at work once it was woken.
				prev := observeRetaskCore
				observeRetaskCore = func(ctx context.Context, v workerView, rc retaskCaller) (retaskResult, error) {
					res, err := prev(ctx, v, rc)
					c.list(true)
					return res, err
				}
				t.Cleanup(func() { observeRetaskCore = prev })
			}
			c.passes(t, 15)

			stops, _, wakes := actionCount(c.rf.stubCalls(t))
			want := 1
			if owed {
				want = 0
				if !slices.Contains(c.words(t), inDoubt) {
					t.Errorf("the record says %q, want %s among it", c.words(t), inDoubt)
				}
			}
			if stops != want || wakes != want {
				t.Errorf("%d stops and %d wakes, want %d of each; the record says %q", stops, wakes, want, c.words(t))
			}
			onlyMembers(t, sessionPath, "schema", "session_id", "mode", "ledger", "checkpoint", "hook_evicted_through")
			onlyMembers(t, watcherPath, "schema", "class", "first_seen", "last_dialog", "attempts", "last_attempt", "wakes", "in_flight",
				"pending_wake", "dropped_wake", "updated", "prompt_id", "call_id", "answer_hold", "answer_released", "orphan", "mode_answer",
				"auto_since", "refused_at", "bring_back")
		})
	}
}

// onlyMembers checks that the document at path has no member but known.
func onlyMembers(t *testing.T, path string, known ...string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	for name := range doc {
		if !slices.Contains(known, name) {
			t.Errorf("%s has the member %q", filepath.Base(path), name)
		}
	}
}
