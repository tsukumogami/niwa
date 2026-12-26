package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/activity"
	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/wake"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The tests in this file cover a niwa stop that has to hold: what releases it,
// that no part of niwa which acts by itself stops or wakes a session while it
// stands, and that niwa stop and niwa resume say when they couldn't write or
// remove what says so.

// labelledTurn is one dated turn with origin as its label.
func labelledTurn(at time.Time, origin string) string {
	return transcriptTurn(at.Format(time.RFC3339Nano), origin, "a turn")
}

// ledgerEntry appends one entry to the session's ledger.
func ledgerEntry(t *testing.T, root, sessionID, kind string, at time.Time) {
	t.Helper()
	if err := workspace.AppendSessionLedger(context.Background(), root, sessionID, "test", kind, at); err != nil {
		t.Fatal(err)
	}
}

// breakLedgerFile leaves the session's state file there and unreadable.
func breakLedgerFile(t *testing.T, root, sessionID string) {
	t.Helper()
	ledgerEntry(t, root, sessionID, workspace.LedgerKindObserve, time.Now().Add(-24*time.Hour))
	p := filepath.Join(workspace.SessionStateDir(root), sessionID+".json")
	if err := os.WriteFile(p, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestStopStanding(t *testing.T) {
	now := time.Now().UTC()
	note := now.Add(-time.Hour)
	before, after := note.Add(-time.Minute), note.Add(time.Minute)
	const newID = "99999999-8888-4777-8666-555555555555"
	cases := []struct {
		name  string
		lines string
		setup func(t *testing.T, s stopNoteSession)
		want  string
	}{
		{"nothing since", "", nil, retaskStoppedOnPurpose},
		{"a person's turn", labelledTurn(after, "human"), nil, ""},
		{"a task notification", labelledTurn(after, "task_notification"), nil, retaskStoppedOnPurpose},
		{"a turn with no label", tLine(map[string]any{"type": "user", "timestamp": after, "message": map[string]any{"content": "hi"}}) + "\n", nil, retaskReleaseUnknown},
		{"the observer's wake", labelledTurn(after.Add(time.Second), "human"), func(t *testing.T, s stopNoteSession) {
			ledgerEntry(t, s.root, stopNoteSID, workspace.LedgerKindObserve, after)
		}, retaskStoppedOnPurpose},
		{"a review continuation's wake", labelledTurn(after.Add(time.Second), "human"), func(t *testing.T, s stopNoteSession) {
			ledgerEntry(t, s.root, stopNoteSID, workspace.LedgerKindWatchContinue, after)
		}, retaskStoppedOnPurpose},
		{"a resume outside niwa", labelledTurn(after.Add(time.Second), "human"), func(t *testing.T, s stopNoteSession) {
			ledgerEntry(t, s.root, stopNoteSID, workspace.LedgerKindOutsideResume, after)
		}, retaskReleaseUnknown},
		{"niwa retask, its turn not landed", "", func(t *testing.T, s stopNoteSession) {
			ledgerEntry(t, s.root, stopNoteSID, workspace.LedgerKindRetask, after)
		}, ""},
		{"a wake sent just before the stop whose turn lands after it", labelledTurn(note.Add(time.Second), "human"), func(t *testing.T, s stopNoteSession) {
			ledgerEntry(t, s.root, stopNoteSID, workspace.LedgerKindRetask, note.Add(-time.Second))
		}, retaskStoppedOnPurpose},
		{"niwa resume with a prompt", labelledTurn(after.Add(time.Second), "human"), func(t *testing.T, s stopNoteSession) {
			ledgerEntry(t, s.root, stopNoteSID, workspace.LedgerKindResume, after)
		}, ""},
		{"niwa resume whose launch failed", "", func(t *testing.T, s stopNoteSession) {
			ledgerEntry(t, s.root, stopNoteSID, workspace.LedgerKindResume, after)
		}, retaskStoppedOnPurpose},
		{"a ledger that can't be read", "", func(t *testing.T, s stopNoteSession) { breakLedgerFile(t, s.root, stopNoteSID) }, retaskReleaseUnknown},
		{"a transcript that is gone", "", func(t *testing.T, s stopNoteSession) {
			if err := os.Remove(s.transcript); err != nil {
				t.Fatal(err)
			}
		}, retaskReleaseUnknown},
		{"a note that can't be read", labelledTurn(after, "human"), func(t *testing.T, s stopNoteSession) {
			if err := os.WriteFile(filepath.Join(workspace.StopNoteDir(s.root), stopNoteSID+".json"), []byte("{"), 0o600); err != nil {
				t.Fatal(err)
			}
		}, retaskStopNoteUnreadable},
		{"no note", "", func(t *testing.T, s stopNoteSession) {
			if err := workspace.RemoveStopNote(s.root, stopNoteSID); err != nil {
				t.Fatal(err)
			}
		}, ""},
		{"a note retask wrote before its own stop", "", func(t *testing.T, s stopNoteSession) { s.note(t, retaskCallerWake, note) }, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newStopNoteSession(t)
			s.turns(t, before)
			appendFile(t, s.transcript, tc.lines)
			s.note(t, workspace.StopNoteByNiwaStop, note)
			if tc.setup != nil {
				tc.setup(t, s)
			}
			got := stopStanding(s.snapshot().View, now)
			if got.Word != tc.want || got.stands() != (tc.want != "") || (tc.want != "" && got.Detail == "") {
				t.Errorf("stopStanding = %+v, want %q", got, tc.want)
			}
		})
	}

	// A session Claude Code runs under a new id keeps its note under the
	// recorded one, while its turns and entries land under the new one.
	t.Run("a session under a new id", func(t *testing.T) {
		s := newStopNoteSession(t)
		s.note(t, workspace.StopNoteByNiwaStop, note)
		s.transcript = sessionattach.TranscriptPath(enginebase.HomeDir(), s.inst, newID)
		s.turns(t, before)
		v := s.snapshot().View
		v.RunningID = newID
		if got := stopStanding(v, now); got.Word != retaskStoppedOnPurpose {
			t.Errorf("stopStanding = %+v, want %s", got, retaskStoppedOnPurpose)
		}
		s.turns(t, before, after)
		if got := stopStanding(v, now); got.stands() {
			t.Errorf("stopStanding = %+v after a person's turn under the new id, want none", got)
		}
	})
}

// appendFile adds content to the file at p.
func appendFile(t *testing.T, p, content string) {
	t.Helper()
	f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(content); err != nil {
		t.Fatal(err)
	}
}

// selfActing are the callers a niwa stop holds against, each with the view
// and the prompt it runs with.
func selfActing(t *testing.T, rf *retaskFixture) map[string]func() (retaskResult, error) {
	t.Helper()
	run := func(v workerView, c retaskCaller) func() (retaskResult, error) {
		return func() (retaskResult, error) { return retaskCore(context.Background(), v, c) }
	}
	return map[string]func() (retaskResult, error){
		retaskCallerObserve:         run(observeView(t, rf), observeCaller()),
		retaskCallerWake:            run(observeView(t, rf), retaskCaller{Kind: retaskCallerWake, Prompt: "the wait is met"}),
		retaskCallerWatch:           run(ledgerWatchView(rf), retaskCaller{Kind: retaskCallerWatch, Prompt: "a new push"}),
		retaskCallerAuthorityChange: run(observeView(t, rf), retaskCaller{Kind: retaskCallerAuthorityChange}),
	}
}

// standingNote writes niwa stop's note for the fixture's worker, dated a
// minute ago, beside a transcript whose turns are all older.
func standingNote(t *testing.T, rf *retaskFixture) {
	t.Helper()
	at := time.Now().UTC().Add(-time.Minute)
	writeLabelledTranscript(t, rf, at)
	rf.writeStopNote(t, workspace.StopNote{SessionID: resumeTestSessionID, PriorClass: stopPriorIdle, By: workspace.StopNoteByNiwaStop, WrittenAt: at})
}

// assertLeftDown checks a run was refused with word, that nothing was stopped,
// woken or written to the ledger, and that the stop note is as it was.
func assertLeftDown(t *testing.T, rf *retaskFixture, res retaskResult, err error, word string, noteBefore []byte) {
	t.Helper()
	var wr *workerRefusal
	if !errors.As(err, &wr) || wr.State != word || res.Reason != word || res.Stopped {
		t.Errorf("result = %+v, error %v; want a refusal %s with no stop", res, err, word)
	}
	if stops, rms, wakes := actionCount(rf.stubCalls(t)); stops+rms+wakes != 0 {
		t.Errorf("stub log holds %d stop, %d rm and %d wake calls, want none", stops, rms, wakes)
	}
	if got := ledgerOf(t, rf.root, resumeTestSessionID); len(got) != 0 {
		t.Errorf("a refused run wrote the ledger: %+v", got)
	}
	if got, err := os.ReadFile(rf.stopNoteFile(resumeTestSessionID)); err != nil || string(got) != string(noteBefore) {
		t.Errorf("the stop note changed (%v):\n%s\nwant\n%s", err, got, noteBefore)
	}
}

// Every caller that acts by itself is refused by the core, under the lock,
// while a stop stands, whether the session is down or was opened again with no
// turn: a pass that read no note before it took the lock still can't wake it.
func TestCoreLeavesAStoppedSessionDown(t *testing.T) {
	states := map[string]func(*retaskFixture, *retaskSetup){"down": stoppedWorker, "opened again": nil}
	words := map[string]func(t *testing.T, rf *retaskFixture){
		retaskStoppedOnPurpose: func(*testing.T, *retaskFixture) {},
		retaskReleaseUnknown: func(t *testing.T, rf *retaskFixture) {
			appendFile(t, sessionattach.TranscriptPath(rf.home, rf.instancePath(), resumeTestSessionID), tUserPrompt("no label")+"\n")
		},
		retaskStopNoteUnreadable: func(t *testing.T, rf *retaskFixture) {
			if err := os.WriteFile(rf.stopNoteFile(resumeTestSessionID), []byte("{"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
	}
	for state, mod := range states {
		for word, setup := range words {
			for _, kind := range []string{retaskCallerObserve, retaskCallerWake, retaskCallerWatch, retaskCallerAuthorityChange} {
				t.Run(state+"/"+word+"/"+kind, func(t *testing.T) {
					rf := newRetaskFixture(t, mod)
					if kind == retaskCallerAuthorityChange {
						writeChangedRecord(t, rf)
					}
					standingNote(t, rf)
					setup(t, rf)
					before, err := os.ReadFile(rf.stopNoteFile(resumeTestSessionID))
					if err != nil {
						t.Fatal(err)
					}
					res, err := selfActing(t, rf)[kind]()
					assertLeftDown(t, rf, res, err, word, before)
				})
			}
		}
	}
}

// A note put on disk after the core's first check still stops the wake: the
// core looks again right before it, and the run's hooks are told.
func TestCoreChecksTheStopAgainRightBeforeTheWake(t *testing.T) {
	for _, kind := range []string{retaskCallerObserve, retaskCallerWake, retaskCallerWatch} {
		t.Run(kind, func(t *testing.T) {
			rf := newRetaskFixture(t, stoppedWorker)
			view := observeView(t, rf)
			if kind == retaskCallerWatch {
				view = ledgerWatchView(rf)
			}
			var told retaskResult
			c := retaskCaller{Kind: kind, Prompt: "go on",
				PreDeliver: func(context.Context, workerSnapshot) error { standingNote(t, rf); return nil },
				PostCommit: func(_ context.Context, _ workerSnapshot, res retaskResult) error { told = res; return nil },
			}
			res, err := retaskCore(context.Background(), view, c)
			before, rerr := os.ReadFile(rf.stopNoteFile(resumeTestSessionID))
			if rerr != nil {
				t.Fatal(rerr)
			}
			assertLeftDown(t, rf, res, err, retaskStoppedOnPurpose, before)
			if told.Outcome != retaskRefused {
				t.Errorf("PostCommit was told %+v, want the refusal", told)
			}
		})
	}
}

// A note that lands while the core is about to stop a live session is left as
// it is: the core's own note would have replaced it.
func TestCoreNeverReplacesAStandingNote(t *testing.T) {
	rf := newRetaskFixture(t, permissionPrompt)
	rf.writeTranscriptLines(t, promptLines()...)
	list := removalpass.ListClaudeSessionsFunc
	lists := 0
	removalpass.ListClaudeSessionsFunc = func(ctx context.Context) ([]removalpass.ClaudeSessionRow, error) {
		// The second listing is the read right before the stop.
		if lists++; lists == 2 {
			rf.writeStopNote(t, workspace.StopNote{SessionID: resumeTestSessionID, PriorClass: stopPriorBusy, By: workspace.StopNoteByNiwaStop})
		}
		return list(ctx)
	}
	t.Cleanup(func() { removalpass.ListClaudeSessionsFunc = list })
	res, err := retaskCore(context.Background(), observeView(t, rf), observeCaller())
	if err == nil || res.Stopped || !stopStands(res.Reason) {
		t.Fatalf("result = %+v, %v; want a refusal for the stop, with nothing stopped", res, err)
	}
	if n, err := workspace.ReadStopNote(rf.root, resumeTestSessionID); err != nil || !n.StoppedOnPurpose() {
		t.Errorf("note = %+v, %v; want niwa stop's", n, err)
	}
	if stops, _, wakes := actionCount(rf.stubCalls(t)); stops+wakes != 0 {
		t.Errorf("%d stops and %d wakes, want none", stops, wakes)
	}
}

// stopStands reports whether reason is one of the words of a standing stop.
func stopStands(reason string) bool {
	return slices.Contains([]string{retaskStoppedOnPurpose, retaskReleaseUnknown, retaskStopNoteUnreadable}, reason)
}

// niwa retask is the deliberate wake: it runs whatever the note says, and the
// passes may wake the session again after it.
func TestRetaskReleasesAStop(t *testing.T) {
	rf := newRetaskFixture(t, stoppedWorker)
	standingNote(t, rf)
	if _, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err != nil {
		t.Fatalf("retask: %v\n%s", err, stderr)
	}
	if got := stopStanding(observeView(t, rf), time.Now()); got.stands() {
		t.Errorf("the stop still stands after niwa retask: %+v", got)
	}
}

// A retask refused before it acts releases nothing.
func TestARefusedRetaskKeepsTheStop(t *testing.T) {
	rf := newRetaskFixture(t, stoppedWorker)
	standingNote(t, rf)
	setKnob(t, rf, "VERSION", "2.1.300")
	before, err := os.ReadFile(rf.stopNoteFile(resumeTestSessionID))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err == nil {
		t.Fatal("retask succeeded below the version floor")
	}
	if got, err := os.ReadFile(rf.stopNoteFile(resumeTestSessionID)); err != nil || string(got) != string(before) {
		t.Errorf("the note changed: %s (%v)", got, err)
	}
	if got := stopStanding(observeView(t, rf), time.Now()); got.Word != retaskStoppedOnPurpose {
		t.Errorf("stopStanding = %+v, want %s", got, retaskStoppedOnPurpose)
	}
}

// The observer's own act: a wake it owes and a dialog it decided about before
// the stop landed are both refused, before the stop and before the wake.
func TestObserverUnstickLeavesAStoppedSessionDown(t *testing.T) {
	assertRefused := func(t *testing.T, rf *retaskFixture, res observe.UnstickResult) {
		t.Helper()
		if res.Reason != string(observe.WhyStoppedOnPurpose) || res.Sent || res.Stopped {
			t.Fatalf("result = %+v, want stopped-on-purpose with no stop and no wake", res)
		}
		if stops, _, wakes := actionCount(rf.stubCalls(t)); stops+wakes != 0 {
			t.Errorf("%d stops and %d wakes, want none", stops, wakes)
		}
		if got := observerStopStanding(unstickMarker(rf), time.Now()); got != observe.WhyStoppedOnPurpose {
			t.Errorf("observerStopStanding = %q, want %s", got, observe.WhyStoppedOnPurpose)
		}
	}
	t.Run("a wake it owes", func(t *testing.T) {
		rf := newRetaskFixture(t, stoppedWorker)
		withAuthority(t, rf, authority.Autonomous)
		withFacts(t, autoFacts)
		standingNote(t, rf)
		id := lastTurn(t, rf)
		standingNote(t, rf)
		appendFile(t, sessionattach.TranscriptPath(rf.home, rf.instancePath(), resumeTestSessionID), tLine(map[string]any{"type": "assistant", "uuid": id, "message": map[string]any{"stop_reason": "end_turn", "content": []any{}}})+"\n")
		assertRefused(t, rf, observerUnstick(context.Background(), unstickMarker(rf), observe.UnstickRequest{
			Class: observe.ClassPermissionPrompt, StillArmed: armedNow, Finish: true, StoppedAt: time.Now(), TurnID: id}))
	})
	t.Run("a stop between the checks", func(t *testing.T) {
		rf := newRetaskFixture(t, stoppedWorker)
		withAuthority(t, rf, authority.Autonomous)
		id := lastTurn(t, rf)
		reads := 0
		withFacts(t, func() observe.SessionFacts {
			if reads++; reads == 2 {
				standingNote(t, rf)
				appendFile(t, sessionattach.TranscriptPath(rf.home, rf.instancePath(), resumeTestSessionID), tLine(map[string]any{"type": "assistant", "uuid": id, "message": map[string]any{"stop_reason": "end_turn", "content": []any{}}})+"\n")
			}
			return autoFacts()
		})
		res := observerUnstick(context.Background(), unstickMarker(rf), observe.UnstickRequest{
			Class: observe.ClassPermissionPrompt, StillArmed: armedNow, Finish: true, StoppedAt: time.Now(), TurnID: id})
		if reads < 2 {
			t.Fatalf("the facts were read %d times, so no note was placed", reads)
		}
		assertRefused(t, rf, res)
	})
}

// The watcher runs with the shared check: a configuration without it reads
// every stopped session as free to act on.
func TestTheObserverIsGivenTheStopCheck(t *testing.T) {
	rf := newRetaskFixture(t, stoppedWorker)
	standingNote(t, rf)
	cfg := observerConfig(rf.home, "", io.Discard)
	if cfg.StopStanding == nil {
		t.Fatal("the watcher has no check of a niwa stop")
	}
	if got := cfg.StopStanding(unstickMarker(rf), time.Now()); got != observe.WhyStoppedOnPurpose {
		t.Errorf("StopStanding = %q, want %s", got, observe.WhyStoppedOnPurpose)
	}
}

// The observer's marker names the id a session was dispatched under. One its
// agent resumed under a new id has its turns there, so a person's turn under
// the new id releases the stop, and a stop with none still stands.
func TestObserverStopStandingFollowsANewID(t *testing.T) {
	rf := newRetaskFixture(t, resumedRetaskSetup(t))
	at := time.Now().UTC().Add(-time.Minute)
	rf.writeStopNote(t, workspace.StopNote{SessionID: resumeTestSessionID, PriorClass: stopPriorIdle, By: workspace.StopNoteByNiwaStop, WrittenAt: at})
	p := sessionattach.TranscriptPath(rf.home, rf.instancePath(), retaskResumedSID)
	writeTestFile(t, p, labelledTurn(at.Add(-time.Hour), "human"))
	if got := observerStopStanding(unstickMarker(rf), time.Now()); got != observe.WhyStoppedOnPurpose {
		t.Errorf("with no turn since the stop: %q, want %s", got, observe.WhyStoppedOnPurpose)
	}
	appendFile(t, p, labelledTurn(at.Add(time.Second), "human"))
	if got := observerStopStanding(unstickMarker(rf), time.Now()); got != "" {
		t.Errorf("after a person's turn under the new id: %q, want none", got)
	}
}

// Nobody typed a compaction's summary, though Claude Code labels it like the
// turn it interrupted, so one written after a niwa stop doesn't lift the stop,
// alone or on a transcript longer than niwa reads. A person's turn after it
// does.
func TestACompactionSummaryDoesntLiftAStop(t *testing.T) {
	now := time.Now().UTC()
	at := now.Add(-time.Minute)
	opening := labelledTurn(at.Add(-3*time.Hour), "human")
	for name, before := range map[string]string{
		"a short transcript": opening,
		"a long transcript":  opening + fillerAt(int(activity.MaxRead)+1000, at.Add(-time.Hour)),
	} {
		t.Run(name, func(t *testing.T) {
			s := newStopNoteSession(t)
			s.note(t, workspace.StopNoteByNiwaStop, at)
			v := s.snapshot().View
			m := observe.Marker{SessionID: v.SessionID, WorkspaceRoot: v.Root, Instance: v.InstancePath}
			body := before + compactSummary(at.Add(10*time.Second))
			s.writeRaw(t, body)
			if got := stopStanding(v, now); got.Word != retaskStoppedOnPurpose {
				t.Errorf("a summary alone: %+v, want %s", got, retaskStoppedOnPurpose)
			}
			if got := observerStopStanding(m, now); got != observe.WhyStoppedOnPurpose {
				t.Errorf("a summary alone, in the watcher's pass: %q, want %s", got, observe.WhyStoppedOnPurpose)
			}
			s.writeRaw(t, body+labelledTurn(at.Add(20*time.Second), "human"))
			if got := stopStanding(v, now); got.Word != "" {
				t.Errorf("with a person's turn after it: %+v, want the stop lifted", got)
			}
		})
	}
}

// The same holds for a session that went on under a new id: the stop note is
// under the first, and a summary under the second, its opening line too, lifts
// nothing. A person's turn there does.
func TestACompactionSummaryUnderANewIDDoesntLiftAStop(t *testing.T) {
	now := time.Now().UTC()
	at := now.Add(-time.Minute)
	summary := compactSummary(at.Add(10 * time.Second))
	for name, body := range map[string]string{
		"it opens the transcript": summary,
		"a short transcript":      labelledTurn(at.Add(-time.Hour), "human") + summary,
		"a long transcript":       fillerAt(int(activity.MaxRead)+1000, at.Add(-time.Hour)) + summary,
	} {
		t.Run(name, func(t *testing.T) {
			rf := newRetaskFixture(t, resumedRetaskSetup(t))
			rf.writeStopNote(t, workspace.StopNote{SessionID: resumeTestSessionID, PriorClass: stopPriorIdle, By: workspace.StopNoteByNiwaStop, WrittenAt: at})
			writeTestFile(t, sessionattach.TranscriptPath(rf.home, rf.instancePath(), resumeTestSessionID), labelledTurn(at.Add(-3*time.Hour), "human"))
			p := sessionattach.TranscriptPath(rf.home, rf.instancePath(), retaskResumedSID)
			writeTestFile(t, p, body)
			markers := map[string]observe.Marker{"both ids": continuedMarker(rf), "the first id": unstickMarker(rf)}
			for named, m := range markers {
				if got := observerStopStanding(m, now); got != observe.WhyStoppedOnPurpose {
					t.Errorf("a summary alone, the marker naming %s: %q, want %s", named, got, observe.WhyStoppedOnPurpose)
				}
			}
			appendFile(t, p, labelledTurn(at.Add(20*time.Second), "human"))
			for named, m := range markers {
				if got := observerStopStanding(m, now); got != "" {
					t.Errorf("with a person's turn after it, the marker naming %s: %q, want the stop lifted", named, got)
				}
			}
		})
	}
}

// niwa watch defers a continuation of a review somebody stopped and opened
// again without a turn. A note there before the core runs stops nothing; one
// that lands during the head fetch, which follows the core's own stop, still
// keeps the wake from being sent.
func TestContinueReview_AStoppedReviewDefers(t *testing.T) {
	for _, when := range []string{"before the core", "during the fetch"} {
		t.Run(when, func(t *testing.T) {
			f := newWatchContinueFixture(t, false, nil)
			at := time.Now().UTC().Add(-time.Minute)
			writeTestFile(t, sessionattach.TranscriptPath(f.home, f.inst, watchCharSessionID), labelledTurn(at.Add(-time.Hour), "human"))
			note := func() {
				if err := workspace.WriteStopNote(f.root, workspace.StopNote{SessionID: watchCharSessionID, PriorClass: stopPriorIdle, By: workspace.StopNoteByNiwaStop, WrittenAt: at}); err != nil {
					t.Error(err)
				}
			}
			if when == "before the core" {
				note()
			} else {
				f.fetchHook = note
			}
			recBefore := f.recordBytes(t)
			out, _, err := f.run(t)
			if err != nil {
				t.Fatalf("continueReview: %v\n%s", err, out)
			}
			assertDeferLine(t, out, retaskStoppedOnPurpose)
			if when == "before the core" {
				f.assertNothingDone(t, recBefore)
			}
			if _, _, wakes := actionCount(f.calls(t)); wakes != 0 {
				t.Errorf("%d wakes, want none", wakes)
			}
		})
	}
}

// The notice of an authority change waits: the change stands, the session
// stays down, and the next wake carries the notice.
func TestAuthorityChangeLeavesItsNoticePendingOnAStop(t *testing.T) {
	rf := newRetaskFixture(t, stoppedWorker)
	writeChangedRecord(t, rf)
	standingNote(t, rf)
	if _, err := retaskCore(context.Background(), observeView(t, rf), retaskCaller{Kind: retaskCallerAuthorityChange, Target: resumeTestSessionID}); err == nil || !strings.Contains(err.Error(), "niwa stop stopped session") {
		t.Fatalf("authority change's wake = %v, want a refusal for the stop", err)
	}
	if noticed(t, rf) != 0 {
		t.Error("the notice was taken for a wake that was never sent")
	}
	if _, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err != nil {
		t.Fatalf("retask: %v\n%s", err, stderr)
	}
	if noticed(t, rf) != 1 {
		t.Error("niwa retask's wake didn't carry the notice")
	}
}

// A pending notice says a stop is why, in both forms, by the core's own word.
func TestAPendingNoticeNamesTheStop(t *testing.T) {
	for _, word := range []string{retaskStoppedOnPurpose, retaskReleaseUnknown, retaskStopNoteUnreadable} {
		t.Run(word, func(t *testing.T) {
			f := newChangeFixture(t)
			f.setWake(t, workerRefuse(verbRetask, modeTestSession, word, "niwa stop stopped it"))
			out, _, err := runChangeCommand(t, "--session", modeTestSession, "--add", "close-issue", "-w", f.root)
			if code := exitCode(t, err); code != clidoc.ExitNoticePending {
				t.Fatalf("exit %d (%v), want %d", code, err, clidoc.ExitNoticePending)
			}
			if out != "added close-issue\nnotice pending: "+word+"\n" {
				t.Errorf("output = %q", out)
			}
			if msg := err.Error(); !strings.Contains(msg, "("+word+"): niwa stop stopped it") {
				t.Errorf("message = %q", msg)
			}

			f = newChangeFixture(t)
			f.setWake(t, workerRefuse(verbRetask, modeTestSession, word, "niwa stop stopped it"))
			out, _, _ = runChangeCommand(t, "--session", modeTestSession, "--add", "close-issue", "-w", f.root, "--json")
			if !strings.Contains(out, `"notice":{"state":"pending","reason":"`+word+`"}`) {
				t.Errorf("document = %s", out)
			}
		})
	}
}

// A turn the session takes while it is being stopped is older than the note
// niwa stop leaves, whoever sent it, and the second note names the calls the
// first did.
func TestStopNoteIsNewerThanTheStoppedProcess(t *testing.T) {
	for _, origin := range []string{"task_notification", "human"} {
		t.Run(origin, func(t *testing.T) {
			f := newStopFixture(t)
			tgtSeed(t, f.root, tgtAlpha)
			f.job(t, tgtAlpha.sessionID, stopJob(tgtAlpha.sessionID, stopJobBusy))
			f.before = []removalpass.ClaudeSessionRow{stopLiveRow(tgtAlpha)}
			f.after = []removalpass.ClaudeSessionRow{stopDoneRow(tgtAlpha)}
			inst := filepath.Join(f.root, tgtAlpha.instanceName)
			p := sessionattach.TranscriptPath(enginebase.HomeDir(), inst, tgtAlpha.sessionID)
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				t.Fatal(err)
			}
			writeTestFile(t, p, labelledTurn(time.Now().UTC().Add(-time.Hour), "human")+tToolUse(guardModel, "toolu_cut", "Bash")+"\n")
			var first workspace.StopNote
			inner := stopSessionFunc
			stopSessionFunc = func(ctx context.Context, short string) error {
				var err error
				if first, err = workspace.ReadStopNote(f.root, tgtAlpha.sessionID); err != nil {
					t.Errorf("no note before the stop: %v", err)
				}
				appendFile(t, p, labelledTurn(time.Now().UTC(), origin))
				return inner(ctx, short)
			}
			if _, err := f.run(t, tgtAlpha.instanceName); err != nil {
				t.Fatalf("stop: %v", err)
			}
			second, err := workspace.ReadStopNote(f.root, tgtAlpha.sessionID)
			if err != nil {
				t.Fatal(err)
			}
			if !second.WrittenAt.After(first.WrittenAt) || !second.StoppedOnPurpose() || second.PriorClass != stopPriorBusy ||
				!slices.Equal(second.PendingCallIDs, []string{"toolu_cut"}) || !slices.Equal(first.PendingCallIDs, second.PendingCallIDs) {
				t.Errorf("notes = %+v then %+v, want the same calls and class, the second newer", first, second)
			}
			v := workerView{Root: f.root, SessionID: tgtAlpha.sessionID, InstancePath: inst}
			if got := stopStanding(v, time.Now()); got.Word != retaskStoppedOnPurpose {
				t.Errorf("stopStanding = %+v, want %s", got, retaskStoppedOnPurpose)
			}
		})
	}
}

// A second note that can't be written isn't a success: the stop took effect,
// and running it again writes the note.
func TestStopSaysWhenTheSecondNoteFails(t *testing.T) {
	f := newStopFixture(t)
	tgtSeed(t, f.root, tgtAlpha)
	f.job(t, tgtAlpha.sessionID, stopJob(tgtAlpha.sessionID, stopJobIdle))
	f.before = []removalpass.ClaudeSessionRow{stopLiveRow(tgtAlpha)}
	f.after = []removalpass.ClaudeSessionRow{stopDoneRow(tgtAlpha)}
	saved := writeStopNoteFunc
	t.Cleanup(func() { writeStopNoteFunc = saved })
	writes := 0
	writeStopNoteFunc = func(root string, n workspace.StopNote) error {
		if writes++; writes == 2 {
			return errors.New("disk full")
		}
		return saved(root, n)
	}
	out, err := f.run(t, "--json", tgtAlpha.instanceName)
	wr := assertStopRefused(t, nil, out, err, tgtAlpha.instanceName, retaskStateUnknown)
	for _, want := range []string{"is down", "run niwa stop again"} {
		if !strings.Contains(wr.Detail, want) {
			t.Errorf("detail %q lacks %q", wr.Detail, want)
		}
	}
	at := time.Now()
	if _, err := f.run(t, tgtAlpha.instanceName); err != nil {
		t.Fatalf("stop again: %v", err)
	}
	if len(f.stops) != 1 {
		t.Errorf("claude stop ran %d times, want 1", len(f.stops))
	}
	if n, err := workspace.ReadStopNote(f.root, tgtAlpha.sessionID); err != nil || n.WrittenAt.Before(at.Add(-time.Second)) || !n.StoppedOnPurpose() {
		t.Errorf("note = %+v, %v; want one the second run wrote", n, err)
	}
}

// A session that is already down gets the note too, which is what keeps niwa
// from waking it, and a note that can't be written fails the command.
func TestStopNotesASessionAlreadyDown(t *testing.T) {
	cases := map[string]string{"crashed": stopJobIdle, "recorded stopped": stopJobStopped}
	for name, fields := range cases {
		t.Run(name, func(t *testing.T) {
			f := newStopFixture(t)
			tgtSeed(t, f.root, tgtAlpha)
			f.job(t, tgtAlpha.sessionID, stopJob(tgtAlpha.sessionID, fields))
			f.before = []removalpass.ClaudeSessionRow{stopDoneRow(tgtAlpha)}
			// niwa's own stop left a note, which stands for nothing.
			if err := workspace.WriteStopNote(f.root, workspace.StopNote{SessionID: tgtAlpha.sessionID, PendingCallIDs: []string{"toolu_old"}, PriorClass: stopPriorIdle, By: retaskCallerObserve}); err != nil {
				t.Fatal(err)
			}
			if _, err := f.run(t, tgtAlpha.instanceName); err != nil {
				t.Fatalf("stop: %v", err)
			}
			n, err := workspace.ReadStopNote(f.root, tgtAlpha.sessionID)
			if err != nil || !n.StoppedOnPurpose() || n.PriorClass != stopPriorStopped || len(n.PendingCallIDs) != 0 {
				t.Errorf("note = %+v, %v; want niwa stop's, stopped, with no call", n, err)
			}

			saved := writeStopNoteFunc
			t.Cleanup(func() { writeStopNoteFunc = saved })
			writeStopNoteFunc = func(string, workspace.StopNote) error { return errors.New("disk full") }
			out, err := f.run(t, "--json", tgtAlpha.instanceName)
			wr := assertStopRefused(t, f, out, err, tgtAlpha.instanceName, retaskStateUnknown)
			if !strings.Contains(wr.Detail, "already down") || !strings.Contains(wr.Detail, "run niwa stop again") {
				t.Errorf("detail %q doesn't say the session is down and to run it again", wr.Detail)
			}
		})
	}
}

// niwa stop refused by an act that holds the lock says the session isn't
// stopped and to run it again, writes no note, and works once the lock is
// free.
func TestStopRefusedByAnActSaysToRunItAgain(t *testing.T) {
	f := newStopFixture(t)
	tgtSeed(t, f.root, tgtAlpha)
	f.job(t, tgtAlpha.sessionID, stopJob(tgtAlpha.sessionID, stopJobIdle))
	f.before = []removalpass.ClaudeSessionRow{stopLiveRow(tgtAlpha)}
	f.after = []removalpass.ClaudeSessionRow{stopDoneRow(tgtAlpha)}
	f.lockErr = fmt.Errorf("%w: niwa observe (pid 4242)", workspace.ErrLockHeld)
	out, err := f.run(t, "--json", tgtAlpha.instanceName)
	wr := assertStopRefused(t, f, out, err, tgtAlpha.instanceName, retaskConcurrency)
	for _, want := range []string{"isn't stopped", "run niwa stop again once that is over"} {
		if !strings.Contains(wr.Detail, want) {
			t.Errorf("detail %q lacks %q", wr.Detail, want)
		}
	}
	if _, err := workspace.ReadStopNote(f.root, tgtAlpha.sessionID); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refused stop left a note (%v)", err)
	}
	f.lockErr = nil
	if _, err := f.run(t, tgtAlpha.instanceName); err != nil {
		t.Fatalf("stop again: %v", err)
	}
	if n, err := workspace.ReadStopNote(f.root, tgtAlpha.sessionID); err != nil || !n.StoppedOnPurpose() {
		t.Errorf("note = %+v, %v", n, err)
	}
}

// newStoppedResumeFixture is a resume fixture whose session niwa stop stopped.
func newStoppedResumeFixture(t *testing.T) *resumeFixture {
	t.Helper()
	f := newResumeFixture(t, "")
	f.writeRecord(t, f.record())
	f.writeTranscript(t, resumeTestSessionID)
	f.presentInstance(t)
	if err := workspace.WriteStopNote(f.root, workspace.StopNote{SessionID: resumeTestSessionID, PriorClass: stopPriorIdle, By: workspace.StopNoteByNiwaStop}); err != nil {
		t.Fatal(err)
	}
	return f
}

// niwa resume ends the stop once the session is running, with a prompt or
// without; one that is refused or fails to launch leaves it.
func TestResumeAndTheStopNote(t *testing.T) {
	noteThere := func(t *testing.T, f *resumeFixture) bool {
		t.Helper()
		_, err := workspace.ReadStopNote(f.root, resumeTestSessionID)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		return err == nil
	}
	noteBytes := func(t *testing.T, f *resumeFixture) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(workspace.StopNoteDir(f.root), resumeTestSessionID+".json"))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	for name, args := range map[string][]string{"no prompt": {resumeTestInstance}, "a prompt": {resumeTestInstance, "go on"}} {
		t.Run(name, func(t *testing.T) {
			t.Run("works", func(t *testing.T) {
				f := newStoppedResumeFixture(t)
				if _, stderr, err := runResumeCmd(t, args...); err != nil {
					t.Fatalf("resume: %v\n%s", err, stderr)
				}
				if noteThere(t, f) {
					t.Error("the stop note outlived a resume that worked")
				}
			})
			t.Run("refused", func(t *testing.T) {
				f := newStoppedResumeFixture(t)
				f.sessions = []removalpass.ClaudeSessionRow{{ID: "11111111", SessionID: resumeTestSessionID, Cwd: f.instancePath()}}
				before := noteBytes(t, f)
				if _, _, err := runResumeCmd(t, args...); err == nil {
					t.Fatal("resume succeeded with the job entry still listed")
				}
				if !noteThere(t, f) {
					t.Fatal("a refused resume removed the stop note")
				}
				if after := noteBytes(t, f); after != before {
					t.Errorf("a refused resume changed the stop note:\n%s\nwas\n%s", after, before)
				}
			})
			t.Run("launch failed", func(t *testing.T) {
				f := newStoppedResumeFixture(t)
				prev := resumeLaunchFunc
				resumeLaunchFunc = func(context.Context, string, []string, string, []string) error { return errors.New("exit status 1") }
				t.Cleanup(func() { resumeLaunchFunc = prev })
				before := noteBytes(t, f)
				if _, _, err := runResumeCmd(t, args...); err == nil {
					t.Fatal("resume succeeded though the launch failed")
				}
				if !noteThere(t, f) {
					t.Fatal("a resume whose launch failed removed the stop note")
				}
				if after := noteBytes(t, f); after != before {
					t.Errorf("a resume whose launch failed changed the stop note:\n%s\nwas\n%s", after, before)
				}
				v := workerView{Root: f.root, SessionID: resumeTestSessionID, InstancePath: f.instancePath()}
				if got := stopStanding(v, time.Now()); !got.stands() {
					t.Error("the stop is over though the session never ran")
				}
			})
		})
	}
}

// A resume that works and can't remove the note isn't a plain success: the
// session runs, and the stop still stands.
func TestResumeSaysWhenTheStopNoteStays(t *testing.T) {
	fail := func(t *testing.T) {
		t.Helper()
		prev := removeStopNoteFunc
		removeStopNoteFunc = func(string, string) error { return errors.New("read-only file system") }
		t.Cleanup(func() { removeStopNoteFunc = prev })
	}
	t.Run("human lines", func(t *testing.T) {
		f := newStoppedResumeFixture(t)
		fail(t)
		stdout, _, err := runResumeCmd(t, resumeTestInstance)
		if err == nil {
			t.Fatal("resume reported a plain success while the stop still stands")
		}
		for _, want := range []string{"was resumed and is running", "read-only file system", "won't wake it by itself", workspace.StopNoteDir(f.root)} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error lacks %q: %v", want, err)
			}
		}
		if strings.Contains(err.Error(), "cannot resume") {
			t.Errorf("the error says the session wasn't resumed: %v", err)
		}
		if !strings.Contains(stdout, "Resumed session "+resumeTestSessionID) {
			t.Errorf("stdout doesn't say the session runs:\n%s", stdout)
		}
		if len(f.calls(t)) != 1 {
			t.Errorf("claude was called %d times, want 1", len(f.calls(t)))
		}
	})
	t.Run("json", func(t *testing.T) {
		newStoppedResumeFixture(t)
		fail(t)
		stdout, _, err := runResumeJSON(t, resumeTestInstance)
		if err == nil {
			t.Fatal("resume --json reported a plain success while the stop still stands")
		}
		var doc map[string]any
		if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
			t.Fatalf("stdout isn't one document: %v\n%s", err, stdout)
		}
		if doc["schema"] != clidoc.KindRefusal || !strings.Contains(fmt.Sprint(doc["detail"]), "was resumed and is running") {
			t.Errorf("document = %v, want a refusal saying the session runs", doc)
		}
	})
}

// A session the wake pass woke, then stopped with one niwa stop, stays down:
// ten passes with a new wait met each hold it, also once its turn lands late
// and once Claude Code runs it under a new id. Each pass is a process of its
// own on a host, so nothing here is kept from one to the next. niwa retask's
// entry is what lets the next pass wake it again.
func TestTheWakePassLeavesAStoppedSessionDown(t *testing.T) {
	f := newWakePassFixture(t)
	f.turnOn(t)
	wakeStanding = wakeStandingOf
	home := enginebase.HomeDir()
	p := sessionattach.TranscriptPath(home, f.inst, answerTestSession)
	now := time.Now().UTC()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, p, labelledTurn(now.Add(-time.Hour), "human"))

	f.run(t)
	if f.sent != 1 {
		t.Fatalf("the first pass sent %d turns, want 1", f.sent)
	}
	// The wake's entry is older than the stop, and its turn lands after it.
	ledgerEntry(t, f.root, answerTestSession, workspace.LedgerKindRetask, now.Add(-10*time.Second))
	if err := workspace.WriteStopNote(f.root, workspace.StopNote{SessionID: answerTestSession, PriorClass: stopPriorBusy, By: workspace.StopNoteByNiwaStop, WrittenAt: now.Add(-9 * time.Second)}); err != nil {
		t.Fatal(err)
	}
	appendFile(t, p, labelledTurn(now.Add(-8*time.Second), "human")+labelledTurn(now.Add(-7*time.Second), "task_notification"))
	// A new wait is met, which the once-per-wait rule wouldn't hold.
	waitFor := func(id string) {
		doc := strings.ReplaceAll(waitsTestDoc(id), passWait, "w-2")
		f.writeConfig(t, answersTable("waits", f.script(t, "waits2.sh", "cat >/dev/null\necho '"+doc+"'\n")))
	}
	waitFor(answerTestSession)
	const newID = "99999999-8888-4777-8666-555555555555"
	for i := range 10 {
		if i == 5 {
			// Claude Code runs the session under a new id from here on.
			waitFor(newID)
			data, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			writeTestFile(t, sessionattach.TranscriptPath(home, f.inst, newID), string(data))
			resolve := wakeResolve
			wakeResolve = func(root, sid string) (workerView, error) {
				v, err := resolve(root, sid)
				if sid == answerTestSession {
					v.RunningID = newID
				}
				return v, err
			}
			ledgerEntry(t, f.root, newID, workspace.LedgerKindRetask, now.Add(-10*time.Second))
		}
		asked := len(f.cores)
		out := f.run(t)
		if !slices.Contains(f.cores[asked:], answerTestSession) {
			t.Fatalf("pass %d never asked to wake the session, so it shows nothing about the stop:\n%s", i+1, out)
		}
		if rec := f.record(t); f.sent != 1 || rec.State != wake.StateHeld || rec.Reason != wakeReasonStoppedOnPurpose || rec.WaitID != "w-2" {
			t.Fatalf("pass %d: %d turns sent and record %+v, want the stop to hold", i+1, f.sent, rec)
		}
	}
	ledgerEntry(t, f.root, newID, workspace.LedgerKindRetask, now)
	f.run(t)
	if f.sent != 2 {
		t.Errorf("%d turns sent after niwa retask, want 2; record %+v", f.sent, f.record(t))
	}
}

// A job recorded stopped whose process hasn't gone gets its note before niwa
// stop waits for it: a wait that runs out, or a command killed in it, still
// leaves the stop standing. A note that can't be written fails the command.
func TestStopNotesASessionStillEndingBeforeItWaits(t *testing.T) {
	setup := func(t *testing.T) *stopFixture {
		f := newStopFixture(t)
		tgtSeed(t, f.root, tgtAlpha)
		f.job(t, tgtAlpha.sessionID, stopJob(tgtAlpha.sessionID, stopJobStopped))
		f.before = []removalpass.ClaudeSessionRow{stopLiveRow(tgtAlpha)}
		retaskSettleBound = 0
		return f
	}
	// niwaStopNote reads the note and checks it is niwa stop's, with no call.
	niwaStopNote := func(t *testing.T, root, sessionID string) workspace.StopNote {
		t.Helper()
		n, err := workspace.ReadStopNote(root, sessionID)
		if err != nil || !n.StoppedOnPurpose() || n.PriorClass != stopPriorStopped || len(n.PendingCallIDs) != 0 {
			t.Errorf("note = %+v, %v; want niwa stop's, stopped, with no call", n, err)
		}
		return n
	}
	t.Run("the wait runs out", func(t *testing.T) {
		rf := newRetaskFixture(t, func(_ *retaskFixture, s *retaskSetup) { s.Session.State = "stopped" })
		writeLabelledTranscript(t, rf, time.Now().UTC().Add(-time.Minute))
		appendFile(t, sessionattach.TranscriptPath(rf.home, rf.instancePath(), resumeTestSessionID), tToolUse(guardModel, "toolu_open", "Bash")+"\n")
		probeRegistry(t, probeEntry("ws", rf.root))
		savedPlace := stopPlace
		t.Cleanup(func() { stopPlace = savedPlace })
		stopPlace = func(string) attribution.Attribution { return testPerson }
		retaskSettleBound = 0
		_, err := runStopCommand(t, "--workspace", rf.root, "--json", resumeTestInstance)
		var wr *workerRefusal
		if !errors.As(err, &wr) || wr.State != retaskSettleTimeout || !strings.Contains(wr.Detail, "as running") {
			t.Fatalf("stop = %v, want a %s refusal saying the session still runs", err, retaskSettleTimeout)
		}
		niwaStopNote(t, rf.root, resumeTestSessionID)
		before, err := os.ReadFile(rf.stopNoteFile(resumeTestSessionID))
		if err != nil {
			t.Fatal(err)
		}
		// The process ends after the command gave up on it: from here on the
		// note is all that keeps niwa from waking the session.
		if err := rf.stub.SetAlive(retaskTestShort, false, ""); err != nil {
			t.Fatal(err)
		}
		writeChangedRecord(t, rf) // what the authority-change caller wakes for
		for kind, act := range selfActing(t, rf) {
			t.Run(kind, func(t *testing.T) {
				for range 3 {
					res, err := act()
					assertLeftDown(t, rf, res, err, retaskStoppedOnPurpose, before)
				}
			})
		}
	})
	t.Run("the process goes", func(t *testing.T) {
		f := setup(t)
		retaskSettleBound = 5 * time.Second
		var first workspace.StopNote
		calls := 0
		removalpass.ListClaudeSessionsFunc = func(context.Context) ([]removalpass.ClaudeSessionRow, error) {
			if calls++; calls == 1 {
				return []removalpass.ClaudeSessionRow{stopLiveRow(tgtAlpha)}, nil
			}
			if calls == 2 {
				first = niwaStopNote(t, f.root, tgtAlpha.sessionID)
			}
			return []removalpass.ClaudeSessionRow{stopDoneRow(tgtAlpha)}, nil
		}
		if _, err := f.run(t, tgtAlpha.instanceName); err != nil {
			t.Fatalf("stop: %v", err)
		}
		if second := niwaStopNote(t, f.root, tgtAlpha.sessionID); !second.WrittenAt.After(first.WrittenAt) {
			t.Errorf("notes dated %v then %v, want the second newer", first.WrittenAt, second.WrittenAt)
		}
	})
	t.Run("the note can't be written", func(t *testing.T) {
		f := setup(t)
		saved := writeStopNoteFunc
		t.Cleanup(func() { writeStopNoteFunc = saved })
		writeStopNoteFunc = func(string, workspace.StopNote) error { return errors.New("disk full") }
		out, err := f.run(t, "--json", tgtAlpha.instanceName)
		wr := assertStopRefused(t, f, out, err, tgtAlpha.instanceName, retaskStateUnknown)
		if !strings.Contains(wr.Detail, "still ending") || !strings.Contains(wr.Detail, "run niwa stop again") {
			t.Errorf("detail %q doesn't say the session is still ending and to run it again", wr.Detail)
		}
	})
}

// A stop holds against every caller but the two that are a person's niwa
// retask, an empty kind and one nobody has named here yet included.
func TestAStopHoldsUnlessTheCallerIsARetask(t *testing.T) {
	for kind, want := range map[string]bool{
		retaskCallerCLI:             false,
		retaskCallerReviewFollowup:  false,
		retaskCallerObserve:         true,
		retaskCallerWake:            true,
		retaskCallerWatch:           true,
		retaskCallerAuthorityChange: true,
		"a kind added later":        true,
		"":                          true,
	} {
		if got := stopHolds(kind); got != want {
			t.Errorf("stopHolds(%q) = %v, want %v", kind, got, want)
		}
	}
}
