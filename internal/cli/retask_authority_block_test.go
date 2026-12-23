package cli

import (
	"context"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// retaskBlockTask is the task the tests' wakes carry.
const retaskBlockTask = "next task"

// claudeWake runs the retask deliverer for Claude Code against the session
// dispatchTestSessionID dispatched into inst under root, with the agent
// binary and the wake stubbed, and returns the prompt the wake sent: the
// last element of its argv.
func claudeWake(t *testing.T, root, inst string) string {
	t.Helper()
	return claudeWakeTask(t, root, inst, retaskBlockTask)
}

// claudeWakeTask is claudeWake with the task given.
func claudeWakeTask(t *testing.T, root, inst, task string) string {
	t.Helper()
	return claudeWakeWith(t, root, inst, "", task)
}

// claudeWakeWith is claudeWakeTask for a worker whose transcript is the file
// at transcript ("" for one the wake doesn't know).
func claudeWakeWith(t *testing.T, root, inst, transcript, task string) string {
	t.Helper()
	prevLook, prevWake := lookAgentBinary, retaskWakeFunc
	t.Cleanup(func() { lookAgentBinary, retaskWakeFunc = prevLook, prevWake })
	lookAgentBinary = func(string) (string, error) { return "/usr/bin/claude", nil }
	var argv []string
	retaskWakeFunc = func(_ context.Context, _ string, args []string, _ string, _ []string, _ io.Writer) error {
		argv = args
		return nil
	}
	view := workerView{SessionID: dispatchTestSessionID, InstancePath: inst, Root: root}
	if m, err := workspace.ReadSessionMapping(root, dispatchTestSessionID); err == nil {
		if rec, err := workspace.ReadLaunchRecordChecked(root, m.DispatchID); err == nil {
			view.Record = &rec
		}
	}
	if err := (resumeWakeDeliverer{spec: claudeLaunchSpec()}).Deliver(context.Background(), workerSnapshot{View: view, Transcript: transcript}, task, nil); err != nil {
		t.Fatalf("the wake failed: %v", err)
	}
	if len(argv) == 0 {
		t.Fatal("the wake ran no command")
	}
	return argv[len(argv)-1]
}

// TestRetaskWakeClaudeCarriesTheBlock: a Claude Code worker woken by a
// retask gets no SessionStart hook on that wake, so the wake prompt carries
// its authority block, once, ahead of the task: the block the instance-root
// hook renders for the same session on resume, set off by a blank line.
func TestRetaskWakeClaudeCarriesTheBlock(t *testing.T) {
	root, inst, _ := hookDispatch(t, r8aExample)
	want := hookBlock(t, hookContext(t, inst, dispatchTestSessionID, "resume"))
	prompt := claudeWake(t, root, inst)
	if n := strings.Count(prompt, authority.BlockHeader); n != 1 {
		t.Fatalf("a Claude `niwa retask` wake: the prompt holds the block header %d times, want once (no authority block reaches the woken session):\n%s", n, prompt)
	}
	if prompt != want+"\n"+retaskBlockTask {
		t.Errorf("a Claude `niwa retask` wake: prompt\n%q\nwant the hook's resume block, a blank line and the task\n%q", prompt, want+"\n"+retaskBlockTask)
	}
}

// TestRetaskWakeClaudeBlockOnceWithHook: when Claude Code does fire the
// SessionStart hook on the wake, the hook adds no second block to the one
// the wake prompt carried. The guard is spent by that one resume: the next
// resume, and a compact, get the block from the hook as before.
func TestRetaskWakeClaudeBlockOnceWithHook(t *testing.T) {
	root, inst, _ := hookDispatch(t, r8aExample)
	want := hookBlock(t, hookContext(t, inst, dispatchTestSessionID, "resume"))
	prompt := claudeWake(t, root, inst)
	if n := strings.Count(prompt, authority.BlockHeader); n != 1 {
		t.Fatalf("a Claude `niwa retask` wake: the prompt holds the block header %d times, want once (no authority block reaches the woken session):\n%s", n, prompt)
	}
	if text := hookContext(t, inst, dispatchTestSessionID, "resume"); strings.Contains(text, authority.BlockHeader) {
		t.Fatalf("a Claude `niwa retask` wake: the resume hook printed the block a second time:\n%s", text)
	}
	if got := hookBlock(t, hookContext(t, inst, dispatchTestSessionID, "resume")); got != want {
		t.Errorf("the next resume's block\n%q\nwant\n%q", got, want)
	}
	if got := hookBlock(t, hookContext(t, inst, dispatchTestSessionID, "compact")); got != want {
		t.Errorf("compact's block\n%q\nwant\n%q", got, want)
	}
}

// TestRetaskWakeClaudeNotDispatched: a session the check answers as not
// dispatched is woken with the task alone.
func TestRetaskWakeClaudeNotDispatched(t *testing.T) {
	root, inst, _ := hookDispatch(t, r8aExample)
	m, err := workspace.ReadSessionMapping(root, dispatchTestSessionID)
	if err != nil {
		t.Fatal(err)
	}
	checkMapping(t, root, dispatchTestSessionID, inst, "", m.DispatchID)
	if doc, err := checkSession(dispatchTestSessionID, inst, nil); err != nil || doc.State != authority.StateNotDispatched {
		t.Fatalf("check answers %q (%v), want not-dispatched", doc.State, err)
	}
	if prompt := claudeWake(t, root, inst); prompt != retaskBlockTask {
		t.Errorf("a not-dispatched session's wake prompt = %q, want the task alone", prompt)
	}
}

// TestRetaskWakeClaudeRecordUnusable: a dispatched session whose record
// can't be read is woken with the one-line block that says so, ahead of the
// task.
func TestRetaskWakeClaudeRecordUnusable(t *testing.T) {
	root, inst, _ := hookDispatch(t, r8aExample)
	// Both copies, the root copy check reads among them.
	writeRawRecord(t, inst, "{broken")
	if doc, err := checkSession(dispatchTestSessionID, inst, nil); err != nil || doc.State != authority.StateRecordUnusable {
		t.Fatalf("check answers %q (%v), want record-unusable", doc.State, err)
	}
	prompt := claudeWake(t, root, inst)
	block, task, ok := strings.Cut(prompt, "\n\n")
	if !ok || task != retaskBlockTask {
		t.Fatalf("a Claude `niwa retask` wake: prompt %q, want a block, a blank line and the task (no authority block reaches the woken session)", prompt)
	}
	assertUnreadableBlock(t, "retask", block+"\n")
}

// TestWakeMarkerOnlyQuietsAFreshResume: clear and compact after a wake
// print the block and leave the marker for the wake's own resume; a marker
// older than the window doesn't quiet a resume.
func TestWakeMarkerOnlyQuietsAFreshResume(t *testing.T) {
	root, inst, _ := hookDispatch(t, r8aExample)
	want := hookBlock(t, hookContext(t, inst, dispatchTestSessionID, "resume"))
	claudeWake(t, root, inst)
	for _, source := range []string{"clear", "compact"} {
		if got := hookBlock(t, hookContext(t, inst, dispatchTestSessionID, source)); got != want {
			t.Errorf("%s after a wake: block\n%q\nwant\n%q", source, got, want)
		}
	}
	if text := hookContext(t, inst, dispatchTestSessionID, "resume"); strings.Contains(text, authority.BlockHeader) {
		t.Errorf("the wake's resume printed the block after a clear and a compact:\n%s", text)
	}
	stale := time.Now().Add(-wakeAuthorityWindow - time.Minute)
	if err := workspace.MarkWakeAuthority(context.Background(), root, dispatchTestSessionID, stale); err != nil {
		t.Fatal(err)
	}
	if got := hookBlock(t, hookContext(t, inst, dispatchTestSessionID, "resume")); got != want {
		t.Errorf("a resume after a stale marker: block\n%q\nwant\n%q", got, want)
	}
}

// TestResumeClearsTheWakeMarker: niwa resume's launch carries no block for
// Claude Code, which gets it from the resume hook, so a marker a retask wake
// left just before is removed before the launch and can't quiet that hook.
func TestResumeClearsTheWakeMarker(t *testing.T) {
	var launches, envs [][]string
	c := resumeGoldenCase{
		name:    "clears-wake-marker",
		present: true,
		before: func(t *testing.T, f *resumeFixture) {
			countResumeLaunches(&launches, &envs)
			if err := workspace.MarkWakeAuthority(context.Background(), f.root, resumeTestSessionID, time.Now()); err != nil {
				t.Fatal(err)
			}
		},
	}
	f, _, stderr, code, err := runResumeCase(t, c)
	if code != 0 {
		t.Fatalf("resume exited %d: %v\nstderr:\n%s", code, err, stderr)
	}
	if len(launches) != 1 {
		t.Fatalf("%d launches, want 1", len(launches))
	}
	if workspace.TakeWakeAuthority(f.root, resumeTestSessionID, time.Now(), wakeAuthorityWindow) {
		t.Error("the wake marker survived niwa resume's launch")
	}
}

// TestWakeNotDispatchedLeavesNoMarker: a wake that carries no block leaves
// no marker, so the session's next resume is untouched.
func TestWakeNotDispatchedLeavesNoMarker(t *testing.T) {
	root, inst, _ := hookDispatch(t, r8aExample)
	m, err := workspace.ReadSessionMapping(root, dispatchTestSessionID)
	if err != nil {
		t.Fatal(err)
	}
	checkMapping(t, root, dispatchTestSessionID, inst, "", m.DispatchID)
	claudeWake(t, root, inst)
	path, err := workspace.WakeAuthorityPath(root, dispatchTestSessionID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); err == nil {
		t.Error("a wake that carried no block left a marker")
	}
}

// TestWakeTaskWithNoRoomGoesAlone: a task that leaves no room for the block
// in the one argument the wake travels in goes alone, rather than failing a
// wake whose worker is already stopped, and leaves no marker, so the next
// resume gets the block from the hook. A task with just enough room still
// carries it.
func TestWakeTaskWithNoRoomGoesAlone(t *testing.T) {
	root, inst, _ := hookDispatch(t, r8aExample)
	block := hookBlock(t, hookContext(t, inst, dispatchTestSessionID, "resume"))
	path, err := workspace.WakeAuthorityPath(root, dispatchTestSessionID)
	if err != nil {
		t.Fatal(err)
	}

	fits := strings.Repeat("a", maxArgStringBytes-len(block)-1)
	if got := claudeWakeTask(t, root, inst, fits); got != block+"\n"+fits {
		t.Errorf("a task with just enough room went without the block (%d bytes sent)", len(got))
	}
	if err := workspace.ClearWakeAuthority(root, dispatchTestSessionID); err != nil {
		t.Fatal(err)
	}

	over := fits + "a"
	if got := claudeWakeTask(t, root, inst, over); got != over {
		t.Errorf("a task with no room for the block was sent as %d bytes, want the task alone (%d)", len(got), len(over))
	}
	if _, err := os.Lstat(path); err == nil {
		t.Error("a wake that carried no block left a marker")
	}
	if got := hookContext(t, inst, dispatchTestSessionID, "resume"); strings.Count(got, authority.BlockHeader) != 1 {
		t.Errorf("the resume after a wake with no block holds the block %d times, want once", strings.Count(got, authority.BlockHeader))
	}
}
