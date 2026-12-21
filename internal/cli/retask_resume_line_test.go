package cli

import (
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/testutil/claudestub"
	"github.com/tsukumogami/niwa/internal/worktree"
)

// framedWakeTask is the last wake's task with only the authority block taken
// off, so the resume line, when there is one, is still at its head.
func framedWakeTask(t *testing.T, rf *retaskFixture) string {
	t.Helper()
	var last []string
	for _, c := range rf.stubCalls(t) {
		if claudestub.HasPrefix(c, "--bg") {
			last = c
		}
	}
	if len(last) != 5 || !slices.Equal(last[:4], []string{"--bg", "--resume", resumeTestSessionID, "--"}) {
		t.Fatalf("wake argv %q, want the resume with exactly one task", last)
	}
	return withoutAuthorityBlock(last[4])
}

// TestRetaskTaskOpensWithResumeLine: a message sent through niwa retask
// reaches the worker as the task of an ordinary resume (one "--" and the task,
// so Claude Code takes it as a user message), opening with the line that says
// the turn is a resume carrying a new message: the stopped-first line for a
// live worker, the woken line for one that was already stopped. The caller's
// prompt stays the task's exact suffix.
func TestRetaskTaskOpensWithResumeLine(t *testing.T) {
	for name, tc := range map[string]struct {
		mod  func(*retaskFixture, *retaskSetup)
		line string
	}{
		"live worker":    {nil, resumeLineStopped},
		"stopped worker": {stoppedWorker, resumeLineWoken},
	} {
		t.Run(name, func(t *testing.T) {
			rf := newRetaskFixture(t, tc.mod)
			if _, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err != nil {
				t.Fatalf("retask: %v\n%s", err, stderr)
			}
			rf.assertWokeIn(t, rf.instancePath())
			if task := framedWakeTask(t, rf); task != tc.line+retaskTestPrompt {
				t.Errorf("the wake task is\n%q\nwant the resume line and the prompt\n%q", task, tc.line+retaskTestPrompt)
			}
		})
	}
}

// TestRetaskLiveWorkerInWorktreeResumesThere: a live worker that moved into
// one of its instance's worktrees (Claude Code then keeps its transcript in
// that worktree's folder) is stopped and woken from the worktree, so Claude
// Code's worktree isolation still holds it there, and its task is the resume
// line and the prompt, with no note sending it back to the worktree.
func TestRetaskLiveWorkerInWorktreeResumesThere(t *testing.T) {
	rf := newRetaskFixture(t, nil)
	wt := rf.addWorktree(t, "abcd1234", worktree.SessionStatusActive)
	moveTranscript(t, rf.home, rf.instancePath(), wt, resumeTestSessionID,
		withCwd(t, tUserPrompt("first task"), wt), withCwd(t, tAssistantEnd("claude-opus-5-5"), wt))
	if _, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err != nil {
		t.Fatalf("retask: %v\n%s", err, stderr)
	}
	rf.assertWokeIn(t, wt)
	if task := framedWakeTask(t, rf); task != resumeLineStopped+retaskTestPrompt {
		t.Errorf("the wake task is\n%q\nwant the stopped-first resume line and the prompt\n%q", task, resumeLineStopped+retaskTestPrompt)
	}
}

// TestWithResumeLineFits: the line goes only where it fits the one argument
// the wake travels in; a task with no room for it goes alone.
func TestWithResumeLineFits(t *testing.T) {
	fits := strings.Repeat("a", maxArgStringBytes-len(resumeLineStopped))
	if got := withResumeLine(true, fits); got != resumeLineStopped+fits {
		t.Errorf("a task with just enough room went without the line (%d bytes)", len(got))
	}
	if over := fits + "a"; withResumeLine(true, over) != over {
		t.Error("a task with no room for the line wasn't sent alone")
	}
	if got := withResumeLine(false, "x"); got != resumeLineWoken+"x" {
		t.Errorf("withResumeLine(false) = %q, want the woken line", got)
	}
}

// TestRetaskSendsResumeLineOnlyForRetaskMessages: the line heads a message
// sent to a worker through niwa retask, and neither a review follow-up, whose
// turn is the person's text exactly, nor any of niwa's own wakes, whose text
// already says what the turn is for.
func TestRetaskSendsResumeLineOnlyForRetaskMessages(t *testing.T) {
	for kind, want := range map[string]bool{
		retaskCallerCLI:             true,
		retaskCallerReviewFollowup:  false,
		retaskCallerWatch:           false,
		retaskCallerObserve:         false,
		retaskCallerAuthorityChange: false,
		retaskCallerWake:            false,
	} {
		if got := retaskSendsResumeLine(kind); got != want {
			t.Errorf("retaskSendsResumeLine(%q) = %v, want %v", kind, got, want)
		}
	}
}
