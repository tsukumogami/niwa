package removalpass

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The trim: a unit an acting pass keeps, whose session is gone or stopped,
// loses its idle build trees and keeps everything else. The rule names them
// (removal.Evaluate's KeepAndTrim, with Verdict.Trim); the pass removes each,
// under the unit's instance lock, in this order:
//
//  1. the workspace's apply lock, tried shared and without waiting: while a
//     root niwa apply holds it the pass trims nothing in the workspace for
//     the rest of the pass;
//  2. a fresh process listing: one that fails, or that finds a process with
//     its working directory in the tree or a file there open, keeps the tree;
//  3. the gate, [session.before_remove], with step "trim": a refusal keeps
//     the whole tree;
//  4. whether a program has a session of the instance open now, or may have:
//     either keeps the tree. It is asked again here with a read of its own,
//     although the unit was judged with it, so that the answer is the last
//     thing read before the removal;
//  5. the removal, through removal.TrimTree's no-follow walk from the
//     instance's directory descriptor. It stops at a repository or another
//     filesystem it meets and keeps what's left of the tree.
//
// A tree kept at any step is named on one "niwa: kept build tree" line. The
// unit stays whatever happens to its trees, and the pass carries on.

// trimStep is an acting pass's trim: its gate, the session ids the gate is
// told, why the gate can't be told them, when the session store couldn't be
// read, and, once an apply was found holding the apply lock, why the rest
// of the pass trims nothing.
type trimStep struct {
	gate        *RemovalGate
	sessionIDs  map[string][]string
	storeUnread string
	applyHeld   string
}

// TryApplyLockFunc tries the workspace's apply lock, shared and without
// waiting, for one trim. A variable so a test can hold it.
//
// Lock order: a root apply takes the apply lock first and then waits, for a
// bounded time, on each instance's lock (provision.TakeLock). The trim holds
// an instance's lock (trimStoppedUnit) and then tries the apply lock, the
// reverse order. That cannot deadlock only because this try never blocks and
// the apply's wait on the instance lock is bounded. Don't make either a
// blocking take.
var TryApplyLockFunc = func(workspaceRoot string) (func(), error) {
	home := enginebase.HomeDir()
	if home == "" {
		return nil, errors.New("the home directory can't be resolved")
	}
	return workspace.TryFileLockShared(workspace.ApplyLockPath(home, workspaceRoot))
}

// TrimTreeFunc removes one build tree. A variable so a test can watch the
// removals.
var TrimTreeFunc = removal.TrimTree

// newTrimStep sets up the trim for an acting pass, or returns nil when the
// workspace turns it off.
func (a *PassActor) newTrimStep(deadline time.Time) *trimStep {
	if a.Cfg != nil && !a.Cfg.Session.Removal.TrimEnabled() {
		return nil
	}
	gate := NewRemovalGate(a.Root, RemoveStepTrim, a.Out)
	gate.Deadline = deadline
	s := &trimStep{gate: gate}
	if gate.Active() {
		ids, err := SessionIDsByInstance(a.Root)
		if err != nil {
			s.storeUnread = "the instance's sessions couldn't be read: " + err.Error()
		}
		s.sessionIDs = ids
	}
	return s
}

// trimUnit removes the idle build trees a KeepAndTrim verdict names from the
// unit at instance, whose lock the caller holds, and returns how many it
// removed.
func (a *PassActor) trimUnit(name, instance string, v removal.Verdict) int {
	if a.trim == nil || a.verdictOnly || v.Kind != removal.KeepAndTrim {
		return 0
	}
	n := 0
	for _, tree := range v.Trim {
		reason, answer := a.trimTree(instance, tree)
		if reason == "" {
			n++
			fmt.Fprintf(a.Out, "niwa: trimmed %s in %s\n",
				removal.ScrubEvidence(tree, 200), removal.ScrubEvidence(name, 80))
			continue
		}
		fmt.Fprintf(a.Out, "niwa: kept build tree %s in %s: %s: %s\n",
			removal.ScrubEvidence(tree, 200), removal.ScrubEvidence(name, 80), KeptWord(answer), removal.ScrubEvidence(reason, GateReasonMax))
	}
	return n
}

// trimTree takes one build tree through the trim's steps and returns why it
// was kept with the answer that keep gives, or "" when it was removed: held
// for something found (a process using the tree, a gate's refusal with a
// reason, a session a program has open, a stop the walk made on what it found),
// could-not-check for a lock, a listing, a gate that never answered, records
// that don't tell whether a session is open, or a step that failed.
func (a *PassActor) trimTree(instance, tree string) (string, string) {
	if a.trim.storeUnread != "" {
		return a.trim.storeUnread, clidoc.AnswerCouldNotCheck
	}
	if a.trim.applyHeld != "" {
		return a.trim.applyHeld, clidoc.AnswerCouldNotCheck
	}
	if a.Ctx.Err() != nil {
		return "the pass's time ran out", clidoc.AnswerCouldNotCheck
	}
	release, err := TryApplyLockFunc(a.Root)
	if err != nil {
		if errors.Is(err, workspace.ErrLockHeld) {
			a.trim.applyHeld = fmt.Sprintf("a niwa apply holds the workspace's apply lock (%v)", err)
			return a.trim.applyHeld, clidoc.AnswerCouldNotCheck
		}
		return "could not take the workspace's apply lock: " + err.Error(), clidoc.AnswerCouldNotCheck
	}
	defer release()

	abs := filepath.Join(instance, filepath.FromSlash(strings.TrimSuffix(tree, "/")))
	fresh := ListProcessesFunc(a.Ctx, a.env)
	switch {
	case fresh == nil:
		return "no process listing was taken", clidoc.AnswerCouldNotCheck
	case fresh.Err != nil:
		return "the process listing failed: " + fresh.Err.Error(), clidoc.AnswerCouldNotCheck
	}
	if procs := fresh.Within(abs); len(procs) > 0 {
		return fmt.Sprintf("process %d is using it", procs[0].PID), clidoc.AnswerHeld
	}
	if allowed, reason := a.trim.gate.Check(abs, a.trim.sessionIDs[instance]); !allowed {
		return reason, GateAnswerOf(a.trim.gate)
	}
	if why := a.openHold(instance, nil); why.Reason != "" {
		return why.Reason, why.Answer
	}
	if err := TrimTreeFunc(instance, tree); err != nil {
		var stop *removal.WalkStop
		if errors.As(err, &stop) {
			return "the removal stopped: " + stop.Reason, RemoveStepAnswer(err)
		}
		return "the removal stopped: " + err.Error(), clidoc.AnswerCouldNotCheck
	}
	return "", ""
}

// trimStoppedUnits trims the stopped units an acting pass doesn't take as
// reap targets: each stopped unit with no valid mark, kept on its liveness.
// Each is judged again under its instance's lock, as stopped and unmarked,
// and only its idle build trees are removed. It returns how many trees it
// removed.
func (a *PassActor) trimStoppedUnits(units []stoppedUnit, taken map[string]bool) int {
	if a.trim == nil {
		return 0
	}
	n := 0
	for _, u := range units {
		if a.Ctx.Err() != nil {
			break
		}
		if taken[filepath.Clean(u.InstancePath)] {
			continue
		}
		n += a.trimStoppedUnit(u)
	}
	return n
}

// trimStoppedUnit judges one stopped unit under its instance's lock, taken
// without blocking, and trims what the verdict names. A held lock, a unit
// gone, one the dispatch-retain marker holds, one with a session a program has
// open or may have (by the pass's shared read, and trimTree asks again), one
// whose sessions aren't all stopped now, and one whose facts can't be read in
// time are left alone.
func (a *PassActor) trimStoppedUnit(u stoppedUnit) int {
	release, err := instancelock.Take(u.InstancePath, a.LockHolder)
	if err != nil {
		return 0
	}
	defer release()
	if _, err := os.Lstat(u.InstancePath); err != nil {
		return 0
	}
	if held, _ := removal.DispatchRetained(u.InstancePath); held {
		return 0
	}
	if a.openHold(u.InstancePath, a.open).Reason != "" {
		return 0
	}
	t := ReapTarget{SessionID: u.SessionID, InstancePath: u.InstancePath, Agent: u.Mapping.Agent, Mapping: u.Mapping}
	l, reason := StoppedLiveness(a.Root, t, a.JobsDir, time.Now(), a.Grace)
	if l != removal.LivenessStopped {
		return 0
	}
	return a.trimKeptUnit(removal.Unit{
		Name:           u.Name,
		InstancePath:   u.InstancePath,
		Liveness:       l,
		LivenessReason: reason,
		SessionID:      u.SessionID,
	})
}

// trimKeptUnit judges a unit that stays whatever the rule finds, whose lock the
// caller holds and whose liveness it read, and trims what the verdict names.
func (a *PassActor) trimKeptUnit(unit removal.Unit) int {
	sessions, read := UnitSessionFactsFunc(a.Ctx, a.Root, unit.InstancePath, a.JobsDir, a.Now, a.Out)
	if !read {
		return 0
	}
	unit.Sessions = sessions
	unit.JobDir, unit.JobDirGone = removal.FindJobDir(a.JobsDir, unit.SessionID)
	unit.LaunchRecord, _ = unitLaunchRecord(a.Root, unit.InstancePath)
	v := EvaluateFunc(a.Ctx, unit, a.unitPolicy(unit.InstancePath))
	if a.Ctx.Err() != nil {
		return 0
	}
	return a.trimUnit(unit.Name, unit.InstancePath, v)
}
