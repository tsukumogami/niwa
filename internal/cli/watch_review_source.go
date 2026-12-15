package cli

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/watch"
)

// reviewSourceName is the review source's name in the pass's output.
const reviewSourceName = "reviews"

// reviewSource is the review-request source behind the watch.PassSource seam. It
// wraps the review path as it was before the seam: the poll for pull requests
// that request the developer's review, the handled set, watch.Decide,
// stageReview and continueReview. Its state file (.niwa/watch-handled) and
// its output are unchanged.
type reviewSource struct {
	cmd    *cobra.Command
	root   string
	cwd    string
	token  string
	client *github.APIClient
	plan   reviewPlan
	scope  *watch.WorkspaceScope

	// prs is what Poll found, and polled says whether the poll succeeded.
	prs    []github.PRRef
	polled bool
	// live and continuableRecs are the pass's liveness walk, keyed by PR
	// identity; the pass sets them before Decide.
	live            map[string]bool
	continuableRecs map[string]watch.StagedRecord
	// handled and heads are what Decide read, kept for Commit's adopt step.
	handled map[string]string
	heads   map[string]string
}

var _ watch.PassSource = (*reviewSource)(nil)

func (s *reviewSource) Name() string { return reviewSourceName }

// Poll resolves the developer's login and searches the review-requested pull
// requests. A failure is fail-loud: a broken poll must not look like
// "nothing to review".
func (s *reviewSource) Poll(ctx context.Context) error {
	login, err := s.client.CurrentLogin(ctx)
	if err != nil {
		return fmt.Errorf("niwa watch: resolving GitHub login (check auth): %w", err)
	}
	prs, err := s.client.SearchReviewRequestedPRs(ctx, login)
	if err != nil {
		return fmt.Errorf("niwa watch: searching review-requested PRs: %w", err)
	}
	s.prs = prs
	s.polled = true
	return nil
}

// requested is the set of PR identities the poll found still requesting the
// developer's review, which the prune's freshness check reads. It is nil when
// the poll failed: no answer then says whether a review is still requested,
// and the prune must not read the gap as "no longer requested".
func (s *reviewSource) requested() map[string]bool {
	if !s.polled {
		return nil
	}
	return requestedIdentities(s.prs)
}

// polledByIdentity is the poll indexed by PR identity, which the prune
// refreshes a kept record's open time and draft flag from. It is nil when the
// poll failed, so the prune refreshes the state only.
func (s *reviewSource) polledByIdentity() map[string]github.PRRef {
	if !s.polled {
		return nil
	}
	return polledRequests(s.prs)
}

// Decide reads the handled set, confirms the current head of every
// previously-handled PR, and runs watch.Decide against the pass's liveness.
func (s *reviewSource) Decide(ctx context.Context) ([]watch.SourcePlan, error) {
	handled, err := watch.LoadHandledSet(s.root)
	if err != nil {
		return nil, fmt.Errorf("niwa watch: reading handled-set: %w", err)
	}
	s.handled = handled

	// Project the continuable records onto the bool map Decide consumes (Decide
	// stays a pure function of maps; the record is looked up at apply time).
	continuable := make(map[string]bool, len(s.continuableRecs))
	for id := range s.continuableRecs {
		continuable[id] = true
	}

	// Confirm the current head of every previously-handled, in-scope PR so the
	// decision can compare it against the last-dispatched SHA. Never-handled PRs
	// need no re-check (they stage fresh regardless of head), so this re-polls
	// only the PRs already in the handled-set. A fetch failure is fail-loud: a
	// broken head re-check must not masquerade as "nothing changed".
	heads, err := currentHeads(ctx, s.client, s.prs, s.scope, handled)
	if err != nil {
		return nil, fmt.Errorf("niwa watch: confirming PR heads: %w", err)
	}
	s.heads = heads

	plans := watch.Decide(s.prs, s.scope, handled, s.live, continuable, heads, watch.DefaultPerRunBound)
	out := make([]watch.SourcePlan, 0, len(plans))
	for _, p := range plans {
		out = append(out, watch.SourcePlan{
			Source: reviewSourceName,
			Key:    watch.HandledIdentity(p.PR.Owner, p.PR.Repo, p.PR.Number),
			Kind:   p.Kind,
			Item:   p.PR,
		})
	}
	return out, nil
}

// Stage stages a fresh review. stageReview records the PR handled itself, so
// a staged review's Commit has nothing left to record.
func (s *reviewSource) Stage(_ context.Context, p watch.SourcePlan) error {
	pr := p.Item.(github.PRRef)
	return stageReview(s.cmd, s.root, s.cwd, s.token, s.client, pr, s.plan)
}

// Commit applies a plan that stages nothing new. Continue wakes the idle
// session at the new head (cap-neutral: it reuses an already-counted live
// agent); a legacy unknown-SHA Noop adopts the current head; Defer records
// nothing.
func (s *reviewSource) Commit(_ context.Context, p watch.SourcePlan) error {
	pr := p.Item.(github.PRRef)
	switch p.Kind {
	case watch.Continue:
		// continueReview wakes the idle session behind the pre-wake
		// containment gate. A head that didn't move forward from the
		// dispatched one is deferred there without touching the session.
		// The continuable record was resolved during the liveness sweep; a missing
		// entry (a race between the sweep and now) degrades to a no-op this pass.
		rec, ok := s.continuableRecs[p.Key]
		if !ok {
			return nil
		}
		if err := continueReview(s.cmd, s.root, s.cwd, s.token, s.client, pr, rec, s.plan); err != nil {
			return fmt.Errorf("niwa watch: continuing %s/%s#%d: %w", pr.Owner, pr.Repo, pr.Number, err)
		}
	case watch.Noop:
		// A legacy unknown-SHA entry adopts the current head without staging, so
		// it only re-fires on genuinely new activity later. A non-legacy Noop
		// (unchanged or unconfirmed head) records nothing.
		if recorded, ok := s.handled[p.Key]; ok && recorded == "" {
			if head, ok := s.heads[p.Key]; ok && head != "" {
				if err := watch.AppendHandled(s.root, pr.Owner, pr.Repo, pr.Number, head); err != nil {
					return fmt.Errorf("niwa watch: adopting head for %s/%s#%d: %w", pr.Owner, pr.Repo, pr.Number, err)
				}
			}
		}
	}
	return nil
}
