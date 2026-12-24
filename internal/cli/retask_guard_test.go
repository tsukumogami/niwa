package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/observe/sources"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The stop note's tests: the note niwa writes before it stops a worker
// itself, which retask reads as label evidence and never as a refusal.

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
	// The transcript still ends on the call the stop cut, which the wake
	// now declines: its task is the block, then SECOND.
	wakes := wakeCalls(rf.stubCalls(t))
	got := wakes[len(wakes)-1]
	if len(got) != 5 || !slices.Equal(got[:4], []string{"--bg", "--resume", resumeTestSessionID, "--"}) {
		t.Fatalf("second wake argv %q, want the resume with one task", got)
	}
	if task := got[4]; !strings.HasSuffix(task, "\n\nSECOND") || !strings.Contains(task, declineCutHeading+"\n"+declineFence+"\n1. Bash") {
		t.Errorf("second wake task:\n%s\nwant the cut-call block, then SECOND", task)
	}
	if sid, err := rf.stub.SessionID(retaskTestShort); err != nil || sid != resumeTestSessionID {
		t.Errorf("short id %s names %q (%v) after the wake, want %s", retaskTestShort, sid, err, resumeTestSessionID)
	}
	// The woken session's prompt is the decline block naming the cut call,
	// then the task, anchored at the end after "The task follows.".
	wokenWithBlock := slices.ContainsFunc(rf.transcriptPrompts(t, resumeTestSessionID), func(p string) bool {
		return strings.Contains(p, declineCutHeading+"\n"+declineFence+"\n1. Bash") &&
			strings.HasSuffix(p, "\nThe task follows.\n\nSECOND")
	})
	if got := rf.transcriptPrompts(t, resumeTestSessionID); !wokenWithBlock {
		t.Errorf("the worker's transcript prompts %q, want one that is the cut-call block, then SECOND", got)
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
	innerLock := instancelock.TryFunc
	innerStop := stopSessionFunc
	t.Cleanup(func() { instancelock.TryFunc, stopSessionFunc = innerLock, innerStop })
	instancelock.TryFunc = func(instancePath, holder string) (func(), error) {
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
			atStop = append(atStop, strings.Join(note.PendingCallIDs, ",")+"/"+note.PriorClass+"/"+note.By)
		}
		return innerStop(ctx, short)
	}

	if _, stderr, code, err := runRetaskCommandLine(t, []string{"--" + retaskInterruptFlag, resumeTestInstance, retaskTestPrompt}); err != nil || code != 0 {
		t.Fatalf("retask --interrupt: exit %d, %v\nstderr:\n%s", code, err, stderr)
	}
	if !slices.Equal(atStop, []string{"toolu_cut/" + stopPriorBusy + "/" + retaskCallerCLI}) {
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
			f.before = []removalpass.ClaudeSessionRow{stopLiveRow(tgtAlpha)}
			f.after = []removalpass.ClaudeSessionRow{stopDoneRow(tgtAlpha)}
			inst := filepath.Join(f.root, tgtAlpha.instanceName)
			if tc.lines != nil {
				p := sessionattach.TranscriptPath(enginebase.HomeDir(), inst, tgtAlpha.sessionID)
				if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(strings.Join(tc.lines, "\n")+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			held := false
			fakeLock := instancelock.TryFunc
			instancelock.TryFunc = func(path, holder string) (func(), error) {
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
			if !slices.Equal(atStop.PendingCallIDs, tc.calls) || atStop.PriorClass != tc.prior || atStop.By != workspace.StopNoteByNiwaStop {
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
	f.before = []removalpass.ClaudeSessionRow{stopLiveRow(tgtAlpha)}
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

// TestRetaskStopNoteNamesTheCallerKind: the note retask writes before its own
// stop names the caller kind, never niwa stop, so the wake pass doesn't read
// a retask's stop as a person's. The note is read at the stop: a delivered
// wake removes it.
func TestRetaskStopNoteNamesTheCallerKind(t *testing.T) {
	for _, c := range []retaskCaller{
		{Kind: retaskCallerCLI, Prompt: retaskTestPrompt},
		observeCaller(),
	} {
		t.Run(c.Kind, func(t *testing.T) {
			rf := newRetaskFixture(t, nil)
			inner := stopSessionFunc
			t.Cleanup(func() { stopSessionFunc = inner })
			var atStop []string
			stopSessionFunc = func(ctx context.Context, short string) error {
				n, err := workspace.ReadStopNote(rf.root, resumeTestSessionID)
				if err != nil {
					atStop = append(atStop, "no note: "+err.Error())
				} else {
					atStop = append(atStop, n.By+"/"+strconv.FormatBool(n.StoppedOnPurpose()))
				}
				return inner(ctx, short)
			}
			if _, err := retaskCore(context.Background(), observeView(t, rf), c); err != nil {
				t.Fatalf("core: %v", err)
			}
			if want := []string{c.Kind + "/false"}; !slices.Equal(atStop, want) {
				t.Errorf("note at the stop = %q, want %q", atStop, want)
			}
		})
	}
}
