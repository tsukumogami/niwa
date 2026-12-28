package cli

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/activity"
	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/observe/runner"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The watcher's one rule for whether somebody is there, at each place that
// reads it: the pass for a dialog, the pass for a stopped session, and the
// read right before an act. Every transcript is made up, in a temporary home.

// presenceReads are those places, each as the watcher is given it. The read
// before an act takes the time itself, so a case must hold for a while after
// now, or from now on.
func presenceReads(m observe.Marker, now time.Time) map[string]observe.SessionFacts {
	cfg := observerConfig(enginebase.HomeDir(), "", io.Discard)
	return map[string]observe.SessionFacts{
		"a dialog in the pass":   cfg.Facts(m, now),
		"a stop in the pass":     cfg.BringBackFacts(m, now),
		"the read before an act": observeFactsNow(m),
	}
}

// decideDialog is the table's answer for a permission prompt that has stood
// its time, on facts.
func decideDialog(facts observe.SessionFacts, now time.Time) (observe.Decision, observe.DecisionReason) {
	return observe.Decide(observe.DecideInput{Class: observe.ClassPermissionPrompt, Facts: facts, StateOK: true, HostOK: true, CanAct: true,
		Now: now, FirstSeen: now.Add(-observe.DialogWait)})
}

// refusedFor is the reason word of a refused re-read, "" for none.
func refusedFor(t *testing.T, facts observe.SessionFacts, now time.Time) observe.DecisionReason {
	t.Helper()
	err := observeFactsRefusal(facts, observe.ClassPermissionPrompt, now, nil)
	if err == nil {
		return ""
	}
	var hr *retaskHookRefusal
	if !errors.As(err, &hr) {
		t.Fatalf("refusal = %v, want a hook's", err)
	}
	return observe.DecisionReason(hr.Reason)
}

// An entry niwa can't place holds the session as an unattributed turn does, at
// the latest time it may have been written, and no longer than 30 minutes from
// then. The person's own activity stays what niwa found, so the count of
// attempts isn't started again, and a mode command is told of no turn.
func TestObserverHoldsForAnEntryItCantPlace(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	known := now.Add(-5 * time.Hour)
	recent, over := now.Add(-10*time.Minute), now.Add(-observe.PersonWindow)
	m := func(f *modeFixture) observe.Marker {
		return observe.Marker{SessionID: modeTestSession, WorkspaceRoot: f.root, Instance: filepath.Join(f.root, "inst-mode")}
	}
	cases := func(at time.Time) map[string]func(*testing.T, hiddenSession, time.Time) {
		all := hiddenEdges(at, now)
		for settled, write := range settledBy {
			for kind, h := range hiddenTurns(at, now) {
				all[kind+" after "+settled] = func(t *testing.T, s hiddenSession, known time.Time) {
					write(t, s, known, h.lines, now)
					s.sent(t, h.sent)
				}
			}
		}
		// A command typed at the prompt carries no sender.
		all["a command nothing says who sent"] = func(t *testing.T, s hiddenSession, known time.Time) {
			s.write(t, openingAndTurn(known)+commandLine(at)+transcriptReply(at), now)
		}
		return all
	}
	older := cases(over)
	for name, write := range cases(recent) {
		t.Run(name, func(t *testing.T) {
			setConfigDir(t, false)
			f := newModeFixture(t, "auto")
			s := hiddenSession{f.root, modeTestSession, sessionattach.TranscriptPath(enginebase.HomeDir(), filepath.Join(f.root, "inst-mode"), modeTestSession)}
			write(t, s, known)
			for place, facts := range presenceReads(m(f), now) {
				if got := facts.LastUnattributedActivity; !got.OK || !got.Value.Equal(recent) {
					t.Errorf("%s: unattributed = %+v, want %v", place, got, recent)
				}
				if got := facts.LastPersonActivity; !got.OK || !(got.Value.IsZero() || got.Value.Equal(known)) {
					t.Errorf("%s: person = %+v, want what niwa found, %v or none", place, got, known)
				}
				if d, why := decideDialog(facts, now); d != observe.DecisionLeave || why != observe.WhyUnattributedActive {
					t.Errorf("%s: Decide = %s, %s; want leave, unattributed-active", place, d, why)
				}
				if got := refusedFor(t, facts, now); got != observe.WhyUnattributedActive {
					t.Errorf("%s: refused for %q, want unattributed-active", place, got)
				}
			}
			_, act := modeOwnFacts(m(f), now)
			if got := removalpass.ModeActivityFor(act); got != nil && got.At != known.Format(time.RFC3339) {
				t.Errorf("a mode command is told of a turn at %s, want none but the one at %v", got.At, known)
			}

			cfg := observerConfig(enginebase.HomeDir(), "", io.Discard)
			for _, end := range []struct {
				at   time.Time
				want observe.DecisionReason
			}{{recent.Add(observe.PersonWindow - time.Second), observe.WhyUnattributedActive}, {recent.Add(observe.PersonWindow), observe.WhyNobodyThere}} {
				for place, facts := range map[string]observe.SessionFacts{"a dialog": cfg.Facts(m(f), end.at), "a stop": cfg.BringBackFacts(m(f), end.at)} {
					if _, why := decideDialog(facts, end.at); why != end.want {
						t.Errorf("%s, %v after the entry: %s, want %s", place, end.at.Sub(recent), why, end.want)
					}
				}
			}
		})
		t.Run(name+", 30 minutes ago", func(t *testing.T) {
			setConfigDir(t, false)
			f := newModeFixture(t, "auto")
			s := hiddenSession{f.root, modeTestSession, sessionattach.TranscriptPath(enginebase.HomeDir(), filepath.Join(f.root, "inst-mode"), modeTestSession)}
			older[name](t, s, known)
			for place, facts := range presenceReads(m(f), now) {
				if got := refusedFor(t, facts, time.Now()); got != "" {
					t.Errorf("%s: refused for %q, want nothing in the way", place, got)
				}
			}
		})
	}
}

// commandLine is a command typed at the prompt at at, which carries no label
// that says who sent it.
func commandLine(at time.Time) string {
	return fmt.Sprintf(`{"type":"user","isSidechain":false,"timestamp":%q,"message":{"role":"user","content":"<command-name>/model</command-name>\n<command-message>model</command-message>\n<command-args></command-args>"}}`,
		at.UTC().Format(time.RFC3339Nano)) + "\n"
}

// A transcript longer than the read hides any turn before its tail. The watcher
// takes that as nobody there once no such turn can be within the window of 30
// minutes; until then it can't tell. It is the same for a dialog, a stop and
// the read before an act. A fact settled this way has no time.
func TestObserverSettlesALongTranscript(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	long := func(at time.Time) string { return fillerAt(int(activity.MaxRead)+1000, at) }
	human := func(at time.Time) string { return transcriptTurn(at.Format(time.RFC3339Nano), "human", "x") }
	edge := now.Add(-observe.PersonWindow)
	inside := edge.Add(5 * time.Minute)
	for name, tc := range map[string]struct {
		transcript string
		sent       time.Time // when niwa's own prompt went out, zero for none
		written    time.Time // when the file was last written, zero for now
		refused    observe.DecisionReason
	}{
		"the first line read is 30 minutes old":        {transcript: long(edge)},
		"it is newer":                                  {transcript: long(inside), refused: observe.WhyActivityUnreadable},
		"past the wake pass's 15 minutes only":         {transcript: long(now.Add(-20 * time.Minute)), refused: observe.WhyActivityUnreadable},
		"it is dated ahead":                            {transcript: long(now.Add(time.Hour)), refused: observe.WhyActivityUnreadable},
		"nine lines with a wrong old time come first":  {transcript: wrongFirst(9, now, inside), refused: observe.WhyActivityUnreadable},
		"ten such lines, which the rule doesn't catch": {transcript: wrongFirst(10, now, inside)},
		"a line in the tail can't be read":             {transcript: long(edge) + "{not json\n", refused: observe.WhyUnattributedActive},
		"one that was written 30 minutes ago":          {transcript: long(edge) + "{not json\n", written: edge},
		"niwa's own prompt 30 minutes ago":             {transcript: long(edge.Add(-time.Minute)) + human(edge), sent: edge.Add(-time.Second)},
		"niwa's own prompt inside the window":          {transcript: long(edge.Add(-time.Minute)) + human(inside), sent: inside.Add(-time.Second), refused: observe.WhyActivityUnreadable},
		// The command holds nothing any more, and settles nothing either.
		"the same after a command 30 minutes ago": {transcript: long(edge.Add(-time.Minute)) + commandLine(edge) + human(inside), sent: inside.Add(-time.Second), refused: observe.WhyActivityUnreadable},
		"a compaction's summary a minute ago":     {transcript: long(edge) + compactSummary(now.Add(-time.Minute))},
	} {
		t.Run(name, func(t *testing.T) {
			f := newModeFixture(t, "auto")
			setConfigDir(t, false)
			path := f.writeTranscript(t, tc.transcript)
			if tc.written.IsZero() {
				tc.written = now
			}
			setModTime(t, path, tc.written)
			// A resume whose turn the read doesn't reach, so the unattributed
			// turn can't be ruled out either.
			f.appendLedger(t, workspace.LedgerKindOutsideResume, now.Add(-3*time.Hour))
			if !tc.sent.IsZero() {
				f.appendLedger(t, workspace.LedgerKindRetask, tc.sent)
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

			for place, facts := range presenceReads(m, now) {
				if got := refusedFor(t, facts, now); got != tc.refused {
					t.Errorf("%s: refused for %q, want %q", place, got, tc.refused)
				}
				want := map[observe.DecisionReason]observe.Decision{
					"": observe.DecisionAct, observe.WhyActivityUnreadable: observe.DecisionCantTell, observe.WhyUnattributedActive: observe.DecisionLeave,
				}[tc.refused]
				if d, why := decideDialog(facts, now); d != want || tc.refused != "" && why != tc.refused {
					t.Errorf("%s: Decide = %s, %s; want %s", place, d, why, want)
				}
				if got := facts.LastPersonActivity; !got.Value.IsZero() || got.OK != (tc.refused != observe.WhyActivityUnreadable) {
					t.Errorf("%s: person = %+v, want no time", place, got)
				}
			}
		})
	}
}

// wrongFirst is a transcript longer than the read, whose tail begins with n
// lines dated two days before now and goes on with lines dated at.
func wrongFirst(n int, now, at time.Time) string {
	wrong := transcriptReply(now.AddDate(0, 0, -2))
	tail := strings.Repeat(wrong, n) + fillerAt(int(activity.MaxRead)-100<<10, at)
	pad := `{"type":"progress","x":""}` + "\n"
	pad = strings.Replace(pad, `""`, `"`+strings.Repeat("m", int(activity.MaxRead)-len(tail)-len(pad))+`"`, 1)
	return strings.Repeat(wrong, 20) + tail + pad
}

// Whole passes over one session, on a transcript the read doesn't reach the
// start of and whose first read line is two hours old, and on a short one. A
// stop on a usage limit is decided past the activity rows, as far as the holder
// read nothing supplies yet, and a question dialog as far as the time it has
// stood. With a line written just now that can't be read, both are left alone.
func TestAPassGoesByWhetherSomebodyMayBeThere(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	job := modeTestSession[:8]
	limit := now.Add(-time.Hour)
	for name, tc := range map[string]struct {
		tail  string
		row   runner.Row
		cause observe.Cause
		quiet observe.DecisionReason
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
			"", observe.WhyTooSoon,
		},
	} {
		for length, head := range map[string]string{"long": fillerAt(int(activity.MaxRead)+1000, now.Add(-2*time.Hour)), "short": transcriptReply(now.Add(-2 * time.Hour))} {
			for last, c := range map[string]struct {
				line string
				want observe.DecisionReason
			}{"": {"", tc.quiet}, ", then a line that can't be read": {"{not json\n" + transcriptReply(now.Add(-time.Minute)), observe.WhyUnattributedActive}} {
				t.Run(name+", "+length+last, func(t *testing.T) {
					f := newModeFixture(t, "auto")
					setConfigDir(t, false)
					sessionsJob(t, f.jobs, modeTestSession, fmt.Sprintf(`{"sessionId":%q,"state":%q}`, modeTestSession, tc.row.State))
					if tc.row.PID != 0 {
						writeQuestionRecords(t, enginebase.HomeDir(), modeTestSession, tc.row.PID)
					}
					f.writeTranscript(t, head+c.line+tc.tail)
					got := passDecisions(t, f, now, tc.row)
					if len(got) != 1 || got[0].Cause != tc.cause || got[0].Reason != c.want {
						t.Fatalf("decision lines = %+v; want one, cause %q, %s", got, tc.cause, c.want)
					}
				})
			}
		}
	}
}

// An unattributed turn after an entry niwa can't place keeps its own time, so
// the entry never ends the hold early.
func TestAnUnattributedTurnAfterAnEntryNiwaCantPlace(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	turn := now.Add(-10 * time.Minute)
	f := newModeFixture(t, "auto")
	setConfigDir(t, false)
	f.writeTranscript(t, openingAndTurn(now.Add(-5*time.Hour))+commandLine(now.Add(-20*time.Minute))+labelledTurn(turn, "human"))
	// The two pair, which makes the turn unattributed, and niwa's own entry
	// just before it keeps it from being an entry niwa can't place too.
	f.appendLedger(t, workspace.LedgerKindRetask, turn.Add(-2*time.Second))
	f.appendLedger(t, workspace.LedgerKindOutsideResume, turn.Add(-time.Second))
	for place, facts := range presenceReads(observe.Marker{SessionID: modeTestSession, WorkspaceRoot: f.root}, now) {
		if got := facts.LastUnattributedActivity; !got.OK || !got.Value.Equal(turn) {
			t.Errorf("%s: unattributed = %+v, want the turn's own time, %v", place, got, turn)
		}
	}
}

// Under two ids the later of the entries niwa can't place counts, whichever
// transcript holds it, and a command that opens the second transcript counts
// too: only the first begins with what niwa sent.
func TestAnEntryNiwaCantPlaceCountsUnderEitherID(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	prompt := labelledTurn(ago(5*time.Hour), "human")
	command := func(d time.Duration) string { return commandLine(ago(d)) + transcriptReply(ago(d)) }
	for name, tc := range map[string]struct {
		first, second string
		want          time.Time
	}{
		"in the first":                      {prompt + command(20*time.Minute), "{}\n", ago(20 * time.Minute)},
		"opening the second":                {prompt, command(10 * time.Minute), ago(10 * time.Minute)},
		"in both, the second later":         {prompt + command(20*time.Minute), command(10 * time.Minute), ago(10 * time.Minute)},
		"in both, the first later":          {prompt + command(10*time.Minute), command(20 * time.Minute), ago(10 * time.Minute)},
		"beside a known turn in the second": {prompt + command(10*time.Minute), labelledTurn(ago(2*time.Hour), "human"), ago(10 * time.Minute)},
		"opening the first":                 {command(10 * time.Minute), "{}\n", time.Time{}},
	} {
		t.Run(name, func(t *testing.T) {
			rf := newRetaskFixture(t, resumedRetaskSetup(t))
			for id, body := range map[string]string{resumeTestSessionID: tc.first, retaskResumedSID: tc.second} {
				writeTestFile(t, sessionattach.TranscriptPath(rf.home, rf.instancePath(), id), body)
			}
			for place, facts := range presenceReads(continuedMarker(rf), now) {
				if got := facts.LastUnattributedActivity; !got.OK || !got.Value.Equal(tc.want) {
					t.Errorf("%s: unattributed = %+v, want %v", place, got, tc.want)
				}
			}
		})
	}
}

// Under two ids each transcript is judged by its own first lines, so one longer
// than the read settles only once it is old enough, whichever id it is under,
// and never hides a person's turn in the other.
func TestALongTranscriptUnderEitherID(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	prompt := labelledTurn(ago(5*time.Hour), "human")
	long := func(d time.Duration) string { return fillerAt(int(activity.MaxRead)+1000, ago(d)) }
	short := transcriptReply(ago(2 * time.Hour))
	typed := labelledTurn(ago(10*time.Minute), "human")
	for name, tc := range map[string]struct {
		first, second string
		want          observe.DecisionReason
	}{
		"the first, two hours old":                    {prompt + long(2*time.Hour), short, ""},
		"the first, 20 minutes old":                   {prompt + long(20*time.Minute), short, observe.WhyActivityUnreadable},
		"the second, two hours old":                   {prompt, long(2 * time.Hour), ""},
		"the second, 20 minutes old":                  {prompt, long(20 * time.Minute), observe.WhyActivityUnreadable},
		"both, two hours old":                         {prompt + long(2*time.Hour), long(2 * time.Hour), ""},
		"both, the first 20 minutes old":              {prompt + long(20*time.Minute), long(2 * time.Hour), observe.WhyActivityUnreadable},
		"the first, and a person under the second":    {prompt + long(2*time.Hour), typed, observe.WhyPersonActive},
		"the second, and a person under the first":    {prompt + typed, long(2 * time.Hour), observe.WhyPersonActive},
		"the first, and a person after its long part": {prompt + long(2*time.Hour) + typed, short, observe.WhyPersonActive},
	} {
		t.Run(name, func(t *testing.T) {
			resumed := resumedRetaskSetup(t)
			rf := newRetaskFixture(t, func(rf *retaskFixture, s *retaskSetup) {
				resumed(rf, s)
				withRecordedMode(t, config.DispatchModeAuto)(rf, s)
			})
			for id, body := range map[string]string{resumeTestSessionID: tc.first, retaskResumedSID: tc.second} {
				writeTestFile(t, sessionattach.TranscriptPath(rf.home, rf.instancePath(), id), body)
			}
			for place, facts := range presenceReads(continuedMarker(rf), now) {
				if got := refusedFor(t, facts, now); got != tc.want {
					t.Errorf("%s: refused for %q, want %q", place, got, tc.want)
				}
			}
		})
	}
}
