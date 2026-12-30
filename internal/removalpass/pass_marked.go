package removalpass

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/jobstate"
	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The pass's reap on a mark: a stopped unit (its Claude session still listed
// but not working) whose retire mark is valid goes through the same lock,
// rule, gate and acting steps as a unit whose session is deleted, with three
// differences.
//
//   - Its liveness is read as stopped rather than gone: every session mapped
//     to it must be gone or stopped, and no other job may be rooted in it. A
//     session that started working again since selection keeps the unit.
//   - The rule asks for its launch record: a marked unit with none, or one
//     that can't be read, keeps.
//   - Its sessions still exist, so the reap removes them: after every read
//     that can keep the unit and after the worktrees inside the instance are
//     gone, exactly one claude rm per session, each after its job-directory
//     vet. No force flag is ever passed.
//
// A refusal by the gate, by niwa's job-directory vet or by claude rm keeps
// the unit with the mark still valid, and is recorded against the mark as a
// disagreement. The next pass doesn't ask the over question again: it asks
// the gate again, and reaps once every step allows.

// Pass outcome kinds, one per unit the pass took.
const (
	OutcomeReapedOnMark           = "reaped_on_mark"
	OutcomeReapedOnDeletedSession = "reaped_on_deleted_session"
	outcomeReapedBackstop         = "reaped_backstop"
	OutcomeKept                   = "kept"
	OutcomeUnreached              = "unreached"
)

// UnitOutcome is what the pass did with one unit: reaped (on its mark, on its
// deleted session, or by the age backstop), kept, or not reached. A kept unit
// carries the rule's first keeping check in Keep, or an acting step's refusal
// in Reason; Checks is the rule's whole verdict when the rule ran. A stopped
// unit the over question was asked about carries that answer in Over.
type UnitOutcome struct {
	Name         string
	InstancePath string
	Kind         string
	Keep         *removal.Check
	Reason       string
	// ReasonClass is the answer Reason gives, held or could-not-check;
	// empty when no step's refusal kept the unit.
	ReasonClass string
	Checks      []removal.Check
	// Disagreement is the refusal recorded against the unit's mark by this
	// pass, when a step after the rule refused a reap on the mark.
	Disagreement *removal.Disagreement
	Over         *UnitOver
	// SessionID is the session the unit was taken for, empty for a backstop
	// unit.
	SessionID string
	// Marked is set when the rule judged the unit stopped on a valid mark,
	// and Judged when the rule ran at all.
	Marked bool
	Judged bool
	// Reach is how far the pass got with the unit; NoRecord is set when its
	// lock was held or it was gone, so no unit record is written for it.
	Reach    reach
	NoRecord bool
	// Released is what a release let go when the pass removed the unit;
	// empty for a unit it kept.
	Released []release.Release
	// KeptEntry is the kept-set entry the reap moved the unit's named files
	// into, empty when it moved none.
	KeptEntry string
}

// notReached reports whether the pass didn't reach the unit, or was cut
// short in it. A unit whose lock was held or that is gone isn't counted.
func (o UnitOutcome) NotReached() bool {
	return !o.NoRecord && o.Reach != ReachDone
}

// mergeOver attaches each over result to the outcome of the same instance,
// and adds a kept outcome for a stopped unit the pass asked about but didn't
// take (it carries no valid mark, so its liveness keeps it). A unit the over
// step reached and the take didn't, or the other way round, was started and
// not finished: it reads as cut short.
func mergeOver(outcomes []UnitOutcome, over []UnitOver) []UnitOutcome {
	byPath := make(map[string]int, len(outcomes))
	for i, o := range outcomes {
		byPath[o.InstancePath] = i
	}
	for i := range over {
		o := over[i]
		if j, ok := byPath[o.InstancePath]; ok {
			outcomes[j].Over = &o
			outcomes[j].Reach = mergeReach(outcomes[j].Reach, o.Reach)
			continue
		}
		outcomes = append(outcomes, UnitOutcome{
			Name:         o.Name,
			InstancePath: o.InstancePath,
			Kind:         OutcomeKept,
			Reason:       "its session is stopped and it carries no valid mark",
			Over:         &o,
			Reach:        o.Reach,
			NoRecord:     o.NoRecord,
		})
	}
	return outcomes
}

// mergeReach is how far the pass got with a unit two steps took: done when
// both finished, never started when neither started, cut short otherwise.
func mergeReach(a, b reach) reach {
	switch {
	case a == ReachDone && b == ReachDone:
		return ReachDone
	case a == ReachNone && b == ReachNone:
		return ReachNone
	}
	return ReachCut
}

// workingAgainReason is what the reap says of a session that works though it
// was selected as stopped. A command that names the instance never saw it
// stopped, so NamedReason drops the "again" there.
const workingAgainReason = "its session started working again"

// NamedReason is a StoppedLivenessOf reason as a command that names the
// instance says it.
func NamedReason(reason string) string {
	if reason == workingAgainReason {
		return "its session is working"
	}
	return reason
}

// StoppedLiveness is a stopped unit's liveness, read under its instance's
// lock. Every session mapped to the instance must be gone or a Claude
// session that is listed and not working (its state isn't "working" and its
// tempo isn't "active"), and no Claude Code job or agent session record other
// than those sessions' own may be rooted in the instance. Then it is stopped.
// A session working again, or another one there, reads live; a store or
// session that can't be read reads unreadable. When every mapped session is
// gone the unit is a deleted session's, and its liveness is RereadLiveness's.
func StoppedLiveness(workspaceRoot string, t ReapTarget, jobsDir string, at time.Time, grace *sessionlist.GraceWarning) (removal.Liveness, string) {
	mappings, err := workspace.ListSessionMappings(workspaceRoot)
	if err != nil {
		return removal.LivenessUnreadable, "the session store can't be read again: " + err.Error()
	}
	return StoppedLivenessOf(workspaceRoot, t, mappings, jobsDir, at, grace)
}

// StoppedLivenessOf is StoppedLiveness over mappings, a session store the
// caller read, so a caller that acts on each mapped session judges exactly
// the sessions it acts on.
func StoppedLivenessOf(workspaceRoot string, t ReapTarget, mappings []workspace.SessionMapping, jobsDir string, at time.Time, grace *sessionlist.GraceWarning) (removal.Liveness, string) {
	if why := UnplacedMapping(mappings, t.InstancePath); why != "" {
		return removal.LivenessUnreadable, why
	}
	var stopped []string
	for _, m := range MappingsByInstance(mappings)[filepath.Clean(t.InstancePath)] {
		switch v, reason := sessionlist.State(m.Agent, m.SessionID, jobsDir, t.InstancePath, at, grace); v {
		case sessionlist.IsGone:
			continue
		case sessionlist.IsUnreadable:
			return removal.LivenessUnreadable, reason
		}
		if !ObservedAgentMapping(m.Agent) {
			return removal.LivenessLive, "another session mapped to the instance is still there"
		}
		if !jobStopped(jobsDir, m.SessionID) {
			return removal.LivenessLive, workingAgainReason
		}
		stopped = append(stopped, m.SessionID)
	}
	if len(stopped) == 0 {
		return RereadLiveness(workspaceRoot, t, jobsDir, at, grace)
	}
	if removal.InstanceHasJobBesides(jobsDir, t.InstancePath, stopped) {
		return removal.LivenessLive, removal.RootedReason("")
	}
	if reason, recorded := removal.InstanceHasRecordedSessionBesides(enginebase.HomeDir(), os.Getenv, sessionlist.ReapIdleGrace(grace), t.InstancePath, at, stopped); recorded {
		return removal.LivenessLive, removal.RootedReason(reason)
	}
	return removal.LivenessStopped, "its session is stopped"
}

// SessionWorks reports whether m's own session is what keeps its instance from
// being retired, by the readings StoppedLivenessOf takes of it.
func SessionWorks(m workspace.SessionMapping, jobsDir string, at time.Time, grace *sessionlist.GraceWarning) bool {
	v, _ := sessionlist.State(m.Agent, m.SessionID, jobsDir, m.InstancePath, at, grace)
	return v == sessionlist.IsLive && (!ObservedAgentMapping(m.Agent) || !jobStopped(jobsDir, m.SessionID))
}

// jobStopped reports whether the session's job entry says that it is stopped.
func jobStopped(jobsDir, sessionID string) bool {
	js, ok := jobstate.Find(jobsDir, sessionID)
	return ok && js.State != "working" && js.Tempo != "active"
}

// LastActivity is the latest of since and every session's activity time in
// sessions (removal.SessionFacts.LatestActivity): the time a mark is voided
// after.
func LastActivity(sessions []removal.SessionFacts, since time.Time) time.Time {
	latest := since
	for _, s := range sessions {
		if a := s.LatestActivity(); a.After(latest) {
			latest = a
		}
	}
	return latest
}

// markLooksValid is the pass's selection-time reading of a stopped unit's
// mark, made without its lock: a mark that counts, before anything voids it.
// Only such a unit is taken as a reap candidate; under the lock its mark is
// read again, voids included.
func markLooksValid(ledger removal.LedgerStore, instancePath string, now time.Time) bool {
	return removal.ReadMark(ledger, instancePath, now, nil).Kind == removal.MarkValid
}

// readUnitMark reads a stopped unit's mark under its lock, voided by any
// session activity after it (the sessions' facts, or else the job state and
// transcript times) and by a basis branch that moved or is gone.
func (a *PassActor) readUnitMark(t PassUnit, sessions []removal.SessionFacts) removal.MarkState {
	activity := LastActivity(sessions, StoppedActivity(a.JobsDir, enginebase.HomeDir(), t.InstancePath, t.SessionID))
	void := &removal.VoidInput{
		LastActivity: activity,
		Branches: func() ([]removal.BasisBranch, error) {
			return a.env.ReadBranches(a.Ctx, t.InstancePath)
		},
	}
	return removal.ReadMark(removal.NewLedgerStore(enginebase.HomeDir(), a.Root), t.InstancePath, time.Now(), void)
}

// unitLaunchRecord looks up the launch record of the unit at instancePath in
// the launch store under workspaceRoot: the record each mapping naming the
// instance points to by its dispatch id, and any record naming the
// instance's directory. Each is read strictly
// (workspace.ReadLaunchRecordStrict). The first one that reads and names the
// instance is the unit's; a record that exists and can't be read makes the
// state unreadable, naming the record, and so does a session store that can't
// be read, naming the store. With no launch store, or no record, the unit has
// none.
func unitLaunchRecord(workspaceRoot, instancePath string) (removal.LaunchRecordState, *workspace.LaunchRecord) {
	st := removal.LaunchRecordState{Checked: true}
	if err := workspace.CheckLaunchStore(workspaceRoot); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return st, nil
		}
		st.Path, st.Unreadable = workspace.LaunchDir(workspaceRoot), err.Error()
		return st, nil
	}
	name := filepath.Base(instancePath)
	ids := map[string]bool{}
	mappings, err := workspace.ListSessionMappings(workspaceRoot)
	if err != nil {
		st.Path, st.Unreadable = workspace.SessionsDir(workspaceRoot), err.Error()
		return st, nil
	}
	for _, m := range MappingsByInstance(mappings)[filepath.Clean(instancePath)] {
		if m.DispatchID != "" {
			ids[m.DispatchID] = true
		}
	}
	entries, err := workspace.ListLaunchRecords(workspaceRoot)
	if err != nil {
		st.Path, st.Unreadable = workspace.LaunchDir(workspaceRoot), err.Error()
		return st, nil
	}
	for _, e := range entries {
		if e.Err == nil && e.Record.InstanceName == name {
			ids[e.Record.DispatchID] = true
		}
	}
	sorted := make([]string, 0, len(ids))
	for id := range ids {
		sorted = append(sorted, id)
	}
	sort.Strings(sorted)
	for _, id := range sorted {
		path, err := workspace.LaunchRecordPath(workspaceRoot, id)
		if err != nil {
			st.Path, st.Unreadable = filepath.Join(workspace.LaunchDir(workspaceRoot), id+".json"), err.Error()
			return st, nil
		}
		rec, err := workspace.ReadLaunchRecordStrict(workspaceRoot, id)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case err != nil:
			st.Path, st.Unreadable = path, err.Error()
			return st, nil
		case rec.InstanceName != name:
			st.Path, st.Unreadable = path, fmt.Sprintf("it names instance %q, not %q", rec.InstanceName, name)
			return st, nil
		}
		st.Present, st.Path = true, path
		return st, &rec
	}
	return st, nil
}

// markedVetRefusal is a failed job-directory vet on a marked unit: the
// disagreement to record against the mark, and the removal answer the vet
// gave (held, or could not check).
type markedVetRefusal struct {
	Disagreement removal.Disagreement
	Answer       string
}

// markedSessions is the unit's mapped Claude sessions the pass's listing
// holds, none of them running, or the reason the unit keeps: a store or
// listing that can't be read, a damaged record that may name the unit, or a
// session running in the instance under a mapped id or any other.
func (a *PassActor) MarkedSessions(t PassUnit) ([]ClaudeSessionRow, KeepWhy) {
	owners, missing, why := a.unitSessions(t, "the session store can't be read, so its sessions can't be told")
	if len(owners)+len(missing) == 0 || why.Reason != "" {
		return nil, why
	}
	rows, err := a.claudeListing()
	if err != nil {
		return nil, FailedWhy("Claude Code's sessions could not be listed: " + err.Error())
	}
	if why := FailedWhy(unrecordedWhy(missing, rows)); why.Reason != "" {
		return nil, why
	}
	remove, refused := ListedRemovals(owners, rows)
	if len(refused) > 0 {
		return nil, HeldWhy(refused[0])
	}
	if why := RunningHereWhy(rows, t.InstancePath, owners); why.Reason != "" {
		return nil, why
	}
	return remove, KeepWhy{}
}

// markedRemovals is a marked unit's session step: its markedSessions, which
// the reap will pass to claude rm, each with its job directory vetted. It
// returns the sessions, or a keep reason, or, when the vet fails, the refusal
// to record against the mark.
func (a *PassActor) markedRemovals(t PassUnit) ([]ClaudeSessionRow, KeepWhy, *markedVetRefusal) {
	remove, why := a.MarkedSessions(t)
	if why.Reason != "" {
		return nil, why, nil
	}
	if err := VetBeforeRemoval(a.Ctx, a.claude, remove); err != nil {
		return nil, KeepWhy{}, &markedVetRefusal{
			Disagreement: removal.Disagreement{Step: MarkStepVet, Message: err.Error() + VetRemedy(err)},
			Answer:       VetAnswer(err),
		}
	}
	return remove, KeepWhy{}, nil
}

// Steps a disagreement with a mark names.
const (
	MarkStepGate     = "before_remove"
	MarkStepVet      = "vet"
	MarkStepClaudeRm = "claude rm"
)

// LastMarkedSessionCheck is a marked unit's last read of its sessions before
// the first removal: the session store read again and a fresh claude agents
// listing. The second look at the instance comes after it.
// Every mapped Claude session the listing holds must be one of chosen, the
// sessions the session step chose to remove, listed under the same id and
// still stopped, and no other session may be running in the instance.
// Anything else, a store or listing that can't be read, or a damaged record
// that may name the unit, keeps it.
func (a *PassActor) LastMarkedSessionCheck(t PassUnit, chosen []ClaudeSessionRow) KeepWhy {
	owners, missing, why := a.unitSessions(t, "the session store can't be read again before the first removal")
	if len(owners)+len(missing) == 0 || why.Reason != "" {
		return why
	}
	rows, err := ListClaudeSessionsFunc(WithClaudeCalls(a.Ctx, a.claude))
	if err != nil {
		return FailedWhy("Claude Code's sessions could not be listed again before the first removal: " + err.Error())
	}
	if why := FailedWhy(unrecordedWhy(missing, rows)); why.Reason != "" {
		return why
	}
	want := make(map[string]string, len(chosen))
	for _, s := range chosen {
		want[s.SessionID] = s.ID
	}
	now, refused := ListedRemovals(owners, rows)
	if len(refused) > 0 {
		return HeldWhy(refused[0])
	}
	for _, s := range now {
		if id, ok := want[s.SessionID]; !ok || id != s.ID {
			return HeldWhy(fmt.Sprintf("Claude session %s appeared in the listing during the pass", s.ID))
		}
	}
	return RunningHereWhy(rows, t.InstancePath, owners)
}

// removeMarkedSessions runs one claude rm for each of chosen, in order. Each
// call lists the sessions again and vets the session's job directory right
// before it runs (RealRemoveClaudeSession), and none passes a force flag. The
// first failure stops the rest and is returned as the disagreement, with the
// answer it gives. The count is how many sessions' agent entries were gone by
// then, so the caller knows whether anything is already gone. A job directory
// a claude rm left behind is removed by f; when it can't be, that session
// counts, and is the failure.
func (a *PassActor) removeMarkedSessions(f *JobDirFinisher, chosen []ClaudeSessionRow) (removed int, ran bool, answer string, d *removal.Disagreement) {
	for _, s := range chosen {
		err := f.RemoveSession(a.Ctx, s)
		var left *JobDirLeftError
		var kept *JobDirKeptError
		remedy := ""
		switch {
		case err == nil:
			removed, ran = removed+1, true
			continue
		case errors.As(err, &kept):
			removed, ran, answer, remedy = removed+1, true, kept.Answer, strings.TrimSuffix(VetRemedy(err), ".")
		case errors.As(err, &left):
			removed, ran, answer = removed+1, true, clidoc.AnswerCouldNotCheck
		case removal.VetInUse(err):
			// claude rm never ran, and a process found in the job directory
			// holds the session: only one that couldn't be looked for is a
			// check that couldn't run.
			answer = VetAnswer(err)
		default:
			ran, answer = ran || !ClaudeRmNeverRan(err), clidoc.AnswerCouldNotCheck
		}
		return removed, ran, answer, &removal.Disagreement{Step: MarkStepClaudeRm, Message: err.Error() + remedy}
	}
	return removed, ran, "", nil
}

// recordDisagreement records d against the unit's mark and returns it with
// its time. The ledger record is matched by the instance's path, and is
// skipped when the directory is already gone. A ledger that can't be written
// leaves the ledger as it was; the kept line still names the step.
func (a *PassActor) recordDisagreement(instancePath string, d removal.Disagreement) *removal.Disagreement {
	d.At = time.Now().UTC()
	if _, err := os.Lstat(instancePath); err == nil {
		_ = removal.RecordMarkDisagreement(removal.NewLedgerStore(enginebase.HomeDir(), a.Root), instancePath, d.Step, d.Message, d.At)
	}
	return &d
}

// DisagreementReason is the kept line's reason for a step that refused a
// reap on the mark.
func DisagreementReason(d removal.Disagreement) string {
	return fmt.Sprintf("%s refused the reap on its mark: %s; the mark stands and the next pass asks again", d.Step, d.Message)
}

// stampReaped is where a reap records the removal on the unit's launch
// record: the reap kind, when it happened (reaped_at), how long it can be
// undone (restore_until) and the kept-set entry holding what the reap set
// aside (kept_entry). It runs after the instance is gone, with the record
// when the unit has one. It writes nothing yet: the kept set and the restore
// window come later. keptEntry is the kept-set entry the move made, empty
// when the unit's keep record named no files.
func stampReaped(kind string, rec *workspace.LaunchRecord, keptEntry string) {
	_ = kind
	_ = rec
	_ = keptEntry
}

// KeepWhy is why a step of the reap keeps the unit, with the answer the keep
// gives: held for an item the step found (a listed session, a hold, a
// worktree niwa won't remove), could-not-check for a read or a step that
// couldn't finish. The zero value keeps nothing.
type KeepWhy struct {
	Reason string
	Answer string
}

func HeldWhy(reason string) KeepWhy {
	if reason == "" {
		return KeepWhy{}
	}
	return KeepWhy{Reason: reason, Answer: clidoc.AnswerHeld}
}

func FailedWhy(reason string) KeepWhy {
	return KeepWhy{Reason: reason, Answer: clidoc.AnswerCouldNotCheck}
}
