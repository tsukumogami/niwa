package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/activity"
	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/observe/runner"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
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
	facts, read := removalpass.UnitSessionFacts(context.Background(), f.root, f.inst, f.jobsDir, time.Now(), io.Discard)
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

// removalpass.RemovalUnattributed keeps only a known time, and removalpass.LastActivity takes the
// later of a session's two facts and since.
func TestRemovalUnattributedAndLastActivity(t *testing.T) {
	at := time.Date(2026, 12, 19, 8, 30, 0, 0, time.UTC)
	if got := removalpass.RemovalUnattributed(clidoc.Activity{State: clidoc.ActivityNone, LastUnattributedAt: at.Format(time.RFC3339)}); !got.Equal(at) {
		t.Errorf("at: %v; want %v", got, at)
	}
	for _, a := range []clidoc.Activity{
		{State: clidoc.ActivityNone},
		{State: clidoc.ActivityAt, At: at.Format(time.RFC3339)},
		{State: clidoc.ActivityUnknown, Reason: clidoc.ActivityReasonBeyondRead, UnattributedReason: clidoc.ActivityReasonBeyondRead},
		{State: clidoc.ActivityNone, LastUnattributedAt: "not a time"},
	} {
		if got := removalpass.RemovalUnattributed(a); !got.IsZero() {
			t.Errorf("%+v: %v; want zero", a, got)
		}
	}

	since := at.Add(-3 * time.Hour)
	sessions := []removal.SessionFacts{
		{ID: "a", Activity: at.Add(-2 * time.Hour)},
		{ID: "b", Activity: at.Add(-time.Hour), UnattributedActivity: at},
	}
	if got := removalpass.LastActivity(sessions, since); !got.Equal(at) {
		t.Errorf("lastActivity = %v; want the unattributed turn at %v", got, at)
	}
	if got := removalpass.LastActivity(nil, since); !got.Equal(since) {
		t.Errorf("lastActivity of no sessions = %v; want since %v", got, since)
	}
}

// runPassAt runs the fixture's pass with the rule's clock at now.
func runPassAt(t *testing.T, f markedPass, now time.Time) removalpass.PassResult {
	t.Helper()
	res, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: now})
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

		facts, read := removalpass.UnitSessionFacts(context.Background(), f.root, f.inst, f.jobsDir, time.Now(), io.Discard)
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

					facts, read := removalpass.UnitSessionFacts(context.Background(), f.root, f.inst, f.jobsDir, time.Now(), io.Discard)
					if !read || len(facts) != 1 || !facts[0].Activity.IsZero() || !facts[0].UnattributedActivity.Equal(turn) {
						t.Fatalf("facts %+v, read %v; want only the later unattributed turn", facts, read)
					}
					since := removalpass.StoppedActivity(f.jobsDir, f.home, f.inst, passSessionID)
					if since.Truncate(time.Second).After(marked) {
						t.Fatalf("the job state or transcript is dated %s, after the mark at %s; the test needs only the fact to void it", since, marked)
					}
					st := removal.ReadMark(f.ledger(), f.inst, time.Now(), &removal.VoidInput{LastActivity: removalpass.LastActivity(facts, since)})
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
				if o := f.outcome(t, res); o.Kind == removalpass.OutcomeReapedOnMark || o.Marked {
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
			spec, _ := enginebase.DispatchLaunchSpec(agent.AgentClaude)
			sessionsJob(t, removal.RecordStoreRoot(spec.Records, enginebase.HomeDir(), os.Getenv), modeTestSession, `{"state":"idle","options":{"settings":"x"}}`)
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
// decision about a stopped or stalled session takes that as nobody there once
// no such turn can be within the window of 30 minutes; until then it can't
// tell. A settled fact has no time. The decision about a dialog never settles
// it, however old the turn would be: neither the pass nor the re-read before
// an act does.
func TestObserverSettlesALongTranscriptOnlyForAStoppedSession(t *testing.T) {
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
			for which, a := range map[string]activity.Activity{"person": first(sessionlist.LastPersonTurn(c, now)), "unattributed": second(sessionlist.LastPersonTurn(c, now))} {
				if a.State != activity.StateUnknown || a.Reason != activity.ReasonBeyondRead {
					t.Fatalf("%s activity = %+v; the case needs one beyond the read", which, a)
				}
			}

			// The facts as the observer is given them for each decision, and as
			// the act reads them again.
			cfg := observerConfig(enginebase.HomeDir(), "", io.Discard)
			for _, r := range []struct {
				name  string
				facts observe.SessionFacts
				ok    bool
			}{
				{"bring-back", cfg.BringBackFacts(m, now), tc.settled},
				{"dialog", cfg.Facts(m, now), false},
				{"re-read", observeFactsNow(m), false},
			} {
				for which, got := range map[string]observe.Fact[time.Time]{"person": r.facts.LastPersonActivity, "unattributed": r.facts.LastUnattributedActivity} {
					if got.OK != r.ok || !got.Value.IsZero() {
						t.Errorf("%s: %s fact = %+v; want read %v, with no time", r.name, which, got, r.ok)
					}
				}
			}
			in := observe.DecideInput{Class: observe.ClassPermissionPrompt, Facts: cfg.Facts(m, now), StateOK: true, HostOK: true, CanAct: true,
				Now: now, FirstSeen: now.Add(-observe.DialogWait)}
			if d, why := observe.Decide(in); d != observe.DecisionCantTell || why != observe.WhyActivityUnreadable {
				t.Errorf("Decide = %s, %s; want cant-tell, activity-unreadable", d, why)
			}
			err = observeFactsRefusal(observeFactsNow(m), observe.ClassPermissionPrompt, now, nil)
			if hr, ok := err.(*retaskHookRefusal); !ok || hr.Reason != string(observe.WhyActivityUnreadable) {
				t.Errorf("re-read refusal = %v; want activity-unreadable", err)
			}
		})
	}
}

// Whole passes of the observer's own configuration over one long transcript
// whose first read line is two hours old. A session that stopped on a usage
// limit is decided past the activity rows, as far as the holder read nothing
// supplies yet. One on a question dialog is left alone, since when a person
// last typed can't be read.
func TestAPassSettlesALongTranscriptOnlyForAStoppedSession(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	job := modeTestSession[:8]
	limit := now.Add(-time.Hour)
	for name, tc := range map[string]struct {
		tail  string
		row   runner.Row
		cause observe.Cause
		why   observe.DecisionReason
	}{
		"stopped on a usage limit": {
			fmt.Sprintf(`{"type":"assistant","isApiErrorMessage":true,"error":"rate_limit","timestamp":%q,"quotaLimits":{"resetsAt":%d,"rateLimitType":"five_hour"},"message":{"role":"assistant","stop_reason":"stop_sequence"}}`,
				limit.Format(time.RFC3339Nano), limit.Add(10*time.Minute).Unix()) + "\n",
			runner.Row{ID: job, SessionID: modeTestSession, State: "failed"},
			observe.CauseUsageLimit, observe.WhyHolderUnreadable,
		},
		"on a question dialog": {
			fmt.Sprintf(`{"type":"assistant","timestamp":%q,"message":{"role":"assistant","stop_reason":"tool_use","content":[{"type":"tool_use","id":"toolu_1","name":"AskUserQuestion","input":{}}]}}`,
				limit.Format(time.RFC3339Nano)) + "\n",
			runner.Row{ID: job, SessionID: modeTestSession, PID: 4243, Status: "waiting", State: "working", WaitingFor: "input needed"},
			"", observe.WhyActivityUnreadable,
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newModeFixture(t, "auto")
			setConfigDir(t, false)
			sessionsJob(t, f.jobs, modeTestSession, fmt.Sprintf(`{"sessionId":%q,"state":%q}`, modeTestSession, tc.row.State))
			f.writeTranscript(t, fillerAt(int(activity.MaxRead)+1000, now.Add(-2*time.Hour))+tc.tail)
			got := passDecisions(t, f, now, tc.row)
			if len(got) != 1 || got[0].Cause != tc.cause || got[0].Decision != observe.DecisionCantTell || got[0].Reason != tc.why {
				t.Fatalf("decision lines = %+v; want one, cause %q, cant-tell, %s", got, tc.cause, tc.why)
			}
		})
	}
}

// passDecisions runs one pass of the observer's own configuration over f's
// session, watched under modeTestSession, with row the listing's only row and
// a daemon log that settled the row's job an hour before now. It returns the
// decision lines the pass wrote.
func passDecisions(t *testing.T, f *modeFixture, now time.Time, row runner.Row) []observe.DecisionLine {
	t.Helper()
	return passDecisionsFor(t, f, now, observe.Marker{SessionID: modeTestSession}, row)
}

// passDecisionsFor is passDecisions over f's session watched by m, whose ids
// the caller gives.
func passDecisionsFor(t *testing.T, f *modeFixture, now time.Time, m observe.Marker, row runner.Row) []observe.DecisionLine {
	t.Helper()
	home := enginebase.HomeDir()
	m.DispatchID, m.WorkspaceRoot, m.Instance, m.DispatchedAt = modeTestDispatch, f.root, filepath.Join(f.root, "inst-mode"), now.Add(-3*time.Hour)
	if err := os.MkdirAll(hostdir.ObserverWatchedDir(home), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := observe.WriteMarker(hostdir.ObserverWatchedDir(home), m); err != nil {
		t.Fatal(err)
	}
	daemon := filepath.Join(t.TempDir(), "daemon.log")
	line := func(at time.Time, rest string) string {
		return "[" + at.Format("2006-01-02T15:04:05.000Z") + "] [bg] bg " + rest + "\n"
	}
	if err := os.WriteFile(daemon, []byte(line(now.Add(-3*time.Hour), "claimed-spare "+row.ID+" (shell)")+line(now.Add(-time.Hour), "settled "+row.ID+" (crashed): exit 1")), 0o600); err != nil {
		t.Fatal(err)
	}

	// The observer's own configuration, its two fact readers among it;
	// the stand-ins are for the listing, the process tree and the
	// records this fixture has none of.
	cfg := observerConfig(home, "", io.Discard)
	cfg.Reader = listingRunner{runner.Listing{Rows: []runner.Row{row}}}
	cfg.Now = func() time.Time { return now }
	cfg.DaemonLog = daemon
	cfg.Trees = func(_ context.Context, queries []observe.TreeQuery) map[string]observe.TreeReading {
		out := map[string]observe.TreeReading{}
		for _, q := range queries {
			out[q.Session] = observe.TreeReading{Tree: observe.TreeQuiet, Process: observe.ProcessGone}
		}
		return out
	}
	cfg.StopFacts = func(observe.Marker, time.Time) observe.StopFacts {
		return observe.StopFacts{StopNote: observe.NoteFact{Kind: observe.NoteNone}, Over: observe.OverNo, WakeRecord: observe.WakeFact{Known: true}}
	}
	cfg.PromptOwner = func(observe.Marker) observe.PromptOwner { return observe.PromptOwnerNone }
	cfg.FillIn = nil
	cfg.Unstick = nil
	if err := observe.NewWatcher(cfg, "v").Pass(context.Background()); err != nil {
		t.Fatal(err)
	}

	entries, err := observe.ReadLog(home, observe.LogFilter{})
	if err != nil {
		t.Fatal(err)
	}
	var got []observe.DecisionLine
	for _, e := range entries {
		got = append(got, e.Decisions...)
	}
	return got
}

func first(person, _ activity.Activity) activity.Activity        { return person }
func second(_, unattributed activity.Activity) activity.Activity { return unattributed }
