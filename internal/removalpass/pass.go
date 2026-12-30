package removalpass

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// PassDeadline bounds one pass over every unit, except a verdict-only pass
// run without a pass deadline (NoPassDeadline), whose setup alone it bounds.
// A unit's judgment gets a share of it (passUnitShareDivisor). A variable so
// a test can watch a pass run out of time without waiting for it.
var PassDeadline = 30 * time.Second

// passUnitShareDivisor bounds the judgment of one unit of a pass to the
// pass's deadline divided by it, capped by what the pass has left: a unit
// whose checks are slow is cut short and kept, and the pass goes on to the
// next, so one slow unit can't use the whole pass. Half leaves a second unit
// time to start after a slow first one, while a slow but removable unit
// still has most of the pass. A cut unit records that it was reached, so
// the next pass takes it after the units it never started.
const passUnitShareDivisor = 2

// VerdictUnitDeadline bounds the work on one instance of a verdict-only pass
// with no deadline of its own (PassScope.NoPassDeadline). A variable so a
// test can shorten it.
var VerdictUnitDeadline = 30 * time.Second

// NewRemovalEnv resolves the rule's environment for a pass. A variable so a
// test can admit its local file remotes.
var NewRemovalEnv = func(root, home, pathEnv string, opts ...removal.EnvOption) *removal.Env {
	return removal.NewEnv(root, home, pathEnv, opts...)
}

// PassMode is what a pass does with the units it reaches.
type PassMode uint8

const (
	// PassActAll acts on every unit: a unit the rule lets go is removed.
	PassActAll PassMode = iota + 1
	// PassVerdictOnly judges every instance of the workspace, or the one
	// named, and acts on none: it records each verdict and removes, settles
	// and sweeps nothing.
	PassVerdictOnly
)

// PassScope is what a pass covers and the readings it is given.
type PassScope struct {
	// JobsDir is the jobs root: the directory liveness is read from and the
	// one each unit's job directory is found under. The pass uses this one
	// root for both, so a live session's entry is never looked for where
	// Claude Code didn't write it.
	JobsDir string
	// JobsErr, when set, is why the jobs root couldn't be resolved. The pass
	// then can't tell a live session from a gone one, so it keeps every
	// unit with this as the reason and removes nothing.
	JobsErr error
	// Now is the time selection reads liveness at.
	Now time.Time
	// Instance, when set, is the one instance a verdict-only pass judges,
	// by its directory's name. Empty judges every instance.
	Instance string
	// NoPassDeadline drops the shared deadline of a verdict-only pass: each
	// unit gets VerdictUnitDeadline of its own, however long the pass runs,
	// so every unit is judged or named as cut short. Only Verdicts
	// sets it; an acting pass ignores it.
	NoPassDeadline bool
	// LockHeld is set when the caller holds the lock of the one instance a
	// verdict-only pass judges, so the pass neither reads it nor takes it.
	LockHeld bool
	// OnVerdict, when set, is handed each verdict of a verdict-only pass as
	// soon as the unit is judged, in the order of res.Verdicts.
	OnVerdict func(UnitVerdict)
	// NoPullLookups makes a verdict-only pass ask GitHub nothing: a branch
	// only its pull request can decide is kept as one that couldn't be
	// checked.
	NoPullLookups bool
	// Out takes every line the pass prints, and the warnings of the commands
	// it runs. It can't be nil.
	Out io.Writer
	// Grace takes the warning of a grace period set below its floor, which
	// one pass prints once. It can't be nil.
	Grace *sessionlist.GraceWarning
	// GateWarnings, when set, takes what the secrets of a verdict-only pass's
	// before_remove questions warn of. Unset, as in the list a refused launch
	// prints, they are dropped; the verdicts still give every reason. An
	// acting pass ignores it and always warns on Out.
	GateWarnings io.Writer
}

// PassUnit is one unit a pass takes in turn. never, when set, says why the
// act mode would never target the instance; a verdict-only pass judges it
// anyway, with its liveness unreadable for that reason. backstop marks an
// unmapped dispatch instance the age backstop found: its liveness is read
// from the two rooted-worker guards, and it has no session to run the
// on-reap command for.
type PassUnit struct {
	ReapTarget
	never string
	// neverHeld is true when never names something found about the instance
	// (no ephemeral session mapping: a developer's instance the reap leaves
	// alone), and false when it names a read that failed (the jobs root).
	neverHeld bool
	// asDestroy is true for an instance no session mapping names, and for
	// one a non-ephemeral mapping names. A verdict-only pass judges it as an
	// unforced destroy does: the session listing, the process tree and the
	// other checks decide, not the selection class. The reap's own pass
	// still leaves it alone.
	asDestroy bool
	backstop  bool
}

// KeptUnit is a unit the pass kept: by the rule, with the check that decided
// it, or by a refusal in one of the acting steps after the rule let it go,
// with the reason.
type KeptUnit struct {
	Name   string
	Check  removal.Check
	Reason string
	// Class is the unit's removal answer, held or could-not-check, set where
	// the keep is made. Empty reads as held for a refusal's Reason, and as
	// the check's own class for a Check.
	Class string
}

// answer is the removal answer the kept unit gives: held, or could-not-check
// when what kept it was a check that couldn't run.
func (k KeptUnit) Answer() string {
	switch {
	case k.Class != "":
		return k.Class
	case k.Reason == "" && !k.Check.Held():
		return clidoc.AnswerCouldNotCheck
	}
	return clidoc.AnswerHeld
}

// KeptWord is the word a kept line starts with after the name.
func KeptWord(answer string) string {
	if answer == clidoc.AnswerCouldNotCheck {
		return "could not check"
	}
	return "held"
}

// PassResult is what a pass did.
type PassResult struct {
	// Reaped counts the instances removed.
	Reaped int
	// Trimmed counts the build trees the trim removed from units it kept.
	Trimmed int
	// Kept lists the units the rule kept for something other than their
	// liveness, in the order the pass reached them.
	Kept []KeptUnit
	// Unreached counts the units the deadline left in place.
	Unreached int
	// Verdicts is every unit a verdict-only pass covered, in the order it
	// took them, reached or not. The act mode leaves it empty.
	Verdicts []UnitVerdict
	// SettingsInvalid is true when the workspace's removal settings are
	// invalid: the pass printed its removed-nothing line and judged no unit.
	SettingsInvalid bool
	// SettingsErr is what is invalid in them, when SettingsInvalid is true.
	SettingsErr error
	// LookupStop is set when a verdict-only pass stopped asking GitHub about
	// pull requests before it was done.
	LookupStop *LookupStop
	// Over is what the over question did for each stopped unit, in the
	// order the pass took them. Only an acting pass with [session.over]
	// configured asks.
	Over []UnitOver
	// Outcomes is what the pass did with each unit it took or meant to take,
	// in order: reaped on its mark, on its deleted session or by the age
	// backstop, kept, or not reached. Each stopped unit the over question
	// covered carries that result too, merged in by instance.
	Outcomes []UnitOutcome
	// StoreUnread is each instance that stayed because a reading of the
	// workspace's session records failed while the pass ran. A caller that
	// reports the pass says so, since such a pass isn't a clean one.
	StoreUnread map[string]bool
}

// Run is the one pass every removal niwa makes on its own runs through.
// It gathers the mapped units whose session is gone, takes them in a fresh
// random order, and for each, under the instance's lock, re-reads liveness
// and asks removal.Evaluate for a verdict. Only a unit the rule lets go goes
// on to the workspace's [session.before_remove] gate and the acting steps
// pass_act.go describes: the flip of the instance's marker to removing, the
// re-read after it, and the removal in place, then the on-reap command. A
// tombstone an older niwa's interrupted pass left is renamed back first,
// when no pass holds it.
//
// The whole pass runs under one deadline, and each unit under a budget of its
// own capped by what the pass has left (passUnitShareDivisor). A unit whose
// budget runs out is cut short and kept, and the pass goes on to the next; a
// unit the pass can't reach before the deadline is left in place, and the
// next pass asks again. A verdict-only pass with scope.NoPassDeadline has no
// shared deadline: each unit gets VerdictUnitDeadline.
//
// The pass runs only inside the niwa command that called it: it starts no
// daemon, timer or background process. Each git call runs in its own
// process group, which the deadline kills. The mapped units' gate and
// on-reap commands run in their own process groups too, killed on their own
// timeouts, which are capped at what the pass has left. The backstop's gate
// keeps its own budget.
//
// In verdict-only mode the pass covers every instance of the workspace, or
// the one scope.Instance names, and each goes through the same lock, liveness
// re-read and rule as a target of the act mode, so its verdict is the one a
// reap would reach at that moment. An instance the act mode would never
// target is judged with its liveness unreadable, so it keeps on liveness with
// every later check still listed. No unit goes on to the gate, the destroy
// or the on-reap settlement, and the stored mappings, launch records and
// backstop are left alone: the pass records each verdict in res.Verdicts and
// returns.
//
// What a pass prints and warns goes to scope.Out and scope.Grace, never to a
// stream of the process, so two passes at once each keep their own.
func Run(ctx context.Context, workspaceRoot string, mode PassMode, scope PassScope) (PassResult, error) {
	res := PassResult{StoreUnread: map[string]bool{}}
	if mode != PassActAll && mode != PassVerdictOnly {
		return res, fmt.Errorf("unknown pass mode %d", mode)
	}
	ctx = withRetaskReads(ctx)
	verdictOnly := mode == PassVerdictOnly
	if verdictOnly {
		ctx = withCaller(ctx)
	}
	unitBudget := PassDeadline / passUnitShareDivisor
	var setupCtx context.Context
	if verdictOnly && scope.NoPassDeadline {
		// No shared deadline: each unit gets its own budget, and the setup
		// before the units keeps the pass's bound.
		unitBudget = VerdictUnitDeadline
		var cancelSetup context.CancelFunc
		setupCtx, cancelSetup = context.WithTimeout(ctx, PassDeadline)
		defer cancelSetup()
	} else {
		// An acting pass runs inside commands that wait on it (reap, the
		// dispatch and launch paths, the launch refusal's way out), so it
		// keeps one bound for the whole pass.
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, PassDeadline)
		defer cancel()
		setupCtx = ctx
	}

	// The workspace configuration says what the rule counts as disposable
	// and where build trees are. An invalid [session.removal] or build_trees
	// ends the pass before anything is removed: the rule can't say what a
	// unit holds without them. A configuration that can't be read at all is
	// handed to the rule, which keeps every unit holding a clone.
	cfg, cfgErr := sessionlist.LoadWorkspaceConfig(workspaceRoot)
	if RemovalSettingsInvalid(scope.Out, cfgErr) {
		res.SettingsInvalid, res.SettingsErr = true, cfgErr
		return res, nil
	}

	jobsDir, now := scope.JobsDir, scope.Now
	if scope.JobsErr != nil {
		jobsDir = ""
		if !verdictOnly {
			return keepAllOnJobsRoot(scope.Out, workspaceRoot, scope.JobsErr)
		}
	}
	if !verdictOnly {
		// A tombstone an interrupted pass left goes back under its
		// instance's name before selection, so the pass judges it as usual.
		// The verdict-only mode leaves it where it is.
		recoverTombstones(scope.Out, workspaceRoot, &res)
		// A directory a removal left holding nothing but an empty .niwa/ has
		// no marker to judge; its last steps are finished here.
		finishLeftovers(scope.Out, workspaceRoot, jobsDir, now, &res)
	}
	var targets []PassUnit
	var stored []workspace.SessionMapping
	open := NewOpenRecords(workspaceRoot, jobsDir)
	// A staged review's instance is kept from every route below, read once:
	// its staged record names it, or a record that can't be read or a watch
	// mapping with no record makes niwa keep it rather than guess.
	keeps, err := PassReviewKeeps(workspaceRoot)
	if err != nil {
		return res, err
	}
	if verdictOnly {
		units, err := selectVerdictUnits(workspaceRoot, scope.Instance)
		if err != nil {
			return res, err
		}
		for i := range units {
			if keep, ok := keeps.Keeps(units[i].InstancePath); ok {
				units[i].never, units[i].neverHeld = keep.Reason, keep.Answer != clidoc.AnswerCouldNotCheck
				// A staged review's keep is a liveness keep the question
				// adds, not a selection class it judges as destroy does:
				// the unit's missing or non-ephemeral mapping doesn't
				// override it.
				units[i].asDestroy = false
			}
		}
		if scope.JobsErr != nil {
			// With no jobs root no session's liveness can be read: every
			// unit keeps on liveness, its later checks still listed.
			for i := range units {
				if units[i].never == "" {
					units[i].never = JobsRootReason(scope.JobsErr)
				}
			}
		}
		targets = units
	} else {
		selected, unreadable, err := SelectReapTargets(workspaceRoot, jobsDir, now, scope.Grace)
		if err != nil {
			return res, err
		}
		for _, t := range selected {
			if _, ok := keeps.Keeps(t.InstancePath); ok {
				continue
			}
			targets = append(targets, PassUnit{ReapTarget: t})
		}
		stored, err = SelectStoredMappingTargets(workspaceRoot, jobsDir, now, scope.Grace)
		if err != nil {
			return res, err
		}
		reportUnplaced(scope.Out, workspaceRoot)
		ReportSparedInstances(scope.Out, unreadable)
		// The stored mappings go first, on a share of the pass of their own,
		// so the mapped units can't use all of it pass after pass and leave
		// them waiting for a later reap that never has time either.
		SettleStoredMappings(ctx, workspaceRoot, jobsDir, stored, open, scope.Out, scope.Grace)
	}

	// The rule's environment and the process listing are taken once for the
	// pass, and only when there is a unit to judge, so a pass with nothing to
	// do makes no scratch directory and lists no processes.
	a := &PassActor{Ctx: ctx, Root: workspaceRoot, JobsDir: jobsDir, Now: now, verdictOnly: verdictOnly, Cfg: cfg, CfgErr: cfgErr, LockHolder: "reap", LockHeld: verdictOnly && scope.LockHeld, Out: scope.Out, Grace: scope.Grace, open: open, StoreUnread: res.StoreUnread}
	defer a.Close()
	if verdictOnly {
		a.LockHolder = "reap --verdict-only"
		a.lookups = newPullLookups(VerdictRequestLimit)
		if scope.NoPullLookups {
			a.lookups.off()
		}
		if scope.GateWarnings != nil {
			a.gateWarnings = &onceWriter{w: scope.GateWarnings}
		}
	}
	if len(targets) > 0 {
		instances := make([]string, 0, len(targets))
		for _, t := range targets {
			instances = append(instances, t.InstancePath)
		}
		a.Setup(setupCtx, instances)
	}

	// The stopped units of an acting pass: the over question, when the
	// workspace configures [session.over], asks every one with no valid
	// mark, at every pass, before the units are judged; it removes nothing.
	// Then every stopped unit whose mark counts is a reap candidate, judged
	// with the units whose sessions are gone.
	var stopped []stoppedUnit
	if !verdictOnly {
		var err error
		stopped, err = SelectStoppedUnits(workspaceRoot, jobsDir)
		if err != nil {
			return res, err
		}
		kept := stopped[:0]
		for _, u := range stopped {
			if _, ok := keeps.Keeps(u.InstancePath); ok {
				continue
			}
			kept = append(kept, u)
		}
		stopped = kept
		ledger := removal.NewLedgerStore(enginebase.HomeDir(), workspaceRoot)
		// The units a pass reached longest ago go first, so a unit the
		// deadline cuts off is first in line at the next pass.
		OrderByReached(ledger, stopped, func(u stoppedUnit) string { return u.InstancePath })
		if len(stopped) > 0 {
			// Every stopped unit is read for its mark and recorded, asked or
			// not: with no [session.over] command its answer is recorded as
			// no command.
			instances := make([]string, 0, len(stopped))
			for _, u := range stopped {
				instances = append(instances, u.InstancePath)
			}
			a.Setup(ctx, instances)
			var seam *OverSeam
			if cfg != nil && cfg.Session.Over.Configured() {
				seam = newOverSeam(workspaceRoot, cfg.Session.Over, ledger, a.env)
				seam.Deadline, _ = ctx.Deadline()
			}
			res.Over = a.askStoppedUnits(seam, stopped)
		}
		for _, u := range stopped {
			if !markLooksValid(ledger, u.InstancePath, time.Now()) {
				reportDamagedHere(scope.Out, workspaceRoot, u)
				continue
			}
			targets = append(targets, PassUnit{ReapTarget: ReapTarget{
				SessionID:    u.SessionID,
				InstancePath: u.InstancePath,
				Agent:        u.Mapping.Agent,
				Mapping:      u.Mapping,
			}})
		}
		OrderByReached(ledger, targets, func(t PassUnit) string { return t.InstancePath })
	} else {
		rand.Shuffle(len(targets), func(i, j int) { targets[i], targets[j] = targets[j], targets[i] })
		// The verdict-only mode asks the over question of the stopped units
		// an acting pass would ask, writing nothing (verdict_over.go). A
		// store that can't be read asks none of them, and says so.
		if len(targets) > 0 {
			stopped, err := SelectStoppedUnits(workspaceRoot, jobsDir)
			if err != nil {
				fmt.Fprintf(scope.Out, "niwa: no stopped session is asked whether its work is over: %s\n", removal.ScrubEvidence(err.Error(), GateReasonMax))
				stopped = nil
			}
			deadline, _ := ctx.Deadline()
			a.vover = a.newVerdictOverStep(stopped, deadline)
		}
	}

	// The pass's deadline bounds the commands it runs too: neither the gate
	// nor the on-reap command gets more time than the pass has left. A
	// verdict-only pass sets up neither for acting: no unit goes on to them.
	// Its question asks the pre-removal command itself (askQuestion), within
	// the same deadline.
	deadline, _ := ctx.Deadline()
	var onReap *OnReapStep
	var steps UnitSteps
	if !verdictOnly {
		onReap = NewOnReapStep(workspaceRoot, scope.Out)
		onReap.Deadline = deadline
		// The workspace's pre-removal command gets the last word on each
		// target, after the rule. Its spare lines go where the on-reap
		// command's warnings go.
		gate := NewRemovalGate(workspaceRoot, RemoveStepReap, scope.Out)
		gate.Deadline = deadline
		steps = UnitSteps{Gate: gate, OnReap: onReap, TellsEnded: true}
		a.trim = a.newTrimStep(deadline)
	}
	for i, t := range targets {
		if ctx.Err() != nil {
			res.Unreached = len(targets) - i
			for _, left := range targets[i:] {
				name := reapTargetName(left.ReapTarget)
				if verdictOnly {
					v := UnitVerdict{Name: name, OutOfTime: OutOfTimePass}
					res.Verdicts = append(res.Verdicts, v)
					if scope.OnVerdict != nil {
						scope.OnVerdict(v)
					}
				}
				res.Outcomes = append(res.Outcomes, UnitOutcome{Name: name, InstancePath: left.InstancePath, Kind: OutcomeUnreached,
					Reason: "the pass's time ran out", SessionID: left.SessionID, Reach: ReachNone})
			}
			break
		}
		// Selection happened before the spared report was printed and before
		// every earlier destroy in this loop, so the verdict that chose the
		// target is stale by the time it is acted on: the session can have
		// come back, a resume can have relaunched into the instance, or
		// another worker can be rooted there now.
		//
		// So the instance's lock is taken first, and only then is everything
		// that justified the destroy read again: the liveness verdict, for
		// every agent and not only one whose liveness is read from activity,
		// and the two guards that spare an instance a worker is rooted in.
		// The rule runs under the same lock, and the lock is held through the
		// removal gate, the flip, the re-read, the removal and then the
		// on-reap command and the mapping's settlement, so no other niwa command
		// can act on the instance between the rule's verdict and the
		// instance being gone.
		//
		// A held lock spares the instance for this sweep, with one "niwa:
		// kept" line naming the holder, and the next sweep asks again. A kept
		// target is left exactly as it was, mapping and on-reap failure count
		// included.
		//
		// A verdict-only pass makes the same re-read and evaluation, reading
		// the lock without taking it (except for a workspace with an over
		// command), records the verdict, and stops there.
		//
		// Each unit runs under its own budget, capped by what the pass has
		// left, so a unit whose checks are slow is cut short and kept rather
		// than leaving every unit after it unreached.
		//
		// Filling its scratch stores from the mirrors has one limit within
		// that budget, however many stores it fills.
		unitCtx, cancelUnit := context.WithTimeout(removal.WithSeedLimit(ctx), unitBudget)
		// A copy per unit, so the unit's contexts stay with it: what units
		// share (the listing cache, the sessions, the policy) is behind
		// pointers set in setup, and takeUnit changes only the copy's ctx.
		u := *a
		u.Ctx, u.passCtx = unitCtx, ctx
		take := u.TakeUnit(t, steps)
		cancelUnit()
		reclaimed, kept, judged := take.Reaped, take.kept, take.judged
		res.Trimmed += take.trimmed
		res.Outcomes = append(res.Outcomes, take.Outcome)
		switch {
		case judged != nil && verdictOnly:
			res.Verdicts = append(res.Verdicts, *judged)
			if scope.OnVerdict != nil {
				scope.OnVerdict(*judged)
			}
		case judged != nil && !judged.Reached:
			// An acting pass's unit whose facts read didn't finish: left in
			// place, unjudged, like a unit the deadline never reached.
			res.Unreached++
		}
		if reclaimed {
			res.Reaped++
			// Printed after the removal rather than before it, so the line
			// is a report of something that happened rather than of
			// something intended: a unit kept on the way says nothing here.
			if t.Notice.Reason != "" {
				fmt.Fprintf(scope.Out, "niwa: reclaimed %s: %s\n",
					removal.ScrubEvidence(t.Notice.Name, 80), removal.ScrubEvidence(t.Notice.Reason, 200))
			}
		}
		for _, k := range kept {
			res.Kept = append(res.Kept, k)
			ReportReapKept(scope.Out, k)
		}
	}
	if !verdictOnly {
		// The stopped units no target covered stay on their liveness:
		// each loses its idle build trees, after every target had its turn.
		taken := make(map[string]bool, len(targets))
		for _, t := range targets {
			taken[filepath.Clean(t.InstancePath)] = true
		}
		res.Trimmed += a.trimStoppedUnits(stopped, taken)
	}
	res.Outcomes = mergeOver(res.Outcomes, res.Over)
	if verdictOnly {
		// Nothing past the units: the stored mappings, the launch records
		// and the backstop all act, and this mode acts on nothing.
		res.LookupStop = a.lookups.stop()
		return res, nil
	}
	// Each unit still in place gets its record, after its take, so the
	// rule's re-read never sees one change.
	a.recordUnits(res.Outcomes)

	// The kept set's due entries: each part due is shown due once and
	// removed at the first acting pass a day after that, once its files
	// match entry.json. It runs on every acting pass, after the units, under
	// the kept-set lock, whatever time the pass has left; its lock wait is
	// bounded on its own.
	expireKeptSet(context.Background(), workspaceRoot, cfg, time.Now(), scope.Out)

	// After the mapped units, the deadline decides what starts, not how long
	// it runs. The stored mappings were settled before the units, on their
	// own share. The launch-record sweep and the backstop start only while
	// time is left and take no deadline once started. Whatever is left waits
	// for the next pass, which finds it the same way.
	if ctx.Err() != nil {
		return res, nil
	}

	// The launch records go only once their transcripts have, which is
	// independent of whether any instance went above: a record outlives its
	// instance on purpose.
	SweepLaunchRecords(workspaceRoot, enginebase.HomeDir(), scope.Out, now)
	if ctx.Err() != nil {
		return res, nil
	}

	// Second pass: the name+TTL backstop. This is a SEPARATE scan, not a
	// branch in SelectReapTargets, because EnumerateInstanceRecords derives
	// Ephemeral solely from the mapping store -- an unmapped orphan is already
	// Ephemeral:false and is dropped before any per-record branch there. The
	// backstop is the only path that may act on an UNMAPPED instance, and only
	// under its own gates (dispatch instance name, no mapping, age past the TTL).
	// It runs after the primary reclamation so the existing sweep keeps ownership
	// of every mapped instance (DESIGN Decision 4). It starts only while the
	// pass has time left, and each candidate goes through the same lock,
	// rule, gate, flip, re-read and removal as a mapped unit.
	if err := a.Backstop(now, &res); err != nil {
		return res, err
	}
	return res, nil
}

// backstopTargetDeadline bounds the work on one backstop candidate: its
// evaluation, flip, re-read and removal. A variable so a test can
// shorten it.
var backstopTargetDeadline = 30 * time.Second

// backstop gathers the unmapped dispatch instances past the age backstop
// and takes each through the rule under its instance's lock, with its
// liveness read from the two rooted-worker guards, then through the gate
// under step reap-backstop, the flip, the re-read and the removal. An
// unmapped instance has no session, so no on-reap command runs and no
// mapping is settled.
//
// The backstop starts only while the pass has time left, and once started
// it takes no pass deadline, as before it went through the rule: each
// candidate gets its own bound instead, so one slow candidate can't hold
// the rest, and the gate keeps its own budget across them.
func (a *PassActor) Backstop(now time.Time, res *PassResult) error {
	targets, spared, err := SelectBackstopTargets(a.Root, a.JobsDir, now, a.Grace)
	if err != nil {
		return err
	}
	ReportSparedInstances(a.Out, spared)
	// A staged review's instance is never a backstop target, however old:
	// its staged record keeps it until niwa watch discard removes it.
	// niwa reap prints the keep (reportReviewKeeps).
	keeps, err := PassReviewKeeps(a.Root)
	if err != nil {
		return err
	}
	kept := targets[:0]
	for _, t := range targets {
		if _, ok := keeps.Keeps(t.InstancePath); !ok {
			kept = append(kept, t)
		}
	}
	targets = kept
	if len(targets) == 0 {
		return nil
	}
	instances := make([]string, 0, len(targets))
	for _, t := range targets {
		instances = append(instances, t.InstancePath)
	}
	base := context.WithoutCancel(a.Ctx)
	a.Setup(base, instances)
	// An unmapped instance has no session ids to hand the command; its path
	// is the whole question. The gate keeps its own budget.
	steps := UnitSteps{Gate: NewRemovalGate(a.Root, RemoveStepReapBackstop, a.Out)}
	for _, t := range targets {
		ctx, cancel := context.WithTimeout(base, backstopTargetDeadline)
		b := *a
		b.Ctx = ctx
		u := PassUnit{ReapTarget: ReapTarget{InstancePath: t.InstancePath}, backstop: true}
		take := b.TakeUnit(u, steps)
		b.RecordUnit(take.Outcome)
		cancel()
		reclaimed, kept, judged := take.Reaped, take.kept, take.judged
		res.Outcomes = append(res.Outcomes, take.Outcome)
		if reclaimed {
			res.Reaped++
		}
		if judged != nil && !judged.Reached {
			res.Unreached++
		}
		for _, k := range kept {
			res.Kept = append(res.Kept, k)
			ReportReapKept(a.Out, k)
		}
	}
	return nil
}

// RemovalSettingsInvalid reports whether cfgErr says the workspace's
// [session.removal] or build_trees settings are invalid, and when they are,
// prints the line saying the pass removed nothing to out.
func RemovalSettingsInvalid(out io.Writer, cfgErr error) bool {
	var settingsErr *config.RemovalSettingsError
	if !errors.As(cfgErr, &settingsErr) {
		return false
	}
	fmt.Fprintf(out, "niwa: removed nothing: the workspace's removal settings are invalid: %s\n",
		removal.ScrubEvidence(cfgErr.Error(), 400))
	return true
}

// JobsRootReason is the liveness reason every unit keeps with when the jobs
// root can't be resolved.
func JobsRootReason(err error) string {
	return "the jobs root can't be resolved: " + err.Error()
}

// keepAllOnJobsRoot is an act-mode pass whose jobs root couldn't be
// resolved. No session's liveness can be read, so the pass removes nothing:
// it prints one kept line for each mapped ephemeral unit, records each in
// res.Kept, and stops before the stored mappings, the launch records and
// the backstop, which all read liveness from the same root.
func keepAllOnJobsRoot(out io.Writer, workspaceRoot string, jobsErr error) (PassResult, error) {
	var res PassResult
	units, err := selectVerdictUnits(workspaceRoot, "")
	if err != nil {
		return res, err
	}
	for _, u := range units {
		if u.never != "" {
			continue
		}
		k := KeptUnit{
			Name:  reapTargetName(u.ReapTarget),
			Check: removal.Check{Name: removal.CheckLiveness, Class: removal.KeepCouldNotCheck, Evidence: JobsRootReason(jobsErr)},
		}
		res.Kept = append(res.Kept, k)
		ReportReapKept(out, k)
	}
	return res, nil
}

// reapTargetName is the name a target is reported by: the mapping's
// instance name, or the directory's when the mapping records none.
func reapTargetName(t ReapTarget) string {
	if t.Mapping.InstanceName != "" {
		return t.Mapping.InstanceName
	}
	return filepath.Base(t.InstancePath)
}

// RereadLiveness is the reap's own liveness verdict, read again under the
// instance's lock: the session must still be gone, and no worker may be
// rooted in the instance by either reading niwa has. The rule carries it
// unchanged. It is removal.ReadLiveness with no process listing: the rule's
// own liveness check reads the pass's listing.
//
// Every other mapping that names the instance now, read from the store
// again, has to be gone too, as selection required: a mapping written since
// selection counts. A store that can't be read leaves the liveness
// unreadable, and so does a damaged record that may be the instance's
// (UnreadMayName), whatever the readable ones say.
func RereadLiveness(workspaceRoot string, t ReapTarget, jobsDir string, at time.Time, grace *sessionlist.GraceWarning) (removal.Liveness, string) {
	r := removal.ReadLiveness(context.Background(), sessionlist.LivenessEnv(jobsDir, at, grace),
		removal.LivenessUnit{Agent: t.Agent, SessionID: t.SessionID, InstancePath: t.InstancePath}, nil)
	if r.Liveness != removal.LivenessGone {
		return r.Liveness, r.Reason
	}
	mappings, unread, err := workspace.ReadSessionStore(workspaceRoot)
	if err != nil {
		return removal.LivenessUnreadable, "the session store can't be read again: " + err.Error()
	}
	if why := UnownedWhy(mappings, unread, t.InstancePath); why != "" {
		return removal.LivenessUnreadable, why
	}
	named := MappingsByInstance(mappings)[filepath.Clean(t.InstancePath)]
	switch v, reason := otherMappingsState(named, t.Mapping, jobsDir, t.InstancePath, at, grace); v {
	case sessionlist.IsLive:
		return removal.LivenessLive, "another session mapped to the instance is still there"
	case sessionlist.IsUnreadable:
		return removal.LivenessUnreadable, reason
	}
	return r.Liveness, r.Reason
}

// ReportReapKept is reportKeptUnit for niwa reap's own kept lines: the name
// is followed by the unit's answer, held or could not check, then the
// evidence or reason. The count line splits the kept units by the same
// answer.
func ReportReapKept(w io.Writer, k KeptUnit) {
	if k.Reason != "" {
		fmt.Fprintf(w, "niwa: kept %s: %s: %s\n",
			removal.ScrubEvidence(k.Name, 80), removal.ScrubEvidence(KeptWord(k.Answer()), 20),
			removal.ScrubEvidence(k.Reason, GateReasonMax))
		return
	}
	fmt.Fprintf(w, "niwa: kept %s: %s: %s\n",
		removal.ScrubEvidence(k.Name, 80), removal.ScrubEvidence(KeptWord(k.Answer()), 20),
		KeptCheckLine(k.Check))
}

// KeptCheckLine is "<check> check: <evidence>" for one keeping check, the
// evidence scrubbed and bounded as every unit-sourced line is. niwa reap's
// kept line is "niwa: kept <name>: " followed by this, and destroy's refusal
// prints the same text for each check that keeps the instance.
func KeptCheckLine(c removal.Check) string {
	return fmt.Sprintf("%s check: %s", c.Name, removal.ScrubEvidence(c.Evidence, CheckEvidenceMax(c.Name)))
}

// selectVerdictUnits is every instance of the workspace a verdict-only pass
// judges, or only the one whose directory is named instance. Each is joined
// with the session mapping SelectReapTargets would join it with, so one the
// act mode targets is read the same way here. One the act mode would never
// target (no mapping names it, or it isn't ephemeral) carries the reason in
// never. Like SelectReapTargets it reads and writes nothing in an instance.
func selectVerdictUnits(workspaceRoot, instance string) ([]PassUnit, error) {
	mappings, err := workspace.ListSessionMappings(workspaceRoot)
	if err != nil {
		return nil, fmt.Errorf("listing session mappings: %w", err)
	}
	records, err := workspace.EnumerateInstanceRecordsWith(workspaceRoot, mappings)
	if err != nil {
		return nil, fmt.Errorf("enumerating instances: %w", err)
	}
	byPath := make(map[string]workspace.SessionMapping, len(mappings))
	for _, m := range mappings {
		if m.InstancePath != "" {
			byPath[m.InstancePath] = m
		}
	}
	var units []PassUnit
	for _, rec := range records {
		if instance != "" && filepath.Base(rec.Path) != instance {
			continue
		}
		mapping, mapped := byPath[rec.Path]
		u := PassUnit{ReapTarget: ReapTarget{InstancePath: rec.Path}}
		switch {
		case !mapped:
			u.never, u.neverHeld = "no session mapping names it, so it isn't a unit the reap judges", true
			u.asDestroy = true
		case !rec.Ephemeral || !mapping.Ephemeral:
			u.Mapping = mapping
			u.never, u.neverHeld = "it isn't an ephemeral instance, and the mapped reap removes only those", true
			u.asDestroy = true
		default:
			u.ReapTarget = ReapTarget{
				SessionID:    mapping.SessionID,
				InstancePath: rec.Path,
				Agent:        mapping.Agent,
				Mapping:      mapping,
			}
		}
		units = append(units, u)
	}
	return units, nil
}

// ListProcessesFunc takes the pass's process listing. A variable so a test
// can hand the pass a listing of its own.
var ListProcessesFunc = func(ctx context.Context, env *removal.Env) *removal.Listing {
	return env.ListProcesses(ctx)
}

// RemovalPolicy builds the rule's policy for a pass from the workspace
// configuration at the root: the environment, each repository's clone URL
// and declared build trees, and the [session.removal] settings.
func RemovalPolicy(cfg *config.WorkspaceConfig, env *removal.Env) removal.Policy {
	p := removal.Policy{Env: env, CloneURL: CloneURLsFromConfig(cfg), CloneURLs: CloneURLListFromConfig(cfg)}
	if cfg == nil {
		return p
	}
	r := cfg.Session.Removal
	p.IgnoredUnique = r.IgnoredUnique()
	p.JobScratchUnique = r.JobScratchUnique()
	p.WaitKeep = r.WaitKeepDuration()
	p.ProofRemotes = append([]string(nil), r.ProofRemotes...)
	for _, d := range r.Disposable {
		p.Disposable = append(p.Disposable, d.Pattern)
	}
	for _, u := range r.Unique {
		p.Unique = append(p.Unique, u.Pattern)
	}
	trees := map[string][]string{}
	for name, o := range cfg.Repos {
		if len(o.BuildTrees) > 0 {
			trees[name] = append([]string(nil), o.BuildTrees...)
		}
	}
	p.BuildTrees = func(repo string) []string { return trees[repo] }
	return p
}

// JobDirFor is the job directory of a session under jobsDir: the directory
// named by its full id, or else the one whose name is a leading slice of the
// id, the layout Claude Code writes. Empty when the session has none. The
// job-directory vet doesn't use it: it vets the same directory only when
// exactly one name matches, refuses when more than one does, and also
// refuses unless the path claude rm acts on is that directory.
func JobDirFor(jobsDir, sessionID string) string {
	return removal.JobDirFor(jobsDir, sessionID)
}

// CloneURLsFromConfig returns the clone URL the workspace configuration
// gives each repository, read from the root and never from anything inside
// an instance, which the unit's agent can write.
//
// An explicit [repos.<name>] url is that URL. A repository a source names
// is cloned from the SSH URL apply builds for it from the source's org, as
// RepoCloneURL prefers it; one the configuration doesn't name is taken to
// come from the workspace's one auto-discovering source, when there is
// exactly one. Anything else (two sources that could have supplied it, or
// none) gives no URL, and the unit keeps.
func CloneURLsFromConfig(cfg *config.WorkspaceConfig) func(string) (string, bool) {
	explicit := map[string]string{}
	listed := map[string]string{}
	var discovering []string
	if cfg != nil {
		for name, o := range cfg.Repos {
			if o.URL != "" {
				explicit[name] = o.URL
			}
		}
		for _, s := range cfg.Sources {
			if s.Org == "" {
				continue
			}
			if len(s.Repos) == 0 {
				discovering = append(discovering, s.Org)
				continue
			}
			for _, name := range s.Repos {
				if prev, ok := listed[name]; ok && prev != s.Org {
					listed[name] = ""
					continue
				}
				listed[name] = s.Org
			}
		}
	}
	return func(name string) (string, bool) {
		if name == "" || strings.ContainsAny(name, "/\\") {
			return "", false
		}
		if u, ok := explicit[name]; ok {
			return u, true
		}
		if org, ok := listed[name]; ok {
			if org == "" {
				return "", false
			}
			return workspace.SourceSSHURL(org, name), true
		}
		if len(discovering) == 1 {
			return workspace.SourceSSHURL(discovering[0], name), true
		}
		return "", false
	}
}

// CloneURLListFromConfig returns every clone URL the workspace configuration
// gives a repository it names, by an explicit [repos.<name>] url or a
// source's repos list, in a stable order. A repository a discovering source
// would supply isn't named, so it isn't listed; the rule finds its URL
// through CloneURLsFromConfig by the remote's last path segment.
func CloneURLListFromConfig(cfg *config.WorkspaceConfig) []string {
	if cfg == nil {
		return nil
	}
	of := CloneURLsFromConfig(cfg)
	names := map[string]bool{}
	for name, o := range cfg.Repos {
		if o.URL != "" {
			names[name] = true
		}
	}
	for _, s := range cfg.Sources {
		if s.Org == "" {
			continue
		}
		for _, name := range s.Repos {
			names[name] = true
		}
	}
	var urls []string
	for name := range names {
		if u, ok := of(name); ok && u != "" {
			urls = append(urls, u)
		}
	}
	sort.Strings(urls)
	return slices.Compact(urls)
}

// StoredMappingShareDivisor sets the share of a pass the stored mappings get
// before the mapped units: PassDeadline divided by it.
const StoredMappingShareDivisor = 3

// StoredShareRanOut is what a stored mapping's skip line says ran out when
// its share, rather than the whole pass, is what ended.
const StoredShareRanOut = "the share of this reap's time kept for stored session records ran out"

// SettleStoredMappings settles every mapping SelectStoredMappingTargets
// chose, at the start of a pass, on an on-reap step of their own whose runs
// get no time past the earlier of the pass's deadline and a share of the
// pass (PassDeadline / StoredMappingShareDivisor) from now. Running them
// first, capped, is what keeps a pass whose mapped units use all its time
// from skipping them every time: the mapped units get the rest of the pass,
// on a step and budget of their own.
//
// They go fewest failed runs first, then oldest first. A run that starts
// either succeeds, and its mapping goes, or fails and raises its count,
// which moves it behind the mappings that haven't run, so the order moves
// on from pass to pass and every mapping gets a run within a bounded number
// of passes. A skip changes nothing, the count included, so a mapping that
// is skipped keeps its place for the next pass. A config directory that can't
// be read ends the step, with one line.
func SettleStoredMappings(ctx context.Context, workspaceRoot, jobsDir string, stored []workspace.SessionMapping, open *OpenRecords, out io.Writer, grace *sessionlist.GraceWarning) {
	if len(stored) == 0 {
		return
	}
	OrderStoredMappings(stored)
	(&storedJobDirs{jobsDir: jobsDir}).orderLeftLast(stored)
	onReap := NewOnReapStep(workspaceRoot, out)
	passEnd, _ := ctx.Deadline()
	onReap.Deadline = passEnd
	if share := time.Now().Add(PassDeadline / StoredMappingShareDivisor); passEnd.IsZero() || share.Before(passEnd) {
		onReap.Deadline = share
		onReap.deadlineReason = StoredShareRanOut
	}
	for _, m := range stored {
		if err := SettleStoredMapping(workspaceRoot, jobsDir, m, onReap, open, out, grace); err != nil {
			fmt.Fprintf(out, "niwa: the stored session records from %s on were left as they are; the next reap asks again: %s\n",
				removal.ScrubEvidence(m.SessionID, 80), removal.ScrubEvidence(err.Error(), GateReasonMax))
			return
		}
	}
}

// OrderStoredMappings sorts stored mappings for SettleStoredMappings: fewest
// failed on-reap runs first, then the oldest mapping, then by session id so
// the order is the same every time.
func OrderStoredMappings(stored []workspace.SessionMapping) {
	sort.SliceStable(stored, func(i, j int) bool {
		a, b := stored[i], stored[j]
		if a.OnReapFailures != b.OnReapFailures {
			return a.OnReapFailures < b.OnReapFailures
		}
		if !a.Created.Equal(b.Created) {
			return a.Created.Before(b.Created)
		}
		return a.SessionID < b.SessionID
	})
}
