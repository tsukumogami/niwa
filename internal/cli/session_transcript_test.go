package cli

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/observe/sources"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/shellword"
	"github.com/tsukumogami/niwa/internal/workspace"
	"github.com/tsukumogami/niwa/internal/worktree"
)

// These tests move a session's transcript to the folder of one of its
// instance's worktrees, where Claude Code can move it (#1371).
// The lookup's own rules are tested in internal/sessiontranscript; here it is
// what each command does with them.

// moveTranscript takes the session's transcript from the folder of from to
// the folder of to, adding lines, and returns its new path.
func moveTranscript(t *testing.T, home, from, to, sessionID string, lines ...string) string {
	t.Helper()
	src := sessionattach.TranscriptPath(home, from, sessionID)
	dst := sessionattach.TranscriptPath(home, to, sessionID)
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(src); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, append(data, strings.Join(lines, "\n")+"\n"...), 0o600); err != nil {
		t.Fatal(err)
	}
	return dst
}

// assertWokeIn checks the last wake ran in dir and continued the fixture's
// session.
func (rf *retaskFixture) assertWokeIn(t *testing.T, dir string) {
	t.Helper()
	if got, err := rf.stub.LastWakeDir(); err != nil || got != dir {
		t.Errorf("the wake ran in %q (%v), want %q", got, err, dir)
	}
	wakes := wakeCalls(rf.stubCalls(t))
	if len(wakes) != 1 || strings.Join(wakes[0][:4], " ") != "--bg --resume "+resumeTestSessionID+" --" {
		t.Errorf("wake calls %q, want one that resumes %s", wakes, resumeTestSessionID)
	}
}

// TestRetaskWakesInTranscriptsDirectory: the wake starts in the directory the
// transcript belongs to, with the prompt alone as the task, since the worker
// comes back where it was working.
func TestRetaskWakesInTranscriptsDirectory(t *testing.T) {
	t.Run("instance root", func(t *testing.T) {
		rf := newRetaskFixture(t, stoppedWorker)
		if _, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err != nil {
			t.Fatalf("retask: %v\n%s", err, stderr)
		}
		rf.assertWokeIn(t, rf.instancePath())
	})
	t.Run("worktree", func(t *testing.T) {
		rf := newRetaskFixture(t, stoppedWorker)
		wt := rf.addWorktree(t, "abcd1234", worktree.SessionStatusActive)
		moveTranscript(t, rf.home, rf.instancePath(), wt, resumeTestSessionID,
			withCwd(t, tAssistantEnd("claude-opus-5-5"), wt))
		if _, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err != nil {
			t.Fatalf("retask: %v\n%s", err, stderr)
		}
		rf.assertWokeIn(t, wt)
		if task := wakeTask(t, rf); task != retaskTestPrompt {
			t.Errorf("the wake task is %q, want the prompt alone", task)
		}
	})
	// A worker whose transcript is one worktree's and whose last turn ran in
	// another is told which one, and where it is now.
	t.Run("worktree, last turn in another", func(t *testing.T) {
		rf := newRetaskFixture(t, stoppedWorker)
		wt := rf.addWorktree(t, "abcd1234", worktree.SessionStatusActive)
		other := rf.addWorktree(t, "abcd5678", worktree.SessionStatusActive)
		moveTranscript(t, rf.home, rf.instancePath(), wt, resumeTestSessionID,
			withCwd(t, tUserPrompt("x"), wt), withCwd(t, tAssistantEnd("claude-opus-5-5"), other))
		if _, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err != nil {
			t.Fatalf("retask: %v\n%s", err, stderr)
		}
		rf.assertWokeIn(t, wt)
		if task := wakeTask(t, rf); !strings.Contains(task, "resumes in "+wt+",") || !strings.Contains(task, "env -C "+shellword.Token(other)+" ") {
			t.Errorf("the wake task %q doesn't say it resumes in %s and worked in %s", task, wt, other)
		}
	})
	// A live worker's transcript can move between the first look and the stop.
	t.Run("moved before the stop", func(t *testing.T) {
		rf := newRetaskFixture(t, nil)
		wt := rf.addWorktree(t, "abcd1234", worktree.SessionStatusActive)
		inner := stopSessionFunc
		t.Cleanup(func() { stopSessionFunc = inner })
		stopSessionFunc = func(ctx context.Context, short string) error {
			moveTranscript(t, rf.home, rf.instancePath(), wt, resumeTestSessionID,
				withCwd(t, tAssistantEnd("claude-opus-5-5"), wt))
			return inner(ctx, short)
		}
		if _, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err != nil {
			t.Fatalf("retask: %v\n%s", err, stderr)
		}
		rf.assertWokeIn(t, wt)
	})
}

// TestContinueWhenListedAtTheRootAgain: neither the listing nor the job state
// decides where a worker is continued. Here both name its worktree while it
// runs and the instance root once it is stopped, with its transcript in the
// worktree's folder throughout, and retask and resume both follow the
// transcript. The fixture makes that combination up: it hasn't been seen from
// Claude Code for a session whose transcript moved.
func TestContinueWhenListedAtTheRootAgain(t *testing.T) {
	// inWorktree is a live worker in a worktree, whose stop sends its listing
	// and its job state back to the instance root.
	inWorktree := func(t *testing.T) (*retaskFixture, string) {
		rf := newRetaskFixture(t, endedWorkingWorker)
		wt := rf.addWorktree(t, "abcd1234", worktree.SessionStatusActive)
		moveTranscript(t, rf.home, rf.instancePath(), wt, resumeTestSessionID,
			withCwd(t, tAssistantEnd("claude-opus-5-5"), wt))
		if err := rf.stub.SetCwd(retaskTestShort, wt); err != nil {
			t.Fatal(err)
		}
		inner := stopSessionFunc
		t.Cleanup(func() { stopSessionFunc = inner })
		stopSessionFunc = func(ctx context.Context, short string) error {
			if err := inner(ctx, short); err != nil {
				return err
			}
			return rf.stub.SetCwd(short, rf.instancePath())
		}
		return rf, wt
	}
	// assertAtRoot checks that the listing and the job state name the root.
	assertAtRoot := func(t *testing.T, rf *retaskFixture) {
		t.Helper()
		rows, err := removalpass.ListClaudeSessionsFunc(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if row, ok := findSessionRow(rows, resumeTestSessionID); !ok || row.Cwd != rf.instancePath() {
			t.Fatalf("the stopped worker is listed (%t) in %q, want the instance root", ok, row.Cwd)
		}
		rf.editJobState(t, func(doc map[string]any) {
			if doc["cwd"] != rf.instancePath() {
				t.Fatalf("the job state names %v, want the instance root", doc["cwd"])
			}
		})
	}

	// stopped stops the worker before niwa looks at it, with no listing left
	// that still shows its process, and waits for its process to exit. The
	// process outlives the stop for a second, as Claude Code's does while it
	// writes its exit hand-off; a retask run while it is still exiting would
	// wake a copy, which isn't what these cases are about (#1495).
	stopped := func(t *testing.T, rf *retaskFixture) {
		t.Helper()
		if err := rf.stub.SetKnob("SETTLE_LISTINGS", "0"); err != nil {
			t.Fatal(err)
		}
		if err := rf.stub.SetKnob("LINGER", "1"); err != nil {
			t.Fatal(err)
		}
		if err := stopSessionFunc(context.Background(), retaskTestShort); err != nil {
			t.Fatal(err)
		}
		if err := rf.stub.WaitProcessExit(retaskTestShort); err != nil {
			t.Fatal(err)
		}
		assertAtRoot(t, rf)
	}

	t.Run("retask stops it", func(t *testing.T) {
		rf, wt := inWorktree(t)
		if _, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err != nil {
			t.Fatalf("retask: %v\n%s", err, stderr)
		}
		assertAtRoot(t, rf)
		rf.assertWokeIn(t, wt)
	})
	t.Run("retask finds it stopped", func(t *testing.T) {
		rf, wt := inWorktree(t)
		stopped(t, rf)
		if _, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err != nil {
			t.Fatalf("retask: %v\n%s", err, stderr)
		}
		rf.assertWokeIn(t, wt)
	})
	// Resume takes a worker Claude Code no longer lists. A job state left
	// behind still names the root.
	t.Run("resume", func(t *testing.T) {
		rf, wt := inWorktree(t)
		stopped(t, rf)
		// The stub's own state, so the row goes and the job state stays.
		if err := os.RemoveAll(filepath.Join(rf.stub.State, "sessions", retaskTestShort)); err != nil {
			t.Fatal(err)
		}
		_, stderr, err := runResumeCmd(t, resumeTestInstance, retaskTestPrompt)
		if err != nil {
			t.Fatalf("resume: %v\n%s", err, stderr)
		}
		if got, err := rf.stub.LastWakeDir(); err != nil || got != wt {
			t.Errorf("resume launched in %q (%v), want %q", got, err, wt)
		}
		if strings.Contains(stderr, "could not confirm the resumed session's id") {
			t.Errorf("resume didn't capture the session it launched:\n%s", stderr)
		}
		if ids, err := rf.stub.JobEntries(); err != nil || len(ids) != 1 || ids[0] != retaskTestShort {
			t.Errorf("job entries %q (%v), want the same session's alone", ids, err)
		}
	})
}

// TestRetaskRecheckFollowsAMovedTranscript: the check right before the stop
// reads the transcript where it is by then. A worker whose transcript
// moved since the first check and has a call open is busy, though its listing
// and job state still read idle, and one whose transcript can't be found or
// woken any more refuses as the first look would. Nothing is stopped.
func TestRetaskRecheckFollowsAMovedTranscript(t *testing.T) {
	const model = "claude-opus-5-5"
	for _, tc := range []struct {
		name   string
		change func(t *testing.T, rf *retaskFixture, wt string)
		word   string
	}{
		{"an open call in the worktree", func(t *testing.T, rf *retaskFixture, wt string) {
			moveTranscript(t, rf.home, rf.instancePath(), wt, resumeTestSessionID,
				withCwd(t, tUserPrompt("task"), wt), withCwd(t, tToolUse(model, "toolu_1", "Bash"), wt))
		}, retaskBusy},
		{"the worktree is gone", func(t *testing.T, rf *retaskFixture, wt string) {
			moveTranscript(t, rf.home, rf.instancePath(), wt, resumeTestSessionID, withCwd(t, tAssistantEnd(model), wt))
			if err := os.RemoveAll(wt); err != nil {
				t.Error(err)
			}
		}, retaskTranscriptDirGone},
		{"the transcript is gone", func(t *testing.T, rf *retaskFixture, wt string) {
			if err := os.Remove(sessionattach.TranscriptPath(rf.home, rf.instancePath(), resumeTestSessionID)); err != nil {
				t.Error(err)
			}
		}, retaskTranscriptGone},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rf := newRetaskFixture(t, endedWorkingWorker)
			wt := rf.addWorktree(t, "abcd1234", worktree.SessionStatusActive)
			moved := false
			beforeListing(t, 2, func() { moved = true; tc.change(t, rf, wt) })
			_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
			assertRefusal(t, err, resumeTestInstance, tc.word)
			if !moved {
				t.Error("retask refused before its second check")
			}
			if s, r, w := actionCount(rf.stubCalls(t)); s+r+w != 0 {
				t.Errorf("%d stop, %d rm and %d wake calls, want none", s, r, w)
			}
		})
	}
}

// TestRetaskTranscriptRefusals: each refusal comes before anything is stopped
// or woken, and only a transcript that isn't there is called gone.
func TestRetaskTranscriptRefusals(t *testing.T) {
	cases := []struct {
		name string
		// break leaves the transcript as the case has it and returns what
		// the refusal has to name.
		breakIt func(t *testing.T, rf *retaskFixture, wt string) []string
		state   string
	}{
		{"gone", func(t *testing.T, rf *retaskFixture, wt string) []string {
			p := sessionattach.TranscriptPath(rf.home, rf.instancePath(), resumeTestSessionID)
			if err := os.Remove(p); err != nil {
				t.Fatal(err)
			}
			return []string{"is gone", filepath.Dir(p)}
		}, retaskTranscriptGone},
		{"another instance's", func(t *testing.T, rf *retaskFixture, wt string) []string {
			other := rf.instancePath() + "-2"
			return []string{moveTranscript(t, rf.home, rf.instancePath(), other, resumeTestSessionID,
				withCwd(t, tAssistantEnd("claude-opus-5-5"), other))}
		}, retaskTranscriptGone},
		{"worktree removed", func(t *testing.T, rf *retaskFixture, wt string) []string {
			p := moveTranscript(t, rf.home, rf.instancePath(), wt, resumeTestSessionID,
				withCwd(t, tAssistantEnd("claude-opus-5-5"), wt))
			if err := os.RemoveAll(wt); err != nil {
				t.Fatal(err)
			}
			return []string{"is still there", p, wt}
		}, retaskTranscriptDirGone},
		{"unreadable", func(t *testing.T, rf *retaskFixture, wt string) []string {
			src := sessionattach.TranscriptPath(rf.home, rf.instancePath(), resumeTestSessionID)
			dst := sessionattach.TranscriptPath(rf.home, wt, resumeTestSessionID)
			if err := os.Remove(src); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(wt, "x"), dst); err != nil {
				t.Fatal(err)
			}
			return []string{"can't be read", dst}
		}, retaskStateUnknown},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rf := newRetaskFixture(t, nil)
			wt := rf.addWorktree(t, "abcd1234", worktree.SessionStatusActive)
			want := c.breakIt(t, rf, wt)
			_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
			msg := assertRefusal(t, err, resumeTestInstance, c.state)
			for _, w := range want {
				if !strings.Contains(msg, w) {
					t.Errorf("%q doesn't hold %q", msg, w)
				}
			}
			if c.state != retaskTranscriptGone && strings.Contains(msg, "transcript of session "+resumeTestSessionID+" is gone") {
				t.Errorf("%q calls a transcript that is there gone", msg)
			}
			rf.assertNoAction(t)
			rf.assertStoresUnchanged(t)
		})
	}
}

// TestResumeLaunchesInTranscriptsDirectory: resume starts the session in the
// worktree its transcript belongs to and captures it there.
func TestResumeLaunchesInTranscriptsDirectory(t *testing.T) {
	f := newResumeFixture(t, "")
	f.writeRecord(t, f.record())
	f.presentInstance(t)
	f.writeTranscript(t, resumeTestSessionID)
	wt := filepath.Join(f.instancePath(), ".niwa", "worktrees", "niwa-abcd1234")
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	trustDir(t, f.instancePath())
	moveTranscript(t, f.home, f.instancePath(), wt, resumeTestSessionID, withCwd(t, tAssistantEnd("claude-opus-5-5"), wt))
	var dir string
	prev := resumeLaunchFunc
	resumeLaunchFunc = func(ctx context.Context, bin string, args []string, d string, env []string) error {
		dir = d
		// The job record capture reads, where CLAUDE_CONFIG_DIR puts it.
		writeTestFile(t, filepath.Join(f.home, "claude-config", "jobs", retaskTestShort, "state.json"),
			`{"cwd":"`+d+`","sessionId":"`+resumeTestSessionID+`"}`)
		return prev(ctx, bin, args, d, env)
	}
	t.Cleanup(func() { resumeLaunchFunc = prev })

	_, stderr, err := runResumeCmd(t, resumeTestInstance)
	if err != nil {
		t.Fatalf("resume: %v\n%s", err, stderr)
	}
	if dir != wt {
		t.Errorf("resume launched in %q, want %q", dir, wt)
	}
	if strings.Contains(stderr, "could not confirm the resumed session's id") {
		t.Errorf("resume didn't capture the session it launched:\n%s", stderr)
	}
}

// The hook that hands a resumed Claude session its authority block is only in
// the instance root's settings. So a resume that starts the session in a
// worktree carries the block ahead of its prompt, once, for the mode it
// relaunches with; with no prompt it sends none and says so; and a resume at
// the root leaves the block to the hook.
func TestResumeInWorktreeCarriesTheAuthorityBlock(t *testing.T) {
	const prompt = "carry on"
	const warning = "no hook hands it its authority block"
	setup := func(t *testing.T, moved bool) *retaskFixture {
		rf := newResumeNoticeFixture(t)
		// Told of the change already, so no notice rides the prompt.
		err := workspace.RewriteAuthorityRecord(rf.root, rf.instancePath(), resumeTestDispatchID, func(r *authority.Record) error {
			r.Change.Noticed = 1
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if moved {
			moveToWorktree(t, rf)
		}
		return rf
	}

	t.Run("worktree with a prompt", func(t *testing.T) {
		rf := setup(t, true)
		rec := rf.record()
		rec.PermissionMode = "bypassPermissions"
		rf.writeRecord(t, rec)
		rf.setHostMode(t, "plan")
		_, stderr, err := runResumeCmd(t, resumeTestInstance, prompt)
		if err != nil {
			t.Fatalf("resume: %v\n%s", err, stderr)
		}
		want := renderAuthorityBlock(rf.root, rf.instancePath(), resumeTestDispatchID, "plan", nil) + "\n" + prompt
		got := lastResumePrompt(t, rf.resumeFixture, 0)
		if got != want {
			t.Errorf("the resume carried\n%q\nwant\n%q", got, want)
		}
		for _, line := range []string{"Permission mode: plan", "Authority: merge-pr"} {
			if !strings.Contains(got, "\n"+line) {
				t.Errorf("the block has no %q line:\n%s", line, got)
			}
		}
		if !strings.Contains(got, "\nParent: ") || strings.Count(got, authority.BlockHeader) != 1 {
			t.Errorf("want one block with a Parent line:\n%s", got)
		}
		if strings.Contains(stderr, warning) {
			t.Errorf("a resume that carried the block warned it didn't:\n%s", stderr)
		}
	})

	t.Run("worktree without a prompt", func(t *testing.T) {
		rf := setup(t, true)
		_, stderr, err := runResumeCmd(t, resumeTestInstance)
		if err != nil {
			t.Fatalf("resume: %v\n%s", err, stderr)
		}
		if got := strings.Join(rf.calls(t)[0], "\n"); strings.Contains(got, authority.BlockHeader) {
			t.Errorf("a resume with no prompt sent the block as one:\n%s", got)
		}
		if strings.Count(stderr, warning) != 1 || !strings.Contains(stderr, "niwa authority check") {
			t.Errorf("stderr doesn't say once that the session starts without its block:\n%s", stderr)
		}
	})

	t.Run("instance root", func(t *testing.T) {
		for _, args := range [][]string{{resumeTestInstance, prompt}, {resumeTestInstance}} {
			rf := setup(t, false)
			_, stderr, err := runResumeCmd(t, args...)
			if err != nil {
				t.Fatalf("resume %v: %v\n%s", args, err, stderr)
			}
			if got := strings.Join(rf.calls(t)[0], "\n"); strings.Contains(got, authority.BlockHeader) {
				t.Errorf("resume %v at the root carried the block the hook delivers:\n%s", args, got)
			}
			if len(args) == 2 && lastResumePrompt(t, rf.resumeFixture, 0) != prompt {
				t.Errorf("resume at the root changed the prompt")
			}
			if strings.Contains(stderr, warning) {
				t.Errorf("resume %v at the root warned of a missing block:\n%s", args, stderr)
			}
		}
	})

	// The block can push a prompt that fits on its own over one argument.
	// Nothing is launched then, and a change notice already taken for the
	// prompt is pending again.
	t.Run("no room for the block", func(t *testing.T) {
		rf := newResumeNoticeFixture(t)
		moveToWorktree(t, rf)
		notice, undo, err := takeAuthorityNotice(rf.root, rf.instancePath(), resumeTestDispatchID, maxArgStringBytes)
		if err != nil || undo == nil {
			t.Fatalf("the fixture has no pending notice (%v)", err)
		}
		undo()
		long := strings.Repeat("a", maxArgStringBytes-len(notice)-len("\n\n"))
		_, _, err = runResumeCmd(t, resumeTestInstance, long)
		if err == nil || !strings.Contains(err.Error(), "must fit in one argument with the authority block") {
			t.Fatalf("resume = %v, want the size refusal", err)
		}
		if calls := rf.calls(t); len(calls) != 0 {
			t.Errorf("a refused resume launched something")
		}
		if n := noticed(t, rf); n != 0 {
			t.Errorf("noticed = %d after the refusal, want the notice still pending", n)
		}
	})
}

// moveToWorktree moves the worker's transcript to a worktree of its instance.
func moveToWorktree(t *testing.T, rf *retaskFixture) {
	t.Helper()
	wt := filepath.Join(rf.instancePath(), ".niwa", "worktrees", "niwa-abcd1234")
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	trustDir(t, rf.instancePath())
	moveTranscript(t, rf.home, rf.instancePath(), wt, resumeTestSessionID, withCwd(t, tAssistantEnd("claude-opus-5-5"), wt))
}

// TestResumeTranscriptRefusals: a removed worktree and a missing transcript
// refuse apart, before anything is restored or launched.
func TestResumeTranscriptRefusals(t *testing.T) {
	for _, state := range []string{retaskTranscriptGone, retaskTranscriptDirGone} {
		t.Run(state, func(t *testing.T) {
			f := newResumeFixture(t, "")
			f.writeRecord(t, f.record())
			f.writeTranscript(t, resumeTestSessionID)
			// The instance is gone too, so a resume that went on would
			// restore it.
			wt := filepath.Join(f.instancePath(), ".niwa", "worktrees", "niwa-abcd1234")
			p := moveTranscript(t, f.home, f.instancePath(), wt, resumeTestSessionID, withCwd(t, tAssistantEnd("claude-opus-5-5"), wt))
			want := []string{"is still there", p, wt}
			if state == retaskTranscriptGone {
				if err := os.Remove(p); err != nil {
					t.Fatal(err)
				}
				want = []string{"is gone, so there is nothing to resume", filepath.Dir(sessionattach.TranscriptPath(f.home, f.instancePath(), resumeTestSessionID))}
			}
			_, _, err := runResumeCmd(t, resumeTestInstance)
			if err == nil {
				t.Fatalf("resume returned no error, want the %s refusal", state)
			}
			for _, w := range want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("%q doesn't hold %q", err, w)
				}
			}
			if _, err := os.Lstat(f.instancePath()); err == nil {
				t.Error("resume restored the instance")
			}
			if calls := f.calls(t); len(calls) != 0 {
				t.Errorf("resume launched: %q", calls)
			}
		})
	}
}

// TestContinueReview_MovedTranscriptDefers: a review's settings are only at
// its instance root, so one whose transcript is in another directory's folder
// is left alone rather than woken there without them.
func TestContinueReview_MovedTranscriptDefers(t *testing.T) {
	f := newWatchContinueFixture(t, false, nil)
	wt := filepath.Join(f.inst, ".niwa", "worktrees", "widget-abcd1234")
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	trustDir(t, f.inst)
	moveTranscript(t, f.home, f.inst, wt, watchCharSessionID, withCwd(t, tAssistantEnd("claude-opus-5-5"), wt))
	before := f.recordBytes(t)
	out, _, err := f.run(t)
	if err != nil {
		t.Fatalf("continueReview: %v", err)
	}
	assertDeferLine(t, out, retaskStateUnknown)
	f.assertNothingDone(t, before)
}

// TestSweepKeepsRecordOfMovedTranscript: a reap removes a launch record only
// when no file of the session's name is left, so a moved transcript keeps it,
// and so does one niwa doesn't accept.
func TestSweepKeepsRecordOfMovedTranscript(t *testing.T) {
	for _, c := range []struct {
		name string
		dir  func(instance string) string
	}{
		{"in a worktree", func(i string) string { return filepath.Join(i, ".niwa", "worktrees", "niwa-abcd1234") }},
		{"not accepted", func(i string) string { return i + "-2" }},
	} {
		t.Run(c.name, func(t *testing.T) {
			now := time.Now().UTC()
			root, home, rec := launchRecordFixture(t, now.Add(-2*removalpass.LaunchRecordGrace))
			writeTranscript(t, root, home, rec)
			inst := filepath.Join(root, rec.InstanceName)
			dir := c.dir(inst)
			p := moveTranscript(t, home, inst, dir, rec.SessionID, withCwd(t, tAssistantEnd("claude-opus-5-5"), dir))
			if n := removalpass.SweepLaunchRecords(root, home, &bytes.Buffer{}, now); n != 0 || !launchRecordKept(t, root, rec) {
				t.Errorf("removed %d with the transcript at %s", n, p)
			}
			if err := os.Remove(p); err != nil {
				t.Fatal(err)
			}
			if n := removalpass.SweepLaunchRecords(root, home, &bytes.Buffer{}, now); n != 1 || launchRecordKept(t, root, rec) {
				t.Errorf("removed %d with the transcript gone, want 1", n)
			}
		})
	}
}

// TestSessionReadsMovedTranscript: the reads behind niwa sessions, stop and
// the removal keeps follow the transcript.
func TestSessionReadsMovedTranscript(t *testing.T) {
	f := newModeFixture(t, "auto")
	at := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	opening := transcriptTurn(at.Add(-time.Minute).Format(time.RFC3339Nano), "human", "say hello")
	f.writeTranscript(t, opening+transcriptTurn(at.Format(time.RFC3339Nano), "human", "reply"))
	inst := filepath.Join(f.root, "inst-mode")
	wt := filepath.Join(inst, ".niwa", "worktrees", "niwa-abcd1234")
	p := moveTranscript(t, enginebase.HomeDir(), inst, wt, modeTestSession, `{"type":"system","cwd":"`+wt+`"}`)

	doc, _ := f.facts(t, modeTestSession)
	if want := (clidoc.Activity{State: clidoc.ActivityAt, At: at.Format(time.RFC3339)}); doc.Activity != want {
		t.Errorf("activity = %+v, want %+v", doc.Activity, want)
	}
	if got := sessionlist.TranscriptPath(enginebase.HomeDir(), inst, modeTestSession, ""); got != p {
		t.Errorf("TranscriptPath = %s, want %s", got, p)
	}
	// With nothing to find, readers get the root's path and report it
	// missing themselves.
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if got, want := sessionlist.TranscriptPath(enginebase.HomeDir(), inst, modeTestSession, ""), sessionattach.TranscriptPath(enginebase.HomeDir(), inst, modeTestSession); got != want {
		t.Errorf("TranscriptPath = %s, want %s", got, want)
	}
}

// TestWakeReadsAMovedDialog: the wake decides whether it may clear a dialog
// from the transcript where it is, not from the instance root's folder.
func TestWakeReadsAMovedDialog(t *testing.T) {
	w, home := dialogTestRun(t)
	t.Setenv("HOME", home)
	inst := t.TempDir()
	wt := filepath.Join(inst, ".niwa", "worktrees", "niwa-abcd1234")
	writeTestFile(t, sessionattach.TranscriptPath(enginebase.HomeDir(), inst, wakeTestSession), "")
	p := moveTranscript(t, enginebase.HomeDir(), inst, wt, wakeTestSession, `{"type":"system","cwd":"`+wt+`"}`)

	answer, read := readPendingCallsFunc, ""
	readPendingCallsFunc = func(path string) ([]sources.PendingCall, error) {
		read = path
		return answer(path)
	}
	s := wakeTestSnapshot(liveWaiting)
	s.View.InstancePath = inst
	if err := w.preStop(context.Background(), s); err != nil {
		t.Fatalf("preStop = %v, want the session let through to the stop", err)
	}
	if read != p {
		t.Errorf("the dialog was read from %s, want %s", read, p)
	}
}

// TestObserverFollowsJobStateOnly: the observer finds a moved transcript
// through the job state, and never lists the project folders for one the job
// state doesn't point at.
func TestObserverFollowsJobStateOnly(t *testing.T) {
	rf := newRetaskFixture(t, stoppedWorker)
	wt := rf.addWorktree(t, "abcd1234", worktree.SessionStatusActive)
	p := moveTranscript(t, rf.home, rf.instancePath(), wt, resumeTestSessionID,
		withCwd(t, tAssistantEnd("claude-opus-5-5"), wt))
	read := func() string {
		return observerConfig(rf.home, "", io.Discard).Transcript(observe.Marker{SessionID: resumeTestSessionID, Instance: rf.instancePath()})
	}
	if got, want := read(), sessionattach.TranscriptPath(rf.home, rf.instancePath(), resumeTestSessionID); got != want {
		t.Errorf("with a job state naming the root the observer reads %s, want %s", got, want)
	}
	rf.editJobState(t, func(doc map[string]any) { doc["cwd"] = wt })
	if got := read(); got != p {
		t.Errorf("the observer reads %s, want %s", got, p)
	}
}
