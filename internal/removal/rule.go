// Package removal holds the one rule every removal niwa makes on its own goes
// through: a stopped unit is removed only when nothing in it is unique.
//
// Evaluate reads and never writes. It runs every check in a fixed order, keeps
// running them after one keeps, and names the first keeping check, so a caller
// can report everything that held a unit back as well as the one reason that
// decided it.
//
// The rule fails toward keeping. Anything a check can't decide (a git error, a
// clone URL it can't reach, an output it can't parse, a path it doesn't judge
// yet) keeps the unit, so the rule never removes something an earlier, less
// careful reap would have kept.
package removal

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/release"
)

// CheckName names one check of the rule. The constants below are the rule's
// order, and Evaluate runs them in exactly that order.
type CheckName string

const (
	// CheckLiveness keeps a unit whose session is working, or whose liveness
	// can't be read.
	CheckLiveness CheckName = "liveness"
	// CheckHold keeps a unit something asked to be held.
	CheckHold CheckName = "hold"
	// CheckRecords keeps a unit whose records the rule needs are missing or
	// unreadable.
	CheckRecords CheckName = "records"
	// CheckRepository keeps a unit with work in a repository that no live
	// remote ref holds.
	CheckRepository CheckName = "repository"
	// CheckOutside keeps a unit with unique files outside every repository.
	CheckOutside CheckName = "outside"
	// CheckNamedFiles keeps a unit whose named files are missing or changed.
	CheckNamedFiles CheckName = "named files"
)

// The names of the items the removal question adds beside the rule's checks:
// what only the commands that judge an instance (niwa destroy, niwa cleanup
// and niwa reap --verdict-only) read. They are never run by Evaluate; the one
// judgment function in the cli package makes them.
const (
	// CheckGate is the workspace's before_remove command refusing, or not
	// being able to answer.
	CheckGate CheckName = "gate"
	// CheckSession is a Claude Code session of the instance that is running,
	// one still listed that has no session record, or a session listing that
	// couldn't be read.
	CheckSession CheckName = "session"
	// CheckForge is a branch whose work did not land (its pull request
	// merged or closed without its commits reaching the default branch) or
	// whose result could not be verified with the forge.
	CheckForge CheckName = "forge"
	// CheckScan is every other finding of the instance scan: work in a
	// repository or a linked worktree, or a scan that couldn't finish.
	CheckScan CheckName = "scan"
	// CheckLock is another command or program holding the instance's lock.
	CheckLock CheckName = "lock"
)

// checkOrder is the order Evaluate runs the checks in.
var checkOrder = []CheckName{
	CheckLiveness,
	CheckHold,
	CheckRecords,
	CheckRepository,
	CheckOutside,
	CheckNamedFiles,
}

// Kind is what the rule decided about a unit.
type Kind uint8

const (
	// Keep leaves the unit in place. It is the zero value on purpose: a
	// verdict nobody filled in keeps.
	Keep Kind = iota
	// Reap lets the unit go.
	Reap
	// KeepAndTrim leaves the unit in place and lets the trim remove the idle
	// build trees Verdict.Trim lists.
	KeepAndTrim
)

// String is the verdict's word: "reap", or "keep" for a unit that stays,
// with or without a trim. Verdict.Trim says what a trim would remove.
func (k Kind) String() string {
	if k == Reap {
		return "reap"
	}
	return "keep"
}

// Check is one keeping check: which check kept the unit, the paths it names
// (relative to the instance), and what it saw. A keep that a person should
// look at again carries the time to do so in Review, zero when it has none,
// and Due once that time has passed or the keep has no date it can trust.
// Being due changes how a keep is shown, never whether it keeps.
type Check struct {
	Name  CheckName
	Paths []string
	// Items are the findings a scan or forge check holds, one for each,
	// from the scan's own structs; they, not Paths, say what to act on. Sessions are the ids of the sessions a
	// session check holds. Both are additive: a check that has neither
	// leaves them empty.
	Items    []CheckItem
	Sessions []string
	// Reason is a fixed word for why the check keeps, one of
	// clidoc.VerdictCheckReasons, for a caller that has to tell this cause
	// from the check's others. Empty for every cause that has no word.
	Reason   string
	Evidence string
	// What is Evidence without the names in it, set by a keep whose evidence
	// may name only the first few. All of them are then in Listed, when that
	// is set, and in Paths otherwise, a directory standing for what it holds.
	// Listed is set only after Env.ListWork, except on a check of a prunable
	// worktree's index, which always sets it.
	What   string
	Listed []Listed
	Review time.Time
	Due    bool
	// Class says whether the keep is something found or a check that
	// couldn't run. The site that makes the keep sets it; A caller reads an
	// unset class as held (Held), so a keep nobody classified still keeps.
	Class KeepClass
	// Hold is the keep record's hold, set only on the hold check's keep for
	// it, so the pass can record the unit as held.
	Hold *KeepHold
}

// CheckItem is one finding of a scan or forge check: the repository (or
// linked worktree) directory in the instance, the scan's kind word (the
// workspace.LossKind values) and the branch when the finding has one.
type CheckItem struct {
	Repo   string
	Kind   string
	Branch string
}

// KeepClass is what kind of keep a Check is.
type KeepClass uint8

const (
	// KeepUnset is the zero value: a site that left its class out. It is a
	// bug, and TestEveryCheckSiteSetsItsClass fails on it; it is read as held
	// only so a keep nobody classified still keeps the instance.
	KeepUnset KeepClass = iota
	// KeepHeld is an item found: a marker, a live session, a commit no
	// remote has, a file. Every site that finds something says so with it.
	KeepHeld
	// KeepCouldNotCheck is a check that couldn't run: an unreadable path, a
	// remote that couldn't be reached, a git command that failed.
	KeepCouldNotCheck
)

// Held reports whether the keep is an item found: any class but
// KeepCouldNotCheck, so a keep nobody classified is read as held and still
// keeps.
func (c Check) Held() bool { return c.Class != KeepCouldNotCheck }

// ChecksHeldFailed says what a list of keeping checks holds: held when any
// check found an item, failed when any check couldn't run. Both can be true.
func ChecksHeldFailed(checks []Check) (held, failed bool) {
	for _, c := range checks {
		if c.Held() {
			held = true
		} else {
			failed = true
		}
	}
	return held, failed
}

// Verdict is the rule's answer for one unit: the decision, every keeping
// check in rule order, and the class of every path the rule judged, in path
// order. A caller can render all of it without running a check again.
type Verdict struct {
	Kind   Kind
	Checks []Check
	Paths  []PathClass
	// Repos is every repository the walk found, in path order, each with
	// what the rule read in it. The re-read before removal and the check after
	// the flip read these same repositories and compare, so the unit
	// is never walked a second time.
	Repos []RepoRead
	// Jobs are the verdicts of the job directories a hand removal judged on
	// their own and added to this one. Their repositories aren't in Repos: two
	// directories can hold one at the same path.
	Jobs []Verdict
	// Released are the items the repository check let go only because a
	// release names them at their current commit, each once, in the order
	// the check met them. A removal that acts on a reaping verdict writes
	// its removal record from them first. A keeping verdict may list some
	// too; they kept nothing.
	Released []release.Release
	// LetGo are the commits only a clone's logs hold that the rules let go,
	// each with its reason. A removal records them as it does Released.
	LetGo []release.LetGo
	// Lost are the commits only a clone's logs hold that keep the unit, the
	// newest of each line. A person discards one by its repository and id.
	Lost []LostCommit
	// Trim is every idle build tree the trim would remove from a unit that
	// stays, relative to the instance and ending in "/", in path order. It
	// is set only on a KeepAndTrim verdict.
	Trim []string
	// TrimKept is every build tree of a unit that stays that the trim
	// leaves, with why.
	TrimKept []TrimKept
	// Keep is the unit's keep record as the rule read and judged it: the
	// decoded record, each named file's resolved path, recorded hash and
	// size, and its review day. The kept-set move works from it.
	Keep KeepRead
	// Discard is what the unit's discard record released. The kept-set move
	// takes its files.
	Discard DiscardRelease
	// OutOfTime is the check during which the evaluation's context ended,
	// empty when it didn't: the check that ran out of time, and every check
	// after it ran on an ended context. A caller names it for a unit it
	// counts as cut short.
	OutOfTime CheckName
}

// First returns the first keeping check, the one that decided the verdict.
func (v Verdict) First() (Check, bool) {
	if len(v.Checks) == 0 {
		return Check{}, false
	}
	return v.Checks[0], true
}

// Liveness is the caller's verdict on the session behind a unit, as
// ReadLiveness reads it. Evaluate doesn't read sessions itself; it carries the
// verdict the caller read, so a unit the reap would have spared for its
// liveness is still spared.
type Liveness uint8

const (
	// LivenessUnknown is the zero value and keeps: a caller that never said
	// the session was gone never gets a unit removed.
	LivenessUnknown Liveness = iota
	// LivenessGone means the session is proven finished with.
	LivenessGone
	// LivenessLive means the session is still there.
	LivenessLive
	// LivenessUnreadable means no conclusion was reached.
	LivenessUnreadable
	// LivenessStopped means the session is still listed but has stopped, and
	// the unit carries a valid mark saying the work is over. The rule treats
	// it as it treats LivenessGone only when Unit.Marked is set, and keeps
	// it otherwise; a live process inside the instance still keeps the unit.
	LivenessStopped
)

// LaunchRecordState is what the caller found of a marked unit's launch
// record in the workspace's launch store. The rule doesn't read the store
// itself; the caller looks the record up by instance and says what it found.
type LaunchRecordState struct {
	// Checked says the caller looked. A marked unit whose record nobody
	// looked for keeps.
	Checked bool
	// Present says a record naming the instance was found and read.
	Present bool
	// Path is the record's path, when one was found.
	Path string
	// Unreadable, when set, is why a record that exists couldn't be read
	// strictly.
	Unreadable string
}

// Unit is one instance the rule is asked about.
type Unit struct {
	// Name is the instance's name, for messages.
	Name string
	// InstancePath is the instance directory.
	InstancePath string
	// Liveness is the caller's session verdict; LivenessReason says why when
	// it isn't LivenessGone.
	Liveness       Liveness
	LivenessReason string
	// JobDir is the unit's job directory, empty when it has none. The rule
	// judges what is in it as it judges the instance.
	JobDir string
	// JobDirGone says JobDir is empty because the job directory no longer
	// exists, as FindJobDir reads it: a file a discard names there is then
	// missing. False keeps a unit whose discard names one.
	JobDirGone bool
	// SessionID is the session whose job directory JobDir is or was. A
	// discard's job: path counts only when it was confirmed for this session;
	// empty releases none.
	SessionID string
	// Sessions is what the caller read about each session mapped to the
	// unit, the way it reads Liveness: the rule reads no session record
	// itself. Only the hold check decides from it. A unit with no mapped
	// session has none.
	Sessions []SessionFacts
	// Kept, when set, keeps the unit whatever the checks find: the caller knows
	// that it stays, and asks only for the build trees the trim may take.
	Kept *Check
	// Marked says the unit is up for removal on a valid mark rather than on
	// a deleted session. A marked unit needs its launch record.
	Marked bool
	// LaunchRecord is what the caller found of the unit's launch record. The
	// rule reads it only for a marked unit.
	LaunchRecord LaunchRecordState
	// Releases are the instance's releases, which the caller loads from
	// niwa's host store bound to the instance's creation time. The
	// repository check lets a local branch go that no proof remote holds
	// when one of them names it at its current commit. The zero set
	// releases nothing.
	Releases release.Set
	// ReviewHeads are the pull-request heads niwa watch recorded for a review
	// instance's clones, which the caller loads from niwa's host store bound
	// to the instance's creation time. In a repository a head names, a
	// commit the head contains is the pull request's and holds; a commit
	// beyond it, a reviewer's own, keeps. The ancestry is read in the rule's
	// own object store, never in the clone. None changes nothing.
	ReviewHeads []ReviewHead
	// ReviewHeadsErr, when set, is the evidence that keeps the unit: the
	// caller couldn't read the instance's review-head record, and says why.
	// Empty when it read one or found none.
	ReviewHeadsErr string
	// Helpers are the unit's registered helpers, as ReadPidRecords read
	// them: pid records the ledger vouches for as written by niwa helper.
	// A live process whose pid and start time match one is the unit's own
	// helper and doesn't keep a unit whose session is gone or stopped; it
	// changes nothing for a session that is working.
	Helpers []PidRecord
	// Discarded are instance-relative, slash-separated paths of files a
	// person asked to discard with this removal, after being told they are
	// there: niwa watch discard names a review's draft in its list and in
	// its output. The outside check counts a regular file at one of these
	// paths as disposable. A link, a directory or anything else there is
	// judged like any other path. None changes nothing.
	Discarded []string
	// DiscardedDirs are instance-relative, slash-separated paths of folders
	// that hold nothing to save, such as a staged session's build cache. The
	// outside check counts a real folder at one of these paths as disposable,
	// whole. A link, a file or anything else there is judged like any other
	// path. A folder there that one of the workspace's unique patterns
	// matches, a repository inside it and a process running in it still keep
	// the unit.
	DiscardedDirs []string
}

// Policy is what the workspace and the pass give the rule.
type Policy struct {
	// Processes is the pass's one process listing. A nil listing, or one
	// that failed, keeps every unit it would have cleared.
	Processes *Listing
	// IgnoredUnique counts a git-ignored path outside a build tree as
	// unique rather than disposable ([session.removal] ignored_files).
	IgnoredUnique bool
	// JobScratchUnique counts job scratch in a unit with no handoff brief as
	// unique rather than disposable ([session.removal] job_scratch).
	JobScratchUnique bool
	// WaitKeep is how long after a koto wait was recorded its keep is shown
	// due, for a wait with no time item ([session.removal] wait_keep). Zero
	// is KeepReview.
	WaitKeep time.Duration
	// JudgedWorktrees are the instance-relative, slash-separated paths of
	// linked worktrees under .niwa/worktrees that the caller judges itself
	// through the worktree verdict. The outside check then walks
	// .niwa/worktrees rather than counting it whole: a judged worktree is
	// skipped, a directory leading to one is walked (an empty one holds
	// nothing), and anything else there is unique. A hand caller
	// that runs the worktree verdict sets it, and the reap pass sets it per
	// unit on its own copy of the policy; a non-nil empty list means none
	// was found. Nil is left to a caller that judges no worktree, and keeps
	// .niwa/worktrees counted whole.
	JudgedWorktrees []string
	// ProvisionedNames are the instance-relative, slash-separated paths
	// the workspace configuration has provisioning write: a path without a
	// trailing "/" is a file, one with it a directory whose contents are not
	// read. The outside check counts a match as generated only when the
	// instance has no managed-files record (an unlisted directory has none to
	// say what niwa wrote). A regular file, or a real directory where one is
	// written, counts; a link, or a directory where a file is written, is
	// judged like any outside file. An instance with a record ignores them.
	ProvisionedNames []string
	// Disposable are the workspace's own disposable patterns, matched
	// beside the shipped ones.
	Disposable []string
	// Unique are the workspace's patterns for paths that count as unique
	// work. A match keeps the unit and wins over every disposable reading.
	// A configuration error leaves them in place: they can only keep.
	Unique []string
	// BuildTrees returns the build trees the workspace declares for a
	// repository, as paths relative to its root ending in "/".
	BuildTrees func(repo string) []string
	// Env runs every git call. A nil Env can't run git, so any repository
	// found keeps its unit.
	Env *Env
	// CloneURL returns the clone URL the workspace configuration gives a
	// repository, read from the workspace root and never from anything inside
	// an instance. A repository it gives no URL for keeps its unit.
	CloneURL func(repo string) (string, bool)
	// CloneURLs are every clone URL the configuration gives a repository it
	// names. A repository it doesn't name (a nested, bare, submodule-store or
	// outside repository) whose remote equals one of them, or the one
	// CloneURL gives for the remote's last path segment, is judged against
	// that clone URL.
	CloneURLs []string
	// ProofRemotes are the [session.removal] proof_remotes prefixes: a
	// remote under one, on the whole authority and whole path segments,
	// counts as a proof remote beside the clone URL.
	ProofRemotes []string
	// ConfigError, when set, is why the workspace configuration couldn't be
	// read; every repository found then keeps its unit with it as evidence.
	ConfigError error
	// JobsRoot is the pass's jobs root, the directory every unit's job
	// directory sits in. The walk of a job directory compares devices with
	// it.
	JobsRoot string
	// Now is the pass's one clock reading. Every date a keep carries is
	// worked out from the unit's facts and this time, so a preview and a
	// pass at the same time agree. A zero Now can date nothing: every keep
	// that needs it is shown due, and no build tree is trimmed.
	Now time.Time
	// Trim lets the rule offer a kept unit's idle build trees for the trim
	// ([session.removal] trim). TrimAfter is how long a build tree must go
	// without a write to be idle ([session.removal] trim_after); zero reads
	// as DefaultTrimAfter.
	Trim      bool
	TrimAfter time.Duration
	// KeptHolds returns which of the named files the workspace's kept set
	// already holds for the unit's instance: moved there by an earlier pass
	// whose removal didn't finish (KeptSet.Holds). A named file that is
	// missing from the unit and held there keeps nothing, so a later pass
	// can finish the removal. Nil holds none, and a missing file keeps.
	KeptHolds func(u Unit, files []KeepFile) map[string]bool
	// Discards lets the unit's discard record release the paths it names.
	// Only a caller that moves them into the kept set before it removes
	// anything sets it; nil releases nothing.
	Discards *DiscardPolicy
	// LeftoverMemory is where a pass remembers its judgment of the commits
	// only a clone's logs hold, so the next doesn't compare them again while
	// nothing they rest on has changed. The caller holds the instance's lock.
	// Nil, for a caller that writes nothing, judges them in full.
	LeftoverMemory *LedgerStore
}

// evalState is what one evaluation's checks share: the walk of the instance,
// made once by the repository check and read by the outside check, the
// instance's .niwa held open for every read under it, the managed files read
// from instance.json once, and the classes every check gives.
type evalState struct {
	// known are the repositories the repository check finds and leaves
	// unread, since an earlier verdict read them. Nil outside LookAgain.
	known    []RepoRead
	walk     *found
	niwa     niwaDir
	managed  *managedRead
	classes  classes
	reads    []RepoRead
	released []release.Release
	// keep is the one read of the unit's keep record, made on first use.
	keep *KeepRead
	// discard is the one read of the unit's discard record, made on first
	// use, and releaser what it releases, nil when the record doesn't count.
	discard  *DiscardRead
	releaser *discardReleaser
	// letGo are the leftover commits the repository check let go.
	letGo []release.LetGo
	// lost are the ones that keep.
	lost []LostCommit
	// briefCandidates are the files the outside check counted as unique,
	// which the brief's freshness test dates.
	briefCandidates []string
}

// addReleased adds rs to the evaluation's released items, each item and
// commit once: a branch is listed by its clone and by each of its linked
// worktrees.
func (s *evalState) addReleased(rs []release.Release) {
	for _, r := range rs {
		dup := false
		for _, have := range s.released {
			if have.Item == r.Item && have.Commit == r.Commit {
				dup = true
				break
			}
		}
		if !dup {
			s.released = append(s.released, r)
		}
	}
}

// checkFunc is one check: the keeping results it found, none when it keeps
// nothing.
type checkFunc func(ctx context.Context, u Unit, p Policy, s *evalState) []Check

// Evaluate runs the rule over one unit and returns its verdict. It reads and
// never writes. Every check runs even after one keeps, and the verdict lists
// every keeping check in rule order and every judged path with its class.
// A unit it keeps whose session is gone or stopped, with the trim on, gets
// KeepAndTrim when it holds an idle build tree, each listed in Trim; every
// build tree that isn't idle is listed in TrimKept with why.
func Evaluate(ctx context.Context, u Unit, p Policy) Verdict {
	v, p := runChecks(ctx, u, p, nil, nil)
	if u.Kept != nil {
		v.Checks = append([]Check{*u.Kept}, v.Checks...)
	}
	if len(v.Checks) == 0 {
		v.Kind = Reap
	}
	if p.ConfigError == nil && ctx.Err() == nil {
		judgeTrim(ctx, u, p, &v)
	}
	return v
}

// EvaluateHand runs the checks a person's own removal command (destroy or
// cleanup) shares with the rule: hold, records, repository and outside, in
// the rule's order, over the same state Evaluate uses. It never runs the
// liveness check, the session checks or the named-files check: the
// command decides about running sessions itself, and the unit it is given
// carries none. The evidence of every check is the text Evaluate produces
// for the same unit, because the same functions produce it. It reads and
// never writes, and never trims.
//
// A verdict with no keeping check is Reap, as Evaluate's is.
func EvaluateHand(ctx context.Context, u Unit, p Policy) Verdict {
	v, _ := runChecks(ctx, u, p, handChecks, nil)
	if len(v.Checks) == 0 {
		v.Kind = Reap
	}
	return v
}

// handChecks are the checks EvaluateHand and LookAgain run: the ones that find
// work, a hold or an unreadable record in the instance. EvaluateHand says why
// it leaves out liveness and the files a keep record names. LookAgain looks
// for a new file, clone or hold, which changes neither.
var handChecks = map[CheckName]bool{
	CheckHold:       true,
	CheckRecords:    true,
	CheckRepository: true,
	CheckOutside:    true,
}

// ruleChecks is the rule's check table, one function per check name.
func ruleChecks() map[CheckName]checkFunc {
	return map[CheckName]checkFunc{
		CheckLiveness:   checkLiveness,
		CheckHold:       checkHold,
		CheckRecords:    checkRecords,
		CheckRepository: checkRepositories,
		CheckOutside:    checkOutside,
		CheckNamedFiles: checkNamedFiles,
	}
}

// runChecks runs the rule's checks over one unit, in checkOrder, and returns
// the verdict without its Kind or trim. only, when not nil, limits the run to
// the names it holds. It also returns the policy the checks ran under: a
// policy with a ConfigError can't know what the workspace counts as
// disposable, so nothing counts as disposable on its say.
//
// known, when not nil, are repositories an earlier verdict read: the
// repository check still finds them, so what lies in them isn't loose, and
// reads and judges only the others (LookAgain).
func runChecks(ctx context.Context, u Unit, p Policy, only map[CheckName]bool, known []RepoRead) (Verdict, Policy) {
	checks := ruleChecks()
	if p.ConfigError != nil {
		// Without the workspace configuration the rule can't know what the
		// workspace counts as disposable, so nothing counts as disposable
		// on its say: ignored files and job scratch act as unique, and no
		// workspace pattern or declared build tree applies.
		p.IgnoredUnique, p.JobScratchUnique = true, true
		p.Disposable, p.BuildTrees = nil, nil
	}
	s := &evalState{niwa: openNiwaDir(u.InstancePath), known: known}
	defer s.niwa.close()
	var v Verdict
	for _, name := range checkOrder {
		if only != nil && !only[name] {
			continue
		}
		for _, c := range checks[name](ctx, u, p, s) {
			c.Name = name
			v.Checks = append(v.Checks, c)
		}
		if v.OutOfTime == "" && ctx.Err() != nil {
			// The first check that ended on an ended context: it ran out of
			// time, or the time ran out just before it started.
			v.OutOfTime = name
		}
	}
	v.Keep = *s.keepRead(u)
	v.Discard = s.discards(u, p).release()
	v.Paths = s.classes.sorted()
	v.Repos = s.reads
	v.Released = s.released
	v.LetGo, v.Lost = s.letGo, s.lost
	return v, p
}

// EvidenceStoppedUnmarked is the evidence a stopped unit with no retire mark
// keeps with.
const EvidenceStoppedUnmarked = "its session is stopped and it carries no retire mark"

// checkLiveness keeps a unit whose session isn't proven gone, and one with a
// live process whose working directory is inside the instance. A stopped
// session passes only for a unit that carries a valid retire mark (Marked);
// a stopped unit with no mark keeps, and what the look at the processes finds
// comes after that keep as checks of their own. A process listing that is
// missing or failed keeps every unit it would have cleared.
func checkLiveness(_ context.Context, u Unit, p Policy, _ *evalState) []Check {
	var keeps []Check
	switch u.Liveness {
	case LivenessGone:
	case LivenessStopped:
		if !u.Marked {
			keeps = append(keeps, Check{Class: KeepHeld, Reason: clidoc.CheckReasonStoppedUnmarked, Evidence: EvidenceStoppedUnmarked})
		}
	case LivenessLive:
		// A unit read live for a reason other than its own session -- a
		// worker rooted in the instance, or an agent's store niwa can't
		// find -- keeps with that reason, so the kept line says why.
		if u.LivenessReason != "" {
			return []Check{{Class: KeepHeld, Evidence: u.LivenessReason}}
		}
		return []Check{{Class: KeepHeld, Evidence: "its session is still there"}}
	default:
		reason := u.LivenessReason
		if reason == "" {
			reason = "its session's liveness could not be read"
		}
		return []Check{{Class: KeepCouldNotCheck, Evidence: reason}}
	}
	// The tree reading the session watcher gets from ReadLiveness, so the two
	// can't word a live process differently. The session is gone or stopped
	// here, so the unit's registered helpers are left out of the listing:
	// each matched by pid and start time, so a reused pid still keeps.
	_, inside := readTree(p.Processes.WithoutHelpers(u.Helpers), u.InstancePath)
	return append(keeps, inside...)
}

// relOrSelf is p relative to base, or p itself when it isn't under base.
func relOrSelf(base, p string) string {
	if rel, err := filepath.Rel(base, p); err == nil && rel != ".." && !strings.HasPrefix(rel, "../") {
		return rel
	}
	if rb, err := filepath.EvalSymlinks(base); err == nil {
		if rel, err := filepath.Rel(rb, p); err == nil && rel != ".." && !strings.HasPrefix(rel, "../") {
			return rel
		}
	}
	return p
}

// ReviewHead is one pull-request head niwa watch fetched into a review
// instance's clone.
type ReviewHead struct {
	// Repo is the repository's path relative to the instance,
	// slash-separated.
	Repo string
	// Commit is the pull-request head commit niwa recorded.
	Commit string
}
