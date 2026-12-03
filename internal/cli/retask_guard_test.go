package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/observe/sources"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The person-prompt guard's tests: what retask refuses as awaiting-input,
// with no flag passing it, and the stop note niwa writes before it stops a
// worker itself.

const guardModel = "claude-opus-5-5"

// tInterrupted is the result Claude Code writes, at the resume, for a call
// the stop cut (measured on Claude Code 2.1.335).
func tInterrupted(id string) string {
	return tLine(map[string]any{
		"type": "user",
		"message": map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "tool_result", "tool_use_id": id, "is_error": true,
				"content": "[Tool call interrupted: the session ended before this call's result was recorded, so its outcome is unknown. Check whether it took effect before relying on it or running it again.]"},
		}},
	})
}

// tSynthetic is the assistant line Claude Code writes after the interrupted
// marker.
func tSynthetic() string {
	return tLine(map[string]any{
		"type":    "assistant",
		"message": map[string]any{"model": "<synthetic>", "stop_reason": "stop_sequence", "content": []any{map[string]any{"type": "text", "text": "No response requested."}}},
	})
}

// stopNoteFile is the path of sessionID's stop note under rf's root.
func (rf *retaskFixture) stopNoteFile(sessionID string) string {
	return filepath.Join(workspace.StopNoteDir(rf.root), sessionID+".json")
}

// writeStopNote writes note as niwa would have.
func (rf *retaskFixture) writeStopNote(t *testing.T, note workspace.StopNote) {
	t.Helper()
	if err := workspace.WriteStopNote(rf.root, note); err != nil {
		t.Fatal(err)
	}
}

// tReplyCall is one line of a reply Claude Code wrote a block per line:
// a single call, carrying the reply's message id, with input as its input.
func tReplyCall(msgID, id, name string, input any) string {
	return tLine(map[string]any{
		"type": "assistant",
		"message": map[string]any{"id": msgID, "model": guardModel, "stop_reason": "tool_use", "content": []any{
			map[string]any{"type": "tool_use", "id": id, "name": name, "input": input},
		}},
	})
}

// liveBusyWorker is a worker in the middle of a turn.
func liveBusyWorker(_ *retaskFixture, s *retaskSetup) {
	s.Session.Status, s.Session.State, s.Session.Tempo = "busy", "working", "active"
}

// TestRetaskRefusesAPersonPrompt: retask refuses awaiting-input, naming
// claude attach and stopping and waking nothing, for every case a person may
// be being asked something, and --interrupt passes none of them.
func TestRetaskRefusesAPersonPrompt(t *testing.T) {
	cut := []string{tUserPrompt("first task"), tToolUse(guardModel, "toolu_cut", "Bash")}
	cases := []struct {
		name  string
		mod   func(*retaskFixture, *retaskSetup)
		lines []string
		// note, when set, is written before the run; rawNote is written
		// as the session's note file as it stands.
		note    *workspace.StopNote
		rawNote string
		job     map[string]any
		why     string
	}{
		{
			name:  "AskUserQuestion with no result",
			lines: []string{tUserPrompt("first task"), tToolUse(guardModel, "toolu_q", "AskUserQuestion")},
			why:   "its transcript ends on an unanswered AskUserQuestion call",
		},
		{
			name: "AskUserQuestion with only the interrupted marker",
			lines: []string{tUserPrompt("first task"), tToolUse(guardModel, "toolu_q", "AskUserQuestion"),
				tInterrupted("toolu_q"), tSynthetic()},
			why: "its transcript ends on an unanswered AskUserQuestion call",
		},
		{
			// A stop note naming the call doesn't pass a question for a
			// person.
			name:  "AskUserQuestion a stop note names",
			lines: []string{tUserPrompt("first task"), tToolUse(guardModel, "toolu_q", "AskUserQuestion")},
			note:  &workspace.StopNote{SessionID: resumeTestSessionID, PendingCallIDs: []string{"toolu_q"}, PriorClass: stopPriorBusy},
			why:   "its transcript ends on an unanswered AskUserQuestion call",
		},
		{
			name:  "ExitPlanMode with no result",
			lines: []string{tUserPrompt("first task"), tToolUse(guardModel, "toolu_p", "ExitPlanMode")},
			note:  &workspace.StopNote{SessionID: resumeTestSessionID, PendingCallIDs: []string{"toolu_p"}, PriorClass: stopPriorIdle},
			why:   "its transcript ends on an unanswered ExitPlanMode call",
		},
		{
			name:  "ExitPlanMode with only the interrupted marker",
			lines: []string{tUserPrompt("first task"), tToolUse(guardModel, "toolu_p", "ExitPlanMode"), tInterrupted("toolu_p"), tSynthetic()},
			why:   "its transcript ends on an unanswered ExitPlanMode call",
		},
		{
			// A permission prompt leaves nothing but the call after the
			// stop.
			name:  "another unanswered call no stop note names",
			lines: cut,
			why:   "no stop of niwa's names",
		},
		{
			// Parallel calls sit on lines of their own: the answered one
			// last mustn't hide the earlier one still waiting on approval.
			name: "a parallel call behind an answered sibling",
			lines: []string{tUserPrompt("first task"),
				tReplyCall("msg_1", "toolu_perm", "Bash", map[string]any{}),
				tReplyCall("msg_1", "toolu_read", "Read", map[string]any{}),
				tToolResult("toolu_read", "ok")},
			note: &workspace.StopNote{SessionID: resumeTestSessionID, PendingCallIDs: []string{"toolu_read"}, PriorClass: stopPriorBusy},
			why:  "no stop of niwa's names",
		},
		{
			// A call that ran while the reply streamed has its result
			// written between the reply's lines: the walk goes on past it
			// to the call still waiting on approval.
			name: "a call behind a sibling's result written inside the reply",
			lines: []string{tUserPrompt("first task"),
				tReplyCall("msg_1", "toolu_perm", "Bash", map[string]any{}),
				tReplyCall("msg_1", "toolu_read", "Read", map[string]any{}),
				tToolResult("toolu_read", "ok"),
				tReplyCall("msg_1", "toolu_read2", "Read", map[string]any{}),
				tToolResult("toolu_read2", "ok")},
			note: &workspace.StopNote{SessionID: resumeTestSessionID, PendingCallIDs: []string{"toolu_read2"}, PriorClass: stopPriorBusy},
			why:  "no stop of niwa's names",
		},
		{
			// A last line longer than the part read leaves the turn
			// unknown, never "nothing pending".
			name: "a last line longer than the part of the transcript read",
			lines: []string{tUserPrompt("first task"),
				tReplyCall("msg_1", "toolu_big", "Write", map[string]any{"content": strings.Repeat("x", sources.TailBytes+1024)})},
			why: "can't be read to tell",
		},
		{
			name:  "a stop note for another call id",
			lines: cut,
			note:  &workspace.StopNote{SessionID: resumeTestSessionID, PendingCallIDs: []string{"toolu_other"}, PriorClass: stopPriorBusy},
			why:   "no stop of niwa's names",
		},
		{
			name:  "a stop note for another session",
			lines: cut,
			note:  &workspace.StopNote{SessionID: retaskTestOtherSID, PendingCallIDs: []string{"toolu_cut"}, PriorClass: stopPriorBusy},
			why:   "no stop of niwa's names",
		},
		{
			name:    "the session's note file naming another session",
			lines:   cut,
			rawNote: `{"schema":"niwa.stop-note/v1","session_id":"` + retaskTestOtherSID + `","pending_call_ids":["toolu_cut"],"prior_class":"busy"}`,
			why:     "no stop of niwa's names",
		},
		{
			name:  "a stop note whose prior class is awaiting-input",
			lines: cut,
			note:  &workspace.StopNote{SessionID: resumeTestSessionID, PendingCallIDs: []string{"toolu_cut"}, PriorClass: stopPriorAwaitingInput},
			why:   "niwa stopped it while it was awaiting-input",
		},
		{
			name:  "a stop note whose prior class is attached",
			lines: cut,
			note:  &workspace.StopNote{SessionID: resumeTestSessionID, PendingCallIDs: []string{"toolu_cut"}, PriorClass: stopPriorAttached},
			why:   "niwa stopped it while it was attached",
		},
		{
			// niwa stop records what the job state said, whatever the
			// transcript holds, and the stop clears the job state: a clean
			// end_turn with nothing pending doesn't pass the note's prior.
			name:  "an end_turn whose stop note's prior class is awaiting-input",
			lines: []string{tUserPrompt("first task"), tAssistantEnd(guardModel)},
			note:  &workspace.StopNote{SessionID: resumeTestSessionID, PendingCallIDs: []string{}, PriorClass: stopPriorAwaitingInput},
			why:   "niwa stopped it while it was awaiting-input",
		},
		{
			name:  "an end_turn whose stop note's prior class is attached",
			lines: []string{tUserPrompt("first task"), tAssistantEnd(guardModel)},
			note:  &workspace.StopNote{SessionID: resumeTestSessionID, PendingCallIDs: []string{}, PriorClass: stopPriorAttached},
			why:   "niwa stopped it while it was attached",
		},
		{
			// A note that can't be read may hold a prior class that
			// refuses, so it refuses even with nothing pending.
			name:    "an end_turn whose stop note can't be read",
			lines:   []string{tUserPrompt("first task"), tAssistantEnd(guardModel)},
			rawNote: `{"schema":"niwa.stop-note/v1","session_id":`,
			why:     "its stop note can't be read",
		},
		{
			name: "a stopped job state that still holds needs",
			job:  map[string]any{"needs": "approve Bash: rm -rf build"},
		},
		{
			name: "a stopped job state that still holds a block",
			job:  map[string]any{"block": map[string]any{"kind": "permission"}},
		},
		{
			name: "a live job state with needs",
			mod:  func(*retaskFixture, *retaskSetup) {},
			job:  map[string]any{"needs": "an answer"},
		},
		{
			name: "a live job state that reads blocked",
			mod:  func(*retaskFixture, *retaskSetup) {},
			job:  map[string]any{"state": "blocked", "tempo": "blocked"},
		},
		{
			name: "a live row whose status is waiting",
			mod: func(_ *retaskFixture, s *retaskSetup) {
				s.Session.Status, s.Session.State, s.Session.Tempo = "waiting", "working", "blocked"
			},
		},
		{
			// A live worker's transcript ending on a question for a person
			// refuses even before its job state catches up.
			name:  "a live worker whose transcript ends on AskUserQuestion",
			mod:   func(*retaskFixture, *retaskSetup) {},
			lines: []string{tUserPrompt("first task"), tToolUse(guardModel, "toolu_q", "AskUserQuestion")},
			why:   "its transcript ends on an unanswered AskUserQuestion call",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mod := tc.mod
			if mod == nil {
				mod = stoppedWorker
			}
			rf := newRetaskFixture(t, mod)
			if tc.lines != nil {
				rf.writeTranscriptLines(t, tc.lines...)
			}
			if tc.job != nil {
				rf.setJobFields(t, tc.job)
			}
			if tc.note != nil {
				rf.writeStopNote(t, *tc.note)
			}
			if tc.rawNote != "" {
				if err := os.MkdirAll(workspace.StopNoteDir(rf.root), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(rf.stopNoteFile(resumeTestSessionID), []byte(tc.rawNote), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			noteBefore, _ := os.ReadFile(rf.stopNoteFile(resumeTestSessionID))

			for _, flags := range [][]string{nil, {"--" + retaskInterruptFlag}} {
				args := append(slices.Clone(flags), resumeTestInstance, retaskTestPrompt)
				_, stderr, code, err := runRetaskCommandLine(t, args)
				if code != 1 {
					t.Errorf("retask %q exited %d, want 1", args, code)
				}
				msg := assertRefusal(t, err, resumeTestInstance, retaskAwaitingInput)
				if !strings.Contains(msg, "claude attach "+retaskTestShort) {
					t.Errorf("refusal doesn't name claude attach %s: %s", retaskTestShort, msg)
				}
				if tc.why != "" && !strings.Contains(msg, tc.why) {
					t.Errorf("refusal %q doesn't say %q", msg, tc.why)
				}
				if !strings.Contains(stderr, retaskAwaitingInput) {
					t.Errorf("standard error lacks the state word:\n%s", stderr)
				}
			}
			rf.assertNoAction(t)
			rf.assertStoresUnchanged(t)
			// A refusal before the stop writes no note and leaves one
			// that was there alone.
			noteAfter, _ := os.ReadFile(rf.stopNoteFile(resumeTestSessionID))
			if string(noteAfter) != string(noteBefore) {
				t.Errorf("the session's stop note changed:\n before %s\n after  %s", noteBefore, noteAfter)
			}
		})
	}
}

// TestRetaskWakesStoppedWorkerWithNeedsAsk: a worker stopped with a question
// put in prose (needsAsk) and no person question open is woken in place, and
// the output says a question was open without quoting it.
func TestRetaskWakesStoppedWorkerWithNeedsAsk(t *testing.T) {
	rf := newRetaskFixture(t, stoppedWorker)
	rf.writeTranscriptLines(t, tUserPrompt("first task"), tAssistantEnd(guardModel))
	rf.setJobFields(t, withNeedsAsk)
	stdout, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
	if err != nil {
		t.Fatalf("retask: %v\nstderr:\n%s", err, stderr)
	}
	if s, r, w := actionCount(rf.stubCalls(t)); s != 0 || r != 0 || w != 1 {
		t.Errorf("stub log holds %d stop, %d rm and %d wake calls, want 0, 0 and 1", s, r, w)
	}
	if !strings.Contains(stdout, "open ask:") {
		t.Errorf("stdout doesn't report the open ask:\n%s", stdout)
	}
	if strings.Contains(stdout+stderr, askText) {
		t.Errorf("the output quotes the question:\n%s%s", stdout, stderr)
	}
	if sid, err := rf.stub.SessionID(retaskTestShort); err != nil || sid != resumeTestSessionID {
		t.Errorf("short id %s names %q (%v) after the wake, want %s", retaskTestShort, sid, err, resumeTestSessionID)
	}
	opts, err := readSavedOptions(filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "jobs"), resumeTestSessionID)
	if err != nil || !slices.Equal(opts, recordRespawn(rf.rec)) {
		t.Errorf("saved options %q (%v) after the wake, want the record's %q", opts, err, recordRespawn(rf.rec))
	}
}

// TestRetaskAfterCopyStartedWakesTheWorker drives the sequence niwa#638
// reported: --interrupt stops a busy worker mid-call, the wake starts a copy
// and retask removes it, and the next retask wakes the worker in place. The
// worker's transcript still ends on the call the stop cut, which the stop
// note names.
func TestRetaskAfterCopyStartedWakesTheWorker(t *testing.T) {
	rf := newRetaskFixture(t, liveBusyWorker)
	rf.writeTranscriptLines(t, tUserPrompt("first task"), tToolUse(guardModel, "toolu_cut", "Bash"))
	transcript := sessionattach.TranscriptPath(rf.home, rf.instancePath(), resumeTestSessionID)
	setKnob(t, rf, "ALWAYS_COPY", "1")

	_, _, code, err := runRetaskCommandLine(t, []string{"--" + retaskInterruptFlag, resumeTestInstance, "FIRST"})
	if code != 1 {
		t.Fatalf("first retask exited %d, want 1", code)
	}
	msg := assertRefusal(t, err, resumeTestInstance, retaskCopyStarted)
	if want := "The worker itself is left stopped; niwa retask " + resumeTestInstance + " <prompt> wakes it in place."; !strings.Contains(msg, want) {
		t.Errorf("copy-started refusal doesn't say %q:\n%s", want, msg)
	}
	note, err := workspace.ReadStopNote(rf.root, resumeTestSessionID)
	if err != nil {
		t.Fatalf("reading the stop note retask wrote: %v", err)
	}
	if !slices.Equal(note.PendingCallIDs, []string{"toolu_cut"}) || note.PriorClass != stopPriorBusy {
		t.Errorf("stop note = %+v, want the cut call and prior class busy", note)
	}
	if s, r, w := actionCount(rf.stubCalls(t)); s != 2 || r != 1 || w != 1 {
		t.Errorf("first retask: %d stop, %d rm, %d wake calls, want 2, 1 and 1 (the worker's stop, the copy's stop and rm, one wake)", s, r, w)
	}

	// Claude Code records a stopped job as state stopped, tempo idle
	// (measured on 2.1.335); the stub leaves the job state alone, so the
	// test writes it as Claude Code would have.
	rf.setJobFields(t, map[string]any{"state": "stopped", "tempo": "idle"})
	if err := rf.stub.ClearKnob("ALWAYS_COPY"); err != nil {
		t.Fatal(err)
	}
	pending, err := sources.ReadPendingCalls(transcript)
	if err != nil || len(pending) != 1 || pending[0].ID != "toolu_cut" {
		t.Fatalf("the worker's transcript ends on %+v (%v), want the cut call", pending, err)
	}

	stdout, stderr, err := rf.run(t, resumeTestInstance, "SECOND")
	if err != nil {
		t.Fatalf("second retask: %v\nstderr:\n%s", err, stderr)
	}
	if !strings.Contains(stdout, "Retasked session "+resumeTestSessionID) {
		t.Errorf("second retask stdout:\n%s", stdout)
	}
	wakes := wakeCalls(rf.stubCalls(t))
	if got, want := wakes[len(wakes)-1], []string{"--bg", "--resume", resumeTestSessionID, "--", "SECOND"}; !slices.Equal(got, want) {
		t.Errorf("second wake argv %q, want %q", got, want)
	}
	if sid, err := rf.stub.SessionID(retaskTestShort); err != nil || sid != resumeTestSessionID {
		t.Errorf("short id %s names %q (%v) after the wake, want %s", retaskTestShort, sid, err, resumeTestSessionID)
	}
	if got := rf.transcriptPrompts(t, resumeTestSessionID); !slices.Contains(got, "SECOND") {
		t.Errorf("the worker's transcript prompts %q, want SECOND among them", got)
	}
	if _, err := os.Stat(rf.stopNoteFile(resumeTestSessionID)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("stop note after the confirmed wake: %v, want it removed", err)
	}
}

// TestRetaskWritesTheStopNoteUnderTheLockBeforeTheStop: retask writes the
// stop note after its guard passed, while it holds the instance lock, and
// before claude stop runs.
func TestRetaskWritesTheStopNoteUnderTheLockBeforeTheStop(t *testing.T) {
	rf := newRetaskFixture(t, liveBusyWorker)
	rf.writeTranscriptLines(t, tUserPrompt("first task"), tToolUse(guardModel, "toolu_cut", "Bash"))

	held := false
	innerLock := tryInstanceLockFunc
	innerStop := stopSessionFunc
	t.Cleanup(func() { tryInstanceLockFunc, stopSessionFunc = innerLock, innerStop })
	tryInstanceLockFunc = func(instancePath, holder string) (func(), error) {
		release, err := innerLock(instancePath, holder)
		if err != nil {
			return nil, err
		}
		held = true
		return func() {
			held = false
			if release != nil {
				release()
			}
		}, nil
	}
	var atStop []string
	stopSessionFunc = func(ctx context.Context, short string) error {
		note, err := workspace.ReadStopNote(rf.root, resumeTestSessionID)
		switch {
		case err != nil:
			atStop = append(atStop, "no note: "+err.Error())
		case !held:
			atStop = append(atStop, "lock not held")
		default:
			atStop = append(atStop, strings.Join(note.PendingCallIDs, ",")+"/"+note.PriorClass)
		}
		return innerStop(ctx, short)
	}

	if _, stderr, code, err := runRetaskCommandLine(t, []string{"--" + retaskInterruptFlag, resumeTestInstance, retaskTestPrompt}); err != nil || code != 0 {
		t.Fatalf("retask --interrupt: exit %d, %v\nstderr:\n%s", code, err, stderr)
	}
	if !slices.Equal(atStop, []string{"toolu_cut/" + stopPriorBusy}) {
		t.Errorf("at claude stop: %q, want one stop with the note naming toolu_cut, prior busy, under the lock", atStop)
	}
}

// TestRetaskRefusesWhenTheStopNoteCantBeWritten: with no note, a later retask
// couldn't tell niwa's stop from a person's prompt, so retask stops nothing.
func TestRetaskRefusesWhenTheStopNoteCantBeWritten(t *testing.T) {
	rf := newRetaskFixture(t, liveBusyWorker)
	saved := writeStopNoteFunc
	t.Cleanup(func() { writeStopNoteFunc = saved })
	writeStopNoteFunc = func(string, workspace.StopNote) error { return errors.New("disk full") }

	_, _, _, err := runRetaskCommandLine(t, []string{"--" + retaskInterruptFlag, resumeTestInstance, retaskTestPrompt})
	msg := assertRefusal(t, err, resumeTestInstance, retaskStateUnknown)
	if !strings.Contains(msg, "stop note") || !strings.Contains(msg, "disk full") {
		t.Errorf("refusal doesn't name the stop note's failure: %s", msg)
	}
	rf.assertNoAction(t)
}

// TestRetaskIdleWorkerNoteNamesNoCall: an idle worker's stop note names no
// call and records it idle, and the confirmed wake removes it.
func TestRetaskIdleWorkerNoteNamesNoCall(t *testing.T) {
	rf := newRetaskFixture(t, nil)
	rf.writeTranscriptLines(t, tUserPrompt("first task"), tAssistantEnd(guardModel))
	var seen *workspace.StopNote
	inner := stopSessionFunc
	t.Cleanup(func() { stopSessionFunc = inner })
	stopSessionFunc = func(ctx context.Context, short string) error {
		if n, err := workspace.ReadStopNote(rf.root, resumeTestSessionID); err == nil {
			seen = &n
		}
		return inner(ctx, short)
	}
	if _, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err != nil {
		t.Fatalf("retask: %v\n%s", err, stderr)
	}
	if seen == nil || len(seen.PendingCallIDs) != 0 || seen.PriorClass != stopPriorIdle {
		t.Errorf("note at the stop = %+v, want no call and prior class idle", seen)
	}
	if _, err := os.Stat(rf.stopNoteFile(resumeTestSessionID)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("stop note after the confirmed wake: %v, want it removed", err)
	}
}

// TestRetaskTranscriptUnreadableRefuses: a transcript the guard can't read
// can't show that no person is being asked.
func TestRetaskTranscriptUnreadableRefuses(t *testing.T) {
	rf := newRetaskFixture(t, stoppedWorker)
	saved := readPendingCallsFunc
	t.Cleanup(func() { readPendingCallsFunc = saved })
	readPendingCallsFunc = func(string) ([]sources.PendingCall, error) { return nil, errors.New("not a regular file") }
	_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
	msg := assertRefusal(t, err, resumeTestInstance, retaskAwaitingInput)
	if !strings.Contains(msg, "can't be read") {
		t.Errorf("refusal: %s", msg)
	}
	rf.assertNoAction(t)
}

// TestRetaskNoteNamesOnlyCallsTheGuardSaw: a call the worker makes after the
// guard read its transcript and before the stop note is written was never
// judged, so the note leaves it out and a later retask refuses it.
func TestRetaskNoteNamesOnlyCallsTheGuardSaw(t *testing.T) {
	rf := newRetaskFixture(t, liveBusyWorker)
	rf.writeTranscriptLines(t, tUserPrompt("first task"), tReplyCall("msg_1", "toolu_cut", "Bash", map[string]any{}))
	transcript := sessionattach.TranscriptPath(rf.home, rf.instancePath(), resumeTestSessionID)

	// The options check runs after the guard and before the note: the
	// worker's reply gains a second call there.
	innerOpts := readSavedOptionsFunc
	innerStop := stopSessionFunc
	t.Cleanup(func() { readSavedOptionsFunc, stopSessionFunc = innerOpts, innerStop })
	appended := false
	readSavedOptionsFunc = func(jobsDir, sid string) ([]string, error) {
		if !appended {
			appended = true
			rf.writeTranscriptLines(t, tUserPrompt("first task"),
				tReplyCall("msg_1", "toolu_cut", "Bash", map[string]any{}),
				tReplyCall("msg_1", "toolu_new", "Bash", map[string]any{}))
		}
		return innerOpts(jobsDir, sid)
	}
	var atStop *workspace.StopNote
	stopSessionFunc = func(ctx context.Context, short string) error {
		if atStop == nil {
			if n, err := workspace.ReadStopNote(rf.root, resumeTestSessionID); err == nil {
				atStop = &n
			}
		}
		return innerStop(ctx, short)
	}

	_, _, _, _ = runRetaskCommandLine(t, []string{"--" + retaskInterruptFlag, resumeTestInstance, retaskTestPrompt})
	if !appended {
		t.Fatal("the options check never ran, so the test added no call between the guard and the note")
	}
	if atStop == nil || !slices.Equal(atStop.PendingCallIDs, []string{"toolu_cut"}) {
		t.Errorf("note at the stop = %+v, want only toolu_cut, the call the guard saw (transcript %s)", atStop, transcript)
	}
}

// stopNoteJSON decodes a note file for a test.
func stopNoteJSON(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// TestStopWritesTheStopNoteBeforeTheStop: niwa stop writes the note, with the
// transcript's unanswered calls and the prior class, under the lock and
// before claude stop, in every activity it stops.
func TestStopWritesTheStopNoteBeforeTheStop(t *testing.T) {
	cases := []struct {
		name   string
		fields string
		prior  string
		lines  []string
		calls  []string
	}{
		{"busy mid-call", stopJobBusy, stopPriorBusy, []string{tUserPrompt("go"), tToolUse(guardModel, "toolu_b", "Bash")}, []string{"toolu_b"}},
		{"idle", stopJobIdle, stopPriorIdle, []string{tUserPrompt("go"), tAssistantEnd(guardModel)}, []string{}},
		{"awaiting input", stopJobAwaiting, stopPriorAwaitingInput, []string{tUserPrompt("go"), tToolUse(guardModel, "toolu_w", "Write")}, []string{"toolu_w"}},
		{"attached", stopJobAttached, stopPriorAttached, nil, []string{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newStopFixture(t)
			tgtSeed(t, f.root, tgtAlpha)
			f.job(t, tgtAlpha.sessionID, stopJob(tgtAlpha.sessionID, tc.fields))
			f.before = []claudeSessionRow{stopLiveRow(tgtAlpha)}
			f.after = []claudeSessionRow{stopDoneRow(tgtAlpha)}
			inst := filepath.Join(f.root, tgtAlpha.instanceName)
			if tc.lines != nil {
				p := sessionattach.TranscriptPath(userHomeDir(), inst, tgtAlpha.sessionID)
				if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(strings.Join(tc.lines, "\n")+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			held := false
			fakeLock := tryInstanceLockFunc
			tryInstanceLockFunc = func(path, holder string) (func(), error) {
				rel, err := fakeLock(path, holder)
				if err != nil {
					return nil, err
				}
				held = true
				return func() { held = false; rel() }, nil
			}
			fakeStop := stopSessionFunc
			var atStop *workspace.StopNote
			stopSessionFunc = func(ctx context.Context, short string) error {
				if n, err := workspace.ReadStopNote(f.root, tgtAlpha.sessionID); err == nil && held {
					atStop = &n
				}
				return fakeStop(ctx, short)
			}
			if _, err := f.run(t, tgtAlpha.instanceName); err != nil {
				t.Fatalf("stop: %v", err)
			}
			if atStop == nil {
				t.Fatal("no stop note was there, under the lock, when claude stop ran")
			}
			if !slices.Equal(atStop.PendingCallIDs, tc.calls) || atStop.PriorClass != tc.prior {
				t.Errorf("note = %+v, want calls %q and prior class %s", atStop, tc.calls, tc.prior)
			}
			file := filepath.Join(workspace.StopNoteDir(f.root), tgtAlpha.sessionID+".json")
			if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0o600 {
				t.Errorf("note file mode: %v %v, want 0600", info, err)
			}
			if info, err := os.Stat(workspace.StopNoteDir(f.root)); err != nil || info.Mode().Perm() != 0o700 {
				t.Errorf("note directory mode: %v %v, want 0700", info, err)
			}
			if m := stopNoteJSON(t, file); m["schema"] != workspace.StopNoteSchema || m["session_id"] != tgtAlpha.sessionID {
				t.Errorf("note document %v", m)
			}
		})
	}
}

// TestStopRefusesWhenTheStopNoteCantBeWritten: niwa stop doesn't stop a
// session it can't write the note for.
func TestStopRefusesWhenTheStopNoteCantBeWritten(t *testing.T) {
	f := newStopFixture(t)
	tgtSeed(t, f.root, tgtAlpha)
	f.job(t, tgtAlpha.sessionID, stopJob(tgtAlpha.sessionID, stopJobBusy))
	f.before = []claudeSessionRow{stopLiveRow(tgtAlpha)}
	saved := writeStopNoteFunc
	t.Cleanup(func() { writeStopNoteFunc = saved })
	writeStopNoteFunc = func(string, workspace.StopNote) error { return errors.New("disk full") }
	_, err := f.run(t, tgtAlpha.instanceName)
	if err == nil || !strings.Contains(err.Error(), "stop note") {
		t.Fatalf("stop: %v, want a refusal naming the stop note", err)
	}
	if len(f.stops) != 0 {
		t.Errorf("claude stop ran for %v, want none", f.stops)
	}
}

// TestRetaskGuardsAgainAfterTheStop: a live worker can raise a person prompt
// between the guard's read and the stop, and the stop cuts it and clears the
// job state's signals. Retask runs the guard again once the stop settles, so
// a call the first read didn't see, or a koto question opened since, refuses
// awaiting-input and leaves the worker stopped instead of waking it. A busy
// worker under --interrupt and an idle one are covered.
func TestRetaskGuardsAgainAfterTheStop(t *testing.T) {
	type start struct {
		name   string
		mod    func(*retaskFixture, *retaskSetup)
		flags  []string
		lines  []string // the transcript the first guard reads
		before []string // the reply the late call joins, at the stop
	}
	prompt := tUserPrompt("first task")
	seen := tReplyCall("msg_1", "toolu_seen", "Bash", map[string]any{})
	starts := []start{
		{"live idle", nil, nil, []string{prompt, tAssistantEnd(guardModel)}, []string{prompt}},
		{"live busy under --interrupt", liveBusyWorker, []string{"--" + retaskInterruptFlag}, []string{prompt, seen}, []string{prompt, seen}},
	}
	type late struct {
		name string
		call string // a call the worker makes before the stop lands; "" for none
		koto bool   // a person question koto opens before the stop lands
		want string
	}
	lates := []late{
		{"an AskUserQuestion call", "AskUserQuestion", false, "unanswered AskUserQuestion call"},
		{"a call that may be a permission prompt", "Write", false, "no stop of niwa's names"},
		{"a koto question for a person", "", true, "open question(s) addressed to a person"},
	}
	for _, st := range starts {
		for _, lt := range lates {
			t.Run(st.name+"/"+lt.name, func(t *testing.T) {
				rf := newRetaskFixture(t, st.mod)
				rf.writeTranscriptLines(t, st.lines...)
				savedStop, savedQ := stopSessionFunc, personQuestionsFunc
				t.Cleanup(func() { stopSessionFunc, personQuestionsFunc = savedStop, savedQ })
				stopped := false
				stopSessionFunc = func(ctx context.Context, short string) error {
					if lt.call != "" {
						rf.writeTranscriptLines(t, append(slices.Clone(st.before), tReplyCall("msg_1", "toolu_late", lt.call, map[string]any{}))...)
					}
					stopped = true
					return savedStop(ctx, short)
				}
				reads := 0
				personQuestionsFunc = func(context.Context, string, string) (personQuestions, error) {
					reads++
					if lt.koto && stopped {
						return personQuestions{Open: 1, Positions: 1}, nil
					}
					return personQuestions{}, nil
				}
				args := append(slices.Clone(st.flags), resumeTestInstance, retaskTestPrompt)
				_, _, _, err := runRetaskCommandLine(t, args)
				msg := assertRefusal(t, err, resumeTestInstance, retaskAwaitingInput)
				for _, w := range []string{lt.want, "left stopped", "claude attach " + retaskTestShort} {
					if !strings.Contains(msg, w) {
						t.Errorf("refusal lacks %q: %s", w, msg)
					}
				}
				// A late call refuses on the transcript, before koto is read
				// again; a koto question needs the second read to be seen.
				if want := map[bool]int{true: 2, false: 1}[lt.koto]; reads != want {
					t.Errorf("koto was read %d times, want %d", reads, want)
				}
				if stops, rms, wakes := actionCount(rf.stubCalls(t)); stops != 1 || rms != 0 || wakes != 0 {
					t.Errorf("stub log holds %d stop, %d rm and %d wake calls, want one stop and nothing else", stops, rms, wakes)
				}
				// The note still names only what the first guard saw, so a
				// later retask refuses the late call too.
				note, nerr := workspace.ReadStopNote(rf.root, resumeTestSessionID)
				if nerr != nil {
					t.Fatalf("no stop note after the stop: %v", nerr)
				}
				if slices.Contains(note.PendingCallIDs, "toolu_late") {
					t.Errorf("the note names toolu_late, a call the first guard never saw: %+v", note)
				}
			})
		}
	}
}
