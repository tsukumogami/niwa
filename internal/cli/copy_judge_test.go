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

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/testutil/claudestub"
	"github.com/tsukumogami/niwa/internal/worktree"
)

// assertKeptDocument checks a --json refusal over one kept session: the word,
// the short id and directory a person needs, and the work or the failed check
// as members of their own.
func assertKeptDocument(t *testing.T, stdout, short, jobDir, answer string) clidoc.Refusal {
	t.Helper()
	doc := decodeRefusal(t, []byte(stdout))
	if doc.Reason != retaskCopyKept {
		t.Errorf("reason = %q, want %s", doc.Reason, retaskCopyKept)
	}
	if doc.RemovalAnswer != answer {
		t.Errorf("removal_answer = %q, want %q", doc.RemovalAnswer, answer)
	}
	wantLosses := answer == clidoc.AnswerHeld
	if (len(doc.Losses) > 0) != wantLosses || (len(doc.Checks) > 0) == wantLosses {
		t.Errorf("answer %s with losses %+v and checks %+v", answer, doc.Losses, doc.Checks)
	}
	for _, want := range []string{"short id " + short, jobDir, "commit and push it, or copy it somewhere else", "a person removes the session"} {
		if !strings.Contains(doc.Detail, want) {
			t.Errorf("detail lacks %q: %s", want, doc.Detail)
		}
	}
	return doc
}

// noProcessBehindPIDs makes every listed pid one with no process behind it, so
// a made-up pid never reads as a process of this machine.
func noProcessBehindPIDs(t *testing.T) {
	t.Helper()
	prevObserve, prevAlive := observeWorkerProcessFunc, extraPIDAlive
	t.Cleanup(func() { observeWorkerProcessFunc, extraPIDAlive = prevObserve, prevAlive })
	observeWorkerProcessFunc = func(int) workerProcess { return workerProcess{} }
	extraPIDAlive = func(int) bool { return false }
}

// namedInRefusal is what a refusal has to name of w's work.
func namedInRefusal(w copyWork) string {
	if w.kept == "notes.txt" {
		return w.kept
	}
	return "never-pushed"
}

func untrackedCopyWork() copyWork { return unsavedCopyWork()[0] }

func TestRetaskSaysWhatAKeptCopyHolds(t *testing.T) {
	jobDir := func() string { return filepath.Join(testJobsRoot(), stubCopyShort) }
	run := func(t *testing.T) string {
		t.Helper()
		stdout, _, code, err := runRetaskCommandLine(t, []string{"--" + retaskJSONFlag, resumeTestInstance, retaskTestPrompt})
		if err == nil || code != 1 {
			t.Fatalf("retask --json: exit %d, %v; want a refusal that exits 1", code, err)
		}
		return stdout
	}
	for _, w := range unsavedCopyWork() {
		t.Run(w.name, func(t *testing.T) {
			rf := copyingRetask(t)
			place, _ := w.prepare(t, rf.root, jobDir())
			beforeStopOf(t, stubCopyShort, place)
			doc := assertKeptDocument(t, run(t), stubCopyShort, jobDir(), clidoc.AnswerHeld)
			// The repository, the work, and the session to go on with.
			for _, want := range []string{"copywork", namedInRefusal(w), resumeTestSessionID} {
				if !strings.Contains(doc.Detail, want) {
					t.Errorf("detail doesn't name %s: %s", want, doc.Detail)
				}
			}
		})
	}
	t.Run("a directory that can't be read", func(t *testing.T) {
		copyingRetask(t)
		beforeStopOf(t, stubCopyShort, lockedDir(t, jobDir()))
		assertKeptDocument(t, run(t), stubCopyShort, jobDir(), clidoc.AnswerCouldNotCheck)
	})
}

func TestResumeSaysWhatAKeptJobHolds(t *testing.T) {
	short := lifecycleNewID[:8]
	run := func(t *testing.T) string {
		t.Helper()
		stdout, _, err := runResumeJSON(t, resumeTestInstance, retaskTestPrompt)
		if err == nil {
			t.Fatal("a resume whose state move failed succeeded")
		}
		if strings.Contains(err.Error(), "left running") {
			t.Errorf("the refusal says a stopped job is running: %v", err)
		}
		return stdout
	}
	for _, w := range unsavedCopyWork() {
		t.Run(w.name, func(t *testing.T) {
			f, _, jobDir := unfinishableResume(t)
			place, _ := w.prepare(t, f.root, jobDir)
			beforeStopOf(t, short, place)
			doc := assertKeptDocument(t, run(t), short, jobDir, clidoc.AnswerHeld)
			for _, want := range []string{"copywork", namedInRefusal(w), "stays resumable under " + resumeTestSessionID} {
				if !strings.Contains(doc.Detail, want) {
					t.Errorf("detail lacks %q: %s", want, doc.Detail)
				}
			}
		})
	}
	t.Run("a directory that can't be read", func(t *testing.T) {
		_, _, jobDir := unfinishableResume(t)
		beforeStopOf(t, short, lockedDir(t, jobDir))
		assertKeptDocument(t, run(t), short, jobDir, clidoc.AnswerCouldNotCheck)
	})
}

// While a kept copy is there, another retask neither starts a second copy nor
// touches the kept one.
func TestRetaskAgainLeavesAKeptCopyAlone(t *testing.T) {
	rf := copyingRetask(t)
	place, clone := untrackedCopyWork().prepare(t, rf.root, filepath.Join(testJobsRoot(), stubCopyShort))
	beforeStopOf(t, stubCopyShort, place)
	_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
	assertRefusal(t, err, resumeTestInstance, retaskCopyKept)
	stops, rms, wakes := actionCount(rf.stubCalls(t))

	_, _, err = rf.run(t, resumeTestInstance, retaskTestPrompt)
	msg := assertRefusal(t, err, resumeTestInstance, retaskStraySession)
	if !strings.Contains(msg, stubCopyShort) {
		t.Errorf("the refusal doesn't name the kept copy: %s", msg)
	}
	if s, r, w := actionCount(rf.stubCalls(t)); s != stops || r != rms || w != wakes {
		t.Errorf("the second retask made %d stop, %d rm and %d wake calls, want none", s-stops, r-rms, w-wakes)
	}
	if _, err := os.Lstat(filepath.Join(clone, "notes.txt")); err != nil {
		t.Errorf("the kept copy's work is gone: %v", err)
	}
}

// slowExit makes the process behind the row last seen before short's stop
// outlive that stop by polls checks of it, and runs atExit as it exits.
func slowExit(t *testing.T, short string, polls int, atExit func()) {
	t.Helper()
	prevObserve := observeWorkerProcessFunc
	t.Cleanup(func() { observeWorkerProcessFunc = prevObserve })
	last, slow := 0, 0
	observeWorkerProcessFunc = func(pid int) workerProcess {
		last = pid
		if pid <= 0 {
			return workerProcess{}
		}
		return workerProcess{pid: pid, start: 1}
	}
	beforeStopOf(t, short, func() { slow = last })
	extraProcessesAre(t, 1, func(pid int) bool {
		if pid != slow || slow == 0 {
			return false
		}
		if polls > 0 {
			polls--
			return true
		}
		if atExit != nil {
			atExit()
			atExit = nil
		}
		return false
	})
}

// shortSettle makes retask give up quickly on a process that stays. The stub
// drops a stopped session's pid from its next listing (by default it shows it
// for two more), so the listing settles on its first read however slow the
// runner is, and only the wait for the process can pass the bound.
func shortSettle(t *testing.T, rf *retaskFixture) {
	t.Helper()
	shortenRetaskBounds(t, 100*time.Millisecond, 5*time.Second)
	setKnob(t, rf, "SETTLE_LISTINGS", "0")
}

// extraProcessesAre has alive answer for every pid an extra session showed,
// each with the start time start.
func extraProcessesAre(t *testing.T, start int64, alive func(pid int) bool) {
	t.Helper()
	prevAlive, prevStart := extraPIDAlive, extraPIDStart
	t.Cleanup(func() { extraPIDAlive, extraPIDStart = prevAlive, prevStart })
	extraPIDAlive = alive
	extraPIDStart = func(int) (int64, error) { return start, nil }
}

// Claude Code stops listing a session while its process still writes, so the
// check waits for the exit: work written until then keeps the session.
func TestACopyIsJudgedOnlyOnceItsProcessHasExited(t *testing.T) {
	t.Run("retask", func(t *testing.T) {
		rf := copyingRetask(t)
		place, clone := untrackedCopyWork().prepare(t, rf.root, filepath.Join(testJobsRoot(), stubCopyShort))
		slowExit(t, stubCopyShort, 3, place)
		_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
		assertRefusal(t, err, resumeTestInstance, retaskCopyKept)
		if _, err := os.Lstat(filepath.Join(clone, "notes.txt")); err != nil {
			t.Errorf("the work is gone: %v", err)
		}
	})
	t.Run("resume", func(t *testing.T) {
		f, jobs, jobDir := unfinishableResume(t)
		shortenRetaskBounds(t, time.Second, time.Second)
		place, _ := untrackedCopyWork().prepare(t, f.root, jobDir)
		slowExit(t, lifecycleNewID[:8], 3, place)
		stdout, _, _ := runResumeJSON(t, resumeTestInstance, retaskTestPrompt)
		assertKeptDocument(t, stdout, lifecycleNewID[:8], jobDir, clidoc.AnswerHeld)
		if len(jobs.removed) != 0 {
			t.Errorf("claude rm ran for %q, want no call", jobs.removed)
		}
	})
}

// A copy that stops by itself between the listing that found it and the one
// before its removal shows no pid in the second, and its process can still be
// writing: the check waits for the process the first listing showed.
func TestACopyThatStoppedByItselfIsJudgedOnceItsProcessHasExited(t *testing.T) {
	rf := newRetaskFixture(t, nil)
	shortenRetaskBounds(t, time.Second, time.Second)
	stopped := removalpass.ClaudeSessionRow{ID: stubCopyShort, SessionID: "c0de0001-0001-4001-8001-000000000001", Cwd: rf.instancePath()}
	seen := stopped
	seen.PID = 4242
	place, clone := untrackedCopyWork().prepare(t, rf.root, filepath.Join(testJobsRoot(), stubCopyShort))
	scriptedList(t, []removalpass.ClaudeSessionRow{stopped})
	prevObserve, prevRemove := observeWorkerProcessFunc, removalpass.RemoveClaudeSessionFunc
	t.Cleanup(func() {
		observeWorkerProcessFunc, removalpass.RemoveClaudeSessionFunc = prevObserve, prevRemove
	})
	observeWorkerProcessFunc = func(pid int) workerProcess { return workerProcess{pid: pid, start: 1} }
	polls := 0
	extraProcessesAre(t, 1, func(pid int) bool {
		if polls++; pid == seen.PID && polls <= 3 {
			return true
		}
		if polls == 4 {
			place()
		}
		return false
	})
	removed := 0
	removalpass.RemoveClaudeSessionFunc = func(context.Context, string) (string, error) {
		removed++
		return "", nil
	}

	cc := newClaudeCalls(rf.root)
	defer cc.Close()
	r := &retaskRun{
		ctx:    removalpass.WithClaudeCalls(context.Background(), cc),
		v:      workerView{SessionID: resumeTestSessionID, ShortID: retaskTestShort, InstancePath: rf.instancePath(), Root: rf.root},
		target: resumeTestInstance,
	}
	gone, why, kept := r.removeCopy(seen, map[string]bool{resumeTestSessionID: true})
	if gone || kept == nil || !kept.holdsWork() {
		t.Fatalf("gone %v, left because %q, kept %+v, want the copy kept for its work", gone, why, kept)
	}
	if !kept.ended {
		t.Error("the copy is reported as stopped by retask, want as one that had already stopped")
	}
	if removed != 0 {
		t.Errorf("%d claude rm calls, want none", removed)
	}
	if _, err := os.Lstat(filepath.Join(clone, "notes.txt")); err != nil {
		t.Errorf("the work is gone: %v", err)
	}
}

// A session no listing shows a pid for may still be writing, and niwa can't
// tell: it is kept, though its directory holds nothing.
func TestASessionWhoseProcessWasNeverSeenIsKept(t *testing.T) {
	const never = "niwa never saw its process"
	t.Run("retask", func(t *testing.T) {
		rf := newRetaskFixture(t, nil)
		shortenRetaskBounds(t, 50*time.Millisecond, time.Second)
		cp := removalpass.ClaudeSessionRow{ID: stubCopyShort, SessionID: "c0de0001-0001-4001-8001-000000000001", Cwd: rf.instancePath()}
		scriptedList(t, []removalpass.ClaudeSessionRow{cp})
		r := &retaskRun{ctx: context.Background(), v: workerView{SessionID: resumeTestSessionID, ShortID: retaskTestShort, InstancePath: rf.instancePath(), Root: rf.root}, target: resumeTestInstance}
		_, err := r.handleCopies([]removalpass.ClaudeSessionRow{cp}, map[string]bool{resumeTestSessionID: true})
		msg := assertRefusal(t, err, resumeTestInstance, retaskCopyKept)
		for _, want := range []string{never, "had already stopped, and retask left it in place"} {
			if !strings.Contains(msg, want) {
				t.Errorf("the refusal lacks %q: %s", want, msg)
			}
		}
		if n := claudestub.Count(rf.stubCalls(t), "rm"); n != 0 {
			t.Errorf("%d claude rm calls, want none", n)
		}
	})
	t.Run("resume", func(t *testing.T) {
		_, jobs, _ := unfinishableResume(t)
		shortenRetaskBounds(t, 50*time.Millisecond, time.Second)
		hidePIDs(t, func() bool { return true })
		stdout, _, _ := runResumeJSON(t, resumeTestInstance, retaskTestPrompt)
		doc := decodeRefusal(t, []byte(stdout))
		if doc.Reason != retaskCopyKept || doc.RemovalAnswer != clidoc.AnswerCouldNotCheck || !strings.Contains(stdout, never) {
			t.Errorf("refusal %s, want copy-kept naming a process never seen", stdout)
		}
		if len(jobs.removed) != 0 {
			t.Errorf("claude rm ran for %q, want no call", jobs.removed)
		}
	})
}

// A session still being launched is listed before it has a pid. It isn't one
// whose process is never seen: niwa looks again, then removes it when it holds
// nothing.
func TestASessionListedBeforeItsPIDIsRemoved(t *testing.T) {
	hideFirst := func(t *testing.T) {
		n := 0
		hidePIDs(t, func() bool { n++; return n <= 3 })
	}
	t.Run("retask", func(t *testing.T) {
		rf := copyingRetask(t)
		// The worker's own listings show its pid; only the copy's don't.
		hideFirst(t)
		_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
		assertRefusal(t, err, resumeTestInstance, retaskCopyStarted)
	})
	t.Run("resume", func(t *testing.T) {
		_, jobs, _ := unfinishableResume(t)
		shortenRetaskBounds(t, 5*time.Second, time.Second)
		hideFirst(t)
		if _, _, err := runResumeJSON(t, resumeTestInstance, retaskTestPrompt); err == nil {
			t.Error("the resume reported no failure")
		}
		if len(jobs.removed) != 1 {
			t.Errorf("claude rm ran for %q, want the resumed job", jobs.removed)
		}
	})
}

// hidePIDs lists the extra sessions of both commands with no pid and no status
// while hide, asked once per listing that holds one, says so.
func hidePIDs(t *testing.T, hide func() bool) {
	t.Helper()
	prev := removalpass.ListClaudeSessionsFunc
	t.Cleanup(func() { removalpass.ListClaudeSessionsFunc = prev })
	removalpass.ListClaudeSessionsFunc = func(ctx context.Context) ([]removalpass.ClaudeSessionRow, error) {
		rows, err := prev(ctx)
		rows = slices.Clone(rows)
		for i := range rows {
			if (rows[i].ID == stubCopyShort || rows[i].ID == lifecycleNewID[:8]) && hide() {
				rows[i].PID, rows[i].Status = 0, ""
			}
		}
		return rows, err
	}
}

// A process that never exits within the bound keeps the session: the wait
// ends, and nothing is removed under a session that may still write.
func TestACopyWhoseProcessStaysIsKept(t *testing.T) {
	const forever = 1 << 30
	t.Run("retask", func(t *testing.T) {
		rf := copyingRetask(t)
		shortSettle(t, rf)
		slowExit(t, stubCopyShort, forever, nil)
		_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
		msg := assertRefusal(t, err, resumeTestInstance, retaskCopyKept)
		for _, want := range []string{"still running", "First make sure its process has exited", filepath.Join(testJobsRoot(), stubCopyShort)} {
			if !strings.Contains(msg, want) {
				t.Errorf("the refusal lacks %q: %s", want, msg)
			}
		}
		if _, rms, _ := actionCount(rf.stubCalls(t)); rms != 0 {
			t.Errorf("%d claude rm calls, want none", rms)
		}
	})
	t.Run("resume", func(t *testing.T) {
		_, jobs, _ := unfinishableResume(t)
		shortenRetaskBounds(t, 100*time.Millisecond, time.Second)
		slowExit(t, lifecycleNewID[:8], forever, nil)
		stdout, _, _ := runResumeJSON(t, resumeTestInstance, retaskTestPrompt)
		doc := decodeRefusal(t, []byte(stdout))
		if doc.Reason != retaskCopyKept || doc.RemovalAnswer != clidoc.AnswerCouldNotCheck || len(doc.Checks) != 1 {
			t.Errorf("refusal %+v, want copy-kept over one check that couldn't run", doc)
		}
		if len(jobs.removed) != 0 {
			t.Errorf("claude rm ran for %q, want no call", jobs.removed)
		}
	})
}

// With one copy kept and another that couldn't be removed the word is
// copy-left, and the kept one is still named with its work and its way out.
func TestRetaskNamesAKeptCopyBesideOneLeft(t *testing.T) {
	rf := newRetaskFixture(t, nil)
	inst := rf.instancePath()
	row := func(short, sid string) removalpass.ClaudeSessionRow {
		return removalpass.ClaudeSessionRow{ID: short, SessionID: sid, Cwd: inst}
	}
	kept := row(stubCopyShort, "c0de0001-0001-4001-8001-000000000001")
	left := row("c0de0002", "c0de0002-0002-4002-8002-000000000002")
	jobDir := filepath.Join(testJobsRoot(), kept.ID)
	place, clone := untrackedCopyWork().prepare(t, rf.root, jobDir)
	place()
	scriptedList(t, []removalpass.ClaudeSessionRow{kept, left})
	prev := removalpass.RemoveClaudeSessionFunc
	t.Cleanup(func() { removalpass.RemoveClaudeSessionFunc = prev })
	var asked []string
	removalpass.RemoveClaudeSessionFunc = func(_ context.Context, id string) (string, error) {
		asked = append(asked, id)
		return "", errors.New("exit status 1")
	}

	cc := newClaudeCalls(rf.root)
	defer cc.Close()
	r := &retaskRun{
		ctx:    removalpass.WithClaudeCalls(context.Background(), cc),
		v:      workerView{SessionID: resumeTestSessionID, ShortID: retaskTestShort, InstancePath: inst, Root: rf.root},
		target: resumeTestInstance,
	}
	// Both had a pid when the wake's listing found them, and none behind it now.
	noProcessBehindPIDs(t)
	kept.PID, left.PID = 4242, 4243
	res, err := r.handleCopies([]removalpass.ClaudeSessionRow{kept, left}, map[string]bool{resumeTestSessionID: true})
	msg := assertRefusal(t, err, resumeTestInstance, retaskCopyLeft)
	for _, want := range []string{"\nshort id " + left.ID, "copy with short id " + kept.ID, jobDir, "copywork", "commit and push it, or copy it somewhere else"} {
		if !strings.Contains(msg, want) {
			t.Errorf("the refusal lacks %q: %s", want, msg)
		}
	}
	if strings.Contains(msg, "\nshort id "+kept.ID) {
		t.Errorf("the kept copy is listed among those to stop and remove: %s", msg)
	}
	if res.CopyID != left.ID {
		t.Errorf("CopyID = %q, want the copy to remove, %s", res.CopyID, left.ID)
	}
	if len(asked) != 1 || asked[0] != left.ID {
		t.Errorf("claude rm ran for %q, want %s alone", asked, left.ID)
	}
	var k *keptRefusal
	if !errors.As(err, &k) || len(k.RefusalLosses()) == 0 || k.RefusalAnswer() != clidoc.AnswerHeld {
		t.Errorf("the refusal carries no losses for the kept copy: %+v", k)
	}
	if _, err := os.Lstat(filepath.Join(clone, "notes.txt")); err != nil {
		t.Errorf("the kept copy's work is gone: %v", err)
	}
}

// The unchecked reason reaches a document cleaned, whatever it held.
func TestUncheckedSessionCleansItsReason(t *testing.T) {
	k := uncheckedSession(context.Background(), stubCopyShort, removal.CheckOutside, "read it", "")
	if len(k.checks) != 1 || k.checks[0].Reason != clidoc.UnprintableCheckValue {
		t.Errorf("checks = %+v, want the stand-in for a reason with nothing to print", k.checks)
	}
}

// A resumed job whose clone holds nothing of its own is judged and removed.
func TestResumeRemovesAJobWithACleanClone(t *testing.T) {
	f, jobs, jobDir := unfinishableResume(t)
	place, _ := copyWork{}.prepare(t, f.root, jobDir)
	beforeStopOf(t, lifecycleNewID[:8], place)
	if _, _, err := runResumeJSON(t, resumeTestInstance, retaskTestPrompt); err == nil {
		t.Fatal("a resume whose state move failed succeeded")
	}
	if len(jobs.removed) != 1 {
		t.Errorf("claude rm ran for %q, want the resumed job", jobs.removed)
	}
}

// unreadableStart makes the start time of every listed pid unreadable while a
// process stays behind it for polls checks, and runs atExit as it goes.
func unreadableStart(t *testing.T, polls int, atExit func()) {
	t.Helper()
	noProcessBehindPIDs(t)
	extraPIDAlive = func(int) bool {
		if polls > 0 {
			polls--
			return true
		}
		if atExit != nil {
			atExit()
			atExit = nil
		}
		return false
	}
}

// A start time that can't be read doesn't say the process is gone: niwa waits
// on the pid, and keeps the session when it never goes.
func TestAProcessWhoseStartCantBeReadIsWaitedOn(t *testing.T) {
	const forever = 1 << 30
	t.Run("retask judges after the exit", func(t *testing.T) {
		rf := copyingRetask(t)
		place, clone := untrackedCopyWork().prepare(t, rf.root, filepath.Join(testJobsRoot(), stubCopyShort))
		unreadableStart(t, 4, place)
		_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
		assertRefusal(t, err, resumeTestInstance, retaskCopyKept)
		if _, err := os.Lstat(filepath.Join(clone, "notes.txt")); err != nil {
			t.Errorf("the work is gone: %v", err)
		}
	})
	t.Run("retask keeps one that stays", func(t *testing.T) {
		rf := copyingRetask(t)
		shortSettle(t, rf)
		unreadableStart(t, forever, nil)
		_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
		if msg := assertRefusal(t, err, resumeTestInstance, retaskCopyKept); !strings.Contains(msg, "still running") {
			t.Errorf("the refusal doesn't say the process was still running: %s", msg)
		}
	})
	t.Run("resume keeps one that stays", func(t *testing.T) {
		_, jobs, _ := unfinishableResume(t)
		shortenRetaskBounds(t, 100*time.Millisecond, time.Second)
		unreadableStart(t, forever, nil)
		stdout, _, _ := runResumeJSON(t, resumeTestInstance, retaskTestPrompt)
		if doc := decodeRefusal(t, []byte(stdout)); doc.Reason != retaskCopyKept || doc.RemovalAnswer != clidoc.AnswerCouldNotCheck {
			t.Errorf("refusal %+v, want copy-kept over a check that couldn't run", doc)
		}
		if len(jobs.removed) != 0 {
			t.Errorf("claude rm ran for %q, want no call", jobs.removed)
		}
	})
}

// behindInit puts pid 1 behind every listed pid: a process that never exits
// here and that niwa may not signal. startOff is added to its start time.
func behindInit(t *testing.T, startOff int64) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root may signal pid 1")
	}
	init := observeWorkerProcess(1)
	if init.pid != 1 {
		t.Skip("the start time of pid 1 can't be read here")
	}
	init.start += startOff
	prevObserve, prevAlive, prevExtra := observeWorkerProcessFunc, workerProcessAlive, extraPIDAlive
	t.Cleanup(func() {
		observeWorkerProcessFunc, workerProcessAlive, extraPIDAlive = prevObserve, prevAlive, prevExtra
	})
	observeWorkerProcessFunc = func(int) workerProcess { return init }
	// The real checks, which the fixtures may have replaced.
	workerProcessAlive, extraPIDAlive = worktree.IsPIDAlive, worktree.IsProcessAlive
}

// A process niwa may not signal hasn't exited: the session is kept, since it
// could still be writing. A start time that differs says the pid has a new
// owner, so the session's own process is gone.
func TestAProcessNiwaMayNotSignalIsNotTakenForExited(t *testing.T) {
	t.Run("retask keeps the copy", func(t *testing.T) {
		rf := copyingRetask(t)
		shortSettle(t, rf)
		behindInit(t, 0)
		_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
		if msg := assertRefusal(t, err, resumeTestInstance, retaskCopyKept); !strings.Contains(msg, "still running") {
			t.Errorf("the refusal doesn't say the process was still running: %s", msg)
		}
		if _, rms, _ := actionCount(rf.stubCalls(t)); rms != 0 {
			t.Errorf("%d claude rm calls, want none", rms)
		}
	})
	t.Run("resume keeps the job", func(t *testing.T) {
		_, jobs, _ := unfinishableResume(t)
		shortenRetaskBounds(t, 100*time.Millisecond, time.Second)
		behindInit(t, 0)
		stdout, _, _ := runResumeJSON(t, resumeTestInstance, retaskTestPrompt)
		if len(jobs.removed) != 0 {
			t.Errorf("claude rm ran for %q, want no call", jobs.removed)
		}
		if doc := decodeRefusal(t, []byte(stdout)); doc.Reason != retaskCopyKept || doc.RemovalAnswer != clidoc.AnswerCouldNotCheck {
			t.Errorf("refusal %+v, want copy-kept over a check that couldn't run", doc)
		}
	})
	t.Run("retask removes the copy once its pid has a new owner", func(t *testing.T) {
		rf := copyingRetask(t)
		shortSettle(t, rf)
		behindInit(t, 1)
		if _, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err == nil {
			t.Fatal("retask reported a wake that started a copy as delivered")
		}
		if _, rms, _ := actionCount(rf.stubCalls(t)); rms != 1 {
			t.Errorf("%d claude rm calls, want one", rms)
		}
	})
	t.Run("resume removes the job once its pid has a new owner", func(t *testing.T) {
		_, jobs, _ := unfinishableResume(t)
		shortenRetaskBounds(t, 100*time.Millisecond, time.Second)
		behindInit(t, 1)
		_, _, _ = runResumeJSON(t, resumeTestInstance, retaskTestPrompt)
		if len(jobs.removed) != 1 {
			t.Errorf("claude rm ran for %q, want the resumed job", jobs.removed)
		}
	})
}

func TestExtraProcessThere(t *testing.T) {
	unreadable := errors.New("no such file or directory")
	for _, c := range []struct {
		name            string
		alive           bool
		recorded, start int64
		err             error
		want            bool
	}{
		{"no process has the pid", false, 5, 5, nil, false},
		{"the same start time", true, 5, 5, nil, true},
		{"another start time", true, 5, 6, nil, false},
		{"a start time that can't be read now", true, 5, 0, unreadable, true},
		{"a start time read as nothing", true, 5, 0, nil, true},
		{"no start time recorded", true, 0, 6, nil, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			extraProcessesAre(t, c.start, func(int) bool { return c.alive })
			if c.err != nil {
				extraPIDStart = func(int) (int64, error) { return 0, c.err }
			}
			if got := extraProcessThere(workerProcess{pid: 4242, start: c.recorded}); got != c.want {
				t.Errorf("extraProcessThere = %v, want %v", got, c.want)
			}
		})
	}
}

// A wait a cancelled command cut short doesn't claim the whole bound passed.
func TestAWaitCutShortSaysSo(t *testing.T) {
	unreadableStart(t, 1<<30, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	kept := waitExtraExited(ctx, removalpass.ClaudeSessionRow{ID: stubCopyShort}, observeExtraProcess(4242))
	if kept == nil || !strings.Contains(kept.why(), "cut short") || strings.Contains(kept.why(), "still running") {
		t.Fatalf("kept = %+v, want the session kept because the wait was cut short", kept)
	}
}

// A copy left before its job directory was judged is one a person is asked to
// remove, so the reason tells them to look for unsaved work first.
func TestACopyLeftUnjudgedSaysToLookFirst(t *testing.T) {
	rf := newRetaskFixture(t, nil)
	noProcessBehindPIDs(t)
	cp := removalpass.ClaudeSessionRow{ID: stubCopyShort, SessionID: "c0de0001-0001-4001-8001-000000000001", Cwd: rf.instancePath(), PID: 4242}
	scriptedList(t, []removalpass.ClaudeSessionRow{cp})
	prev := stopSessionFunc
	t.Cleanup(func() { stopSessionFunc = prev })
	stopSessionFunc = func(context.Context, string) error { return errors.New("exit status 1") }
	r := &retaskRun{ctx: context.Background(), v: workerView{SessionID: resumeTestSessionID, ShortID: retaskTestShort, InstancePath: rf.instancePath(), Root: rf.root}, target: resumeTestInstance}
	_, err := r.handleCopies([]removalpass.ClaudeSessionRow{cp}, map[string]bool{resumeTestSessionID: true})
	msg := assertRefusal(t, err, resumeTestInstance, retaskCopyLeft)
	for _, want := range []string{"stop failed on it", "look in its job directory for unsaved work before removing it"} {
		if !strings.Contains(msg, want) {
			t.Errorf("the refusal lacks %q: %s", want, msg)
		}
	}
}

// A copy listed with a status but never a pid is one retask stops, so it isn't
// reported as one that had already stopped.
func TestACopyWithAStatusAndNoPIDIsReportedStopped(t *testing.T) {
	rf := newRetaskFixture(t, nil)
	shortenRetaskBounds(t, 50*time.Millisecond, time.Second)
	cp := removalpass.ClaudeSessionRow{ID: stubCopyShort, SessionID: "c0de0001-0001-4001-8001-000000000001", Cwd: rf.instancePath(), Status: "busy"}
	stopped := false
	prevList, prevStop := removalpass.ListClaudeSessionsFunc, stopSessionFunc
	t.Cleanup(func() { removalpass.ListClaudeSessionsFunc, stopSessionFunc = prevList, prevStop })
	removalpass.ListClaudeSessionsFunc = func(context.Context) ([]removalpass.ClaudeSessionRow, error) {
		row := cp
		if stopped {
			row.Status = ""
		}
		return []removalpass.ClaudeSessionRow{row}, nil
	}
	stopSessionFunc = func(context.Context, string) error { stopped = true; return nil }
	r := &retaskRun{ctx: context.Background(), v: workerView{SessionID: resumeTestSessionID, ShortID: retaskTestShort, InstancePath: rf.instancePath(), Root: rf.root}, target: resumeTestInstance}
	_, why, kept := r.removeCopy(cp, map[string]bool{resumeTestSessionID: true})
	if !stopped || kept == nil || kept.ended {
		t.Fatalf("stopped %v, left because %q, kept %+v; want the copy kept as one retask stopped", stopped, why, kept)
	}
}

// A copy listed as running with no pid runs in a process niwa can't see, though
// an earlier listing showed one that has exited since: it is kept unless a
// later listing shows the new process.
func TestACopyRunningInAProcessNotSeenIsKept(t *testing.T) {
	for _, c := range []struct {
		name    string
		settle  time.Duration
		shown   int // the pid listed from the third listing on
		removed int
	}{
		{"kept while no pid shows", 50 * time.Millisecond, 0, 0},
		{"removed once its new process is seen and gone", 5 * time.Second, 4343, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			rf := newRetaskFixture(t, nil)
			shortenRetaskBounds(t, c.settle, time.Second)
			noProcessBehindPIDs(t)
			row := removalpass.ClaudeSessionRow{ID: stubCopyShort, SessionID: "c0de0001-0001-4001-8001-000000000001", Cwd: rf.instancePath(), Status: "busy"}
			seen := row
			seen.PID = 4242
			listings, removed, stopped := 0, 0, false
			prevList, prevStop, prevRemove := removalpass.ListClaudeSessionsFunc, stopSessionFunc, removalpass.RemoveClaudeSessionFunc
			t.Cleanup(func() {
				removalpass.ListClaudeSessionsFunc, stopSessionFunc, removalpass.RemoveClaudeSessionFunc = prevList, prevStop, prevRemove
			})
			removalpass.ListClaudeSessionsFunc = func(context.Context) ([]removalpass.ClaudeSessionRow, error) {
				listings++
				now := row
				switch {
				case removed > 0:
					return nil, nil
				case stopped:
					now.Status = ""
				case listings > 2:
					now.PID = c.shown
				}
				return []removalpass.ClaudeSessionRow{now}, nil
			}
			stopSessionFunc = func(context.Context, string) error { stopped = true; return nil }
			removalpass.RemoveClaudeSessionFunc = func(context.Context, string) (string, error) { removed++; return "", nil }

			r := &retaskRun{ctx: context.Background(), v: workerView{SessionID: resumeTestSessionID, ShortID: retaskTestShort, InstancePath: rf.instancePath(), Root: rf.root}, target: resumeTestInstance}
			gone, why, kept := r.removeCopy(seen, map[string]bool{resumeTestSessionID: true})
			if removed != c.removed || gone != (c.removed == 1) || (kept == nil) != (c.removed == 1) {
				t.Errorf("%d claude rm calls, gone %v, left because %q, kept %+v; want %d calls", removed, gone, why, kept, c.removed)
			}
		})
	}
}

// A copy listed under one process and then under another may have two that can
// still write, so its directory is judged only once both have exited.
func TestACopySeenInTwoProcessesIsJudgedOnceBothHaveExited(t *testing.T) {
	for _, c := range []struct {
		name    string
		settle  time.Duration
		exits   bool // whether the first process ends during the wait
		removed int
	}{
		{"kept while the first still runs", 50 * time.Millisecond, false, 0},
		{"removed once the first has exited", 5 * time.Second, true, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			rf := newRetaskFixture(t, nil)
			shortenRetaskBounds(t, c.settle, time.Second)
			row := removalpass.ClaudeSessionRow{ID: stubCopyShort, SessionID: "c0de0001-0001-4001-8001-000000000001", Cwd: rf.instancePath(), PID: 4343, Status: "busy"}
			first := row
			first.PID = 4242
			polls, removed, stopped := 0, 0, false
			// The machine's own process under either pid must not be read.
			noProcessBehindPIDs(t)
			extraProcessesAre(t, 5, func(pid int) bool {
				// Both run until the stop, which ends the second at once.
				if pid != first.PID || !stopped {
					return !stopped
				}
				polls++
				return !c.exits || polls < 4
			})
			prevList, prevStop, prevRemove := removalpass.ListClaudeSessionsFunc, stopSessionFunc, removalpass.RemoveClaudeSessionFunc
			t.Cleanup(func() {
				removalpass.ListClaudeSessionsFunc, stopSessionFunc, removalpass.RemoveClaudeSessionFunc = prevList, prevStop, prevRemove
			})
			removalpass.ListClaudeSessionsFunc = func(context.Context) ([]removalpass.ClaudeSessionRow, error) {
				if removed > 0 {
					return nil, nil
				}
				now := row
				if stopped {
					now.PID, now.Status = 0, ""
				}
				return []removalpass.ClaudeSessionRow{now}, nil
			}
			stopSessionFunc = func(context.Context, string) error { stopped = true; return nil }
			removalpass.RemoveClaudeSessionFunc = func(context.Context, string) (string, error) {
				if c.exits && polls < 4 {
					t.Errorf("claude rm ran after %d looks at the first process, before it had exited", polls)
				}
				removed++
				return "", nil
			}

			r := &retaskRun{ctx: context.Background(), v: workerView{SessionID: resumeTestSessionID, ShortID: retaskTestShort, InstancePath: rf.instancePath(), Root: rf.root}, target: resumeTestInstance}
			gone, why, kept := r.removeCopy(first, map[string]bool{resumeTestSessionID: true})
			if removed != c.removed || gone != (c.removed == 1) || (kept == nil) != (c.removed == 1) {
				t.Fatalf("%d claude rm calls, gone %v, left because %q, kept %+v; want %d calls", removed, gone, why, kept, c.removed)
			}
			if kept != nil && !strings.Contains(kept.why(), "pid 4242") {
				t.Errorf("the reason doesn't name the process still running: %s", kept.why())
			}
		})
	}
}

// A job whose directory failed niwa's vet was stopped by then, and the refusal
// says so and where to look.
func TestResumeSaysAJobItCouldNotRemoveWasStopped(t *testing.T) {
	_, jobs, jobDir := unfinishableResume(t)
	// The vet refuses a link that leads out of the job directory.
	if err := os.Symlink(canonicalTempDir(t), filepath.Join(jobDir, "out")); err != nil {
		t.Fatal(err)
	}
	_, _, err := runResumeJSON(t, resumeTestInstance, retaskTestPrompt)
	if err == nil {
		t.Fatal("a resume whose state move failed succeeded")
	}
	for _, want := range []string{"the resumed job was stopped but not removed", "look in its job directory for unsaved work"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal lacks %q: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "left running") || len(jobs.removed) != 0 {
		t.Errorf("claude rm ran for %q, refusal %v", jobs.removed, err)
	}
}

// A job that comes to be listed under another short id while resume waits for
// its pid is never stopped, and the refusal doesn't claim it was removed.
func TestResumeLeavesAJobWhoseShortIDChanges(t *testing.T) {
	_, jobs, _ := unfinishableResume(t)
	shortenRetaskBounds(t, 5*time.Second, time.Second)
	prev := removalpass.ListClaudeSessionsFunc
	t.Cleanup(func() { removalpass.ListClaudeSessionsFunc = prev })
	listings := 0
	removalpass.ListClaudeSessionsFunc = func(ctx context.Context) ([]removalpass.ClaudeSessionRow, error) {
		rows, err := prev(ctx)
		rows = slices.Clone(rows)
		for i := range rows {
			if rows[i].ID != lifecycleNewID[:8] {
				continue
			}
			if listings++; listings > 1 {
				rows[i].ID = "0ther001"
			}
			rows[i].PID, rows[i].Status = 0, ""
		}
		return rows, err
	}
	_, _, err := runResumeJSON(t, resumeTestInstance, retaskTestPrompt)
	if err == nil || !strings.Contains(err.Error(), "another short id") || strings.Contains(err.Error(), "stopped and removed") {
		t.Errorf("resume = %v, want the job left because its short id changed", err)
	}
	if len(jobs.removed) != 0 {
		t.Errorf("claude rm ran for %q, want no call", jobs.removed)
	}
}

// relistAs makes the listing drop the session under short once it is stopped,
// then show it again under another short id.
func relistAs(t *testing.T, short, sessionID string) {
	t.Helper()
	prevList, prevStop := removalpass.ListClaudeSessionsFunc, stopSessionFunc
	t.Cleanup(func() { removalpass.ListClaudeSessionsFunc, stopSessionFunc = prevList, prevStop })
	stopped := false
	stopSessionFunc = func(ctx context.Context, id string) error {
		stopped = stopped || id == short
		return prevStop(ctx, id)
	}
	removalpass.ListClaudeSessionsFunc = func(ctx context.Context) ([]removalpass.ClaudeSessionRow, error) {
		rows, err := prevList(ctx)
		rows = slices.Clone(rows)
		for i := range rows {
			if stopped && rows[i].SessionID == sessionID {
				rows[i].ID = "0ther001"
			}
		}
		return rows, err
	}
}

// A session listed under another short id after the stop was neither judged
// nor removed, and the reason doesn't claim a removal.
func TestASessionRelistedAfterItsStopIsNotCalledRemoved(t *testing.T) {
	check := func(t *testing.T, why string) {
		t.Helper()
		if !strings.Contains(why, "listed it differently after the stop") || !strings.Contains(why, "look in its job directory") {
			t.Errorf("reason %q, want the changed listing and the advice to look first", why)
		}
		if strings.Contains(why, "after its removal") || strings.Contains(why, "stopped and removed") {
			t.Errorf("reason %q claims a removal that never ran", why)
		}
	}
	t.Run("retask", func(t *testing.T) {
		rf := newRetaskFixture(t, nil)
		noProcessBehindPIDs(t)
		cp := removalpass.ClaudeSessionRow{ID: stubCopyShort, SessionID: "c0de0001-0001-4001-8001-000000000001", Cwd: rf.instancePath(), PID: 4242}
		prevList, prevStop := removalpass.ListClaudeSessionsFunc, stopSessionFunc
		t.Cleanup(func() { removalpass.ListClaudeSessionsFunc, stopSessionFunc = prevList, prevStop })
		removalpass.ListClaudeSessionsFunc = func(context.Context) ([]removalpass.ClaudeSessionRow, error) {
			return []removalpass.ClaudeSessionRow{cp}, nil
		}
		stopSessionFunc = func(context.Context, string) error { return nil }
		relistAs(t, cp.ID, cp.SessionID)
		r := &retaskRun{ctx: context.Background(), v: workerView{SessionID: resumeTestSessionID, ShortID: retaskTestShort, InstancePath: rf.instancePath(), Root: rf.root}, target: resumeTestInstance}
		gone, why, kept := r.removeCopy(cp, map[string]bool{resumeTestSessionID: true})
		if gone || kept != nil {
			t.Fatalf("gone %v, kept %+v, want the copy left", gone, kept)
		}
		check(t, why)
	})
	t.Run("resume", func(t *testing.T) {
		_, jobs, _ := unfinishableResume(t)
		relistAs(t, lifecycleNewID[:8], lifecycleNewID)
		_, _, err := runResumeJSON(t, resumeTestInstance, retaskTestPrompt)
		if err == nil {
			t.Fatal("a resume whose state move failed succeeded")
		}
		check(t, err.Error())
		if len(jobs.removed) != 0 {
			t.Errorf("claude rm ran for %q, want no call", jobs.removed)
		}
	})
}

// A job Claude Code dropped before resume could stop it wasn't removed by
// niwa, and the refusal doesn't say it was.
func TestResumeSaysAJobAlreadyGoneWasNotRemoved(t *testing.T) {
	_, jobs, _ := unfinishableResume(t)
	prev := removalpass.ListClaudeSessionsFunc
	t.Cleanup(func() { removalpass.ListClaudeSessionsFunc = prev })
	removalpass.ListClaudeSessionsFunc = func(ctx context.Context) ([]removalpass.ClaudeSessionRow, error) {
		rows, err := prev(ctx)
		return slices.DeleteFunc(slices.Clone(rows), func(r removalpass.ClaudeSessionRow) bool { return r.SessionID == lifecycleNewID }), err
	}
	_, _, err := runResumeJSON(t, resumeTestInstance, retaskTestPrompt)
	if err == nil || !strings.Contains(err.Error(), "nothing to stop or remove") || strings.Contains(err.Error(), "stopped and removed") {
		t.Errorf("resume = %v, want the job reported as no longer listed", err)
	}
	if len(jobs.removed) != 0 {
		t.Errorf("claude rm ran for %q, want no call", jobs.removed)
	}
}

// The other removals keep what the instance's keep record names in a job
// directory, even where git ignores it. An ignored file nobody named still goes
// with the copy, and a named path that isn't in the copy's directory is the
// worker's, and keeps no copy.
func TestWhatTheKeepRecordNamesKeepsACopy(t *testing.T) {
	ignored := copyWork{change: func(t *testing.T, clone string) {
		writeTestFile(t, filepath.Join(clone, ".git", "info", "exclude"), "cache.bin\n/built/\n")
		writeTestFile(t, filepath.Join(clone, "cache.bin"), "built for hours\n")
		writeTestFile(t, filepath.Join(clone, "built", "out.bin"), "built for hours\n")
	}}
	naming := func(path string) func(string) string {
		return func(instance string) string {
			return fmt.Sprintf(`{"schema":"niwa.keep/v1","instance":%q,"written_at":"2026-01-02T03:04:05Z","files":[{"path":%q,"sha256":%q}]}`,
				instance, path, strings.Repeat("0", 64))
		}
	}
	for _, tc := range []struct {
		name   string
		record func(instance string) string
		// want is what the refusal names, empty when the copy goes.
		want string
	}{
		{"an ignored file it names", naming("job:tmp/copywork/cache.bin"), "cache.bin"},
		{"an ignored folder it names", naming("job:tmp/copywork/built"), "copywork/built"},
		{"a record that can't be read", func(string) string { return "not json" }, "keep record"},
		{"an ignored file nobody named", nil, ""},
		{"a file that isn't in the copy", naming("job:tmp/elsewhere.bin"), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rf := copyingRetask(t)
			if tc.record != nil {
				writeTestFile(t, filepath.Join(rf.instancePath(), removal.KeepRecordPath), tc.record(filepath.Base(rf.instancePath())))
			}
			place, clone := ignored.prepare(t, rf.root, filepath.Join(testJobsRoot(), stubCopyShort))
			beforeStopOf(t, stubCopyShort, place)
			_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
			_, serr := os.Lstat(filepath.Join(clone, "cache.bin"))
			if tc.want == "" {
				assertRefusal(t, err, resumeTestInstance, retaskCopyStarted)
				if !os.IsNotExist(serr) {
					t.Errorf("the copy's directory is still there: %v", serr)
				}
				return
			}
			if msg := assertRefusal(t, err, resumeTestInstance, retaskCopyKept); !strings.Contains(msg, tc.want) {
				t.Errorf("the refusal lacks %q: %s", tc.want, msg)
			}
			if serr != nil {
				t.Errorf("the copy's work is gone: %v", serr)
			}
		})
	}
}

// The second place resume withdraws its job, a mapping it can't write, keeps
// unsaved work too and says where the state went.
func TestResumeKeepsUnsavedWorkWhenTheMappingCantBeWritten(t *testing.T) {
	f := newLifecycleResumeFixture(t)
	seedSessionState(t, f.root, resumeTestSessionID)
	f.writeTranscript(t, lifecycleNewID)
	captureAs(t, lifecycleNewID)
	jobs := installFakeResumedJobs(t, f, lifecycleNewID)
	jobDir := sessionJobDir(t, lifecycleNewID[:8])
	failResumedMappingWrite(t)
	place, clone := untrackedCopyWork().prepare(t, f.root, jobDir)
	beforeStopOf(t, lifecycleNewID[:8], place)
	stdout, _, err := runResumeJSON(t, resumeTestInstance, retaskTestPrompt)
	if err == nil {
		t.Fatal("a resume whose mapping couldn't be written succeeded")
	}
	doc := assertKeptDocument(t, stdout, lifecycleNewID[:8], jobDir, clidoc.AnswerHeld)
	if want := "moved back to " + resumeTestSessionID; !strings.Contains(doc.Detail, want) {
		t.Errorf("detail lacks %q: %s", want, doc.Detail)
	}
	if _, err := os.Lstat(filepath.Join(clone, "notes.txt")); err != nil || len(jobs.removed) != 0 {
		t.Errorf("the work: %v; claude rm ran for %q, want no call", err, jobs.removed)
	}
}
