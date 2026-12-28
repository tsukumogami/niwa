package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/observe/sources"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The tests of the observer's last look before a stop: what a session stands
// on may change between the pass that decides an act and the stop itself.

const (
	stubPID = 2000004242 // the pid the stub lists its sessions with

	statusAtPrompt   = `"status":"waiting","waitingFor":"permission prompt"`
	statusAtQuestion = `"status":"waiting","waitingFor":"input needed"`
	statusFirst      = `"statusUpdatedAt":1798387436192`
	statusNext       = `"statusUpdatedAt":1798387499731`
	statusAlone      = `"unwatched":true`

	// dialogText is in every call these tests write, and must turn up in
	// nothing an act gives back.
	dialogText = "text-of-a-call"
)

// standOn makes Claude Code's records say that m's session stands on the dialog
// req is for, with no terminal attached, and returns req with what a pass would
// have read about that dialog.
func (rf *retaskFixture) standOn(t *testing.T, m observe.Marker, req observe.UnstickRequest) observe.UnstickRequest {
	t.Helper()
	word, status := "permission prompt", statusAtPrompt
	if req.Class == observe.ClassQuestionDialog {
		word, status = "input needed", statusAtQuestion
	}
	rf.waitsOn(t, word)
	rf.setJobFields(t, map[string]any{"inFlight": map[string]any{"tasks": 0, "queued": 0, "kinds": []string{}}})
	rf.writeStatus(t, m.SessionID, status, statusFirst, statusAlone)
	rf.attachSearch(t, false, nil)
	req.PromptID = rf.promptID(m)
	if req.Class == observe.ClassQuestionDialog {
		req.PromptID = rf.questionID(m)
	}
	return req
}

// questionID is the identity a pass gives the question m's session stands on
// now.
func (rf *retaskFixture) questionID(m observe.Marker) string {
	return observe.ReadQuestion(rf.dialogSources(m, "input needed")).ID
}

// promptID is the identity a pass gives the prompt m's session stands on now.
func (rf *retaskFixture) promptID(m observe.Marker) string {
	return observe.ReadPrompt(rf.dialogSources(m, "permission prompt")).ID
}

// dialogSources is where a pass reads about the dialog m's session stands on,
// which the listing names word.
func (rf *retaskFixture) dialogSources(m observe.Marker, word string) observe.PromptSources {
	home := enginebase.HomeDir()
	return observe.PromptSources{
		WaitingFor: word, PID: stubPID, Session: m.SessionID, Recorded: m.Recorded(),
		Transcript: sessionattach.TranscriptPath(rf.home, rf.instancePath(), m.SessionID),
		JobsDir:    jobsDirFor(home), SessionsDir: statusRecordsDirFor(home),
	}
}

// waitsOn changes the word the listing gives for the dialog.
func (rf *retaskFixture) waitsOn(t *testing.T, word string) {
	t.Helper()
	if err := rf.stub.SetWaitingOn(retaskTestShort, word); err != nil {
		t.Fatal(err)
	}
}

// writeStatus writes Claude Code's status record of the worker's process.
func (rf *retaskFixture) writeStatus(t *testing.T, session string, fields ...string) {
	t.Helper()
	writeTestFile(t, statusFile(), fmt.Sprintf(`{"pid":%d,"sessionId":%q,%s}`, stubPID, session, strings.Join(fields, ",")))
}

func statusFile() string {
	return filepath.Join(statusRecordsDirFor(enginebase.HomeDir()), fmt.Sprintf("%d.json", stubPID))
}

// attachSearch is what the search for a `claude attach` process finds.
func (rf *retaskFixture) attachSearch(t *testing.T, found bool, err error) {
	t.Helper()
	prev := attachProcessFunc
	attachProcessFunc = func(string) (bool, error) { return found, err }
	t.Cleanup(func() { attachProcessFunc = prev })
}

// opens writes the worker's transcript with calls open, each as id and tool.
func (rf *retaskFixture) opens(t *testing.T, calls ...string) {
	t.Helper()
	lines := []string{tLine(map[string]any{"type": "user", "uuid": "turn-1", "message": map[string]any{"role": "user", "content": "first task"}})}
	if len(calls) > 0 {
		lines = append(lines, openCalls("turn-2", false, calls...))
	}
	rf.writeTranscriptLines(t, lines...)
}

// subagent writes the transcript of the worker's subagent with calls open.
func (rf *retaskFixture) subagent(t *testing.T, agent string, calls ...string) {
	t.Helper()
	dir := strings.TrimSuffix(sessionattach.TranscriptPath(rf.home, rf.instancePath(), resumeTestSessionID), ".jsonl")
	writeTestFile(t, filepath.Join(dir, "subagents", "agent-"+agent+".jsonl"),
		tLine(map[string]any{"type": "user", "isSidechain": true, "uuid": "s-0", "message": map[string]any{"content": "go"}})+"\n"+
			openCalls("s-"+agent, true, calls...)+"\n")
}

func openCalls(uuid string, sidechain bool, calls ...string) string {
	return openCallsAt(time.Now(), uuid, sidechain, calls...)
}

// openCallsAt is openCalls with the time the reply was written.
func openCallsAt(at time.Time, uuid string, sidechain bool, calls ...string) string {
	var blocks []any
	for _, c := range calls {
		id, name, _ := strings.Cut(c, " ")
		blocks = append(blocks, map[string]any{"type": "tool_use", "id": id, "name": name, "input": map[string]any{"command": dialogText}})
	}
	return tLine(map[string]any{"type": "assistant", "uuid": uuid, "isSidechain": sidechain, "timestamp": at.UTC().Format(time.RFC3339Nano),
		"message": map[string]any{"id": "msg-" + uuid, "model": guardModel, "stop_reason": "tool_use", "content": blocks}})
}

// agentsAtWork has the job state count ids as subagents at work.
func (rf *retaskFixture) agentsAtWork(t *testing.T, ids ...string) {
	t.Helper()
	var fan []any
	for _, id := range ids {
		fan = append(fan, map[string]any{"id": id, "kind": "agent", "startedAt": 1798387370092})
	}
	rf.setJobFields(t, map[string]any{"fan": fan, "inFlight": map[string]any{"tasks": len(ids), "queued": 0, "kinds": []string{"local_agent"}}})
}

// beforeTheListing runs change at the last check retask's core makes before it
// lists the sessions again and stops.
func beforeTheListing(t *testing.T, change func()) {
	t.Helper()
	prev := observePromptOwnerNow
	observePromptOwnerNow = func(observe.Marker) observe.PromptOwner {
		change()
		return observe.PromptOwnerNone
	}
	t.Cleanup(func() { observePromptOwnerNow = prev })
}

// dialogAct is a worker on the dialog req is for, whose open calls the
// transcript has, and the request of a pass that decided to act on it.
func dialogAct(t *testing.T, req observe.UnstickRequest, set func(*retaskFixture)) (*retaskFixture, observe.UnstickRequest) {
	t.Helper()
	rf := newRetaskFixture(t, permissionPrompt)
	withAuthority(t, rf, authority.Autonomous)
	withFacts(t, autoFacts)
	req.StillArmed = armedNow
	m := unstickMarker(rf)
	req = rf.standOn(t, m, req)
	set(rf)
	req.PromptID = rf.promptID(m)
	if req.Class == observe.ClassQuestionDialog {
		req.PromptID = rf.questionID(m)
	}
	if req.PromptID == "" {
		t.Fatal("the worker stands on no dialog niwa can tell")
	}
	return rf, req
}

// wantLeft acts and holds the act to a refusal with why that stopped and woke
// nothing and gave back nothing of a call.
func wantLeft(t *testing.T, rf *retaskFixture, req observe.UnstickRequest, why observe.DecisionReason) {
	t.Helper()
	res := observerUnstick(context.Background(), unstickMarker(rf), req)
	if res.Reason != string(why) || res.State != string(why) || res.Stopped || res.Sent {
		t.Errorf("result = %+v, want a refusal with %s and no stop", res, why)
	}
	rf.assertNoAction(t)
	if strings.Contains(fmt.Sprintf("%+v", res), dialogText) {
		t.Errorf("the result holds text of a call: %+v", res)
	}
}

func wantMoved(t *testing.T, rf *retaskFixture, req observe.UnstickRequest) {
	t.Helper()
	res := observerUnstick(context.Background(), unstickMarker(rf), req)
	if res.State != observe.OutcomeDelivered {
		t.Errorf("result = %+v, want delivered", res)
	}
	if stops, _, wakes := actionCount(rf.stubCalls(t)); stops != 1 || wakes != 1 {
		t.Errorf("%d stops and %d wakes, want one of each", stops, wakes)
	}
}

// TestAPromptThatChangedSinceThePassIsLeft changes one thing about a worker on
// a permission prompt between the pass and the stop. A case with no reason is
// the same prompt, which is still moved.
func TestAPromptThatChangedSinceThePassIsLeft(t *testing.T) {
	const own, next, asks = "toolu_1 Bash", "toolu_2 Write", "toolu_q AskUserQuestion"
	plain := func(t *testing.T, rf *retaskFixture) { rf.opens(t, own) }
	agent := func(t *testing.T, rf *retaskFixture) {
		rf.opens(t)
		rf.subagent(t, "a1", "toolu_s1 Bash")
		rf.agentsAtWork(t, "a1")
	}
	for _, tc := range []struct {
		name   string
		start  func(*testing.T, *retaskFixture)
		change func(*testing.T, *retaskFixture)
		want   observe.DecisionReason
	}{
		{"the same prompt", plain, func(*testing.T, *retaskFixture) {}, ""},
		{"the same prompt of a subagent", agent, func(*testing.T, *retaskFixture) {}, ""},

		// The account question: the command was approved, and the session asks
		// a person something now.
		{"a question now, and listed as one", plain, func(t *testing.T, rf *retaskFixture) {
			rf.opens(t, asks)
			rf.waitsOn(t, "input needed")
		}, observe.WhyDialogChanged},
		{"listed as a question with no call open", plain, func(t *testing.T, rf *retaskFixture) {
			rf.opens(t)
			rf.waitsOn(t, "input needed")
		}, observe.WhyDialogChanged},
		{"listed as a question over the call that was open", plain, func(t *testing.T, rf *retaskFixture) { rf.waitsOn(t, "dialog open") }, observe.WhyDialogChanged},
		{"a question now, still listed as a prompt", plain, func(t *testing.T, rf *retaskFixture) { rf.opens(t, asks) }, observe.WhyQuestionOpen},
		{"a question beside the call that was open", plain, func(t *testing.T, rf *retaskFixture) { rf.opens(t, own, asks) }, observe.WhyQuestionOpen},
		{"a question in the job state", plain, func(t *testing.T, rf *retaskFixture) {
			rf.setJobFields(t, map[string]any{"needsAsk": map[string]any{"q": dialogText}})
		}, observe.WhyQuestionRecorded},
		{"a block record in the job state", plain, func(t *testing.T, rf *retaskFixture) {
			rf.setJobFields(t, map[string]any{"block": map[string]any{"kind": dialogText}})
		}, observe.WhyQuestionRecorded},

		{"another call's prompt", plain, func(t *testing.T, rf *retaskFixture) { rf.opens(t, next) }, observe.WhyDialogChanged},
		{"the first of two approved, at the second now", func(t *testing.T, rf *retaskFixture) { rf.opens(t, own, next) },
			func(t *testing.T, rf *retaskFixture) { rf.opens(t, next) }, observe.WhyDialogChanged},
		{"the same calls open, and another status time", plain, func(t *testing.T, rf *retaskFixture) {
			rf.writeStatus(t, resumeTestSessionID, statusAtPrompt, statusNext, statusAlone)
		}, observe.WhyDialogChanged},
		{"no prompt any more", plain, func(t *testing.T, rf *retaskFixture) {
			rf.opens(t)
		}, observe.WhyNoOpenCall},
		{"a sandbox request now", plain, func(t *testing.T, rf *retaskFixture) { rf.waitsOn(t, "sandbox request") }, observe.WhySandboxRequest},
		{"a wait niwa has no word for", plain, func(t *testing.T, rf *retaskFixture) { rf.waitsOn(t, "something new") }, observe.WhyWaitWordUnknown},

		{"a subagent's next prompt", agent, func(t *testing.T, rf *retaskFixture) { rf.subagent(t, "a1", "toolu_s2 Bash") }, observe.WhyDialogChanged},
		{"a second subagent's call open", agent, func(t *testing.T, rf *retaskFixture) {
			rf.subagent(t, "a2", "toolu_s2 Bash")
			rf.agentsAtWork(t, "a1", "a2")
		}, observe.WhySubagentBesideCall},

		{"a transcript that can't be read", plain, func(t *testing.T, rf *retaskFixture) { rf.writeTranscriptLines(t, "junk") }, observe.WhyOpenCallsUnreadable},
		{"a subagent's transcript that can't be read", agent, func(t *testing.T, rf *retaskFixture) {
			dir := strings.TrimSuffix(sessionattach.TranscriptPath(rf.home, rf.instancePath(), resumeTestSessionID), ".jsonl")
			writeTestFile(t, filepath.Join(dir, "subagents", "agent-a1.jsonl"), "junk\n")
		}, observe.WhyOpenCallsUnreadable},
		{"a job state that doesn't say what is in flight", plain, func(t *testing.T, rf *retaskFixture) {
			rf.editJobState(t, func(doc map[string]any) { delete(doc, "inFlight") })
		}, observe.WhyOpenCallsUnreadable},
		{"a question field niwa can't read", plain, func(t *testing.T, rf *retaskFixture) {
			rf.setJobFields(t, map[string]any{"needsAsk": "yes"})
		}, observe.WhyJobStateUnreadable},
		{"no status record", plain, func(t *testing.T, _ *retaskFixture) {
			if err := os.Remove(statusFile()); err != nil {
				t.Fatal(err)
			}
		}, observe.WhyStatusRecordUndecided},
		{"a status record that says busy", plain, func(t *testing.T, rf *retaskFixture) {
			rf.writeStatus(t, resumeTestSessionID, `"status":"busy"`, statusNext, statusAlone)
		}, observe.WhyStatusRecordUndecided},

		{"a terminal attached", plain, func(t *testing.T, rf *retaskFixture) {
			rf.writeStatus(t, resumeTestSessionID, statusAtPrompt, statusFirst)
		}, observe.WhyTerminalAttached},
		{"an attach process", plain, func(t *testing.T, rf *retaskFixture) { rf.attachSearch(t, true, nil) }, observe.WhyTerminalAttached},
		{"no search for an attach process", plain, func(t *testing.T, rf *retaskFixture) {
			rf.attachSearch(t, false, errors.New(dialogText))
		}, observe.WhyTerminalAttached},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rf, req := dialogAct(t, observe.UnstickRequest{Class: observe.ClassPermissionPrompt, CallID: "toolu_1"},
				func(rf *retaskFixture) { tc.start(t, rf) })
			beforeTheListing(t, func() { tc.change(t, rf) })
			if tc.want == "" {
				wantMoved(t, rf, req)
				return
			}
			wantLeft(t, rf, req, tc.want)
		})
	}
}

// TestTheLastLookComesAfterTheLastListing has the prompt answered and a
// question asked right after the last listing before the stop, so the listing
// still names the prompt and only Claude Code's own records tell.
func TestTheLastLookComesAfterTheLastListing(t *testing.T) {
	rf, req := dialogAct(t, observe.UnstickRequest{Class: observe.ClassPermissionPrompt, CallID: "toolu_1"},
		func(rf *retaskFixture) { rf.opens(t, "toolu_1 Bash") })
	due := false
	beforeTheListing(t, func() { due = true })
	list := removalpass.ListClaudeSessionsFunc
	t.Cleanup(func() { removalpass.ListClaudeSessionsFunc = list })
	removalpass.ListClaudeSessionsFunc = func(ctx context.Context) ([]removalpass.ClaudeSessionRow, error) {
		rows, err := list(ctx)
		if due {
			rf.opens(t, "toolu_q AskUserQuestion")
		}
		return rows, err
	}
	wantLeft(t, rf, req, observe.WhyQuestionOpen)
}

// TestNothingReadsTheTranscriptAfterTheLastLook has the stop note's calls read
// before the last look: a read after it, of up to PendingMaxBytes, would only
// give somebody more time to answer the dialog before the stop. It sees only the
// reads made through readPendingCallsFunc.
func TestNothingReadsTheTranscriptAfterTheLastLook(t *testing.T) {
	rf, req := dialogAct(t, observe.UnstickRequest{Class: observe.ClassPermissionPrompt, CallID: "toolu_1"},
		func(rf *retaskFixture) { rf.opens(t, "toolu_1 Bash") })
	var order []string
	attach, read, stop, write := attachProcessFunc, readPendingCallsFunc, stopSessionFunc, writeStopNoteFunc
	t.Cleanup(func() {
		attachProcessFunc, readPendingCallsFunc, stopSessionFunc, writeStopNoteFunc = attach, read, stop, write
	})
	attachProcessFunc = func(short string) (bool, error) {
		order = append(order, "look")
		return attach(short)
	}
	readPendingCallsFunc = func(path string) ([]sources.PendingCall, error) {
		order = append(order, "read")
		return read(path)
	}
	var noted []string
	writeStopNoteFunc = func(root string, note workspace.StopNote) error {
		order, noted = append(order, "note"), note.PendingCallIDs
		return write(root, note)
	}
	stopSessionFunc = func(ctx context.Context, short string) error {
		order = append(order, "stop")
		return stop(ctx, short)
	}
	wantMoved(t, rf, req)
	at := slices.Index(order, "stop")
	if at < 3 || !slices.Equal(order[at-3:at], []string{"read", "look", "note"}) {
		t.Errorf("order = %v, want the note's read, the last look, the note, then the stop", order)
	}
	if !slices.Equal(noted, []string{"toolu_1"}) {
		t.Errorf("the stop note names %v, want the prompt's call", noted)
	}
}

// TestAStopCommandThatFailedReachesTheWatcher holds what the watcher is told of
// one: its own word for it, and no time or turn of a stop.
func TestAStopCommandThatFailedReachesTheWatcher(t *testing.T) {
	rf, req := dialogAct(t, observe.UnstickRequest{Class: observe.ClassPermissionPrompt, CallID: "toolu_1"},
		func(rf *retaskFixture) { rf.opens(t, "toolu_1 Bash") })
	setKnob(t, rf, "STOP_FAIL", "1")
	res := observerUnstick(context.Background(), unstickMarker(rf), req)
	if res.State != observe.OutcomeStopFailed || !res.Stopped || res.Sent || !res.StoppedAt.IsZero() || res.TurnID != "" {
		t.Fatalf("result = %+v, want stop-failed with no stop noted", res)
	}
}

// TestTheProcessStartReachesTheReaders stands the act on a real process, this
// test's own: a subagent's call from before it started is one an earlier stop
// cut off and doesn't count, and one from after it does.
func TestTheProcessStartReachesTheReaders(t *testing.T) {
	pid := os.Getpid()
	started := processStart(pid)
	if started.IsZero() {
		t.Fatal("the start of this process can't be told")
	}
	if c := observerConfig(t.TempDir(), "", os.Stderr); c.ProcessStart == nil || !c.ProcessStart(pid).Equal(started) {
		t.Error("the pass isn't given the process start")
	}
	for _, tc := range []struct {
		name string
		at   time.Time
		want observe.DecisionReason
	}{
		{"a call from before the start", started.Add(-time.Hour), ""},
		{"a call from after it", time.Now(), observe.WhySubagentBesideCall},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rf, req := dialogAct(t, observe.UnstickRequest{Class: observe.ClassPermissionPrompt, CallID: "toolu_1"},
				func(rf *retaskFixture) { rf.opens(t, "toolu_1 Bash") })
			m := unstickMarker(rf)
			writeTestFile(t, filepath.Join(statusRecordsDirFor(enginebase.HomeDir()), fmt.Sprintf("%d.json", pid)),
				fmt.Sprintf(`{"pid":%d,"sessionId":%q,%s,%s,%s}`, pid, m.SessionID, statusAtPrompt, statusFirst, statusAlone))
			transcript := sessionattach.TranscriptPath(rf.home, rf.instancePath(), m.SessionID)
			writeTestFile(t, filepath.Join(strings.TrimSuffix(transcript, ".jsonl"), "subagents", "agent-s1.jsonl"),
				openCallsAt(tc.at, "s-1", true, "toolu_s1 Bash")+"\n")
			err := dialogRefusal(m, req, workerSnapshot{
				View:       workerView{SessionID: m.SessionID, ShortID: retaskTestShort},
				Row:        removalpass.ClaudeSessionRow{PID: pid, WaitingFor: "permission prompt"},
				Transcript: transcript,
			})
			got := ""
			var refusal *retaskHookRefusal
			if errors.As(err, &refusal) {
				got = refusal.Reason
			}
			if got != string(tc.want) {
				t.Errorf("the last look refuses with %q, want %q (%v)", got, tc.want, err)
			}
		})
	}
}

// TestAQuestionThatChangedSinceThePassIsLeft is the same for a question in a
// workspace whose answers let the observer move it: only the very question the
// pass decided on is moved.
func TestAQuestionThatChangedSinceThePassIsLeft(t *testing.T) {
	const asks = "toolu_q AskUserQuestion"
	for _, tc := range []struct {
		name   string
		change func(*testing.T, *retaskFixture)
		want   observe.DecisionReason
	}{
		{"the same question", func(*testing.T, *retaskFixture) {}, ""},
		{"the same question, with a terminal attached", func(t *testing.T, rf *retaskFixture) { rf.attachSearch(t, true, nil) }, ""},
		{"another question", func(t *testing.T, rf *retaskFixture) { rf.opens(t, "toolu_q2 AskUserQuestion") }, observe.WhyDialogChanged},
		{"another question behind the same call", func(t *testing.T, rf *retaskFixture) {
			rf.writeStatus(t, resumeTestSessionID, statusAtQuestion, statusNext, statusAlone)
		}, observe.WhyDialogChanged},
		{"answered, with no call open", func(t *testing.T, rf *retaskFixture) { rf.opens(t) }, observe.WhyDialogChanged},
		{"a permission prompt now", func(t *testing.T, rf *retaskFixture) {
			rf.opens(t, "toolu_1 Bash")
			rf.waitsOn(t, "permission prompt")
		}, observe.WhyDialogChanged},
		{"a wait niwa has no word for", func(t *testing.T, rf *retaskFixture) { rf.waitsOn(t, "something new") }, observe.WhyWaitWordUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rf, req := dialogAct(t, observe.UnstickRequest{Class: observe.ClassQuestionDialog, CallID: "toolu_q"},
				func(rf *retaskFixture) { rf.opens(t, asks) })
			beforeTheListing(t, func() { tc.change(t, rf) })
			if tc.want == "" {
				wantMoved(t, rf, req)
				return
			}
			wantLeft(t, rf, req, tc.want)
		})
	}
}

// TestTheLastLookIsTheObserversAlone retasks the same worker as a person does,
// with records that would refuse an observer's act.
func TestTheLastLookIsTheObserversAlone(t *testing.T) {
	rf, _ := dialogAct(t, observe.UnstickRequest{Class: observe.ClassPermissionPrompt, CallID: "toolu_1"},
		func(rf *retaskFixture) { rf.opens(t, "toolu_1 Bash") })
	rf.attachSearch(t, true, nil)
	if err := os.Remove(statusFile()); err != nil {
		t.Fatal(err)
	}
	res, err := retaskCore(context.Background(), observeView(t, rf), retaskCaller{Kind: retaskCallerCLI, Prompt: "go on"})
	if err != nil || !res.Stopped {
		t.Fatalf("result = %+v, %v; want a stop and a wake", res, err)
	}
	if stops, _, wakes := actionCount(rf.stubCalls(t)); stops != 1 || wakes != 1 {
		t.Errorf("%d stops and %d wakes, want one of each", stops, wakes)
	}
}

// TestAnOwedWakeAsksNothingOfTheDialog sends a wake a stopped session is owed
// with every record of its old prompt gone: the look is for a stop, and a
// session left stopped would stand still for good.
func TestAnOwedWakeAsksNothingOfTheDialog(t *testing.T) {
	rf := newRetaskFixture(t, stoppedWorker)
	withAuthority(t, rf, authority.Autonomous)
	withFacts(t, autoFacts)
	rf.attachSearch(t, false, errors.New("no search"))
	res := observerUnstick(context.Background(), unstickMarker(rf), observe.UnstickRequest{Class: observe.ClassPermissionPrompt,
		CallID: "toolu_1", PromptID: "another", StillArmed: armedNow, Finish: true, StoppedAt: time.Now(), TurnID: lastTurn(t, rf)})
	if res.State != observe.OutcomeDelivered || res.Stopped {
		t.Fatalf("result = %+v, want the wake delivered with no stop", res)
	}
}
