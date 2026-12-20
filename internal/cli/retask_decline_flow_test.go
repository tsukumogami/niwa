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
	"time"

	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/observe/sources"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The retask flow's decline tests: a worker waiting on a person is stopped
// and woken, never refused, and its task names what was declined.

// wakeTask is the task of the last wake the stub saw: the resume's one
// argument after "--".
func wakeTask(t *testing.T, rf *retaskFixture) string {
	t.Helper()
	wakes := wakeCalls(rf.stubCalls(t))
	if len(wakes) == 0 {
		t.Fatal("the stub saw no wake")
	}
	got := wakes[len(wakes)-1]
	if len(got) != 5 || !slices.Equal(got[:4], []string{"--bg", "--resume", resumeTestSessionID, "--"}) {
		t.Fatalf("wake argv %q, want the resume with exactly one task", got)
	}
	return got[4]
}

// blockHas says whether task's block lists a call of tool under heading.
func blockHas(task, heading, tool string) bool {
	return strings.Contains(task, heading+"\n"+declineFence+"\n") && strings.Contains(task, ". "+tool)
}

func TestRetask_DeclinesPermissionPrompt(t *testing.T) {
	cut := []string{tUserPrompt("first task"), tToolUse(guardModel, "toolu_cut", "Bash")}
	live := func(*retaskFixture, *retaskSetup) {}
	cases := []struct {
		name  string
		mod   func(*retaskFixture, *retaskSetup)
		lines []string
		// note, when set, is written before the run; rawNote is written as
		// the session's note file as it stands.
		note    *workspace.StopNote
		rawNote string
		job     map[string]any
		// heading and tool say the block's one call; both empty says no
		// block, and lost says the fallback line.
		heading, tool string
		lost          bool
	}{
		{name: "AskUserQuestion with no result", lines: []string{tUserPrompt("first task"), tToolUse(guardModel, "toolu_q", "AskUserQuestion")},
			heading: declineWaitingHeading, tool: "AskUserQuestion"},
		{name: "AskUserQuestion with only the interrupted marker",
			lines:   []string{tUserPrompt("first task"), tToolUse(guardModel, "toolu_q", "AskUserQuestion"), tInterrupted("toolu_q"), tSynthetic()},
			heading: declineWaitingHeading, tool: "AskUserQuestion"},
		{name: "AskUserQuestion a stop note names", lines: []string{tUserPrompt("first task"), tToolUse(guardModel, "toolu_q", "AskUserQuestion")},
			note:    &workspace.StopNote{SessionID: resumeTestSessionID, PendingCallIDs: []string{"toolu_q"}, PriorClass: stopPriorBusy},
			heading: declineWaitingHeading, tool: "AskUserQuestion"},
		{name: "ExitPlanMode with no result", lines: []string{tUserPrompt("first task"), tToolUse(guardModel, "toolu_p", "ExitPlanMode")},
			heading: declineWaitingHeading, tool: "ExitPlanMode"},
		{name: "another unanswered call no stop note names", lines: cut, heading: declineCutHeading, tool: "Bash"},
		{name: "a parallel call behind an answered sibling",
			lines: []string{tUserPrompt("first task"),
				tReplyCall("msg_1", "toolu_perm", "Bash", map[string]any{}),
				tReplyCall("msg_1", "toolu_read", "Read", map[string]any{}),
				tToolResult("toolu_read", "ok")},
			note:    &workspace.StopNote{SessionID: resumeTestSessionID, PendingCallIDs: []string{"toolu_read"}, PriorClass: stopPriorBusy},
			heading: declineCutHeading, tool: "Bash"},
		{name: "a last line longer than the part of the transcript read",
			lines: []string{tUserPrompt("first task"),
				tReplyCall("msg_1", "toolu_big", "Write", map[string]any{"content": strings.Repeat("x", sources.PendingMaxBytes+1024)})},
			lost: true},
		{name: "a stop note for another call id", lines: cut,
			note:    &workspace.StopNote{SessionID: resumeTestSessionID, PendingCallIDs: []string{"toolu_other"}, PriorClass: stopPriorAwaitingInput},
			heading: declineCutHeading, tool: "Bash"},
		{name: "a stop note for another session", lines: cut,
			note:    &workspace.StopNote{SessionID: retaskTestOtherSID, PendingCallIDs: []string{"toolu_cut"}, PriorClass: stopPriorAwaitingInput},
			heading: declineCutHeading, tool: "Bash"},
		{name: "a stop note whose prior class is awaiting-input", lines: cut,
			note:    &workspace.StopNote{SessionID: resumeTestSessionID, PendingCallIDs: []string{"toolu_cut"}, PriorClass: stopPriorAwaitingInput},
			heading: declineWaitingHeading, tool: "Bash"},
		{name: "a stop note whose prior class is attached", lines: cut,
			note:    &workspace.StopNote{SessionID: resumeTestSessionID, PendingCallIDs: []string{"toolu_cut"}, PriorClass: stopPriorAttached},
			heading: declineWaitingHeading, tool: "Bash"},
		{name: "a stop note whose prior class is busy", lines: cut,
			note:    &workspace.StopNote{SessionID: resumeTestSessionID, PendingCallIDs: []string{"toolu_cut"}, PriorClass: stopPriorBusy},
			heading: declineCutHeading, tool: "Bash"},
		{name: "an end_turn whose stop note's prior class is awaiting-input",
			lines: []string{tUserPrompt("first task"), tAssistantEnd(guardModel)},
			note:  &workspace.StopNote{SessionID: resumeTestSessionID, PendingCallIDs: []string{}, PriorClass: stopPriorAwaitingInput}},
		{name: "an end_turn whose stop note can't be read",
			lines:   []string{tUserPrompt("first task"), tAssistantEnd(guardModel)},
			rawNote: `{"schema":"niwa.stop-note/v1","session_id":`},
		{name: "a stopped job state that still holds needs", job: map[string]any{"needs": "approve Bash: rm -rf build"}},
		{name: "a stopped job state that still holds a block", job: map[string]any{"block": map[string]any{"kind": "permission"}}},
		{name: "a live job state with needs", mod: live, job: map[string]any{"needs": "an answer"}},
		{name: "a live job state that reads blocked", mod: live, job: map[string]any{"state": "blocked", "tempo": "blocked"}},
		{name: "a live row whose status is waiting",
			mod: func(_ *retaskFixture, s *retaskSetup) {
				s.Session.Status, s.Session.State, s.Session.Tempo = "waiting", "working", "blocked"
			}},
		{name: "a live waiting row with one open call", lines: cut, heading: declineWaitingHeading, tool: "Bash",
			mod: func(_ *retaskFixture, s *retaskSetup) {
				s.Session.Status, s.Session.State, s.Session.Tempo = "waiting", "working", "blocked"
			}},
		{name: "a live job state with needs and one open call", mod: live, lines: cut, job: map[string]any{"needs": "approve Bash"},
			heading: declineWaitingHeading, tool: "Bash"},
		{name: "a live worker whose transcript ends on AskUserQuestion", mod: live,
			lines:   []string{tUserPrompt("first task"), tToolUse(guardModel, "toolu_q", "AskUserQuestion")},
			heading: declineWaitingHeading, tool: "AskUserQuestion"},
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
			stdout, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
			if err != nil {
				t.Fatalf("retask refused: %v\nstderr:\n%s", err, stderr)
			}
			stops, rms, wakes := actionCount(rf.stubCalls(t))
			wantStops := 0
			if tc.mod != nil {
				wantStops = 1
			}
			if stops != wantStops || rms != 0 || wakes != 1 {
				t.Errorf("stub log holds %d stop, %d rm and %d wake calls, want %d, 0 and 1", stops, rms, wakes, wantStops)
			}
			task := wakeTask(t, rf)
			switch {
			case tc.tool != "":
				if !strings.HasSuffix(task, "\n\n"+retaskTestPrompt) || !blockHas(task, tc.heading, tc.tool) {
					t.Errorf("task lacks the %q block for %s:\n%s", tc.heading, tc.tool, task)
				}
				other := declineCutHeading
				if tc.heading == declineCutHeading {
					other = declineWaitingHeading
				}
				if strings.Contains(task, other) {
					t.Errorf("task holds the other heading %q:\n%s", other, task)
				}
				if !strings.Contains(stdout, "declined 1 call(s)") {
					t.Errorf("stdout doesn't say a call was declined:\n%s", stdout)
				}
			case tc.lost:
				if !strings.Contains(task, declineNamesLost) || !strings.HasSuffix(task, "\n\n"+retaskTestPrompt) {
					t.Errorf("task lacks the fallback line:\n%s", task)
				}
			default:
				if task != retaskTestPrompt {
					t.Errorf("task = %q, want the prompt byte for byte", task)
				}
				if strings.Contains(stdout, "declined") {
					t.Errorf("stdout reports a decline:\n%s", stdout)
				}
			}
		})
	}
}

func TestRetask_BusyStillNeedsInterrupt(t *testing.T) {
	rf := newRetaskFixture(t, liveBusyWorker)
	rf.writeTranscriptLines(t, tUserPrompt("first task"), tToolUse(guardModel, "toolu_run", "Bash"))
	_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
	assertRefusal(t, err, resumeTestInstance, retaskBusy)
	rf.assertNoAction(t)
	rf.assertStoresUnchanged(t)

	t.Run("with --interrupt the busy worker is stopped and woken", func(t *testing.T) {
		_, stderr, code, err := runRetaskCommandLine(t, []string{"--" + retaskInterruptFlag, resumeTestInstance, retaskTestPrompt})
		if err != nil || code != 0 {
			t.Fatalf("retask --interrupt: exit %d, %v\n%s", code, err, stderr)
		}
		if s, _, w := actionCount(rf.stubCalls(t)); s != 1 || w != 1 {
			t.Errorf("%d stop and %d wake calls, want 1 and 1", s, w)
		}
		if task := wakeTask(t, rf); !blockHas(task, declineCutHeading, "Bash") {
			t.Errorf("the running call isn't declined as cut:\n%s", task)
		}
	})
}

// fakeKoto puts a koto on PATH that records every run and prints nothing.
// Retask no longer reads koto, so the marker must stay absent.
func fakeKoto(t *testing.T) (marker string) {
	t.Helper()
	dir := t.TempDir()
	marker = filepath.Join(dir, "koto-ran")
	script := "#!/bin/sh\necho \"$@\" >> '" + marker + "'\nexit 0\n"
	if err := os.WriteFile(filepath.Join(dir, "koto"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return marker
}

func TestRetask_AppliesToOpenKotoQuestion(t *testing.T) {
	marker := fakeKoto(t)

	t.Run("an idle worker is woken as if no question were open", func(t *testing.T) {
		rf := newRetaskFixture(t, nil)
		rf.writeTranscriptLines(t, tUserPrompt("first task"), tAssistantEnd(guardModel))
		if _, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err != nil {
			t.Fatalf("retask: %v\n%s", err, stderr)
		}
		if task := wakeTask(t, rf); task != retaskTestPrompt {
			t.Errorf("task = %q, want the prompt byte for byte", task)
		}
	})
	t.Run("a busy worker still needs --interrupt", func(t *testing.T) {
		rf := newRetaskFixture(t, liveBusyWorker)
		rf.writeTranscriptLines(t, tUserPrompt("first task"), tToolUse(guardModel, "toolu_run", "Bash"))
		_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
		assertRefusal(t, err, resumeTestInstance, retaskBusy)
		rf.assertNoAction(t)
	})
	if _, err := os.Stat(marker); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("koto was run by retask (%v), want it never read", err)
	}
}

func TestRetask_AppliesToOpenAskUserQuestion(t *testing.T) {
	// A live worker whose job state still reads idle or busy, with an open
	// AskUserQuestion, counts as waiting: no --interrupt, one stop, one wake.
	for _, tc := range []struct {
		name string
		mod  func(*retaskFixture, *retaskSetup)
	}{
		{"live idle", nil},
		{"live busy", liveBusyWorker},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rf := newRetaskFixture(t, tc.mod)
			rf.writeTranscriptLines(t, tUserPrompt("first task"),
				tReplyCall("msg_1", "toolu_q", "AskUserQuestion", map[string]any{"questions": []any{map[string]any{"question": "Which?"}}}))
			var note *workspace.StopNote
			inner := stopSessionFunc
			t.Cleanup(func() { stopSessionFunc = inner })
			stopSessionFunc = func(ctx context.Context, short string) error {
				if n, err := workspace.ReadStopNote(rf.root, resumeTestSessionID); err == nil {
					note = &n
				}
				return inner(ctx, short)
			}
			stdout, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
			if err != nil {
				t.Fatalf("retask: %v\n%s", err, stderr)
			}
			if s, r, w := actionCount(rf.stubCalls(t)); s != 1 || r != 0 || w != 1 {
				t.Errorf("%d stop, %d rm and %d wake calls, want 1, 0 and 1", s, r, w)
			}
			task := wakeTask(t, rf)
			if !blockHas(task, declineWaitingHeading, "AskUserQuestion") || !strings.Contains(task, `"question":"Which?"`) {
				t.Errorf("the question isn't declined as waiting, input included:\n%s", task)
			}
			if note == nil || note.PriorClass != stopPriorAwaitingInput || !slices.Equal(note.PendingCallIDs, []string{"toolu_q"}) {
				t.Errorf("stop note = %+v, want prior awaiting-input naming toolu_q", note)
			}
			if strings.Contains(stdout, "Which?") {
				t.Errorf("stdout quotes the input:\n%s", stdout)
			}
		})
	}
}

func TestRetask_StopNoteForWaitingSession(t *testing.T) {
	setup := func(t *testing.T) (*retaskFixture, **workspace.StopNote) {
		rf := newRetaskFixture(t, func(*retaskFixture, *retaskSetup) {})
		rf.writeTranscriptLines(t, tUserPrompt("first task"), tToolUse(guardModel, "toolu_cut", "Bash"))
		rf.setJobFields(t, map[string]any{"needs": "approve Bash"})
		var note *workspace.StopNote
		inner := stopSessionFunc
		t.Cleanup(func() { stopSessionFunc = inner })
		stopSessionFunc = func(ctx context.Context, short string) error {
			if n, err := workspace.ReadStopNote(rf.root, resumeTestSessionID); err == nil {
				note = &n
			}
			return inner(ctx, short)
		}
		return rf, &note
	}

	t.Run("written with prior awaiting-input and removed by a delivered wake", func(t *testing.T) {
		rf, note := setup(t)
		if _, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err != nil {
			t.Fatalf("retask: %v\n%s", err, stderr)
		}
		if *note == nil || (*note).PriorClass != stopPriorAwaitingInput || !slices.Equal((*note).PendingCallIDs, []string{"toolu_cut"}) {
			t.Errorf("note at the stop = %+v, want prior awaiting-input naming toolu_cut", *note)
		}
		if _, err := os.Stat(rf.stopNoteFile(resumeTestSessionID)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("stop note after the delivered wake: %v, want it removed", err)
		}
	})
	t.Run("kept by a wake that fails", func(t *testing.T) {
		rf, _ := setup(t)
		setKnob(t, rf, "WAKE", "dead")
		if _, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err == nil {
			t.Fatal("retask succeeded with a dead wake")
		}
		if _, err := os.Stat(rf.stopNoteFile(resumeTestSessionID)); err != nil {
			t.Errorf("stop note after the failed wake: %v, want it kept", err)
		}
	})
}

func TestRetask_DeclinesPostStopCalls(t *testing.T) {
	type start struct {
		name   string
		mod    func(*retaskFixture, *retaskSetup)
		flags  []string
		lines  []string // the transcript the first read sees
		before []string // the reply the late call joins, at the stop
	}
	prompt := tUserPrompt("first task")
	seen := tReplyCall("msg_1", "toolu_seen", "Bash", map[string]any{})
	starts := []start{
		{"live idle", nil, nil, []string{prompt, tAssistantEnd(guardModel)}, []string{prompt}},
		{"live busy under --interrupt", liveBusyWorker, []string{"--" + retaskInterruptFlag}, []string{prompt, seen}, []string{prompt, seen}},
	}
	lates := []struct{ call, heading string }{
		{"AskUserQuestion", declineWaitingHeading},
		{"Write", declineCutHeading},
	}
	for _, st := range starts {
		for _, lt := range lates {
			t.Run(st.name+"/"+lt.call, func(t *testing.T) {
				rf := newRetaskFixture(t, st.mod)
				rf.writeTranscriptLines(t, st.lines...)
				inner := stopSessionFunc
				t.Cleanup(func() { stopSessionFunc = inner })
				var note *workspace.StopNote
				stopSessionFunc = func(ctx context.Context, short string) error {
					if n, err := workspace.ReadStopNote(rf.root, resumeTestSessionID); err == nil {
						note = &n
					}
					rf.writeTranscriptLines(t, append(slices.Clone(st.before), tReplyCall("msg_1", "toolu_late", lt.call, map[string]any{}))...)
					return inner(ctx, short)
				}
				args := append(slices.Clone(st.flags), resumeTestInstance, retaskTestPrompt)
				if _, stderr, code, err := runRetaskCommandLine(t, args); err != nil || code != 0 {
					t.Fatalf("retask: exit %d, %v\n%s", code, err, stderr)
				}
				if s, r, w := actionCount(rf.stubCalls(t)); s != 1 || r != 0 || w != 1 {
					t.Errorf("%d stop, %d rm and %d wake calls, want 1, 0 and 1", s, r, w)
				}
				task := wakeTask(t, rf)
				if !blockHas(task, lt.heading, lt.call) {
					t.Errorf("the late %s call isn't under %q:\n%s", lt.call, lt.heading, task)
				}
				if note != nil && slices.Contains(note.PendingCallIDs, "toolu_late") {
					t.Errorf("the note names toolu_late, a call the first read never saw: %+v", note)
				}
			})
		}
	}
}

func TestRetask_ReadFailuresWake(t *testing.T) {
	t.Run("an unreadable transcript wakes with the fallback line", func(t *testing.T) {
		rf := newRetaskFixture(t, stoppedWorker)
		saved := readPendingCallsFunc
		t.Cleanup(func() { readPendingCallsFunc = saved })
		readPendingCallsFunc = func(string) ([]sources.PendingCall, error) { return nil, errors.New("not a regular file") }
		stdout, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
		if err != nil {
			t.Fatalf("retask: %v\n%s", err, stderr)
		}
		task := wakeTask(t, rf)
		if !strings.Contains(task, declineNamesLost) || !strings.HasSuffix(task, "\n\n"+retaskTestPrompt) {
			t.Errorf("task lacks the fallback line:\n%s", task)
		}
		if !strings.Contains(stdout, "names lost") {
			t.Errorf("stdout doesn't say the names were lost:\n%s", stdout)
		}
	})
	t.Run("an unknown tail wakes with the fallback line", func(t *testing.T) {
		rf := newRetaskFixture(t, nil)
		saved := readPendingCallsFunc
		t.Cleanup(func() { readPendingCallsFunc = saved })
		readPendingCallsFunc = func(string) ([]sources.PendingCall, error) { return nil, sources.ErrPendingUnknown }
		if _, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err != nil {
			t.Fatalf("retask: %v\n%s", err, stderr)
		}
		if task := wakeTask(t, rf); !strings.Contains(task, declineNamesLost) {
			t.Errorf("task lacks the fallback line:\n%s", task)
		}
	})
	t.Run("a refusal after the stop says the calls couldn't be read", func(t *testing.T) {
		for _, unread := range []bool{true, false} {
			rf := newRetaskFixture(t, nil)
			setKnob(t, rf, "SETTLE_LISTINGS", "100000")
			shortenRetaskBounds(t, 60*time.Millisecond, 5*time.Second)
			saved := readPendingCallsFunc
			t.Cleanup(func() { readPendingCallsFunc = saved })
			readPendingCallsFunc = func(string) ([]sources.PendingCall, error) {
				if unread {
					return nil, sources.ErrPendingUnknown
				}
				return nil, nil
			}
			_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
			msg := assertRefusal(t, err, resumeTestInstance, retaskSettleTimeout)
			if got := strings.Contains(msg, callsUnreadNote); got != unread {
				t.Errorf("calls unreadable %v: the refusal says so = %v: %s", unread, got, msg)
			}
		}
	})
	t.Run("a hold set by the stop says the calls couldn't be read", func(t *testing.T) {
		rf := newRetaskFixture(t, nil)
		saved, savedStop := readPendingCallsFunc, stopSessionFunc
		t.Cleanup(func() { readPendingCallsFunc, stopSessionFunc = saved, savedStop })
		readPendingCallsFunc = func(string) ([]sources.PendingCall, error) { return nil, sources.ErrPendingUnknown }
		stopSessionFunc = func(ctx context.Context, short string) error {
			if _, err := workspace.WriteHold(rf.root, resumeTestSessionID, "waiting for the owner"); err != nil {
				t.Error(err)
			}
			return savedStop(ctx, short)
		}
		_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
		if msg := assertRefusal(t, err, resumeTestInstance, retaskHeldForPerson); !strings.Contains(msg, callsUnreadNote) {
			t.Errorf("the refusal doesn't say the calls couldn't be read: %s", msg)
		}
	})
	t.Run("an unreadable stop note drops the note's label", func(t *testing.T) {
		rf := newRetaskFixture(t, stoppedWorker)
		rf.writeTranscriptLines(t, tUserPrompt("first task"), tToolUse(guardModel, "toolu_cut", "Bash"))
		if err := os.MkdirAll(workspace.StopNoteDir(rf.root), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(rf.stopNoteFile(resumeTestSessionID), []byte(`{"schema":"niwa.stop-note/v1","pending_call_ids":["toolu_cut"],"prior_class":"awaiting-input"`), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err != nil {
			t.Fatalf("retask: %v\n%s", err, stderr)
		}
		if task := wakeTask(t, rf); !blockHas(task, declineCutHeading, "Bash") {
			t.Errorf("the call isn't declined as cut:\n%s", task)
		}
	})
	t.Run("a koto that fails is never asked", func(t *testing.T) {
		marker := fakeKoto(t)
		rf := newRetaskFixture(t, nil)
		rf.writeTranscriptLines(t, tUserPrompt("first task"), tAssistantEnd(guardModel))
		if _, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err != nil {
			t.Fatalf("retask: %v\n%s", err, stderr)
		}
		if _, err := os.Stat(marker); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("koto ran (%v)", err)
		}
		if task := wakeTask(t, rf); task != retaskTestPrompt {
			t.Errorf("task = %q, want the prompt byte for byte", task)
		}
	})
	t.Run("a missing transcript still refuses", func(t *testing.T) {
		rf := newRetaskFixture(t, stoppedWorker)
		if err := os.Remove(sessionattach.TranscriptPath(rf.home, rf.instancePath(), resumeTestSessionID)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
		_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
		assertRefusal(t, err, resumeTestInstance, retaskTranscriptGone)
		rf.assertNoAction(t)
	})
}

func TestRetask_PromptReserve(t *testing.T) {
	t.Run("a prompt over the bound is refused before the stop", func(t *testing.T) {
		rf := newRetaskFixture(t, nil)
		_, _, err := rf.run(t, resumeTestInstance, strings.Repeat("p", maxRetaskPromptBytes+1))
		if err == nil {
			t.Fatal("retask took a prompt over the bound")
		}
		rf.assertNoAction(t)
	})
	t.Run("the longest prompt still travels behind a full block", func(t *testing.T) {
		rf := newRetaskFixture(t, func(*retaskFixture, *retaskSetup) {})
		big := map[string]any{"command": strings.Repeat("x", 5000)}
		var lines []string
		lines = append(lines, tUserPrompt("first task"))
		for _, id := range []string{"a", "b", "c", "d", "e"} {
			lines = append(lines, tReplyCall("msg_1", "toolu_"+id, "Bash", big))
		}
		rf.writeTranscriptLines(t, lines...)
		prompt := strings.Repeat("p", maxRetaskPromptBytes)
		if _, stderr, err := rf.run(t, resumeTestInstance, prompt); err != nil {
			t.Fatalf("retask: %v\n%s", err, stderr)
		}
		task := wakeTask(t, rf)
		if len(task) > maxArgStringBytes || !strings.HasSuffix(task, prompt) {
			t.Errorf("task is %d bytes (bound %d) or lost its prompt suffix", len(task), maxArgStringBytes)
		}
		if block := len(task) - len(prompt); block > declineBlockCap {
			t.Errorf("the block takes %d bytes, over %d", block, declineBlockCap)
		}
	})
}

// retaskJSONDeclined decodes the declined list of a retask --json document.
func retaskJSONDeclined(t *testing.T, stdout string) (declined []map[string]string, namesLost bool) {
	t.Helper()
	var doc struct {
		Declined  []map[string]string `json:"declined"`
		NamesLost bool                `json:"names_lost"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("stdout isn't one JSON document: %v\n%s", err, stdout)
	}
	return doc.Declined, doc.NamesLost
}

func TestRetask_JSONDeclined(t *testing.T) {
	rf := newRetaskFixture(t, stoppedWorker)
	rf.writeTranscriptLines(t, tUserPrompt("first task"),
		tReplyCall("msg_1", "toolu_q", "AskUserQuestion", map[string]any{"secret": "do-not-print"}))
	stdout, stderr, code, err := runRetaskCommandLine(t, []string{"--json", resumeTestInstance, retaskTestPrompt})
	if err != nil || code != 0 {
		t.Fatalf("retask --json: exit %d, %v\n%s", code, err, stderr)
	}
	if strings.Contains(stdout, "do-not-print") {
		t.Errorf("the document carries a call's input:\n%s", stdout)
	}
	declined, lost := retaskJSONDeclined(t, stdout)
	if len(declined) != 1 || declined[0]["tool"] != "AskUserQuestion" || declined[0]["label"] != declineLabelWaiting || len(declined[0]) != 2 || lost {
		t.Errorf("declined = %v, names_lost = %v, want one waiting AskUserQuestion", declined, lost)
	}
}
