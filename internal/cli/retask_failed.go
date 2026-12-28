package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/shellword"
	"github.com/tsukumogami/niwa/internal/worktree"
)

// A worker whose job state reads failed. Claude Code leaves every session that
// ran on a host this way when all of them are killed at once: listed, with no
// process and a job entry that still holds its launch options. niwa retask
// wakes one in place as it does a stopped worker. No wake niwa makes by itself
// takes one.
//
// failed alone doesn't show that nothing runs the session, since a live one
// can read failed too, so the wake is sent only when Claude Code's records of
// its running processes name neither the session nor its job.

// jobStateFailed is the job state Claude Code records for a job that failed.
const jobStateFailed = "failed"

// wakesFailed reports whether this run may wake a job that reads failed: only
// the command somebody ran does.
func (r *retaskRun) wakesFailed() bool { return r.c.Kind == retaskCallerCLI }

// failedNotWoken is the detail of the refusal of a failed job for a caller
// that doesn't wake one.
func failedNotWoken(sessionID string) string {
	return fmt.Sprintf("the job state of session %s reads failed, and niwa wakes such a session only for a niwa retask somebody runs", sessionID)
}

// checkFailed is the last check before the wake of a worker whose job state,
// read just now, is state. It passes one that doesn't read failed. For one
// that does, it refuses a caller that doesn't wake a failed job, a session a
// running process still has, and one for which that can't be told.
func (r *retaskRun) checkFailed(state string) (retaskResult, error) {
	if state != jobStateFailed {
		return r.res, nil
	}
	v := r.v
	if !r.wakesFailed() {
		return r.refuse(retaskStateUnknown, "%s%s", failedNotWoken(v.SessionID), r.stoppedSuffix())
	}
	return r.noRecordedProcess("reads failed")
}

// noRecordedProcess refuses the wake of a session a running process still has,
// and of one for which that can't be told. what is what its job state says
// that made retask look.
func (r *retaskRun) noRecordedProcess(what string) (retaskResult, error) {
	v := r.v
	again := fmt.Sprintf("run niwa retask %s <prompt> again once", shellword.Token(r.target))
	pid, err := sessionRecordedProcess(statusRecordsDirBeside(r.jobsDir), v.ShortID, v.SessionID, v.running())
	if err != nil {
		return r.refuse(retaskStateUnknown, "the job state of session %s %s, and retask can't tell whether a process of it is still running: %v; a wake would start a copy of a running session, so retask didn't wake it; %s Claude Code's records of its processes can be read%s", v.SessionID, what, err, again, r.stoppedSuffix())
	}
	if pid > 0 {
		return r.refuse(retaskStateUnknown, "the job state of session %s %s, but Claude Code's records show process %d still running it; a wake would start a copy, so retask didn't wake it; %s that process has ended%s", v.SessionID, what, pid, again, r.stoppedSuffix())
	}
	return r.res, nil
}

// sessionRecordedProcess is the pid of a running process whose record under
// sessionsDir names one of sessionIDs or the job shortID, and 0 when no
// record of a running process does. An error means it can't be told: the
// directory can't be read, or a running process's record can't. Its text names
// no path.
//
// It sees only what Claude Code recorded there. A process with no record isn't
// seen.
func sessionRecordedProcess(sessionsDir, shortID string, sessionIDs ...string) (int, error) {
	entries, err := os.ReadDir(sessionsDir)
	if err != nil {
		return 0, errors.New("the directory Claude Code records its running processes in can't be read")
	}
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok {
			continue
		}
		pid, err := strconv.Atoi(name)
		if err != nil || pid <= 0 || strconv.Itoa(pid) != name || !worktree.IsProcessAlive(pid) {
			continue
		}
		rec, err := callerplace.ReadProcessRecord(sessionsDir, pid)
		if err != nil {
			return 0, fmt.Errorf("Claude Code's record of process %d can't be read", pid)
		}
		if rec.JobID == shortID {
			return pid, nil
		}
		for _, id := range sessionIDs {
			if rec.SessionID == id {
				return pid, nil
			}
		}
	}
	return 0, nil
}

// retaskWouldTake is nil when niwa retask would take the worker t names,
// listed in rows, and otherwise retask's refusal. It runs the checks retask
// makes before it stops or wakes anything, in retask's order, and each of them
// only reads. A worker in the middle of a turn counts as one retask takes,
// since it does once the turn ends. The caller holds the instance's lock.
//
// It leaves out three checks: the delivery's Accepts, which takes the command in
// every state classify returns, the one of the launch's recorded directories,
// which resolving t already made, and the one for a program's hold, which resume
// made under this same lock.
func retaskWouldTake(ctx context.Context, t workerTarget, arg string, rows []removalpass.ClaudeSessionRow) error {
	v, err := retaskViewFor(t, arg)
	if err != nil {
		return err
	}
	// Interrupt, so classify takes a live worker in the middle of a turn
	// instead of refusing it as busy: a plain retask takes it once that turn
	// ends, and resume says so.
	r := &retaskRun{ctx: ctx, v: v, c: retaskCaller{Kind: retaskCallerCLI, Interrupt: true}, target: arg}
	if _, err := r.rereadUnderLock(); err != nil {
		return err
	}
	if _, err := r.checkHold(false); err != nil {
		return err
	}
	if _, err := r.checkBuild(); err != nil {
		return err
	}
	snap, _, err := r.classify(rows)
	if err != nil {
		return err
	}
	if _, err := r.checkOptionsAndPolicy(&snap); err != nil {
		return err
	}
	if _, err := r.checkSavedModel(snap.Options); err != nil {
		return err
	}
	if snap.State != stoppedWithEntry {
		return nil
	}
	js, err := readJobStateChecked(r.jobsDir, v.SessionID)
	if err != nil {
		_, err = r.refuse(retaskStateUnknown, "the job state of session %s can't be used: %v", v.SessionID, err)
		return err
	}
	if _, err := r.checkFailed(js.State); err != nil {
		return err
	}
	_, err = r.checkBusyState()
	return err
}

// resumeNorRetask is resume's refusal, for the reason own, of a listed worker
// that niwa retask refuses too, with refusal. It carries retask's reason, which
// may say when retask would take the worker, and adds no advice to run retask
// now.
func resumeNorRetask(arg, own string, refusal error) error {
	text := func(why string) string {
		return fmt.Sprintf("%s. niwa retask doesn't take the session as it is now either: %s", own, why)
	}
	out := &workerRefusal{Verb: verbResume, Target: arg, Detail: text(refusal.Error())}
	var wr *workerRefusal
	if errors.As(refusal, &wr) {
		out.Detail = text(wr.Detail)
		if wr.DocDetail != "" {
			out.DocDetail = text(wr.DocDetail)
		}
	}
	return out
}
