package removalpass

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/testhook"
	"github.com/tsukumogami/niwa/internal/workspace"
	"github.com/tsukumogami/niwa/internal/worktree"
)

// The acting half of a pass: what happens to a unit the rule lets go, and to
// a tombstone an interrupted pass left.
//
// A unit the rule lets go is still in use until it is gone, so the pass
// decides first and removes after: every read that can keep the unit runs
// before the first thing is removed, and once removal starts nothing but
// the destructive steps' own guards can stop it. In order:
//
//  1. the gate: the workspace's [session.before_remove] command;
//  2. the re-read: liveness again, a fresh process listing, and every
//     repository the walk found read again and compared with what the rule
//     read, then a snapshot of each one's refs, HEADs and stashes and a
//     hash of every record under .niwa, compared with the hash taken under
//     the lock before the rule judged the unit;
//  3. the sessions: the unit's mapped Claude sessions against the pass's
//     shared claude agents listing (taken once, for every unit). A listing
//     that failed, or a mapped session the listing holds, keeps the unit:
//     a session Claude Code lists still exists, stopped or running, and
//     its instance goes only once the session is deleted. The reap removes
//     no Claude session itself, except for a unit on its retire mark, whose
//     stopped sessions it removes at step 9b, each vetted here first;
//  4. the worktrees inside the instance, each linked worktree niwa's walk
//     found there, read on the instance's own path with nothing removed:
//     its repository's configuration (Env.RecheckConfig), its HEAD and
//     refs matched with the re-read's snapshot, a git status that reports
//     no entry, and the no-follow walk's dry run (removal.CheckWorktree);
//  5. the destroy prepared on the instance's own path;
//  6. the flip: the marker's lifecycle becomes removing, under the
//     instance lock, so the instance reads half-removed from here on;
//  7. the check after the flip, at the instance's own path: the process
//     listing and the snapshot again, compared with the re-read's (the
//     marker's lifecycle left out of its hash), each worktree's
//     repository configuration read again (Env.RecheckConfig), the session
//     store read again and a fresh claude agents listing. A mapped session
//     the listing now holds, or a listing or store that can't be read, keeps
//     the unit. Last, the second look for what arrived since the rule judged
//     the unit (removal.LookAgain);
//  8. the removal record of released items;
//  9. each worktree removed in place by the no-follow walk alone, with no
//     git call: the tree with its .git file last, then the admin
//     directory, then worktrees/ when it is empty;
//  9b. for a unit on its mark, one claude rm for each of its stopped
//     sessions, each after its job-directory vet, never with a force flag;
//  10. the removal of the instance in order: each clone and other
//     top-level entry through staging, the rest of .niwa/, the marker, the
//     directory;
//  11. the on-reap command, for a mapped unit, given the instance's
//     original path as the record of where it was, its result held;
//  12. the mapping's settlement.
//
// Nothing is renamed aside: the instance stays at its own path, so a pass
// that stops after the flip leaves a directory the next pass finishes, under
// the prelude (RemovalPrelude) that runs first for every unit it takes.
//
// A refusal at any step keeps the unit with one "niwa: kept" line naming
// the step and why. A keep from step 4 to step 8 removes nothing at all, and
// a keep at step 6, 7 or 8 puts the marker back. A failure at steps 9 and 10 (a walk
// that stops, a removal that fails) keeps the unit half-removed for the next
// pass to finish; what is gone by then are worktrees every read found clean
// and pushed. No on-reap command runs for a unit any of these keeps, and a
// kept unit's mapping is left exactly as it was.

// WorktreeRemover removes a linked worktree inside an instance for niwa
// destroy: the removal package's no-follow walk.
var WorktreeRemover worktree.WorktreeRemover = removal.NoFollowRemover

// WriteRemovalRecordFunc writes a removal record in niwa's host store and
// returns its name. A variable so a test can make the write fail.
var WriteRemovalRecordFunc = func(root string, r release.Removal) (string, error) {
	return release.WriteRemoval(enginebase.HomeDir(), root, r)
}

// RemovalRecordUnwritten is the word every removal path reports when it
// kept the instance because the removal record of what it lets go couldn't be
// written.
const RemovalRecordUnwritten = clidoc.ReasonRemovalRecordUnwritten

// RemovalRecordStays reports whether a reap that keeps a unit after its
// worktree walk began must leave its removal record in place: a released
// detached HEAD lives in its worktree, which the walk may have removed, and
// so may the only log that named a leftover commit. A released branch
// lives in the clone, which the walk never touches. rmRan is set once a claude
// rm ran, after which every record stays (see ClaudeRmNeverRan).
func RemovalRecordStays(walked, rmRan bool, released []release.Release, letGo []release.LetGo) bool {
	if rmRan {
		return true
	}
	if !walked {
		return false
	}
	if len(letGo) > 0 {
		return true
	}
	for _, r := range released {
		if r.Item.Kind == release.KindDetached {
			return true
		}
	}
	return false
}

// WriteRemovalRecord writes the removal record of r and returns its name,
// the one write every removal path makes before it removes anything a
// release let go: cleanup, destroy, the gone-worktree destroy, reap and
// retire. It then runs the removal-record test hook at path; when the test
// build forces the write to fail there, the record is taken back and the
// write reports failure, so no record is left behind. The caller keeps the
// instance on any error and reports RemovalRecordUnwritten.
func WriteRemovalRecord(root string, r release.Removal, path string) (string, error) {
	name, err := WriteRemovalRecordFunc(root, r)
	if err != nil {
		return "", err
	}
	if testhook.RemovalAfterRecord(path) {
		if derr := release.DropRemoval(enginebase.HomeDir(), root, name); derr != nil {
			return "", fmt.Errorf("the test build forced the write to fail, and the record couldn't be taken back: %v", derr)
		}
		return "", errors.New("the test build forced the write to fail")
	}
	return name, nil
}

// RemoveInstanceFunc removes a unit's instance, in place, through the destroy
// the pass prepared on the instance's own path: the instance's marker has
// been flipped to removing by then, and a stop leaves a half-removed
// instance the next pass finishes. A variable so a test can stand in for
// the removal.
var RemoveInstanceFunc = func(p *workspace.DestroyPlan, at string) error {
	return p.Remove(at)
}

// tryTombstoneLockFunc takes the workspace's tombstone lock exclusively, for
// the recovery of a tombstone an older niwa's interrupted pass left. The
// reap pass itself takes no tombstone lock now that it removes in place. A
// single try that never waits. A variable so a test can watch the takes.
var tryTombstoneLockFunc = func(workspaceRoot string) (func(), error) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil, errors.New("the home directory can't be resolved, so the tombstone lock can't be taken")
	}
	return workspace.TryFileLock(workspace.TombstoneLockPath(home, workspaceRoot), instancelock.Holder("reap"))
}

// maxDifferencesNamed bounds how many differences one kept line names.
const maxDifferencesNamed = 5

// changedReason is the kept reason for the differences a re-read or the
// check after the flip found.
func changedReason(diffs []string) string {
	shown := diffs
	suffix := ""
	if len(shown) > maxDifferencesNamed {
		shown = shown[:maxDifferencesNamed]
		suffix = fmt.Sprintf(" and %d more", len(diffs)-maxDifferencesNamed)
	}
	return "changed during the pass: " + strings.Join(shown, "; ") + suffix
}

// PassActor is what one pass's units share: the rule's environment and
// policy, the pass's first process listing, and where kept units are
// recorded.
type PassActor struct {
	Ctx context.Context
	// passCtx, when set, is the pass's own context while ctx is a unit's
	// budget: the unit is judged under ctx and acted on under passCtx.
	passCtx context.Context
	Root    string
	JobsDir string
	// now is the pass's one clock reading, the rule's Policy.Now.
	Now         time.Time
	verdictOnly bool
	LockHolder  string
	// out and grace are the pass's own (PassScope.Out, PassScope.Grace).
	Out   io.Writer
	Grace *sessionlist.GraceWarning
	// lockHeld is set when the caller holds each unit's instance lock
	// already (a one-unit reap for a command that took it), so takeUnit
	// doesn't take it again.
	LockHeld bool
	Cfg      *config.WorkspaceConfig
	CfgErr   error

	env    *removal.Env
	Policy removal.Policy
	// attributed is every instance a setup call named, the ones the
	// listing is attributed to.
	attributed []string

	// claude is what the pass's claude calls run with: its environment and
	// its jobs root. sessions is the pass's one claude agents listing,
	// shared by every copy of the actor.
	claude   *ClaudeCalls
	Sessions *PassSessions

	// open is the pass's one read of who has a session open, shared by every
	// copy of the actor. Only the first question about a unit uses it. An actor
	// that Setup didn't prepare has none, and each question then reads afresh.
	open *OpenRecords

	// trim is the acting pass's trim of kept units' idle build trees
	// (pass_trim.go); nil when the pass doesn't trim.
	trim *trimStep

	// vover is the verdict-only mode's over question (verdict_over.go);
	// nil in an acting pass.
	vover *verdictOverStep

	// lookups is the verdict-only run's questions to GitHub; nil in an
	// acting pass, which asks none for its units.
	lookups *pullLookups

	// gateWarnings takes what a verdict-only pass's before_remove secrets
	// warn of, each line once; nil prints none (PassScope.GateWarnings).
	gateWarnings io.Writer

	// StoreUnread takes each instance a failed reading of the session store
	// kept. A pass's is its PassResult.StoreUnread, shared by every copy of the
	// actor; nil records nothing.
	StoreUnread map[string]bool
}

// storeFailed records that a reading of the session store failed for instance,
// which stays for it. A reading the deadline ended isn't one: that instance
// counts as not reached.
func (a *PassActor) storeFailed(instance string) {
	if a.StoreUnread != nil && a.Ctx.Err() == nil {
		a.StoreUnread[instance] = true
	}
}

// PassSessions is a pass's one `claude agents --json --all` listing, taken
// when the first unit with a mapped Claude session reaches its session step.
type PassSessions struct {
	listed bool
	rows   []ClaudeSessionRow
	err    error
}

// setup prepares the units of one stage of the pass. The rule's environment
// and the process listing are made once per pass, under ctx, the first time
// a stage has a unit to judge, so a pass with nothing to judge makes no
// scratch directory and lists no processes. The attribution is redone on
// every call, over every instance any call named, so a later stage's units
// (the backstop's candidates, set up after the mapped units) are attributed
// in the same listing as the earlier ones. The listing itself isn't taken
// again: each unit's re-read takes a fresh one and compares.
func (a *PassActor) Setup(ctx context.Context, instances []string) {
	a.attributed = append(a.attributed, instances...)
	if a.env == nil {
		a.env = NewRemovalEnv(a.Root, enginebase.HomeDir(), os.Getenv("PATH"))
		if a.verdictOnly {
			// The question writes nothing into an instance: the scan's
			// merge-tree runs on a scratch copy of the objects.
			a.env.EnableReadOnlyScan()
		}
		a.Policy = RemovalPolicy(a.Cfg, a.env)
		a.Policy.ConfigError = a.CfgErr
		a.Policy.JobsRoot = a.JobsDir
		a.Policy.Now = a.Now
		a.Policy.KeptHolds = keptHoldsFor(a.Root, a.Cfg)
		// The pass moves discarded files into the kept set before it removes
		// anything, so a person's discards count here.
		a.Policy.Discards = discardPolicy(a.Root, a.Cfg)
		if a.Cfg != nil {
			// The rule names a kept unit's idle build trees, which the
			// acting pass trims and the verdict-only mode shows.
			a.Policy.Trim = a.Cfg.Session.Removal.TrimEnabled()
			a.Policy.TrimAfter = a.Cfg.Session.Removal.TrimAfterDuration()
		}
		a.Policy.Processes = ListProcessesFunc(ctx, a.env)
		a.claude = passClaudeCalls(a.env, a.Root, a.JobsDir)
		a.Sessions = &PassSessions{}
		if a.open == nil {
			a.open = NewOpenRecords(a.Root, a.JobsDir)
		}
	}
	a.Policy.Processes.Attribute(a.attributed, nil)
}

// openHold is OpenHold about one instance of the pass. records is a.open for
// the first question about it, and nil, a read of its own, right before
// something of it is removed. With no jobs root the first question is about
// registered holds alone: every unit then keeps on liveness, whose reason says
// why the root can't be resolved.
func (a *PassActor) openHold(instance string, records *OpenRecords) KeepWhy {
	return OpenHold(OpenQuestion{
		Root: a.Root, Instance: instance, JobsDir: a.JobsDir, Now: a.Now, Records: records,
		RegisteredOnly: records != nil && a.JobsDir == "",
		storeFailed:    func() { a.storeFailed(instance) },
	})
}

// close releases the environment.
func (a *PassActor) Close() {
	if a.env != nil {
		a.env.Close()
	}
}

// UnitSteps is what acting on a unit takes beyond the unit: the gate it is
// asked under, and for a mapped unit the on-reap step.
type UnitSteps struct {
	Gate   *RemovalGate
	OnReap *OnReapStep
	// tellsEnded is set by reap and retire alone: their unit's liveness was
	// read for this removal, so the gate may be told, through SessionsEnded,
	// that every session mapped to the path has ended. Every other step
	// leaves it false, and the gate hears an empty value.
	TellsEnded bool
	// byName is set by retire alone: a person or a coordinator named this
	// unit to remove, so the gate is told its sessions ended when they are
	// stopped, not only when they are gone. The pass leaves it false: a
	// stopped session nobody asked to remove can still be resumed.
	ByName bool
}

// unreadRecords is why a removal somebody asked for by name withholds the
// sessions-ended value from the instance: any damaged session record of the
// workspace (anyDamagedWhy), or "". The pass never asks.
func (a *PassActor) unreadRecords() string {
	mappings, unread, err := workspace.ReadSessionStore(a.Root)
	if err != nil {
		return "the session store can't be read again: " + err.Error()
	}
	return anyDamagedWhy(mappings, unread)
}

// SessionsEnded is the bit a removal hands the gate as
// NIWA_REMOVE_SESSIONS_ENDED. It reads nothing: it derives the bit from the
// instance's liveness, as the step's own read left it, and the session ids
// mapped to the path, whatever made each mapping. With no id it is false.
//
// LivenessGone, which says every mapped session was found gone, always sets
// it. LivenessStopped, which says each one is stopped or gone and nothing
// else is rooted there, sets it only when byName is true, for a removal
// somebody asked for by name: the automatic reap of a marked unit passes
// false, so a session that can still be resumed keeps its run there.
//
// The liveness doesn't cover the instance's processes. Each caller has read
// them by the time the bit is used: Evaluate does for a reap and a retire,
// ReadSessionsEnded for a cleanup and a destroy.
func SessionsEnded(liveness removal.Liveness, ids []string, byName bool) bool {
	if len(ids) == 0 {
		return false
	}
	return liveness == removal.LivenessGone || byName && liveness == removal.LivenessStopped
}

// unitTake is what taking one unit did: whether the instance was removed,
// the kept lines to print, the verdict a verdict-only pass records (or, for
// an acting pass, an unreached one to count), and the unit's outcome.
type unitTake struct {
	Reaped  bool
	kept    []KeptUnit
	judged  *UnitVerdict
	Outcome UnitOutcome
	// trimmed counts the build trees the trim removed from a unit kept.
	trimmed int
}

// takeUnit takes one unit under its instance's lock: it reads liveness
// again, reads its sessions' facts, asks the rule, and for a unit the rule
// lets go, asks the gate and acts. A verdict-only pass records the verdict
// and stops there. A unit the rule keeps is reported once for the check that
// decided it and once more for every other hold check, so a unit kept for two
// sessions shows both.
//
// A mapped unit whose session reads live is checked for a reap on its mark:
// when every session in it is stopped (StoppedLiveness) and its retire mark
// is valid under the lock, voids included, it is judged with its liveness
// stopped, marked, and its launch record looked up. Any other live unit is
// left alone as before.
func (a *PassActor) TakeUnit(t PassUnit, steps UnitSteps) unitTake {
	name := reapTargetName(t.ReapTarget)
	out := unitTake{Outcome: UnitOutcome{Name: name, InstancePath: t.InstancePath, Kind: OutcomeUnreached, SessionID: t.SessionID}}
	if a.verdictOnly && (a.vover == nil || a.vover.seam == nil) && !a.LockHeld {
		// The question reads the instance's lock and never takes it: it
		// writes nothing, so another command's hold is read, not waited on
		// or disturbed. A held lock, or one that can't be read, is a check
		// that couldn't run. The one exception is a workspace that
		// configures [session.over]: its command is asked under the lock,
		// as an acting pass asks it, so that unit's judgment takes the lock.
		held, holder, err := readInstanceLock(t.InstancePath)
		if err != nil || held {
			item := lockCheck(holder)
			if err != nil {
				item.Evidence = "the instance's lock couldn't be read: " + removal.ScrubEvidence(err.Error(), 200)
			}
			out.Outcome.Kind, out.Outcome.Reason, out.Outcome.NoRecord = OutcomeKept, instancelock.Reason(workspace.ErrLockHeld), true
			out.judged = &UnitVerdict{Name: name, Reached: true, Verdict: removal.Verdict{Kind: removal.Keep, Checks: []removal.Check{item}}}
			return out
		}
	} else if !a.LockHeld {
		release, err := instancelock.Take(t.InstancePath, a.LockHolder)
		if err != nil {
			// The pass prints the line with its other kept lines, from
			// out.kept, so the count includes the unit.
			out.Outcome.Kind, out.Outcome.Reason, out.Outcome.NoRecord = OutcomeKept, instancelock.Reason(err), true
			out.kept = []KeptUnit{{Name: name, Reason: instancelock.Reason(err), Class: clidoc.AnswerCouldNotCheck}}
			if a.verdictOnly {
				// Reached has one meaning: the unit was read as far as
				// niwa could, and a lock another command holds is a lock
				// check that couldn't run, as in the branch above.
				item := lockCheck("")
				if !errors.Is(err, workspace.ErrLockHeld) {
					item.Evidence = "the instance's lock couldn't be taken: " + removal.ScrubEvidence(err.Error(), 200)
				}
				out.judged = &UnitVerdict{Name: name, Reached: true, Verdict: removal.Verdict{Kind: removal.Keep, Checks: []removal.Check{item}}}
			}
			return out
		}
		defer release()
	}

	if _, err := os.Lstat(t.InstancePath); errors.Is(err, fs.ErrNotExist) {
		// Another pass or command removed the instance since selection:
		// there is nothing left to judge or act on, and nothing to report.
		out.Outcome.Reason, out.Outcome.NoRecord = "the instance is gone", true
		if a.verdictOnly {
			out.judged = &UnitVerdict{Name: name, Gone: true}
		}
		return out
	}
	if why := a.openHold(t.InstancePath, a.open); why.Reason != "" {
		// Asked before the prelude, which removes, and before the rule, whose
		// keep still trims build trees. Nothing of a held instance is removed.
		out.Outcome.Kind, out.Outcome.Reason, out.Outcome.ReasonClass = OutcomeKept, why.Reason, why.Answer
		out.kept = []KeptUnit{{Name: name, Reason: why.Reason, Class: why.Answer}}
		if a.verdictOnly {
			out.judged = &UnitVerdict{Name: name, Reached: true, Verdict: removal.Verdict{Kind: removal.Keep, Checks: []removal.Check{holdCheck(why)}}}
		}
		return out
	}
	if !a.verdictOnly {
		// Under the lock and before any judgment: an earlier removal's
		// staged remains and begun worktree removals are finished, and
		// stale marker temp files go. A prelude that fails keeps the unit
		// with the prelude's own answer; the next pass starts it again.
		if err := RemovalPrelude(t.InstancePath); err != nil {
			reason, answer := removal.ScrubEvidence(err.Error(), GateReasonMax), RefusalAnswerOf(err)
			out.Outcome.Kind, out.Outcome.Reason, out.Outcome.ReasonClass = OutcomeKept, reason, answer
			out.kept = []KeptUnit{{Name: name, Reason: reason, Class: answer}}
			return out
		}
	}
	if t.backstop && BackstopMapped(a.Root, t.InstancePath) {
		// A mapping that names the instance, or may, appeared since selection:
		// the backstop leaves it alone, and the next pass selects or reports it.
		out.Outcome.Reason, out.Outcome.NoRecord = "a session mapping names it now, or one niwa can't read or place may", true
		return out
	}
	if t.backstop && markedLately(t.InstancePath, a.Now) {
		// Its create took longer than the wait, and the marker came after the
		// pass selected it: the last one of a create given a niwa path, or the
		// first one of a plain dispatch (markedLately).
		out.Outcome.Reason, out.Outcome.NoRecord = "it was made a moment ago, and its wait isn't over", true
		return out
	}
	// The records under .niwa as they are before any read the judgment
	// makes, under the lock and after the prelude. The re-read compares its
	// own hash of them with this one, so a record written or changed after
	// the rule judged the unit (while the gate ran, say) keeps it. Only an
	// acting pass reaches the re-read, so a verdict-only pass reads nothing
	// here and leaves records empty. Nothing niwa writes lands under .niwa
	// between here and the re-read: the over step writes its mark before
	// the unit is taken.
	var records removal.Records
	if !a.verdictOnly {
		records = removal.ReadRecords(t.InstancePath)
	}

	unit := removal.Unit{
		Name:         name,
		InstancePath: t.InstancePath,
		SessionID:    t.SessionID,
	}
	unit.JobDir, unit.JobDirGone = removal.FindJobDir(a.JobsDir, t.SessionID)
	// The instance's releases, read once under the lock from niwa's host
	// store and bound to the creation time its state records. One that
	// can't be read is no release, so the rule keeps what it finds.
	var created time.Time
	if c, err := removal.InstanceCreated(t.InstancePath); err == nil {
		created = c
		unit.Releases = release.Load(enginebase.HomeDir(), a.Root, filepath.Base(t.InstancePath), created)
	}
	// A review instance's pull-request clone is judged against the heads
	// niwa watch recorded for it; a record that can't be read keeps.
	unit.ReviewHeads, unit.ReviewHeadsErr = LoadReviewHeads(a.Root, t.InstancePath)
	switch {
	case a.verdictOnly && t.asDestroy:
		// The question must equal unforced destroy, which removes an
		// instance no session is mapped to. The missing mapping alone is
		// no liveness keep here; the session listing, the process tree and
		// every other check still apply. The reap's own pass keeps
		// treating such an instance as live: it acts only on what it
		// dispatched.
		unit.Liveness = removal.LivenessGone
	case t.never != "" && t.neverHeld:
		// Found, not unread: the instance has no ephemeral session mapping.
		unit.Liveness, unit.LivenessReason = removal.LivenessLive, t.never
	case t.never != "":
		unit.Liveness, unit.LivenessReason = removal.LivenessUnreadable, t.never
	case t.backstop:
		unit.Liveness, unit.LivenessReason = GuardLiveness(a.JobsDir, t.InstancePath, time.Now(), a.Grace)
	default:
		unit.Liveness, unit.LivenessReason = RereadLiveness(a.Root, t.ReapTarget, a.JobsDir, time.Now(), a.Grace)
	}
	sessions, read := UnitSessionFactsFunc(a.Ctx, a.Root, t.InstancePath, a.JobsDir, a.Now, a.Out)
	if !read {
		// The deadline ended the read, or the session store can't be read:
		// the unit counts as not reached and stays. An acting pass gets the
		// unreached verdict too, to count it.
		a.storeFailed(t.InstancePath)
		out.Outcome.Reason, out.Outcome.Reach = "its sessions' facts could not be read", ReachCut
		out.judged = &UnitVerdict{Name: name, OutOfTime: outOfTimeSessionFacts}
		return out
	}
	unit.Sessions = sessions
	var rec *workspace.LaunchRecord
	var over *VerdictOver
	if !t.backstop && t.never == "" {
		unit.LaunchRecord, rec = unitLaunchRecord(a.Root, t.InstancePath)
		var mark removal.MarkState
		if unit.Liveness == removal.LivenessLive && ObservedAgentMapping(t.Agent) {
			// An act-time re-read under the lock, like the liveness reads
			// above: it takes the current time, not the pass's clock.
			l, reason := StoppedLiveness(a.Root, t.ReapTarget, a.JobsDir, time.Now(), a.Grace)
			switch {
			case l == removal.LivenessStopped:
				mark = a.readUnitMark(t, sessions)
				if mark.Kind == removal.MarkValid {
					unit.Liveness, unit.LivenessReason, unit.Marked = l, reason, true
				} else if a.verdictOnly {
					// The verdict-only mode shows a stopped unit as the
					// acting pass judges it: kept as stopped and unmarked,
					// with the build trees its trim would remove.
					unit.Liveness, unit.LivenessReason = l, reason
				}
			case l == removal.LivenessLive && a.vover != nil:
				over = &VerdictOver{State: clidoc.OverStateWorking, Exit: -1}
			}
		}
		if a.verdictOnly && over == nil {
			// The over question, asked as the acting pass would ask it
			// and writing nothing; an over answer judges the unit on the
			// mark it would write.
			over = a.verdictOverFor(t, &unit, mark)
		}
	}
	if unit.Liveness == removal.LivenessGone || unit.Liveness == removal.LivenessStopped {
		// The unit's registered helpers: a live process one of them matches
		// doesn't keep a unit whose session is gone or stopped. A working
		// session's unit never gets as far as the listing, so none are read
		// for it.
		unit.Helpers = a.unitHelpers(t.InstancePath)
	}
	dirs := a.PlaceJobDirs(t, &unit)
	if own := dirs.own; !a.verdictOnly {
		if own.Dir == "" && t.SessionID != "" {
			// An unmarked unit's, left behind by Claude Code.
			own = DoomedJobDir{Session: MappedSessionRow(t.SessionID), Dir: unit.JobDir}
		}
		if own.Dir != "" {
			dirs.ownBefore = JudgeJobDir(a.Ctx, unit, a.Policy, own).Checks
		}
	}
	var verdict removal.Verdict
	var policy removal.Policy
	if a.verdictOnly {
		verdict = a.askQuestion(t, unit)
	} else {
		policy = a.unitPolicy(t.InstancePath)
		verdict = EvaluateFunc(a.Ctx, unit, policy)
	}
	verdict = a.WithJobDirs(verdict, unit, dirs)
	if a.verdictOnly {
		// A verdict-only pass runs no prelude and removes nothing: staged
		// remains of an earlier removal keep the unit, as a check that
		// couldn't run, naming the command that finishes it.
		verdict = WithStagedRemains(verdict, t.InstancePath)
	}
	out.Outcome.Checks = verdict.Checks
	out.Outcome.Marked = unit.Marked
	out.Outcome.Judged = true
	ranOut := ""
	if a.Ctx.Err() != nil {
		// The unit's budget, or the pass's deadline, ended during its
		// judgment: the unit keeps, whatever the verdict says, and counts as
		// cut short in its unit record and the not-reached count. It is
		// never acted on, in either mode.
		out.Outcome.Reach = ReachCut
		ranOut = string(verdict.OutOfTime)
		if ranOut == "" {
			ranOut = outOfTimeAfterChecks
		}
		if verdict.Kind == removal.Reap {
			verdict.Kind = removal.Keep
			verdict.Checks = append([]removal.Check{{Name: removal.CheckName(ranOut), Class: removal.KeepCouldNotCheck,
				Evidence: "the unit's time ran out before its judgment finished"}}, verdict.Checks...)
			out.Outcome.Checks = verdict.Checks
		}
	}
	if a.verdictOnly {
		// A unit cut short mid-evaluation has a verdict built from checks
		// that didn't finish: it counts as not reached, naming the check
		// that ran out of time.
		out.judged = &UnitVerdict{Name: name, Reached: ranOut == "", Verdict: verdict, Over: over, OutOfTime: ranOut}
		return out
	}
	if a.passCtx != nil {
		// The unit's budget bounds its judgment, not its removal: the gate,
		// the flip, the removal and the on-reap command run under the
		// pass's deadline, as before units had budgets, so the budget never
		// cuts a removal part-way. A unit whose budget ended is kept above.
		a.Ctx = a.passCtx
	}
	if verdict.Kind != removal.Reap {
		first, _ := verdict.First()
		out.Outcome.Kind, out.Outcome.Keep = OutcomeKept, &first
		if first.Name == removal.CheckLiveness && unit.Liveness != removal.LivenessGone && unit.Liveness != removal.LivenessStopped {
			// A session that came back between selection and this re-read
			// is a live session, not a kept unit: it is left alone without
			// a word, as selection leaves it. A liveness the re-read
			// couldn't read is left the same way, silently, as the reap
			// before the rule left it. A liveness keep for a session read
			// as gone, or as stopped on a mark, names a live process, or a
			// process listing that failed, and is printed like any other
			// keep.
			return out
		}
		out.kept = KeptUnitLines(name, verdict)
		// A unit the rule keeps loses its idle build trees, under the
		// same lock.
		out.trimmed = a.trimUnit(name, t.InstancePath, verdict)
		return out
	}
	return a.actReap(t, unit, policy, dirs, verdict, steps, rec, out, created, records)
}

// KeptUnitLines is the kept-unit lines for a keeping verdict: its first keeping
// check, then every further hold check, so each session hold gets its own
// line after whatever kept the unit first. The pass and the cleanups
// (keptByRule) both report through it, so they print the same lines.
func KeptUnitLines(name string, v removal.Verdict) []KeptUnit {
	first, _ := v.First()
	// Every line of a unit starts with the unit's answer, so the lines and
	// reap's count agree on it.
	class := VerdictAnswer(v)
	kept := []KeptUnit{{Name: name, Check: first, Class: class}}
	for i, c := range v.Checks {
		if i > 0 && c.Name == removal.CheckHold {
			kept = append(kept, KeptUnit{Name: name, Check: c, Class: class})
		}
	}
	return kept
}

// actReap takes a unit the rule let go through the acting steps, in the
// order the file's comment gives, and reports whether it was removed or why
// it was kept. A unit judged stopped on its mark takes the mark's variant of
// the gate, the re-read and the session steps (pass_marked.go): a refusal by
// the gate, the job-directory vet or claude rm is recorded against the mark,
// and its sessions are removed after its worktrees.
//
// A verdict that let released items go has its removal record written right
// after the last check that can keep the unit and before anything is
// removed; a write that fails keeps the unit. A step after it that keeps the
// unit takes the record back only while all it lists is surely still there
// (RemovalRecordStays).
//
// p is the policy v was judged under, for the second look at the instance.
func (a *PassActor) actReap(t PassUnit, unit removal.Unit, p removal.Policy, dirs UnitJobDirs, v removal.Verdict, steps UnitSteps, rec *workspace.LaunchRecord, out unitTake, created time.Time, records removal.Records) unitTake {
	marked := unit.Marked && unit.Liveness == removal.LivenessStopped
	// keepAs keeps the unit for an acting step's refusal, with the answer
	// the step gives: held, or could-not-check for a check that couldn't run.
	keepAs := func(answer, reason string) unitTake {
		out.Outcome.Kind, out.Outcome.Reason, out.Outcome.ReasonClass = OutcomeKept, reason, answer
		out.kept = []KeptUnit{{Name: unit.Name, Reason: reason, Class: answer}}
		return out
	}
	keepFor := func(k KeepWhy) unitTake { return keepAs(k.Answer, k.Reason) }
	// fail keeps the unit for a step that couldn't finish: a read that
	// changed or failed, a lock, a flip to removing or a removal. No item is held.
	fail := func(reason string) unitTake { return keepAs(clidoc.AnswerCouldNotCheck, reason) }
	// disagree keeps a marked unit for a step that refused the reap, with
	// the instance at its own path, and records the refusal against the
	// mark, which stays valid.
	disagreeAs := func(answer string, d removal.Disagreement) unitTake {
		r := keepAs(answer, DisagreementReason(d))
		r.Outcome.Disagreement = a.recordDisagreement(t.InstancePath, d)
		return r
	}
	disagree := func(d removal.Disagreement) unitTake {
		answer := clidoc.AnswerHeld
		if d.Step == MarkStepGate {
			answer = GateAnswerOf(steps.Gate)
		}
		return disagreeAs(answer, d)
	}

	// The gate: the workspace's pre-removal command gets the last word on
	// each unit, after the rule. A refusal prints its own spare line; for a
	// unit on its mark the refusal is a disagreement, printed with the step.
	gate := steps.Gate
	var ids []string
	if gate.Active() {
		var why KeepWhy
		if ids, why = a.commandSessionIDs(t.InstancePath); why.Reason != "" {
			return keepFor(why)
		}
	}
	ended := steps.TellsEnded && SessionsEnded(unit.Liveness, ids, steps.ByName)
	withheld := ""
	if ended && steps.ByName {
		// The rule reads a stopped session from its job entry. Whether one is
		// running now, under its own id or another, is Claude Code's listing
		// to say, so it is read before the gate hears the sessions ended. The
		// session step below reads the same listing again.
		if marked {
			if _, why := a.MarkedSessions(t); why.Reason != "" {
				return keepFor(why)
			}
		}
		if withheld = a.unreadRecords(); withheld != "" {
			ended = false
		}
	}
	allowed, reason := gate.CheckEnded(t.InstancePath, ids, ended)
	if !allowed && withheld != "" && GateAnswerOf(gate) == clidoc.AnswerHeld {
		reason += "; " + WithheldReason(withheld)
	}
	if marked {
		if !allowed {
			return disagree(removal.Disagreement{Step: MarkStepGate, Message: reason})
		}
	} else if !allowed {
		// The refusal's own line is printed with the pass's other kept
		// lines, from out.kept, so the line, the count and the unit record
		// give one answer.
		return keepAs(GateAnswerOf(gate), reason)
	}

	// The re-read. The unit's registered helpers are read again first and
	// apply to the re-read's fresh process listing and to the check after the
	// flip. A pid record that changes after this read changes the snapshot of
	// the records under .niwa, which the check after the flip compares.
	helpers := a.unitHelpers(t.InstancePath)
	reread, diffs, unread := a.reread(t, v, marked, helpers, records)
	if len(diffs) > 0 {
		return keepFor(a.changeKeepWithArrivals(diffs, unread, unit, p, v))
	}

	// The sessions' facts again: a mode or wait record set, or a person's
	// turn, since the rule read them (while the gate ran, say) keeps the
	// unit, as does a read that doesn't finish.
	if why := a.rereadFacts(t); why.Reason != "" {
		return keepFor(why)
	}

	// The sessions: a mapped Claude session Claude Code still lists, stopped
	// or running, still exists, and its instance stays. On a mark, the
	// stopped sessions are the ones the reap removes, each vetted now.
	var chosen []ClaudeSessionRow
	if marked {
		rows, why, vet := a.markedRemovals(t)
		if vet != nil {
			return disagreeAs(vet.Answer, vet.Disagreement)
		}
		if why.Reason != "" {
			return keepFor(why)
		}
		chosen = rows
	} else if why := a.SessionStep(t); why.Reason != "" {
		return keepFor(why)
	}
	finisher := a.jobDirFinisher(unit, dirs, v.LetGo)
	left, why := a.leftJobDirs(t, unit, finisher)
	if why.Reason != "" {
		return keepFor(why)
	}

	// The worktrees inside the instance, read on its own path with nothing
	// removed. They are removed in place, after the flip.
	worktrees, why := a.checkWorktrees(t, v, reread)
	if why.Reason != "" {
		return keepFor(why)
	}

	// The destroy, checked and resolved on the instance's own path: its
	// root and symlink checks, and the trust keys that need the path to
	// exist.
	warnings := NewScrubLineWriter(a.Out, 400)
	defer warnings.Flush()
	plan, err := workspace.PrepareDestroy(a.Root, t.InstancePath,
		workspace.WithDestroyReporter(workspace.NewWarningReporter(warnings)))
	if err != nil {
		return fail("the destroy was refused: " + err.Error())
	}

	// The instance's forms are read while nothing has been removed.
	forms := instanceForms(t.InstancePath)
	testhook.RemovalAtTombstoneLock(t.InstancePath)

	// The flip to removing, after every check that can keep the unit and
	// before the removal record, the worktree walk and the first deletion.
	// Then the last reads, at the instance's own path: the process listing
	// and the snapshot again compared with the re-read's (the marker's
	// lifecycle left out of the hash, since the flip changed it on
	// purpose), each worktree's configuration, the session store and
	// listing, whether niwa owes one of its sessions a wake, and last the
	// instance judged again for a file or a repository that wasn't there when
	// the rule read it, and whether a program has a session of it open now. A
	// read that finds a change restores the marker and keeps the unit with
	// nothing removed.
	lastCheck := a.LastSessionCheck
	if marked {
		lastCheck = func(t PassUnit) KeepWhy {
			if why := a.LastMarkedSessionCheck(t, chosen); why.Reason != "" {
				return why
			}
			return a.RecheckJobDirs(unit, dirs, chosen, v.LetGo)
		}
	}
	var postFlip KeepWhy
	restoreMarker, err := BeginRemoval(t.InstancePath, func() error {
		if diffs, unread := a.postFlipCheck(v, reread, forms, t.InstancePath, helpers); len(diffs) > 0 {
			postFlip = a.changeKeepWithArrivals(diffs, unread, unit, p, v)
			return errors.New(postFlip.Reason)
		}
		for _, w := range worktrees {
			if key, reason := a.env.RecheckConfig(a.Ctx, w.AdminDir, w.WorkTree); reason != "" {
				postFlip = KeepWhy{Reason: worktreeConfigReason(w, reason), Answer: ConfigAnswer(key)}
				return errors.New(postFlip.Reason)
			}
		}
		if why := lastCheck(t); why.Reason != "" {
			postFlip = why
			return errors.New(why.Reason)
		}
		// A wake the watcher came to owe since the facts were read.
		if why := owedWakeWhy(a.Root, t.InstancePath); why.Reason != "" {
			postFlip = why
			return errors.New(why.Reason)
		}
		late := removal.LookAgain(a.Ctx, unit, p, v)
		if diffs, unread := late.Differences(); len(diffs) > 0 {
			postFlip = ChangeKeep(diffs, unread)
			return errors.New(postFlip.Reason)
		}
		v.Released = append(slices.Clip(v.Released), late.Released...)
		v.LetGo = append(slices.Clip(v.LetGo), late.LetGo...)
		// The first answer is from the start of the pass, and a program that
		// opens a session takes no lock, so this one reads for itself.
		if why := a.openHold(t.InstancePath, nil); why.Reason != "" {
			postFlip = why
			return errors.New(why.Reason)
		}
		return nil
	})
	if err != nil {
		if postFlip.Reason != "" {
			// err's text is the reason, and the state the instance is in
			// when its marker couldn't be put back.
			return keepAs(postFlip.Answer, err.Error())
		}
		return keepAs(RefusalAnswerOf(err), err.Error())
	}

	// The removal record of the released items, written after the last
	// check and before the worktree walk, so a failed write keeps an
	// instance with everything in it. From here a step that keeps the unit
	// with its repositories in place takes the record back, unless the
	// walk has begun and what goes includes a detached HEAD or a leftover
	// commit: its worktree, and with it the HEAD or the log that named the
	// commit, may already be gone, so the record stays. So does every record
	// once a claude rm ran. A released branch lives in the
	// clone and is never removed by the walk.
	recordName := ""
	walked, rmRan := false, false
	if len(v.Released) > 0 || len(v.LetGo) > 0 {
		name, err := WriteRemovalRecord(a.Root, release.Removal{
			Instance:      filepath.Base(t.InstancePath),
			Created:       created,
			WorkspaceRoot: a.Root,
			RemovedAt:     time.Now(),
			Released:      v.Released,
			LetGo:         v.LetGo,
		}, t.InstancePath)
		if err != nil {
			restoreMarker()
			return fail(RemovalRecordUnwritten + ": the removal record of what it lets go couldn't be written, so the instance was kept: " + err.Error())
		}
		recordName = name
	}
	takeBack := func(reason string) string {
		if recordName == "" {
			return reason
		}
		if RemovalRecordStays(walked, rmRan, v.Released, v.LetGo) {
			return reason + "; its removal record stays, since what it lists may already be gone"
		}
		if err := release.DropRemoval(enginebase.HomeDir(), a.Root, recordName); err != nil {
			reason += "; its removal record couldn't be taken back: " + err.Error()
		}
		return reason
	}

	// The kept-set move: the files the keep record names, and the ones a
	// discard released, go into the workspace's kept set before any worktree
	// or the instance is removed. Each is opened again under the kept-set
	// lock and a keep record's file or a discard's patch hashed against its
	// record, so one changed, swapped or deleted since the rule's read
	// refuses the move.
	// A refused or failed move moves nothing and keeps the unit with its
	// marker restored. Once it is done, every moved path must be gone from
	// the instance: anything found at one again changed during the pass
	// and keeps the unit, the moved files staying in their entry.
	keptEntry, err := a.moveKept(t, unit, v, created)
	if err != nil {
		restoreMarker()
		return keepAs(keptRefusalAnswer(err), takeBack(err.Error()))
	}
	if keptEntry != "" {
		if back := removal.MovedPathsBack(removal.Base{Instance: t.InstancePath, JobDir: unit.JobDir}, movedPaths(v)); len(back) > 0 {
			restoreMarker()
			return fail(takeBack("changed during the pass: " + strings.Join(back, ", ") + " is back after its move into " + keptEntry))
		}
	}

	// The worktrees, removed in place by the no-follow walk alone, deepest
	// first. No read that can keep the unit runs from here to the
	// directory's removal; a stop here is the walk's own. The marker reads
	// removing, so a stop after the first removal is finished by the next
	// run; one before it restores the marker.
	removedAny := false
	for _, w := range deepestFirst(worktrees) {
		walked = true
		if err := WorktreeRemover.RemoveWorktree(t.InstancePath, w.WorkTree, w.AdminDir); err != nil {
			// A walk that began leaves its begun mark and counts as a removal.
			if removal.WorktreeBegun(w.AdminDir) {
				removedAny = true
			}
			if !removedAny {
				restoreMarker()
			}
			return fail(takeBack("worktree " + w.Rel + " was not removed: " + err.Error()))
		}
		removedAny = true
	}

	// On a mark, the unit's stopped sessions go next, after every worktree
	// inside the instance: one claude rm each, after its job-directory vet.
	// A refusal is recorded against the mark. The worktrees are already
	// gone by then, so the instance stays half-removed: the marker reads
	// removing and the next run finishes it. That is the specified order
	// (worktrees before the session), and no work is lost: the walk removes
	// only each worktree's files and its admin directory under the clone's
	// .git/worktrees/, runs no git and touches no ref, so the branches and
	// their commits stay in the clones. Only a worktree's own HEAD and
	// per-worktree refs and log go with its admin directory; a released
	// detached HEAD or a leftover commit keeps its removal record (see
	// takeBack).
	sessionsGone := 0
	if marked {
		gone, ran, answer, d := a.removeMarkedSessions(finisher, chosen)
		sessionsGone, rmRan = gone, ran
		if d != nil {
			// With a worktree or a session already removed, the removal
			// has begun and the marker stays removing.
			if len(worktrees) == 0 && gone == 0 {
				restoreMarker()
			}
			r := keepAs(answer, takeBack(DisagreementReason(*d)))
			r.Outcome.Disagreement = a.recordDisagreement(t.InstancePath, *d)
			return r
		}
	}

	// The job directories Claude Code left of sessions it no longer lists go
	// last before the instance, which with its session record is what leads
	// to them.
	if len(left) > 0 {
		began, why := a.removeLeftJobDirs(finisher, left)
		if began {
			sessionsGone, rmRan = sessionsGone+1, true
		}
		if why.Reason != "" {
			if !removedAny && sessionsGone == 0 {
				restoreMarker()
			}
			return keepAs(why.Answer, takeBack(why.Reason))
		}
	}

	if err := RemoveInstanceFunc(plan, t.InstancePath); err != nil {
		reason := "removing it failed: " + err.Error()
		// A removal that began may have taken some of the instance with
		// it, so its record stays; one refused before it began removed
		// nothing, and the marker goes back.
		var started *workspace.RemovalStartedError
		if !errors.As(err, &started) {
			reason = takeBack(reason)
			if !removedAny && sessionsGone == 0 {
				restoreMarker()
			}
		}
		return fail(reason)
	}

	// The instance's ledger vouches for records that are gone with it. The
	// destroy removed it already; this covers a removal made another way.
	_ = removal.NewLedgerStore(enginebase.HomeDir(), a.Root).Remove(filepath.Base(t.InstancePath))

	out.Reaped = true
	out.Outcome.Released = v.Released
	switch {
	case marked:
		out.Outcome.Kind = OutcomeReapedOnMark
	case t.backstop:
		out.Outcome.Kind = outcomeReapedBackstop
	default:
		out.Outcome.Kind = OutcomeReapedOnDeletedSession
	}
	out.Outcome.KeptEntry = keptEntry
	stampReaped(out.Outcome.Kind, rec, keptEntry)

	// The session is gone and so is its instance. The on-reap command runs
	// now, for a mapped unit, given the instance's original path as the
	// record of where it was. A failed run isn't a refusal: it has printed
	// its warning, and the mapping settled below keeps the session for the
	// next reap to run it again. The mapping goes once the command has run
	// for it. Both happen before the instance's lock is released, so the
	// next command to take it finds neither.
	if steps.OnReap != nil && t.Mapping.SessionID != "" {
		steps.OnReap.Settle(t.Mapping)
	}
	return out
}

// checkWorktrees is the pass's read of the worktrees inside the unit, on the
// instance's own path, with nothing removed: for every linked worktree
// niwa's walk found there, its repository's configuration, its HEAD and
// refs against the re-read's snapshot and a git status that must report
// nothing the kept-set move won't take, then the no-follow walk's dry run,
// which must find nothing it would stop at. It returns the worktrees, or the
// reason the unit keeps.
func (a *PassActor) checkWorktrees(t PassUnit, v removal.Verdict, snap removal.Snapshot) ([]removal.Worktree, KeepWhy) {
	var worktrees []removal.Worktree
	for _, r := range v.Repos {
		if w, ok := r.Worktree(); ok {
			worktrees = append(worktrees, w)
		}
	}
	for _, w := range worktrees {
		if key, reason := a.env.RecheckConfig(a.Ctx, w.AdminDir, w.WorkTree); reason != "" {
			// A key that names a program is found, so held; a configuration
			// that couldn't be read is could-not-check, as destroy answers.
			return nil, KeepWhy{Reason: worktreeConfigReason(w, reason), Answer: ConfigAnswer(key)}
		}
		if diffs, unread := a.env.WorktreeChanges(a.Ctx, v, snap, t.InstancePath, w); len(diffs) > 0 {
			return nil, ChangeKeep(diffs, unread)
		}
		if err := removal.CheckWorktree(t.InstancePath, w.WorkTree, w.AdminDir); err != nil {
			reason := "worktree " + w.Rel + " would not be removed: " + err.Error()
			// The walk stops on what it found (a repository, a lock, another
			// filesystem) as held; an open or read that failed found nothing.
			if removal.WalkChanged(err) {
				return nil, FailedWhy(reason)
			}
			return nil, HeldWhy(reason)
		}
	}
	return worktrees, KeepWhy{}
}

// LastSessionCheck is the pass's last read of the sessions before its first
// removal: the session store read again and a fresh claude agents listing.
// The second look at the instance comes after it. It keeps
// the unit when Claude Code now lists one of its mapped Claude sessions, or one
// started for it that no session record names (unrecordedSessions), when
// the store or the listing can't be read, or when a damaged record may name
// it. It starts no git. A unit with neither asks for no
// listing. A session mapped after this read is harmless: ClaudeOwners keeps
// only mappings at the unit's original path, which is where the unit stays
// until it is gone.
func (a *PassActor) LastSessionCheck(t PassUnit) KeepWhy {
	owners, missing, why := a.unitSessions(t, "the session store can't be read again before the first removal")
	if len(owners)+len(missing) == 0 || why.Reason != "" {
		return why
	}
	rows, err := ListClaudeSessionsFunc(WithClaudeCalls(a.Ctx, a.claude))
	if err != nil {
		return FailedWhy("Claude Code's sessions could not be listed again before the first removal: " + err.Error())
	}
	if why := a.listedWhy(owners, missing, rows); why.Reason != "" {
		return why
	}
	return RunningHereWhy(rows, t.InstancePath, owners)
}

// worktreeConfigReason is the keep reason for a configuration read that
// keeps a worktree: the read's own reason, the worktree named.
func worktreeConfigReason(w removal.Worktree, reason string) string {
	return reason + " (worktree " + w.Rel + ")"
}

// reread is the re-read before removal. It reads the unit's liveness again
// with the current time (the session, its job entry and both rooted-worker
// guards; the two guards alone for a backstop unit), takes a fresh process
// listing, and reads every repository the walk found again, comparing what
// it reads with what the rule read. It compares the records under .niwa with
// records, the hash takeUnit took before the rule judged the unit. It
// returns the snapshot the check after the flip compares with, and every
// difference it found. A unit on its mark must still read stopped, and its
// mark must still be valid. A process in the
// fresh listing that one of helpers matches by pid and start time is the
// unit's own helper and isn't a difference.
func (a *PassActor) reread(t PassUnit, v removal.Verdict, marked bool, helpers []removal.PidRecord, records removal.Records) (removal.Snapshot, []string, []string) {
	var diffs, unread []string
	// unreadLive notes a liveness that reached no conclusion: a read that
	// failed, not a session found running.
	unreadLive := func(l removal.Liveness, d string) {
		if l == removal.LivenessUnreadable || l == removal.LivenessUnknown {
			unread = append(unread, d)
		}
	}
	switch {
	case t.backstop:
		if l, reason := GuardLiveness(a.JobsDir, t.InstancePath, time.Now(), a.Grace); l != removal.LivenessGone {
			diffs = append(diffs, "session: "+reason)
			unreadLive(l, "session: "+reason)
		}
	case marked:
		if l, reason := StoppedLiveness(a.Root, t.ReapTarget, a.JobsDir, time.Now(), a.Grace); l != removal.LivenessStopped {
			if reason == "" {
				reason = "it is no longer read as stopped"
			}
			diffs = append(diffs, "session "+t.SessionID+": "+reason)
			unreadLive(l, "session "+t.SessionID+": "+reason)
		}
		sessions, read := UnitSessionFactsFunc(a.Ctx, a.Root, t.InstancePath, a.JobsDir, a.Now, a.Out)
		if !read {
			diffs = append(diffs, "its sessions' facts could not be read")
			unread = append(unread, "its sessions' facts could not be read")
		} else if st := a.readUnitMark(t, sessions); st.Kind != removal.MarkValid {
			reason := st.Reason
			if reason == "" {
				reason = "it is gone"
			}
			diffs = append(diffs, "mark: "+reason)
			// A mark that couldn't be read or matched is a read that failed,
			// not a mark found to be gone or voided.
			if strings.HasPrefix(reason, "mark could not be read") || strings.HasPrefix(reason, "mark could not be matched") {
				unread = append(unread, "mark: "+reason)
			}
		}
	default:
		if l, reason := RereadLiveness(a.Root, t.ReapTarget, a.JobsDir, time.Now(), a.Grace); l != removal.LivenessGone {
			if reason == "" {
				reason = "it is no longer read as gone"
			}
			diffs = append(diffs, "session "+t.SessionID+": "+reason)
			unreadLive(l, "session "+t.SessionID+": "+reason)
		}
	}
	procs, procsUnread := a.newProcesses(instanceForms(t.InstancePath), t.InstancePath, helpers)
	diffs = append(diffs, procs...)
	unread = append(unread, procsUnread...)
	snap := a.env.TakeSnapshot(a.Ctx, v, t.InstancePath, t.InstancePath, nil)
	diffs = append(diffs, snap.RuleDifferences(v)...)
	unread = append(unread, snap.Failed()...)
	recDiffs, recUnread := snap.RecordDifferences(records)
	diffs = append(diffs, recDiffs...)
	unread = append(unread, recUnread...)
	for _, r := range v.Repos {
		unread = append(unread, removal.RuleUnfinished(r.Rel))
	}
	return snap, diffs, unread
}

// changeKeepWithArrivals is ChangeKeep for differences in what the rule read
// for v, together with what arrived beside it. The differences keep the unit
// already; the second look only adds the rest to the kept line, which names the
// first few and counts the others.
func (a *PassActor) changeKeepWithArrivals(diffs, unread []string, u removal.Unit, p removal.Policy, v removal.Verdict) KeepWhy {
	late, lateUnread := removal.LookAgain(a.Ctx, u, p, v).Differences()
	return ChangeKeep(append(slices.Clip(diffs), late...), append(slices.Clip(unread), lateUnread...))
}

// ChangeKeep is the keep for differences found during the pass: held when
// any of them is something found (a session, a process, a ref, a path),
// could-not-check when every one is a read that failed.
func ChangeKeep(diffs, unread []string) KeepWhy {
	failed := make(map[string]bool, len(unread))
	for _, d := range unread {
		failed[d] = true
	}
	for _, d := range diffs {
		if !failed[d] {
			return HeldWhy(changedReason(diffs))
		}
	}
	return FailedWhy(changedReason(diffs))
}

// rereadFacts reads the unit's sessions' facts again before removal and
// returns why they keep it now, or "" when they don't. The rule let the unit
// go on the facts it read, so any keep here is a fact set since.
func (a *PassActor) rereadFacts(t PassUnit) KeepWhy {
	sessions, read := UnitSessionFactsFunc(a.Ctx, a.Root, t.InstancePath, a.JobsDir, a.Now, a.Out)
	if !read {
		a.storeFailed(t.InstancePath)
		return FailedWhy("its sessions' facts could not be read")
	}
	keeps := removal.SessionKeeps(sessions, a.Now)
	if len(keeps) == 0 {
		return KeepWhy{}
	}
	held := make([]string, len(keeps))
	for i, c := range keeps {
		held[i] = c.Evidence
	}
	reason := "hold check: " + strings.Join(held, "; ")
	// A fact that couldn't be read keeps as could-not-check; any fact found
	// makes the keep held.
	if found, _ := removal.ChecksHeldFailed(keeps); !found {
		return FailedWhy(reason)
	}
	return HeldWhy(reason)
}

// unitOwners is the unit's mapped Claude sessions, read from the session store
// now, or the reason the unit keeps: a store that can't be read, which failed
// words, or a record that may name the unit and can't be read or placed. A
// record damaged since the pass's earlier reads would otherwise look like a
// unit with no session, which every caller here lets go.
func (a *PassActor) unitOwners(t PassUnit, failed string) ([]workspace.SessionMapping, KeepWhy) {
	mappings, unread, err := workspace.ReadSessionStore(a.Root)
	if err != nil {
		a.storeFailed(t.InstancePath)
		return nil, FailedWhy(failed + ": " + err.Error())
	}
	if why := UnownedWhy(mappings, unread, t.InstancePath); why != "" {
		return nil, FailedWhy(why)
	}
	return ClaudeOwners(mappings, []string{t.InstancePath}), KeepWhy{}
}

// sessionStep is the unit's session step: the unit's mapped Claude
// sessions, read from the session store now, against the pass's one claude
// agents listing. It returns the reason the unit keeps: a store or listing
// that can't be read, a damaged record that may name the unit, or a session
// Claude Code still lists that is mapped to it or was started for it and has no
// session record. A session Claude Code lists still exists,
// stopped or running, and the reap takes an instance only once its session is
// deleted; it never removes a session itself. A unit with no such session asks
// for no listing.
func (a *PassActor) SessionStep(t PassUnit) KeepWhy {
	owners, missing, why := a.unitSessions(t, "the session store can't be read, so whether its sessions still exist is unknown")
	if len(owners)+len(missing) == 0 || why.Reason != "" {
		return why
	}
	rows, err := a.claudeListing()
	if err != nil {
		return FailedWhy("Claude Code's sessions could not be listed: " + err.Error())
	}
	if why := a.listedWhy(owners, missing, rows); why.Reason != "" {
		return why
	}
	return RunningHereWhy(rows, t.InstancePath, owners)
}

// unitSessions is unitOwners, and the unit's unrecordedSessions beside them.
func (a *PassActor) unitSessions(t PassUnit, failed string) (owners []workspace.SessionMapping, missing []string, why KeepWhy) {
	owners, why = a.unitOwners(t, failed)
	if why.Reason != "" {
		return nil, nil, why
	}
	missing, err := unrecordedSessions(a.Root, t.InstancePath)
	if err != nil {
		return nil, nil, FailedWhy(err.Error())
	}
	return owners, missing, KeepWhy{}
}

// listedWhy is why the unit stays while rows, a claude agents listing, holds one
// of owners or of missing, its unrecordedSessions.
func (a *PassActor) listedWhy(owners []workspace.SessionMapping, missing []string, rows []ClaudeSessionRow) KeepWhy {
	if why := HeldWhy(listedSessionReason(owners, rows, a.JobsDir)); why.Reason != "" {
		return why
	}
	return FailedWhy(unrecordedWhy(missing, rows))
}

// RunningHereWhy is the keep reason for a session running in the instance
// under an id no mapping records, as one Claude Code resumed under a new id
// does, or for a running session whose directory can't be resolved and may be
// there. It is the reading destroy and the question make of the same listing
// (PreflightKept), so the pass never removes what they answer is held.
func RunningHereWhy(rows []ClaudeSessionRow, instancePath string, owners []workspace.SessionMapping) KeepWhy {
	if running := RunningSessionsIn(rows, instancePath, owners); len(running) > 0 {
		return HeldWhy(RunningSessionReason(running[0].Row, running[0].Mapping))
	}
	if why := UnplacedRunningSession(rows, instancePath); why != "" {
		return FailedWhy(why)
	}
	return KeepWhy{}
}

// listedSessionReason is the keep reason for the first of owners that rows,
// a claude agents listing, holds, or "" when it holds none of them. The
// session is named by its mapped id, not by an id read from the listing. It names
// niwa cleanup only for a session with a job entry in jobsDir; for one without, it
// sends a person to Claude Code's agent view.
func listedSessionReason(owners []workspace.SessionMapping, rows []ClaudeSessionRow, jobsDir string) string {
	byID := make(map[string]ClaudeSessionRow, len(rows))
	for _, r := range rows {
		if r.SessionID != "" {
			byID[r.SessionID] = r
		}
	}
	for _, m := range owners {
		row, listed := byID[m.SessionID]
		if !listed {
			continue
		}
		short := m.SessionID
		if len(short) > 8 {
			short = short[:8]
		}
		if row.Running() {
			return fmt.Sprintf("Claude session %s is still running", short)
		}
		if jobStateFileFor(jobsDir, m.SessionID) == "" {
			return fmt.Sprintf("Claude session %s still exists: Claude Code lists it, stopped, but niwa finds no job entry for it and can't tell whether it is owed a wake; once its work is over and niwa owes it no wake, a person removes it in Claude Code's agent view and the instance can go; leave it when unsure (see niwa's guide held-sessions.md)", short)
		}
		return fmt.Sprintf("Claude session %s still exists: Claude Code lists it, stopped; the instance goes once the session is removed, which niwa cleanup %s does", short, short)
	}
	return ""
}

// claudeListing is the pass's one claude agents listing, taken on the first
// call and handed, error included, to every later one.
func (a *PassActor) claudeListing() ([]ClaudeSessionRow, error) {
	s := a.Sessions
	if !s.listed {
		rows, err := ListClaudeSessionsFunc(WithClaudeCalls(a.Ctx, a.claude))
		if err != nil && a.Ctx.Err() != nil {
			// The unit's own budget ended the listing: a later unit, with
			// time of its own, lists again rather than inherit the failure.
			return rows, err
		}
		s.listed, s.rows, s.err = true, rows, err
	}
	return s.rows, s.err
}

// instanceForms is the instance's path as given and, when it differs, its
// canonical path: the forms a process listing can report it in. It is
// read while the instance is still at its path.
func instanceForms(instancePath string) []string {
	forms := []string{instancePath}
	if real := workspace.CanonicalPath(instancePath); real != filepath.Clean(instancePath) {
		forms = append(forms, real)
	}
	return forms
}

// postFlipCheck repeats the process listing and the snapshot after the flip
// to removing, at the instance's own path, and compares them with the
// re-read's. Every git read that fails counts as a difference. forms names
// the instance as instanceForms read it before the flip. helpers are the
// unit's registered helpers as the re-read read them: one still alive isn't a
// difference. The snapshot hashes the marker with its lifecycle left out, so
// the flip itself is no difference.
func (a *PassActor) postFlipCheck(v removal.Verdict, before removal.Snapshot, forms []string, instancePath string, helpers []removal.PidRecord) (diffs, unread []string) {
	diffs, unread = a.newProcesses(forms, instancePath, helpers)
	after := a.env.TakeSnapshot(a.Ctx, v, instancePath, instancePath, nil)
	return append(diffs, removal.CompareSnapshots(before, after, nil)...), append(unread, after.Failed()...)
}

// newProcesses takes a fresh process listing and names every process in at
// that the pass's first listing didn't find in the instance, in any of
// instanceForms, leaving out each one helpers matches by pid and start
// time. A listing that fails is a difference, and unread names it, since
// it found nothing.
func (a *PassActor) newProcesses(instanceForms []string, at string, helpers []removal.PidRecord) (diffs, unread []string) {
	fresh := ListProcessesFunc(a.Ctx, a.env).WithoutHelpers(helpers)
	procs, err := removal.NewWithin(a.Policy.Processes, instanceForms, fresh, at)
	if err != nil {
		d := "process listing: " + err.Error()
		return []string{d}, []string{d}
	}
	var out []string
	for _, p := range procs {
		where := p.Cwd
		if rel, err := filepath.Rel(at, p.Cwd); err == nil && rel != ".." && !strings.HasPrefix(rel, "../") {
			where = rel
		}
		out = append(out, fmt.Sprintf("process %d (working directory %s)", p.PID, where))
	}
	return out, nil
}

// unitHelpers reads the registered helpers of the instance at instancePath:
// the pid records under its .niwa/pids that its ledger vouches for as
// written by niwa helper. A record that can't be read or matched is absent,
// so its process keeps the unit.
func (a *PassActor) unitHelpers(instancePath string) []removal.PidRecord {
	return readHelpers(a.Root, instancePath)
}

// GuardLiveness is a backstop unit's liveness: gone unless either of the two
// rooted-worker guards finds a worker in the instance.
func GuardLiveness(jobsDir, instancePath string, now time.Time, grace *sessionlist.GraceWarning) (removal.Liveness, string) {
	if InstanceHasLiveJob(jobsDir, instancePath) {
		return removal.LivenessLive, removal.RootedReason("")
	}
	if reason, recorded := instanceHasRecordedSession(instancePath, now, grace); recorded {
		return removal.LivenessLive, removal.RootedReason(reason)
	}
	return removal.LivenessGone, ""
}

// BackstopMapped reports whether a session mapping names instancePath now.
// A mapping store that can't be read counts as naming it, and so does a
// mapping that might and can't be placed or read, so the backstop leaves the
// instance alone.
func BackstopMapped(workspaceRoot, instancePath string) bool {
	mappings, unread, err := workspace.ReadSessionStore(workspaceRoot)
	if err != nil {
		return true
	}
	for _, m := range mappings {
		if m.InstancePath == instancePath {
			return true
		}
	}
	return UnownedWhy(mappings, unread, instancePath) != ""
}

// recoverTombstones renames back each tombstone an interrupted pass of an
// older niwa left (this niwa's pass removes in place and renames nothing),
// so the pass lists and judges it as usual. It runs only when the tombstone
// lock can be taken exclusively without waiting: a live pass of an older
// niwa holds the lock shared while it owns a tombstone, so recovery never
// touches one, and the operating system drops the lock when its holder
// dies, which is what makes a tombstone left behind recoverable. When the
// lock is held, recovery waits for a later pass.
//
// Holding the lock, it Lstats each leftover tombstone and goes on only for
// a real directory directly under the root, never a symlink, so a link
// planted at a tombstone's name can't have it rename a directory
// elsewhere. A tombstone whose instance name is taken again is kept where
// it is and listed.
func recoverTombstones(out io.Writer, workspaceRoot string, res *PassResult) {
	tombs, err := workspace.ListTombstones(workspaceRoot)
	if err != nil || len(tombs) == 0 {
		return
	}
	release, err := tryTombstoneLockFunc(workspaceRoot)
	if err != nil {
		return
	}
	defer release()
	for _, tomb := range tombs {
		base := filepath.Base(tomb)
		keep := func(reason string) {
			k := KeptUnit{Name: base, Reason: reason, Class: clidoc.AnswerHeld}
			res.Kept = append(res.Kept, k)
			ReportReapKept(out, k)
		}
		if _, ok := workspace.ParseTombstoneName(base); !ok {
			keep("a leftover tombstone whose name doesn't name an instance; left where it is")
			continue
		}
		info, err := os.Lstat(tomb)
		switch {
		case err != nil:
			continue
		case info.Mode()&os.ModeSymlink != 0:
			keep("a leftover tombstone that is a symlink; neither it nor what it points to is touched")
			continue
		case !info.IsDir():
			keep("a leftover tombstone that isn't a directory; left where it is")
			continue
		}
		if _, err := workspace.UntombstoneInstance(workspaceRoot, tomb); err != nil {
			if errors.Is(err, workspace.ErrInstanceNameTaken) {
				keep("a tombstone an interrupted pass left, whose instance name is taken again; left where it is")
				continue
			}
			// The rename failed: nothing was found, the step couldn't finish.
			k := KeptUnit{Name: base, Reason: "a tombstone an interrupted pass left could not be renamed back: " + err.Error(), Class: clidoc.AnswerCouldNotCheck}
			res.Kept = append(res.Kept, k)
			ReportReapKept(out, k)
		}
	}
}

// finishLeftovers finishes each half-removed leftover under workspaceRoot: a
// real directory holding nothing but an empty .niwa/. Each is taken under its
// own instance lock, checked again under it, and removed through the same
// destroy plan every removal ends with. A directory with nothing in it at
// all is not a leftover and is left alone, and one whose lock is held (a
// create or a removal running) is skipped until a later pass. So is one with a
// session that a program has open, or may have, for as long as it does.
func finishLeftovers(out io.Writer, workspaceRoot, jobsDir string, now time.Time, res *PassResult) {
	dirs, err := workspace.EnumerateLeftovers(workspaceRoot)
	if err != nil {
		return
	}
	for _, dir := range dirs {
		finishLeftover(out, workspaceRoot, jobsDir, dir, now, res)
	}
}

func finishLeftover(out io.Writer, workspaceRoot, jobsDir, dir string, now time.Time, res *PassResult) {
	name := filepath.Base(dir)
	release, err := instancelock.Take(dir, "reap")
	if err != nil {
		return
	}
	defer release()
	if !workspace.IsLeftoverShape(dir) {
		return
	}
	keep := func(reason string) {
		k := KeptUnit{Name: name, Reason: reason, Class: clidoc.AnswerCouldNotCheck}
		res.Kept = append(res.Kept, k)
		ReportReapKept(out, k)
	}
	plan, err := workspace.PrepareDestroy(workspaceRoot, dir)
	// Asked last before the removal, and before a refusal is printed. A
	// directory with a dispatch's name and no session mapped to it is left to the
	// backstop, which prints the line once the directory is old enough. Any other
	// is reported here, since no later step would.
	if why := OpenHold(OpenQuestion{Root: workspaceRoot, Instance: dir, JobsDir: jobsDir, Now: now}); why.Reason != "" {
		if !IsDispatchInstanceName(name) || BackstopMapped(workspaceRoot, dir) {
			k := KeptUnit{Name: name, Reason: why.Reason, Class: why.Answer}
			res.Kept = append(res.Kept, k)
			ReportReapKept(out, k)
		}
		return
	}
	if err != nil {
		keep("the destroy of a half-removed directory was refused: " + err.Error())
		return
	}
	if err := RemoveInstanceFunc(plan, dir); err != nil {
		keep("finishing a half-removed directory failed: " + err.Error())
	}
}

// EvaluateFunc is the rule the pass judges a unit with; a test swaps it to
// see the policy each unit is judged under.
var EvaluateFunc = removal.Evaluate

// unitPolicy is the pass's policy for one unit: a copy with JudgedWorktrees
// set from the linked worktrees found under that unit's instance, so the
// outside check walks .niwa/worktrees as destroy and a hand removal do. The
// slice is non-nil when none is found, and the pass's own policy is left as
// it is for the next unit. A pass that may write also remembers its judgment
// of the unit's leftover commits for the next one.
func (a *PassActor) unitPolicy(instance string) removal.Policy {
	p := a.Policy
	p.JudgedWorktrees = JudgedWorktreePaths(FindWorktreesFunc(a.Ctx, instance))
	if !a.verdictOnly {
		store := removal.NewLedgerStore(enginebase.HomeDir(), a.Root)
		p.LeftoverMemory = &store
	}
	return p
}
