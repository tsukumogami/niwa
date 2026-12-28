package workspace

import "github.com/tsukumogami/niwa/internal/clidoc"

// The step and outcome words the pipeline reports through a ProgressSink.
// They are the reference page's words, defined once in clidoc.
const (
	StepClone     = clidoc.StepClone
	StepContent   = clidoc.StepContent
	StepState     = clidoc.StepState
	OutcomeCloned = clidoc.OutcomeCloned
	OutcomeFailed = clidoc.OutcomeFailed
)

// ProgressSink hears how far a create run has got. The pipeline calls it only
// from the goroutine running CreateWith, never from a clone worker, so an
// implementation needs no locking of its own for these calls.
type ProgressSink interface {
	// StepStarted and StepFinished bracket one step; ok is false when the
	// step failed.
	StepStarted(step string)
	StepFinished(step string, ok bool)
	// Repos names every repository the clone step clones, once, before the
	// first RepoStarted.
	Repos(names []string)
	// RepoStarted and RepoFinished bracket one repository's clone, the
	// fill of its host mirror included: RepoStarted comes when niwa first
	// fetches the repository, as its mirror is checked or seeded, or as its
	// clone starts when it has no mirror work. reason and detail are set
	// only for a failed outcome.
	RepoStarted(name string)
	RepoFinished(name, outcome, reason, detail string)
}

// CreateOptions changes what CreateWith does. The zero value changes
// nothing: CreateWith with CreateOptions{} is Create.
type CreateOptions struct {
	// Progress, when set, receives the clone step's start, the repository
	// list, each repository's start and finish, the clone step's finish
	// and the content step's start. The caller reports the steps before
	// and the content step's finish.
	Progress ProgressSink
	// WithholdTrust makes the run write no Claude Code trust entry for the
	// instance or any repository and approve no MCP server, whatever
	// [claude] trust_instances says in any configuration layer. A run for a
	// program, whose repositories nobody has looked at, sets it.
	WithholdTrust bool
	// KeepGoing makes a failed clone a result instead of the run's end: the
	// other clones finish, the failed repository's partial directory is
	// removed, it is recorded cloned: false, and every per-repository step
	// skips it. The instance is kept and the outcome's Failed names it. Any
	// failure that isn't a clone still ends the run and removes an instance the
	// run made, unless a setup script left work in it (KeepOnFailure).
	KeepGoing bool
	// PendingMarker, when set, is called with the instance's directory once
	// the instance is marked as being made and before anything else is
	// written into it, and again as the last thing of a create that made it.
	// Both times the caller's lock on the instance is still held, so a marker
	// that says when the instance's wait began never shows a time from before a
	// long create to a pass that has the lock. An error from it fails the
	// create.
	PendingMarker func(instanceRoot string) error
	// RemoveOnFailure makes a create that fails leave no directory in the
	// cases where it otherwise stays: a failed delivery outside the instance,
	// and a PendingMarker that fails at the end. A directory that can't be
	// removed is named in a LeftoverError. A create that finds anything at the
	// directory's path fails and changes nothing there. For a caller that gives
	// nobody the directory until the create has succeeded. A directory made
	// beforehand to claim the name (Applier.ClaimedInstance) counts as found.
	// A reason from KeepOnFailure wins: the directory then stays all the same,
	// and the error is a KeptInstanceError. Without a KeepOnFailure it goes
	// whatever a setup script left in it.
	RemoveOnFailure bool
	// KeepOnFailure is asked about the instance's directory when a create that
	// made it fails once a repository's setup script may have run there. "" lets
	// the directory go; anything else is why it stays, as display text for the
	// KeptInstanceError. It is asked while the caller still holds the
	// instance's lock, and changes nothing in the directory. Before a "" it may
	// record elsewhere what goes with the directory, but not when stays is
	// true: the directory then stays whatever the answer, which only says more
	// about why. A create that has to ask and has no function keeps the
	// directory, unless RemoveOnFailure is set.
	KeepOnFailure func(instanceRoot string, stays bool) string
	// RecordAsWritten makes the create put the files it writes, with their
	// hashes, into the instance's state several times on the way instead of
	// once at its end. A create that's killed then leaves a record of what is
	// niwa's own, by content, and a removal pass can tell its folder from one
	// somebody has put work in. What plugin delivery writes, and the files an
	// agent's plan entries put in place, are recorded at the end only: a
	// create killed after them leaves a folder a removal pass may keep.
	RecordAsWritten bool
}

// RepoFailure is one repository whose clone failed in a KeepGoing run.
// Reason is a clone reason word; Detail is one line of display text, empty
// when there is none safe to show.
type RepoFailure struct {
	Name   string
	Reason string
	Detail string
}

// CreateOutcome is what CreateWith made.
type CreateOutcome struct {
	// InstanceRoot is the instance directory, set wherever Create would
	// return it.
	InstanceRoot string
	// Failed names each repository whose clone failed, in the order the
	// clones finished. Empty unless KeepGoing was set and a clone failed.
	Failed []RepoFailure
	// KeepFound is set with InstanceRoot when the directory isn't the
	// create's to remove. A caller that then fails leaves the directory and
	// passes its error through KeepFound, which does what a failed create
	// does there and returns a KeptInstanceError.
	KeepFound func(error) error
}
