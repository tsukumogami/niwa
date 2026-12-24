package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/activity"
	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// An unattributed turn only ever makes removal and the watcher more careful:
// it keeps a unit, voids a mark and leaves a session alone, as a person's
// turn does. These tests build the fact from a real transcript and the
// resumed hook's ledger entry, read it through the readers the pass and the
// observer use, and run each with CLAUDE_CONFIG_DIR unset and set.

// configDirCases runs fn once with CLAUDE_CONFIG_DIR unset and once with it
// set to a temporary directory, where Claude Code then keeps its transcripts.
func configDirCases(t *testing.T, fn func(t *testing.T, set bool)) {
	for name, set := range map[string]bool{"CLAUDE_CONFIG_DIR unset": false, "CLAUDE_CONFIG_DIR set": true} {
		t.Run(name, func(t *testing.T) { fn(t, set) })
	}
}

// setConfigDir points CLAUDE_CONFIG_DIR at a temporary directory, or clears
// it, within the test process only.
func setConfigDir(t *testing.T, set bool) {
	t.Helper()
	if set {
		t.Setenv("CLAUDE_CONFIG_DIR", canonicalTempDir(t))
		return
	}
	t.Setenv("CLAUDE_CONFIG_DIR", "")
}

// writePassTranscript writes the marked pass's transcript, with body, and
// dates the file at, so the transcript's own time voids no mark made after
// it.
func writePassTranscript(t *testing.T, f markedPass, body string, at time.Time) {
	t.Helper()
	path := sessionattach.TranscriptPath(f.home, f.inst, passSessionID)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

// resumedPassUnit is a stopped dispatched unit whose transcript holds the
// dispatch prompt and, an hour back, a turn a resume carried: the resumed
// hook's entry sits just before it, so the turn reads unattributed. The
// pass marks it over and keeps it for that turn. It returns the fixture,
// the turn's time and the transcript written so far.
func resumedPassUnit(t *testing.T, set bool) (markedPass, time.Time, string) {
	t.Helper()
	f := newMarkedPass(t, 0, true)
	setConfigDir(t, set)
	turn := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	body := transcriptTurn(turn.Add(-time.Hour).Format(time.RFC3339Nano), "human", "do the task") +
		transcriptTurn(turn.Format(time.RFC3339Nano), "human", "carry on")
	writePassTranscript(t, f, body, turn)
	if err := workspace.AppendOutsideResume(t.Context(), f.root, passSessionID, "test", turn.Add(-3*time.Second), nil); err != nil {
		t.Fatal(err)
	}

	// The facts the pass reads: no person's turn, the unattributed one.
	facts, read := unitSessionFacts(context.Background(), f.root, f.inst, f.jobsDir, time.Now())
	if !read || len(facts) != 1 {
		t.Fatalf("facts %+v, read %v; want the one session", facts, read)
	}
	if !facts[0].Activity.IsZero() || !facts[0].UnattributedActivity.Equal(turn) {
		t.Fatalf("facts %+v; want no person's turn and the unattributed turn at %s", facts[0], turn)
	}

	res := f.run(t)
	held := "held by session " + passSessionID + ": "
	review := turn.Add(removal.ActivityWindow)
	evidence := held + "an unattributed turn at " + turn.Format(time.RFC3339) + "; look again " + review.Format(time.RFC3339)
	f.kept(t, res, "niwa: kept test-ws-pass: held: hold check: "+evidence+"\n")
	if len(res.Kept) != 1 {
		t.Fatalf("kept %+v; want the one hold", res.Kept)
	}
	if got := res.Kept[0].Check; got.Name != removal.CheckHold || got.Evidence != evidence || !got.Review.Equal(review) || got.Due {
		t.Fatalf("kept by %+v; want the unattributed turn's hold, review %s, not due", got, review)
	}
	if f.overAsked() != 1 {
		t.Fatalf("the over command ran %d times; want once", f.overAsked())
	}
	if st := f.mark(); st.Kind != removal.MarkValid {
		t.Fatalf("mark = %s %q; want valid, the turn being before it", st.Kind, st.Reason)
	}
	return f, turn, body
}

// removalUnattributed keeps only a known time, and lastActivity takes the
// later of a session's two facts and since.
func TestRemovalUnattributedAndLastActivity(t *testing.T) {
	at := time.Date(2026, 12, 19, 8, 30, 0, 0, time.UTC)
	if got := removalUnattributed(clidoc.Activity{State: clidoc.ActivityNone, LastUnattributedAt: at.Format(time.RFC3339)}); !got.Equal(at) {
		t.Errorf("at: %v; want %v", got, at)
	}
	for _, a := range []clidoc.Activity{
		{State: clidoc.ActivityNone},
		{State: clidoc.ActivityAt, At: at.Format(time.RFC3339)},
		{State: clidoc.ActivityUnknown, Reason: clidoc.ActivityReasonBeyondRead, UnattributedReason: clidoc.ActivityReasonBeyondRead},
		{State: clidoc.ActivityNone, LastUnattributedAt: "not a time"},
	} {
		if got := removalUnattributed(a); !got.IsZero() {
			t.Errorf("%+v: %v; want zero", a, got)
		}
	}

	since := at.Add(-3 * time.Hour)
	sessions := []removal.SessionFacts{
		{ID: "a", Activity: at.Add(-2 * time.Hour)},
		{ID: "b", Activity: at.Add(-time.Hour), UnattributedActivity: at},
	}
	if got := lastActivity(sessions, since); !got.Equal(at) {
		t.Errorf("lastActivity = %v; want the unattributed turn at %v", got, at)
	}
	if got := lastActivity(nil, since); !got.Equal(since) {
		t.Errorf("lastActivity of no sessions = %v; want since %v", got, since)
	}
}

// runPassAt runs the fixture's pass with the rule's clock at now.
func runPassAt(t *testing.T, f markedPass, now time.Time) passResult {
	t.Helper()
	res, err := runPass(context.Background(), f.root, passActAll, passScope{JobsDir: f.jobsDir, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// An unattributed turn keeps the unit for ActivityWindow with its own keep
// line, in the pass that marks it over.
func TestUnattributedTurnKeepsTheUnit(t *testing.T) {
	configDirCases(t, func(t *testing.T, set bool) {
		resumedPassUnit(t, set)
	})
}

// A resume followed within the claim window by a second human-labelled turn
// can't be told apart: both the person's activity and the unattributed turn
// read ambiguous-claim. Before resumes were claimed, the later turn read as a
// person's and kept the unit. It still keeps, with an undated line, where
// the pass would otherwise remove the unit on its mark.
func TestAnAmbiguousUnattributedTurnKeepsTheUnit(t *testing.T) {
	configDirCases(t, func(t *testing.T, set bool) {
		f := newMarkedPass(t, 0, true)
		setConfigDir(t, set)
		turn := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
		body := transcriptTurn(turn.Add(-time.Hour).Format(time.RFC3339Nano), "human", "do the task") +
			transcriptTurn(turn.Format(time.RFC3339Nano), "human", "carry on") +
			transcriptTurn(turn.Add(30*time.Second).Format(time.RFC3339Nano), "human", "and this too")
		writePassTranscript(t, f, body, turn.Add(30*time.Second))
		if err := workspace.AppendOutsideResume(t.Context(), f.root, passSessionID, "test", turn.Add(-3*time.Second), nil); err != nil {
			t.Fatal(err)
		}

		facts, read := unitSessionFacts(context.Background(), f.root, f.inst, f.jobsDir, time.Now())
		if !read || len(facts) != 1 || !facts[0].Activity.IsZero() || !facts[0].UnattributedActivity.IsZero() || !facts[0].UnattributedUnreadable {
			t.Fatalf("facts %+v, read %v; want no time of either kind and the unattributed turn unreadable", facts, read)
		}

		res := f.run(t)
		evidence := "session " + passSessionID + ": its unattributed turn can't be read; no date to look again, due"
		f.kept(t, res, "niwa: kept test-ws-pass: could not check: hold check: "+evidence+"\n")
		if len(res.Kept) != 1 {
			t.Fatalf("kept %+v; want the one hold", res.Kept)
		}
		if got := res.Kept[0].Check; got.Name != removal.CheckHold || got.Evidence != evidence || !got.Review.IsZero() || !got.Due {
			t.Fatalf("kept by %+v; want the undated unattributed hold, due", got)
		}
		if st := f.mark(); st.Kind != removal.MarkValid {
			t.Fatalf("mark = %s %q; want valid: only the hold keeps the unit", st.Kind, st.Reason)
		}
	})
}

// An unattributed turn after the mark voids it, as a person's later turn
// does. Read past the activity window, where no turn keeps the unit any
// more, the voided mark is asked about again, and a not-over answer keeps
// the unit; without the later turn, the same pass removes the unit on its
// mark without asking.
func TestUnattributedTurnAfterTheMarkVoidsIt(t *testing.T) {
	configDirCases(t, func(t *testing.T, set bool) {
		for name, later := range map[string]bool{"a later unattributed turn": true, "no later turn": false} {
			t.Run(name, func(t *testing.T) {
				f, first, body := resumedPassUnit(t, set)
				marked := f.mark().Mark.MarkedAt
				var turn time.Time
				if later {
					// marked_at holds whole seconds: wait for a second after it.
					for turn = time.Now().UTC().Truncate(time.Second); !turn.After(marked); turn = time.Now().UTC().Truncate(time.Second) {
						time.Sleep(50 * time.Millisecond)
					}
					if err := workspace.AppendOutsideResume(t.Context(), f.root, passSessionID, "test", turn.Add(-2*time.Second), nil); err != nil {
						t.Fatal(err)
					}
					body += transcriptTurn(turn.Format(time.RFC3339Nano), "human", "resumed again")
					// The file stays dated before the mark, so only the fact
					// can void it.
					writePassTranscript(t, f, body, first)

					facts, read := unitSessionFacts(context.Background(), f.root, f.inst, f.jobsDir, time.Now())
					if !read || len(facts) != 1 || !facts[0].Activity.IsZero() || !facts[0].UnattributedActivity.Equal(turn) {
						t.Fatalf("facts %+v, read %v; want only the later unattributed turn", facts, read)
					}
					since := stoppedActivity(f.jobsDir, f.home, f.inst, passSessionID)
					if since.Truncate(time.Second).After(marked) {
						t.Fatalf("the job state or transcript is dated %s, after the mark at %s; the test needs only the fact to void it", since, marked)
					}
					st := removal.ReadMark(f.ledger(), f.inst, time.Now(), &removal.VoidInput{LastActivity: lastActivity(facts, since)})
					if st.Kind != removal.MarkVoided || !strings.Contains(st.Reason, turn.Format(time.RFC3339)) {
						t.Fatalf("mark = %s %q; want voided by the turn at %s", st.Kind, st.Reason, turn)
					}
				}

				// The over command now answers not over: a voided mark is
				// asked again, and only a valid mark lets the unit go.
				f.setOver(t, 1)
				res := runPassAt(t, f, time.Now().Add(removal.ActivityWindow+2*time.Hour))
				if !later {
					if f.overAsked() != 1 {
						t.Fatalf("the over command ran %d times; want once, the mark still valid", f.overAsked())
					}
					if res.Reaped != 1 || len(*f.removed) != 1 {
						t.Fatalf("reaped %d, removed %v; want the unit removed on its mark\nstderr:\n%s", res.Reaped, *f.removed, f.stderr.String())
					}
					return
				}
				if f.overAsked() != 2 {
					t.Fatalf("the over command ran %d times; want it asked again on the voided mark", f.overAsked())
				}
				if res.Reaped != 0 || len(*f.removed) != 0 || len(f.fake.removed) != 0 {
					t.Fatalf("reaped %d, removed %v; want the voided mark to keep the unit\nstderr:\n%s", res.Reaped, *f.removed, f.stderr.String())
				}
				if _, err := os.Stat(filepath.Join(f.inst, ".niwa", "instance.json")); err != nil {
					t.Fatalf("the instance isn't at its own path: %v", err)
				}
				if o := f.outcome(t, res); o.Kind == outcomeReapedOnMark || o.Marked {
					t.Fatalf("outcome %+v; want the unit not taken on its mark", o)
				}
			})
		}
	})
}

// The observer reads a resumed turn as the last unattributed turn, not as a
// person's, and its decision table and its re-read before an act both leave
// the session alone for 30 minutes after it.
func TestObserverLeavesASessionWithAnUnattributedTurn(t *testing.T) {
	configDirCases(t, func(t *testing.T, set bool) {
		f := newModeFixture(t, "auto")
		setConfigDir(t, set)
		if set {
			// The job entry under the jobs root the variable gives.
			spec, _ := dispatchLaunchSpec(agent.AgentClaude)
			sessionsJob(t, recordStoreRoot(spec.Records, userHomeDir(), os.Getenv), modeTestSession, `{"state":"idle","options":{"settings":"x"}}`)
		}
		turn := f.resumedTranscript(t)

		facts := observerFacts(observe.Marker{SessionID: modeTestSession, WorkspaceRoot: f.root}, time.Now())
		if !facts.LastPersonActivity.OK || !facts.LastPersonActivity.Value.IsZero() {
			t.Fatalf("person activity %+v; want read, with none", facts.LastPersonActivity)
		}
		if !facts.LastUnattributedActivity.OK || !facts.LastUnattributedActivity.Value.Equal(turn) {
			t.Fatalf("unattributed %+v; want read, at %s", facts.LastUnattributedActivity, turn)
		}

		in := observe.DecideInput{Class: observe.ClassPermissionPrompt, Facts: facts, StateOK: true, HostOK: true, CanAct: true}
		for _, c := range []struct {
			after  time.Duration
			d      observe.Decision
			reason observe.DecisionReason
		}{
			{time.Minute, observe.DecisionLeave, observe.WhyUnattributedActive},
			{observe.PersonWindow - time.Second, observe.DecisionLeave, observe.WhyUnattributedActive},
			{observe.PersonWindow, observe.DecisionAct, observe.WhyNobodyThere},
		} {
			in.Now = turn.Add(c.after)
			in.FirstSeen = in.Now.Add(-observe.DialogWait)
			if d, r := observe.Decide(in); d != c.d || r != c.reason {
				t.Errorf("%s after the turn: Decide = %s, %s; want %s, %s", c.after, d, r, c.d, c.reason)
			}
		}
		err := observeFactsRefusal(facts, observe.ClassPermissionPrompt, turn.Add(time.Minute), nil)
		if hr, ok := err.(*retaskHookRefusal); !ok || hr.Reason != string(observe.WhyUnattributedActive) {
			t.Errorf("re-read refusal = %v; want unattributed-active", err)
		}
		if err := observeFactsRefusal(facts, observe.ClassPermissionPrompt, turn.Add(observe.PersonWindow), nil); err != nil {
			t.Errorf("re-read refusal past the window = %v; want none", err)
		}
	})
}

// A transcript longer than the read hides any turn before its tail. The
// observer still acts on the session once no such turn can be within its
// window of 30 minutes, in the pass and in the re-read before an act; until
// then it can't tell. A settled fact has no time, so it can't start the
// attempt count again.
func TestObserverSettlesALongTranscriptAfterItsWindow(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	long := func(at time.Time) string { return fillerAt(int(activity.MaxRead)+1000, at) }
	human := func(at time.Time) string { return transcriptTurn(at.Format(time.RFC3339Nano), "human", "x") }
	edge := now.Add(-observe.PersonWindow)
	for name, tc := range map[string]struct {
		transcript string
		sent       time.Time // when niwa's own prompt went out, zero for none
		settled    bool
	}{
		"the first line read is 30 minutes old": {long(edge), time.Time{}, true},
		"it is a second younger":                {long(edge.Add(time.Second)), time.Time{}, false},
		"past the wake pass's 15 minutes only":  {long(now.Add(-20 * time.Minute)), time.Time{}, false},
		"it is dated ahead":                     {long(now.Add(time.Hour)), time.Time{}, false},
		"a line in the tail can't be read":      {long(edge) + "{not json\n", time.Time{}, false},
		"niwa's own prompt 30 minutes ago":      {long(edge.Add(-time.Minute)) + human(edge), edge.Add(-time.Second), true},
		"niwa's own prompt inside the window":   {long(edge.Add(-time.Minute)) + human(edge.Add(time.Second)), edge, false},
		"a compaction's summary a minute ago":   {long(edge) + compactSummary(now.Add(-time.Minute)), time.Time{}, true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newModeFixture(t, "auto")
			setConfigDir(t, false)
			f.writeTranscript(t, tc.transcript)
			// A resume whose turn the read doesn't reach, so the unattributed
			// turn can't be ruled out either.
			if err := workspace.AppendOutsideResume(t.Context(), f.root, modeTestSession, "test", now.Add(-3*time.Hour), nil); err != nil {
				t.Fatal(err)
			}
			if !tc.sent.IsZero() {
				if err := workspace.AppendSessionLedger(t.Context(), f.root, modeTestSession, "test", workspace.LedgerKindRetask, tc.sent); err != nil {
					t.Fatal(err)
				}
			}
			m := observe.Marker{SessionID: modeTestSession, WorkspaceRoot: f.root}
			c, err := resolveDispatchedSession(f.root, verbObserve, modeTestSession)
			if err != nil {
				t.Fatal(err)
			}
			for which, a := range map[string]activity.Activity{"person": first(lastPersonTurn(c, now)), "unattributed": second(lastPersonTurn(c, now))} {
				if a.State != activity.StateUnknown || a.Reason != activity.ReasonBeyondRead {
					t.Fatalf("%s activity = %+v; the case needs one beyond the read", which, a)
				}
			}

			facts := observerFacts(m, now)
			for which, got := range map[string]observe.Fact[time.Time]{"person": facts.LastPersonActivity, "unattributed": facts.LastUnattributedActivity} {
				if got.OK != tc.settled || !got.Value.IsZero() {
					t.Errorf("%s fact = %+v; want read %v, with no time", which, got, tc.settled)
				}
			}
			in := observe.DecideInput{Class: observe.ClassPermissionPrompt, Facts: facts, StateOK: true, HostOK: true, CanAct: true,
				Now: now, FirstSeen: now.Add(-observe.DialogWait)}
			want, why := observe.DecisionCantTell, observe.WhyActivityUnreadable
			if tc.settled {
				want, why = observe.DecisionAct, observe.WhyNobodyThere
			}
			if d, r := observe.Decide(in); d != want || r != why {
				t.Errorf("Decide = %s, %s; want %s, %s", d, r, want, why)
			}
			err = observeFactsRefusal(facts, observe.ClassPermissionPrompt, now, nil)
			if hr, ok := err.(*retaskHookRefusal); tc.settled && err != nil || !tc.settled && (!ok || hr.Reason != string(observe.WhyActivityUnreadable)) {
				t.Errorf("re-read refusal = %v; want one only while the fact can't be read", err)
			}
		})
	}
}

func first(person, _ activity.Activity) activity.Activity        { return person }
func second(_, unattributed activity.Activity) activity.Activity { return unattributed }
