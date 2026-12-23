package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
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
	outcomeReapedOnMark           = "reaped_on_mark"
	outcomeReapedOnDeletedSession = "reaped_on_deleted_session"
	outcomeReapedBackstop         = "reaped_backstop"
	outcomeKept                   = "kept"
	outcomeUnreached              = "unreached"
)

// unitOutcome is what the pass did with one unit: reaped (on its mark, on its
// deleted session, or by the age backstop), kept, or not reached. A kept unit
// carries the rule's first keeping check in Keep, or an acting step's refusal
// in Reason; Checks is the rule's whole verdict when the rule ran. A stopped
// unit the over question was asked about carries that answer in Over.
type unitOutcome struct {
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
	Over         *unitOver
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
func (o unitOutcome) notReached() bool {
	return !o.NoRecord && o.Reach != reachDone
}

// mergeOver attaches each over result to the outcome of the same instance,
// and adds a kept outcome for a stopped unit the pass asked about but didn't
// take (it carries no valid mark, so its liveness keeps it). A unit the over
// step reached and the take didn't, or the other way round, was started and
// not finished: it reads as cut short.
func mergeOver(outcomes []unitOutcome, over []unitOver) []unitOutcome {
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
		outcomes = append(outcomes, unitOutcome{
			Name:         o.Name,
			InstancePath: o.InstancePath,
			Kind:         outcomeKept,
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
	case a == reachDone && b == reachDone:
		return reachDone
	case a == reachNone && b == reachNone:
		return reachNone
	}
	return reachCut
}

// workingAgainReason is what the reap says of a session that works though it
// was selected as stopped. A command that names the instance never saw it
// stopped, so namedReason drops the "again" there.
const workingAgainReason = "its session started working again"

// namedReason is a stoppedLivenessOf reason as a command that names the
// instance says it.
func namedReason(reason string) string {
	if reason == workingAgainReason {
		return "its session is working"
	}
	return reason
}

// stoppedLiveness is a stopped unit's liveness, read under its instance's
// lock. Every session mapped to the instance must be gone or a Claude
// session that is listed and not working (its state isn't "working" and its
// tempo isn't "active"), and no Claude Code job or agent session record other
// than those sessions' own may be rooted in the instance. Then it is stopped.
// A session working again, or another one there, reads live; a store or
// session that can't be read reads unreadable. When every mapped session is
// gone the unit is a deleted session's, and its liveness is rereadLiveness's.
func stoppedLiveness(workspaceRoot string, t reapTarget, jobsDir string, at time.Time) (removal.Liveness, string) {
	mappings, err := workspace.ListSessionMappings(workspaceRoot)
	if err != nil {
		return removal.LivenessUnreadable, "the session store can't be read again: " + err.Error()
	}
	return stoppedLivenessOf(workspaceRoot, t, mappings, jobsDir, at)
}

// stoppedLivenessOf is stoppedLiveness over mappings, a session store the
// caller read, so a caller that acts on each mapped session judges exactly
// the sessions it acts on.
func stoppedLivenessOf(workspaceRoot string, t reapTarget, mappings []workspace.SessionMapping, jobsDir string, at time.Time) (removal.Liveness, string) {
	if why := unplacedMapping(mappings, t.InstancePath); why != "" {
		return removal.LivenessUnreadable, why
	}
	var stopped []string
	for _, m := range mappingsByInstance(mappings)[filepath.Clean(t.InstancePath)] {
		switch v, reason := sessionlist.State(m.Agent, m.SessionID, jobsDir, t.InstancePath, at, idleGraceWarning); v {
		case sessionlist.IsGone:
			continue
		case sessionlist.IsUnreadable:
			return removal.LivenessUnreadable, reason
		}
		if !observedAgentMapping(m.Agent) {
			return removal.LivenessLive, "another session mapped to the instance is still there"
		}
		js, ok := jobstate.Find(jobsDir, m.SessionID)
		if !ok || js.State == "working" || js.Tempo == "active" {
			return removal.LivenessLive, workingAgainReason
		}
		stopped = append(stopped, m.SessionID)
	}
	if len(stopped) == 0 {
		return rereadLiveness(workspaceRoot, t, jobsDir, at)
	}
	if removal.InstanceHasJobBesides(jobsDir, t.InstancePath, stopped) {
		return removal.LivenessLive, removal.RootedReason("")
	}
	if reason, recorded := removal.InstanceHasRecordedSessionBesides(enginebase.HomeDir(), os.Getenv, sessionlist.ReapIdleGrace(idleGraceWarning), t.InstancePath, at, stopped); recorded {
		return removal.LivenessLive, removal.RootedReason(reason)
	}
	return removal.LivenessStopped, "its session is stopped"
}

// lastActivity is the latest of since and every session's activity time in
// sessions, a person's or an unattributed turn's: the time a mark is voided
// after.
func lastActivity(sessions []removal.SessionFacts, since time.Time) time.Time {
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
func (a *passActor) readUnitMark(t passUnit, sessions []removal.SessionFacts) removal.MarkState {
	activity := lastActivity(sessions, stoppedActivity(a.jobsDir, enginebase.HomeDir(), t.InstancePath, t.SessionID))
	void := &removal.VoidInput{
		LastActivity: activity,
		Branches: func() ([]removal.BasisBranch, error) {
			return a.env.ReadBranches(a.ctx, t.InstancePath)
		},
	}
	return removal.ReadMark(removal.NewLedgerStore(enginebase.HomeDir(), a.root), t.InstancePath, time.Now(), void)
}

// unitLaunchRecord looks up the launch record of the unit at instancePath in
// the launch store under workspaceRoot: the record each mapping naming the
// instance points to by its dispatch id, and any record naming the
// instance's directory. Each is read strictly
// (workspace.ReadLaunchRecordStrict). The first one that reads and names the
// instance is the unit's; a record that exists and can't be read makes the
// state unreadable, naming the record. With no store, or no record, the
// unit has none.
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
	if mappings, err := workspace.ListSessionMappings(workspaceRoot); err == nil {
		for _, m := range mappingsByInstance(mappings)[filepath.Clean(instancePath)] {
			if m.DispatchID != "" {
				ids[m.DispatchID] = true
			}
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
// listing that can't be read, or a session running in the instance under a
// mapped id or any other.
func (a *passActor) markedSessions(t passUnit) ([]claudeSessionRow, keepWhy) {
	mappings, err := workspace.ListSessionMappings(a.root)
	if err != nil {
		return nil, failedWhy("the session store can't be read, so its sessions can't be told: " + err.Error())
	}
	owners := claudeOwners(mappings, []string{t.InstancePath})
	if len(owners) == 0 {
		return nil, keepWhy{}
	}
	rows, err := a.claudeListing()
	if err != nil {
		return nil, failedWhy("Claude Code's sessions could not be listed: " + err.Error())
	}
	remove, refused := listedRemovals(owners, rows)
	if len(refused) > 0 {
		return nil, heldWhy(refused[0])
	}
	if why := runningHereWhy(rows, t.InstancePath, owners); why.Reason != "" {
		return nil, why
	}
	return remove, keepWhy{}
}

// markedRemovals is a marked unit's session step: its markedSessions, which
// the reap will pass to claude rm, each with its job directory vetted. It
// returns the sessions, or a keep reason, or, when the vet fails, the refusal
// to record against the mark.
func (a *passActor) markedRemovals(t passUnit) ([]claudeSessionRow, keepWhy, *markedVetRefusal) {
	remove, why := a.markedSessions(t)
	if why.Reason != "" {
		return nil, why, nil
	}
	if err := vetBeforeRemoval(a.ctx, a.claude, remove); err != nil {
		return nil, keepWhy{}, &markedVetRefusal{
			Disagreement: removal.Disagreement{Step: markStepVet, Message: err.Error() + vetRemedy(err)},
			Answer:       vetAnswer(err),
		}
	}
	return remove, keepWhy{}, nil
}

// Steps a disagreement with a mark names.
const (
	markStepGate     = "before_remove"
	markStepVet      = "vet"
	markStepClaudeRm = "claude rm"
)

// lastMarkedSessionCheck is a marked unit's last full read before the first
// removal: the session store read again and a fresh claude agents listing.
// Every mapped Claude session the listing holds must be one of chosen, the
// sessions the session step chose to remove, listed under the same id and
// still stopped, and no other session may be running in the instance.
// Anything else, or a store or listing that can't be read, keeps the unit.
func (a *passActor) lastMarkedSessionCheck(t passUnit, chosen []claudeSessionRow) keepWhy {
	mappings, err := workspace.ListSessionMappings(a.root)
	if err != nil {
		return failedWhy("the session store can't be read again before the first removal: " + err.Error())
	}
	owners := claudeOwners(mappings, []string{t.InstancePath})
	if len(owners) == 0 {
		return keepWhy{}
	}
	rows, err := listClaudeSessionsFunc(withClaudeCalls(a.ctx, a.claude))
	if err != nil {
		return failedWhy("Claude Code's sessions could not be listed again before the first removal: " + err.Error())
	}
	want := make(map[string]string, len(chosen))
	for _, s := range chosen {
		want[s.SessionID] = s.ID
	}
	now, refused := listedRemovals(owners, rows)
	if len(refused) > 0 {
		return heldWhy(refused[0])
	}
	for _, s := range now {
		if id, ok := want[s.SessionID]; !ok || id != s.ID {
			return heldWhy(fmt.Sprintf("Claude session %s appeared in the listing during the pass", s.ID))
		}
	}
	return runningHereWhy(rows, t.InstancePath, owners)
}

// removeMarkedSessions runs one claude rm for each of chosen, in order. Each
// call lists the sessions again and vets the session's job directory right
// before it runs (realRemoveClaudeSession), and none passes a force flag. The
// first failure stops the rest and is returned as the disagreement. The
// count is how many calls had removed a session before that, so the caller
// knows whether anything is already gone.
func (a *passActor) removeMarkedSessions(chosen []claudeSessionRow) (int, *removal.Disagreement) {
	removed := 0
	for _, s := range chosen {
		ctx := withRemovalSession(withClaudeCalls(a.ctx, a.claude), s.SessionID)
		if _, err := removeClaudeSessionFunc(ctx, s.ID); err != nil {
			return removed, &removal.Disagreement{Step: markStepClaudeRm, Message: err.Error()}
		}
		removed++
	}
	return removed, nil
}

// recordDisagreement records d against the unit's mark and returns it with
// its time. The ledger record is matched by the instance's path, and is
// skipped when the directory is already gone. A ledger that can't be written
// leaves the ledger as it was; the kept line still names the step.
func (a *passActor) recordDisagreement(instancePath string, d removal.Disagreement) *removal.Disagreement {
	d.At = time.Now().UTC()
	if _, err := os.Lstat(instancePath); err == nil {
		_ = removal.RecordMarkDisagreement(removal.NewLedgerStore(enginebase.HomeDir(), a.root), instancePath, d.Step, d.Message, d.At)
	}
	return &d
}

// disagreementReason is the kept line's reason for a step that refused a
// reap on the mark.
func disagreementReason(d removal.Disagreement) string {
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

// retireResult is what reapOneUnit did with its unit: removed, or kept with
// the check or refusal that kept it and the paths the check named, or kept
// by a step after the rule that disagreed with the mark.
type retireResult struct {
	Removed bool
	Outcome unitOutcome
	// MarkedBy is the attribution on the mark niwa retire wrote, nil when
	// the mark carries none.
	MarkedBy *attribution.Attribution
	// Ended is the on-reap run niwa retire made for each session of a kept
	// unit; empty when the unit was removed or no command is declared.
	Ended []retireEnd
}

// oneUnitJobsRoot is the Claude Code jobs root a one-unit command reads: the
// one reapOneUnit and niwa retire check liveness against. A test points it
// at its own directory.
var oneUnitJobsRoot = func() (string, error) {
	return removal.ResolveJobsRoot(os.LookupEnv, enginebase.HomeDir())
}

// reapOneUnit takes one instance through the pass's acting path outside an
// all-unit pass, for a command that names the unit itself. It reads the unit
// as stopped and marked, or as a deleted session's, makes the same
// launch-record check, asks the gate under step, vets each session's job
// directory, and flips the instance to removing and removes it, its
// worktrees first, exactly as the pass does. It has no all-unit deadline:
// each step keeps its own bound (the gate's budget, the vet's ten seconds,
// claude's timeouts). When lockHeld is true the caller holds the instance's
// lock already and it isn't taken again.
func reapOneUnit(ctx context.Context, workspaceRoot, instancePath, step string, lockHeld bool) (retireResult, error) {
	var res retireResult
	cfg, cfgErr := sessionlist.LoadWorkspaceConfig(workspaceRoot)
	var settingsErr *config.RemovalSettingsError
	if errors.As(cfgErr, &settingsErr) {
		return res, fmt.Errorf("the workspace's removal settings are invalid: %s", removal.ScrubEvidence(cfgErr.Error(), 400))
	}
	jobsDir, jobsErr := oneUnitJobsRoot()
	if jobsErr != nil {
		return res, fmt.Errorf("the jobs root can't be resolved: %w", jobsErr)
	}
	mappings, err := workspace.ListSessionMappings(workspaceRoot)
	if err != nil {
		return res, fmt.Errorf("listing session mappings: %w", err)
	}
	m, ok := firstEphemeral(mappingsByInstance(mappings)[filepath.Clean(instancePath)])
	if !ok {
		return res, fmt.Errorf("no ephemeral session mapping names %s", filepath.Base(instancePath))
	}
	now := time.Now()
	a := &passActor{ctx: ctx, root: workspaceRoot, jobsDir: jobsDir, now: now, cfg: cfg, cfgErr: cfgErr, lockHolder: step, lockHeld: lockHeld}
	defer a.close()
	a.setup(ctx, []string{instancePath})
	gate := newRemovalGate(workspaceRoot, step, reapStderr)
	steps := unitSteps{gate: gate, onReap: newOnReapStep(workspaceRoot, reapStderr), tellsEnded: true, byName: true}
	if gate.active() {
		steps.sessionIDs = sessionIDsByInstance(workspaceRoot)
	}
	u := passUnit{reapTarget: reapTarget{SessionID: m.SessionID, InstancePath: instancePath, Agent: m.Agent, Mapping: m}}
	take := a.takeUnit(u, steps)
	// A unit kept on the way gets its record, as a pass's would.
	a.recordUnit(take.outcome)
	res.Removed = take.reaped
	res.Outcome = take.outcome
	return res, nil
}

// keepWhy is why a step of the reap keeps the unit, with the answer the keep
// gives: held for an item the step found (a listed session, a hold, a
// worktree niwa won't remove), could-not-check for a read or a step that
// couldn't finish. The zero value keeps nothing.
type keepWhy struct {
	Reason string
	Answer string
}

func heldWhy(reason string) keepWhy {
	if reason == "" {
		return keepWhy{}
	}
	return keepWhy{Reason: reason, Answer: clidoc.AnswerHeld}
}

func failedWhy(reason string) keepWhy {
	return keepWhy{Reason: reason, Answer: clidoc.AnswerCouldNotCheck}
}
