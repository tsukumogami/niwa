package removalpass

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/jobstate"
	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// Claude Code can drop a session's agent entry and leave its job directory on
// disk, and then has nothing left to remove the directory by. So
// RealRemoveClaudeSession looks after every claude rm. Where niwa removes a
// session with its instance or its record, the session is removed only when its
// directory is gone too, and JobDirFinisher removes what is left. Retask and
// resume, which remove an extra session, name the directory instead.

// JobDirLeftWait is how long RealRemoveClaudeSession looks again for the job
// directory before it reports one left behind, in case Claude Code still
// deletes after its command returned. A variable so tests needn't wait.
var JobDirLeftWait = 3 * time.Second

// jobDirLeftPoll is the time between two of those looks.
const jobDirLeftPoll = 100 * time.Millisecond

// JobDirLeftError is a claude rm that reported success while the session's
// job directory is still there, or can't be shown to be gone. Claude Code did
// run, unlike a ClaudeRemovalRefusal, and didn't fail, unlike every other
// error of RealRemoveClaudeSession.
type JobDirLeftError struct {
	// ID is the short id claude rm was given, SessionID the full one.
	ID, SessionID string
	// Dir is the directory, or empty when the jobs root couldn't be read
	// and whether it is gone is unknown.
	Dir string
	// Root is the jobs root.
	Root string
}

func (e *JobDirLeftError) Error() string {
	if e.Dir == "" {
		return fmt.Sprintf("Claude Code said it removed session %s, but niwa can't tell whether its job directory is gone: %s can't be read", e.ID, e.Root)
	}
	return fmt.Sprintf("Claude Code said it removed session %s, but its job directory is still there: %s", e.ID, e.Dir)
}

// jobDirLeft looks for s's job directory after a claude rm that reported
// success, again until it is gone or JobDirLeftWait or ctx ends. It returns a
// *JobDirLeftError unless the directory is gone.
func jobDirLeft(ctx context.Context, jobsRoot string, s ClaudeSessionRow) error {
	deadline := time.Now().Add(JobDirLeftWait)
	for {
		dir, gone := removal.FindJobDir(jobsRoot, s.SessionID)
		if gone {
			return nil
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return &JobDirLeftError{ID: s.ID, SessionID: s.SessionID, Dir: dir, Root: jobsRoot}
		}
		select {
		case <-ctx.Done():
		case <-time.After(jobDirLeftPoll):
		}
	}
}

// JobDirKeptError is a job directory whose session's agent entry is gone and
// that niwa didn't remove, or not wholly.
type JobDirKeptError struct {
	Session ClaudeSessionRow
	// Dir is the directory and Reason why it is still there. VetRemedy has
	// the way out, when there is one to name.
	Dir, Reason string
	// Answer is the removal answer: held, or could not check.
	Answer string
	// Began is set when part of the directory is already removed.
	Began bool
	// Listed is set when Claude Code still lists the session.
	Listed bool

	err error
}

// Unwrap is the vet's or the walk's error, nil when neither stopped.
func (e *JobDirKeptError) Unwrap() error { return e.err }

func (e *JobDirKeptError) Error() string {
	began := ""
	switch {
	case e.Began && removal.WalkChanged(e.err):
		// Running it again finishes nothing while what stopped it is there.
		began = " (part of it is removed)"
	case e.Began:
		began = " (part of it is removed, and running the same command again finishes it)"
	}
	return fmt.Sprintf("session %s's job directory %s is still there%s: %s", e.Session.ID, e.Dir, began, e.Reason)
}

// JobDirFinisher removes the job directory of a session whose agent entry is
// gone. The caller holds the instance's lock, or the session record's when
// the instance is gone.
//
// Nothing but the directory's name leads to it by then, so before anything is
// removed it must be shown to be the session's own and unused (proof), pass
// the vet every claude rm waits on, and be let go by the rule every other job
// directory is judged by (JudgeJobDir). What can't be read keeps it.
type JobDirFinisher struct {
	Calls *ClaudeCalls
	// WorkspaceRoot is where the session records are read.
	WorkspaceRoot string
	Policy        removal.Policy
	// Unit is the instance the session belongs to, as JudgeJobDir takes it.
	Unit removal.Unit
	// Waive lets go of everything the rule's judgment keeps, for a removal
	// that was asked to (cleanup --discard-unpushed, destroy --force) and
	// has judged the directory and recorded what it drops already. It never
	// waives the proof or the vet.
	Waive bool
	// LetGo is the commits this removal's record already lists as left
	// behind. One the rule lets go of that isn't among them keeps the
	// directory.
	LetGo []release.LetGo
	// Known is what the rule keeps a directory for when it judges it alone,
	// as read before it judged the same directory with its instance and let
	// both go. Such a check doesn't keep the directory here.
	Known []removal.Check
}

// Find returns the job directory of the session with full id sessionID, empty
// when it is gone. A jobs root that can't be read is an error.
func (f *JobDirFinisher) Find(sessionID string) (string, error) {
	if f.Calls.JobsErr != nil {
		return "", f.Calls.JobsErr
	}
	dir, gone := removal.FindJobDir(f.Calls.JobsRoot, sessionID)
	if dir != "" || gone {
		return dir, nil
	}
	_, err := os.ReadDir(f.Calls.JobsRoot)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "", nil
	case err == nil:
		err = errors.New("its entries changed while it was read")
	}
	return "", &JobsRootUnlistedError{Root: f.Calls.JobsRoot, Err: err}
}

// LeftSessions is the sessions among owners that rows, Claude Code's listing,
// doesn't hold and whose job directory is still there. A jobs root that can't
// be read is an error when there is a session to look for.
func (f *JobDirFinisher) LeftSessions(owners []workspace.SessionMapping, rows []ClaudeSessionRow) ([]ClaudeSessionRow, error) {
	var left []ClaudeSessionRow
	for _, m := range owners {
		listed := func(r ClaudeSessionRow) bool { return r.SessionID == m.SessionID }
		if slices.ContainsFunc(rows, listed) || slices.ContainsFunc(left, listed) {
			continue
		}
		dir, err := f.Find(m.SessionID)
		if err != nil {
			return nil, err
		}
		if dir != "" {
			left = append(left, MappedSessionRow(m.SessionID))
		}
	}
	return left, nil
}

// CheckProcesses looks for a process in the job directory of each of owners,
// for a removal that goes on though Claude Code's listing can't be read: it
// leaves the directories, but takes the instance the process may need. Without
// the listing, a process of a session that still runs can't be told from one
// that outlived its session, so either is an error. So is a directory that
// can't be looked for.
func (f *JobDirFinisher) CheckProcesses(ctx context.Context, owners []workspace.SessionMapping) error {
	for _, m := range owners {
		dir, err := f.Find(m.SessionID)
		if err != nil {
			return err
		}
		if dir == "" {
			continue
		}
		if err := f.Calls.vetProcesses(ctx, m.SessionID); err != nil {
			return fmt.Errorf("the job directory of Claude session %s failed its check: %w", MappedSessionRow(m.SessionID).ID, err)
		}
	}
	return nil
}

// Check is the proof and the vet of s's job directory, without the rule's
// judgment, for a caller that has other things to remove first. It returns the
// directory, empty with no error when there is none.
func (f *JobDirFinisher) Check(ctx context.Context, s ClaudeSessionRow) (string, error) {
	dir, err := f.Find(s.SessionID)
	if err != nil || dir == "" {
		return "", err
	}
	if kept := f.proof(ctx, s, dir); kept != nil {
		return dir, kept
	}
	if err := f.Calls.Vet(ctx, s.SessionID, filepath.Base(dir)); err != nil {
		return dir, f.vetKept(s, dir, err)
	}
	return dir, nil
}

// Remove removes s's job directory: the vet, the proof and the rule's
// judgment, all made in this call, then the removal. A session with no
// directory is a success. Every other error is a *JobDirKeptError, except a
// jobs root that can't be read.
func (f *JobDirFinisher) Remove(ctx context.Context, s ClaudeSessionRow) error {
	dir, err := f.Find(s.SessionID)
	if err != nil || dir == "" {
		return err
	}
	began, err := removal.RemoveJobDir(ctx, f.Calls.JobsRoot, f.Calls.Home, s.SessionID, func(judged string) error {
		if kept := f.proof(ctx, s, judged); kept != nil {
			return kept
		}
		if kept := f.judge(ctx, s, judged); kept != nil {
			return kept
		}
		return nil
	})
	if err == nil {
		return nil
	}
	var kept *JobDirKeptError
	if errors.As(err, &kept) {
		return kept
	}
	kept = f.vetKept(s, dir, err)
	kept.Began = began
	return kept
}

// RemoveSession runs claude rm for s and finishes the job directory it leaves.
// A claude rm's other errors are returned as they are, a job directory that is
// in use with what to do about it.
func (f *JobDirFinisher) RemoveSession(ctx context.Context, s ClaudeSessionRow) error {
	_, err := RemoveClaudeSessionFunc(WithRemovalSession(WithClaudeCalls(ctx, f.Calls), s.SessionID), s.ID)
	var left *JobDirLeftError
	if errors.As(err, &left) {
		return f.Finish(ctx, s, left)
	}
	if removal.VetInUse(err) {
		// The pass prints the error alone, so it names the way out itself.
		return fmt.Errorf("%w%s", err, strings.TrimSuffix(VetRemedy(err), "."))
	}
	return err
}

// Finish removes, once, the job directory a claude rm for s left. When it
// can't, the error is a *JobDirKeptError that names the directory, whatever
// stopped it. A left that names none, because the jobs root couldn't be read,
// is returned as it is.
func (f *JobDirFinisher) Finish(ctx context.Context, s ClaudeSessionRow, left *JobDirLeftError) error {
	if left.Dir == "" {
		return left
	}
	err := f.Remove(ctx, s)
	var kept *JobDirKeptError
	if err != nil && !errors.As(err, &kept) {
		return f.unread(s, left.Dir, err.Error())
	}
	return err
}

// judge asks the rule about dir, as every removal does.
func (f *JobDirFinisher) judge(ctx context.Context, s ClaudeSessionRow, dir string) *JobDirKeptError {
	if f.Waive {
		return nil
	}
	job := DoomedJobDir{Session: s, Dir: dir}
	v := JudgeJobDir(ctx, f.Unit, f.Policy, job)
	v.Checks = slices.DeleteFunc(v.Checks, func(c removal.Check) bool {
		return slices.ContainsFunc(f.Known, func(k removal.Check) bool { return reflect.DeepEqual(k, c) })
	})
	if len(v.Checks) > 0 {
		// The label JudgeJobDir puts first is what this error starts with.
		return f.kept(s, dir, strings.TrimPrefix(v.Checks[0].Evidence, job.Label()), VerdictAnswer(v))
	}
	if len(LetGoNotIn(v.LetGo, f.LetGo)) > 0 {
		return f.kept(s, dir, "a commit was left behind in it, which the removal record wouldn't list", clidoc.AnswerHeld)
	}
	return nil
}

// proof is nil when dir is s's own job directory and nothing uses it, and
// otherwise says what it couldn't show. dir's name is a leading slice of the
// session's id, at least 8 characters long and the only match (the vet). On
// top of that:
//
//   - a state.json in it names this session, or there is none;
//   - Claude Code lists no session it could be the directory of, this one
//     included, under its recorded id or the running one ctx names
//     (WithContinuedRemovalSession);
//   - no other session record of the workspace could name it;
//   - no process works in it or holds a file in it open, a registered helper
//     apart (jobDirInUse).
func (f *JobDirFinisher) proof(ctx context.Context, s ClaudeSessionRow, dir string) *JobDirKeptError {
	name := filepath.Base(dir)
	if _, err := jobstate.ReadChecked(filepath.Dir(dir), s.SessionID, os.Getuid()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return f.unread(s, dir, "its state.json doesn't show whose it is: "+err.Error())
	}

	rows, err := ListClaudeSessionsFunc(WithClaudeCalls(ctx, f.Calls))
	if err != nil {
		return f.unread(s, dir, "Claude Code's sessions could not be listed, so whether one uses it is unknown: "+err.Error())
	}
	running := runningSessionFrom(ctx, s.SessionID)
	for _, r := range rows {
		switch {
		case r.SessionID == s.SessionID, r.SessionID == running:
			kept := f.kept(s, dir, "Claude Code still lists the session", clidoc.AnswerHeld)
			kept.Listed = true
			return kept
		case r.ID == "" && r.SessionID == "":
			return f.unread(s, dir, "Claude Code lists a session without an id, so whether that one uses it is unknown")
		case strings.HasPrefix(r.SessionID, name), r.ID == name, len(r.ID) >= 8 && strings.HasPrefix(name, r.ID):
			return f.kept(s, dir, "Claude Code lists another session it could belong to", clidoc.AnswerHeld)
		}
	}

	mappings, unread, err := workspace.ReadSessionStore(f.WorkspaceRoot)
	if err != nil {
		return f.unread(s, dir, "the session records can't be read, so whether another one names it is unknown: "+err.Error())
	}
	for _, m := range mappings {
		if m.SessionID != s.SessionID && strings.HasPrefix(m.SessionID, name) {
			return f.kept(s, dir, "the record of another session, "+m.SessionID+", could name it too", clidoc.AnswerHeld)
		}
	}
	for _, e := range unread {
		// The error names the record's file, which is named by the session.
		if strings.Contains(e.Error(), " session record "+name) {
			return f.unread(s, dir, "a session record that could name it can't be read: "+e.Error())
		}
	}

	var helpers []removal.PidRecord
	if f.Unit.InstancePath != "" {
		helpers = readHelpers(f.WorkspaceRoot, f.Unit.InstancePath)
	}
	if why := jobDirInUse(ListProcessesFunc(ctx, f.Policy.Env), helpers, dir); why.Reason != "" {
		return f.kept(s, dir, why.text(), why.Answer)
	}
	return nil
}

func (f *JobDirFinisher) kept(s ClaudeSessionRow, dir, reason, answer string) *JobDirKeptError {
	return &JobDirKeptError{Session: s, Dir: dir, Reason: removal.ScrubEvidence(reason, VerdictEvidenceMax), Answer: answer}
}

func (f *JobDirFinisher) unread(s ClaudeSessionRow, dir, reason string) *JobDirKeptError {
	return f.kept(s, dir, reason, clidoc.AnswerCouldNotCheck)
}

// vetKept is the keep for a vet or a walk that stopped with err. A walk's stop
// found something in the way unless the tree changed under it or time ran out.
func (f *JobDirFinisher) vetKept(s ClaudeSessionRow, dir string, err error) *JobDirKeptError {
	answer := VetAnswer(err)
	if removal.WalkChanged(err) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		answer = clidoc.AnswerCouldNotCheck
	}
	kept := f.kept(s, dir, err.Error(), answer)
	// The path to unmount, and that the next run may not know why this one
	// stopped, stand where a shorter limit would cut them.
	kept.Reason = removal.ScrubEvidence(err.Error(), GateReasonMax)
	kept.err = err
	return kept
}
