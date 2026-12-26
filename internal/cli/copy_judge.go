package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/worktree"
)

// keptSession is a session retask or resume started beside the one it was
// asked for (a copy, or a resumed job it can't finish re-keying), stopped and
// then left in place: claude rm deletes a session's job directory, and that
// directory holds work found nowhere else, is used by another process, or
// couldn't be checked for one of them.
type keptSession struct {
	// short is the session's short id, which passed safeRetaskHandle.
	short string
	// dir is the job directory, empty when the jobs root isn't known.
	dir string
	// found is what kept it, or why it couldn't be checked, one text each.
	found []string
	// losses and checks are the same for a refusal's document: work found,
	// and checks that couldn't run.
	losses []clidoc.Loss
	checks []clidoc.FailedCheck
	// ended is set for a session that had stopped by itself, so nothing
	// stopped it here.
	ended bool
	// writing is set when its process may still run, and so may still write
	// to the job directory.
	writing bool
	// inUse is set when another process uses the job directory: what a person
	// does about that process, without a final period.
	inUse string
	// maybeInUse is set when niwa couldn't tell whether another process uses
	// the job directory.
	maybeInUse bool
	// dirLeft is set when the session itself is removed and only its job
	// directory is still there: what says so and what a person does with it,
	// without a final period. Of the other fields only short and found are set
	// then, found with the first half alone.
	dirLeft string
}

// removedDirLeft is the session with short id short when err says that its
// claude rm reported success and left the job directory, and nil otherwise.
// Claude Code has no entry to remove it by any more, and no session record
// leads niwa to it, so the text sends a person to the directory itself.
func removedDirLeft(short string, err error) *keptSession {
	var left *removalpass.JobDirLeftError
	if !errors.As(err, &left) {
		return nil
	}
	next := "niwa found no unsaved work in it before the removal, and neither niwa nor Claude Code removes it later, so look in it once more and delete it by hand"
	if left.Dir == "" {
		next = fmt.Sprintf("once it can be read, look there for %s and, if it is still there, delete it by hand", short)
	}
	return &keptSession{short: short, found: []string{left.Error()}, dirLeft: left.Error() + "; " + next}
}

// uncheckedSession is a session kept because attempted didn't finish. Its
// directory is the one its short id names, which is what claude rm deletes.
func uncheckedSession(ctx context.Context, short string, check removal.CheckName, attempted, reason string) *keptSession {
	reason = removal.ScrubEvidence(reason, 400)
	docReason, ok := clidoc.Clean(reason)
	if !ok || docReason == "" {
		docReason = clidoc.UnprintableCheckValue
	}
	dir := ""
	if cc := removalpass.ClaudeCallsFrom(ctx); cc != nil && cc.JobsErr == nil {
		dir = filepath.Join(cc.JobsRoot, short)
	}
	return &keptSession{short: short, dir: dir, found: []string{reason},
		checks: []clidoc.FailedCheck{{Check: string(check), Attempted: attempted, Reason: docReason}}}
}

// inUseSession is the session with short id short kept because err says that a
// process uses its job directory, or that whether one does couldn't be told,
// and nil for any other err.
func inUseSession(ctx context.Context, short string, err error) *keptSession {
	if !removal.VetInUse(err) {
		return nil
	}
	kept := uncheckedSession(ctx, short, removal.CheckLiveness, "make sure that no process uses the job directory", err.Error())
	kept.inUse = removal.StripControls(removal.VetRemedy(err))
	// The vet names a way out only for a process it found.
	kept.maybeInUse = kept.inUse == ""
	return kept
}

// judgeExtraSession judges the job directory of s, a session stopped in the
// instance at instanceDir, by the rule every removal uses. It returns nil when
// claude rm may delete the directory, and the kept session when it holds
// unsaved work, is in use or can't be checked. Call it once the session's
// process has exited (waitExtraExited), so the session writes nothing after
// the check. A background shell it left behind isn't waited on: one that uses
// the directory keeps the session (inUseSession).
//
// An error is a job-directory vet that refused what it found, such as a
// directory another account can write to: the removal would refuse it too, and
// nothing in the directory was judged.
//
// A session with no job directory has nothing to lose, and the removal's own
// vet answers for it. So does a ctx with no ClaudeCalls, which
// RealRemoveClaudeSession refuses.
func judgeExtraSession(ctx context.Context, workspaceRoot, instanceDir string, s removalpass.ClaudeSessionRow) (*keptSession, error) {
	cc := removalpass.ClaudeCallsFrom(ctx)
	if cc == nil {
		return nil, nil
	}
	// The rule reads only a directory that passed its vet.
	if err := cc.Vet(ctx, s.SessionID, s.ID); err != nil {
		if kept := inUseSession(ctx, s.ID, err); kept != nil {
			return kept, nil
		}
		if removal.VetClass(err) == removal.KeepCouldNotCheck {
			return uncheckedSession(ctx, s.ID, removal.CheckOutside, "check who could have written into the job directory", err.Error()), nil
		}
		return nil, err
	}
	jobs, err := vettedJobDirs(cc, []removalpass.ClaudeSessionRow{s})
	if err != nil {
		return uncheckedSession(ctx, s.ID, removal.CheckOutside, "find the session's job directory", err.Error()), nil
	}
	if len(jobs) == 0 {
		return nil, nil
	}
	env := removalpass.NewRemovalEnv(workspaceRoot, enginebase.HomeDir(), os.Getenv("PATH"))
	defer env.Close()
	v := judgeJobDirsAlone(ctx, env, workspaceRoot, instanceDir, jobs)
	v = removalpass.AddJobVerdict(v, removal.Verdict{Checks: namedJobFiles(instanceDir, jobs[0])})
	if v.Kind == removal.Reap && len(v.Checks) == 0 {
		return nil, nil
	}
	// The verdict's two forms in a document are a hand removal's.
	r := &handRefusal{verdict: v}
	kept := &keptSession{short: s.ID, dir: jobs[0].Dir, losses: r.JSON(), checks: r.failedChecks()}
	for _, c := range v.Checks {
		kept.found = append(kept.found, removal.ScrubEvidence(strings.TrimPrefix(c.Evidence, jobs[0].Label()), 400))
	}
	return kept, nil
}

// namedJobFiles is the keep for each file in j that the keep record of the
// instance at instanceDir names with a job: path, such as a git-ignored one
// the rule alone lets go. The record doesn't say which session's directory it
// means, and usually it is the worker's. So a file that isn't in j says nothing
// about j, though a removal of the whole instance keeps such a file as unclear.
// A record that can't be read keeps the session, as it keeps an instance.
func namedJobFiles(instanceDir string, j removalpass.DoomedJobDir) []removal.Check {
	keep := removal.ReadKeep(removal.Base{Instance: instanceDir, JobDir: j.Dir})
	if keep.Err != nil {
		return []removal.Check{{Name: removal.CheckRecords, Class: removal.KeepCouldNotCheck, Paths: []string{removal.KeepRecordPath},
			Evidence: "the instance's keep record could not be read: " + keep.Err.Error()}}
	}
	keep.Files = slices.DeleteFunc(keep.Files, func(f removal.KeepFileRead) bool { return f.Missing() })
	return keepRecordJobFiles(keep, []removalpass.DoomedJobDir{j})
}

// waitExtraExited waits, for at most retaskSettleBound in all, until every
// process seen behind s has exited, and returns the kept session when one
// hasn't. Claude Code stops listing a process that is still writing
// (waitWorkerExited), so a check before the exit could miss what it writes.
// procs are the processes as they were before the stop. A session no listing
// showed a pid for has nothing to wait on, and is kept instead
// (unseenSession).
func waitExtraExited(ctx context.Context, s removalpass.ClaudeSessionRow, procs ...workerProcess) *keptSession {
	p, gone := waitExtraGone(ctx, procs)
	if gone {
		return nil
	}
	why := fmt.Sprintf("its process (pid %d) was still running %s after it stopped", p.pid, retaskSettleBound)
	if ctx.Err() != nil {
		why = fmt.Sprintf("the wait for its process (pid %d) to exit was cut short", p.pid)
	}
	kept := uncheckedSession(ctx, s.ID, removal.CheckSession, "wait for the session's process to exit", why)
	kept.writing = true
	return kept
}

// extraPIDAlive reports whether any process has pid, one niwa may not signal
// included. Tests replace it.
var extraPIDAlive = worktree.IsProcessAlive

// extraPIDStart reads the start time of the process that has pid now. Tests
// replace it.
var extraPIDStart = worktree.PIDStartTime

// extraProcessThere reports whether p may still run. Only two things say it is
// gone: no process has its pid, or the one that does started at another time,
// so the pid has a new owner. Being refused the signal says neither, and
// workerProcessAlive reads that as exited, so it isn't used before a delete.
func extraProcessThere(p workerProcess) bool {
	if !extraPIDAlive(p.pid) {
		return false
	}
	if p.start == 0 {
		return true
	}
	start, err := extraPIDStart(p.pid)
	return err != nil || start == 0 || start == p.start
}

// observeExtraProcess is observeWorkerProcess for an extra session, whose job
// directory is about to be deleted. A start time that can't be read doesn't
// say the process is gone: the read itself can fail. So a pid that still has
// a process is recorded without a start time, and waited on by its pid alone.
// If the system has handed that pid to another process, the wait ends at its
// bound and the session is kept, which loses nothing.
func observeExtraProcess(pid int) workerProcess {
	p := observeWorkerProcessFunc(pid)
	if p.pid <= 0 && pid > 0 && extraPIDAlive(pid) {
		return workerProcess{pid: pid}
	}
	return p
}

// waitExtraGone polls until all of procs are gone, or retaskSettleBound passes
// or ctx ends. It reports whether they are gone, and one that isn't. The bound
// covers them together, so a second process adds nothing to the longest wait.
func waitExtraGone(ctx context.Context, procs []workerProcess) (workerProcess, bool) {
	deadline := time.Now().Add(retaskSettleBound)
	for {
		i := slices.IndexFunc(procs, extraProcessThere)
		if i < 0 {
			return workerProcess{}, true
		}
		if !time.Now().Before(deadline) || retaskSleep(ctx, retaskSettlePoll) != nil {
			return procs[i], false
		}
	}
}

// sightExtraProcess lists until s shows a pid, for at most retaskSettleBound,
// and returns the row as last listed. It returns false once Claude Code no
// longer lists s, or lists it under another short id, which the row then
// shows. A session being launched can be listed before it
// has a pid, and one that stopped by itself never shows one again.
func sightExtraProcess(ctx context.Context, s removalpass.ClaudeSessionRow) (removalpass.ClaudeSessionRow, bool) {
	deadline := time.Now().Add(retaskSettleBound)
	for s.PID == 0 && time.Now().Before(deadline) && retaskSleep(ctx, retaskSettlePoll) == nil {
		rows, err := removalpass.ListClaudeSessionsFunc(ctx)
		if err != nil {
			continue
		}
		row, ok := findSessionRow(rows, s.SessionID)
		if !ok {
			return s, false
		}
		if row.ID != s.ID {
			return row, false
		}
		s = row
	}
	return s, true
}

// unseenSession is s kept because no listing showed its process, so nothing
// says the process has exited.
func unseenSession(ctx context.Context, s removalpass.ClaudeSessionRow) *keptSession {
	kept := uncheckedSession(ctx, s.ID, removal.CheckSession, "wait for the session's process to exit",
		"niwa never saw its process, so it can't tell whether it has finished writing")
	kept.writing = true
	return kept
}

// lookFirst ends the reason an extra session was left before its job directory
// was judged, since the refusal goes on to ask a person to remove it.
const lookFirst = "; look in its job directory for unsaved work before removing it, since niwa didn't"

// holdsWork reports whether unsaved work was found, as opposed to a check that
// couldn't run.
func (k *keptSession) holdsWork() bool { return len(k.losses) > 0 }

// why says why the session was left in place.
func (k *keptSession) why() string {
	dir := "its job directory"
	if k.dir != "" {
		dir += " (" + safeText(k.dir) + ")"
	}
	found := strings.TrimSuffix(strings.Join(k.found, "; "), ".")
	if k.holdsWork() {
		return fmt.Sprintf("removing it would delete %s, which holds work niwa didn't find anywhere else: %s", dir, found)
	}
	if k.inUse != "" {
		return fmt.Sprintf("removing it would delete %s, which is still in use: %s", dir, found)
	}
	if k.maybeInUse {
		return fmt.Sprintf("removing it would delete %s, which a process may still use: %s", dir, found)
	}
	return fmt.Sprintf("removing it would delete %s, which niwa couldn't check for unsaved work: %s", dir, found)
}

// wayOut says how to save the work and remove the session afterwards.
func (k *keptSession) wayOut() string {
	save := "First save"
	switch {
	case k.inUse != "":
		save = k.inUse + ". Next save"
	case k.maybeInUse:
		save = "First make sure that no process uses that directory. Next save"
	case k.writing:
		save = "First make sure its process has exited, since it could still write there. Next save"
	}
	return fmt.Sprintf("%s what is worth keeping there: commit and push it, or copy it somewhere else. Then a person removes the session in Claude Code (short id %s); no niwa command reaches it, since it has no session record.", save, k.short)
}

// keptRefusal is a refusal that left sessions in place: the refusal, with
// what each one holds as the document's losses, removal_answer and checks.
type keptRefusal struct {
	error
	kept []*keptSession
}

// withKept is err carrying kept, or err itself when nothing was kept.
func withKept(err error, kept []*keptSession) error {
	if err == nil || len(kept) == 0 {
		return err
	}
	return &keptRefusal{error: err, kept: kept}
}

func (e *keptRefusal) Unwrap() error { return e.error }

// RefusalLosses is the unsaved work in every kept session.
func (e *keptRefusal) RefusalLosses() []clidoc.Loss {
	var out []clidoc.Loss
	for _, k := range e.kept {
		out = append(out, k.losses...)
	}
	return out
}

// RefusalRecords is empty: a kept session has no niwa record.
func (e *keptRefusal) RefusalRecords() []clidoc.RecordOutcome { return nil }

// RefusalAnswer is held when any kept session holds work, and
// could-not-check when each was kept only because a check couldn't run.
func (e *keptRefusal) RefusalAnswer() string {
	return clidoc.Combine(len(e.RefusalLosses()) > 0, len(e.RefusalChecks()) > 0)
}

// RefusalChecks is every check of a kept session that couldn't run.
func (e *keptRefusal) RefusalChecks() []clidoc.FailedCheck {
	var out []clidoc.FailedCheck
	for _, k := range e.kept {
		out = append(out, k.checks...)
	}
	return out
}
