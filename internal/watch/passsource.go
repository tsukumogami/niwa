package watch

import "context"

// PassSource is one origin of staged sessions in a watch pass: review requests
// or accepted documents. The pass owns everything the sources share -- the
// lock, the preflight, the scope, the prune of staged records, the liveness
// walk and the staging budget -- and each source owns its poll, its item
// identity, its dedup state and what it stages.
//
// A pass runs Poll on every enabled source, then prunes and reads liveness,
// then calls Decide on each, reviews first and then documents, before the
// pause step: a paused pass records the plans as waiting and stages nothing.
// Decide can act as well as plan: the document source's settles a staging an
// earlier pass cut short, paused or not. An unpaused pass then stages each
// source's Fresh plans in the same order, reviews first, while the shared
// budget and daily limit last, and calls Commit on each plan that stages
// nothing.
// A Fresh plan the budget doesn't reach is reported and never committed, so
// the source sees it again on a later pass.
//
// Whether a staged Fresh plan is also committed is the source's own
// contract: the document source records its staging in Commit, and the review
// source records it inside Stage (the handled set is written there), so the
// pass doesn't commit a staged review. Today the pass drives the two sources
// with one loop each in the cli package rather than through this interface.
// It is not the source registry (Source): that describes the records a
// source leaves for the staged list, discard and pause to read.
type PassSource interface {
	// Name is the source's name in the pass's output.
	Name() string
	// Poll reads the forge. A failure is the source's own; the pass reports
	// it.
	Poll(ctx context.Context) error
	// Decide returns the source's plans for this pass, in the order the
	// source offers them.
	Decide(ctx context.Context) ([]SourcePlan, error)
	// Stage stages one Fresh plan.
	Stage(ctx context.Context, p SourcePlan) error
	// Commit records a plan in the source's own state: a Fresh plan after
	// Stage succeeded, or a plan that stages nothing.
	Commit(ctx context.Context, p SourcePlan) error
}

// SourcePlan is one item a source decided on: the source it came from, a key
// stable across passes, the kind of action (the review kinds: Fresh, Noop,
// Defer, Continue) and the source's own payload. Only Fresh consumes the
// staging budget.
type SourcePlan struct {
	Source string
	Key    string
	Kind   PlanKind
	Item   any
}
