package cli

import (
	"context"
	"io"
	"os"
	"strings"
	"testing"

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
	if err := (resumeWakeDeliverer{spec: claudeLaunchSpec()}).Deliver(context.Background(), workerSnapshot{View: view}, retaskBlockTask, nil); err != nil {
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
	if err := os.WriteFile(workspace.AuthorityRecordPath(inst), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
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
