package workspace

import "github.com/tsukumogami/niwa/internal/clidoc"

// The step and outcome words the pipeline reports through a ProgressSink.
// They are the reference page's words, defined once in clidoc.
const (
	StepClone     = clidoc.StepClone
	StepContent   = clidoc.StepContent
	OutcomeCloned = clidoc.OutcomeCloned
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
	// RepoStarted and RepoFinished bracket one repository's clone. reason
	// and detail are set only for a failed outcome.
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
}

// CreateOutcome is what CreateWith made.
type CreateOutcome struct {
	// InstanceRoot is the instance directory, set wherever Create would
	// return it.
	InstanceRoot string
}
