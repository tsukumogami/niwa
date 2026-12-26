package removalpass

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// What niwa asks GitHub about pull requests when it judges many units in one
// run. GitHub asks clients to stop once it refuses them for a rate limit, and
// going on can get the login blocked for longer, so a run stops at the first
// refusal that covers every question and never asks one question twice.
//
// A question that wasn't sent is an error (workspace.ErrForgeStopped), never
// an answer: "no pull request" and "merged" both let something be removed.

// VerdictRequestLimit is how many requests one verdict-only run sends
// GitHub. A login gets 5,000 an hour for everything it does, this
// person's other tools included, and 300 is 6% of that: enough for a
// workspace with well over a hundred unlanded branches, at up to two requests
// a branch and one a repository, and little enough that a few runs in an
// hour don't use up the login. Without a login GitHub allows 60 an hour,
// so there its own refusal stops the run first. A variable only so that
// a test can lower it.
var VerdictRequestLimit = 300

// LookupsOff is the stop of a run that asks GitHub nothing from the start. It
// is not one of clidoc's stop reasons: no document reports it.
const LookupsOff = "off"

// AskBudget is what one run may still ask GitHub. It is safe for concurrent
// use, and once stopped it stays stopped. A caller sets Limit and Stop only
// before it shares the budget, and afterwards reads the stop through Stopped.
type AskBudget struct {
	Limit int

	mu   sync.Mutex
	sent int
	Stop string // why no more is asked, "" while asking
	// refused is set once a question met the stop.
	refused bool
}

// take counts one request, or refuses it when the run has stopped or this one
// would go over the limit.
func (b *AskBudget) take() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.Stop == "" && b.sent >= b.Limit {
		b.Stop = clidoc.LookupStopLimit
	}
	if b.Stop != "" {
		b.refused = true
		return workspace.ErrForgeStopped
	}
	b.sent++
	return nil
}

// Settle reads the error a call ended with. A refusal that covers every
// question stops the run, and the question that met it becomes one that
// wasn't answered, like those after it. The first reason to stop is kept.
func (b *AskBudget) Settle(err error) error {
	if errors.Is(err, workspace.ErrForgeStopped) {
		return workspace.ErrForgeStopped
	}
	var se *github.StatusError
	if !errors.As(err, &se) || !se.Refusal.StopsEverything() {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.Stop == "" {
		b.Stop = clidoc.LookupStopCredentials
		if se.Refusal == github.RefusalRateLimit {
			b.Stop = clidoc.LookupStopRateLimit
		}
	}
	return workspace.ErrForgeStopped
}

// Stopped is why the run asks nothing more, or "".
func (b *AskBudget) Stopped() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.Stop
}

// Open reports whether the run may still ask, without counting a request.
func (b *AskBudget) Open() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.Stop != "" {
		b.refused = true
	}
	return b.Stop == ""
}

// TurnedAway reports whether a question went unasked because of the stop.
func (b *AskBudget) TurnedAway() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.refused
}

// LookupStopText is a stop reason as a person reads it.
func LookupStopText(reason string, limit int) string {
	switch reason {
	case clidoc.LookupStopRateLimit:
		return "GitHub's rate limit was reached"
	case clidoc.LookupStopCredentials:
		return "GitHub refused the login"
	}
	return fmt.Sprintf("the limit of %d requests to GitHub was reached", limit)
}

// budgetTransport counts each request as it goes out, so a list's further
// pages and a redirect count too.
type budgetTransport struct {
	budget *AskBudget
	base   http.RoundTripper
}

// errNotSent is a question whose unit had no time left to send it, or to wait
// for the one who had. Another unit may still have the time, so the question
// isn't settled for the run.
var errNotSent = errors.New("no time left to ask GitHub")

func notSent(ctxErr error) error { return fmt.Errorf("%w: %w", errNotSent, ctxErr) }

func (t budgetTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := req.Context().Err(); err != nil {
		return nil, notSent(err)
	}
	if err := t.budget.take(); err != nil {
		return nil, err
	}
	return t.base.RoundTrip(req)
}

// BudgetedClient is a removal's GitHub client whose requests budget counts.
func BudgetedClient(token string, budget *AskBudget) *github.APIClient {
	c := RemovalGitHubClient(token)
	hc := *c.HTTPClient
	base := hc.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	hc.Transport = budgetTransport{budget: budget, base: base}
	c.HTTPClient = &hc
	return c
}

// answerStore keeps the answer to each question a run asked, a failure too,
// and lets a question asked again while the first is in flight wait for it.
type answerStore[K comparable, V any] struct {
	mu   sync.Mutex
	asks map[K]*storedAnswer[V]
}

type storedAnswer[V any] struct {
	done chan struct{} // closed once val and err are set
	val  V
	err  error
}

// get returns the stored answer to key, or asks and stores it. Everyone who
// waited gets what the one who asked got, its error included. A question sent
// is stored whatever came of it, a timeout too; one that ran out of time
// before a request it still needed was sent isn't.
func (s *answerStore[K, V]) get(ctx context.Context, key K, ask func() (V, error)) (V, error) {
	s.mu.Lock()
	a, known := s.asks[key]
	if !known {
		if err := ctx.Err(); err != nil {
			s.mu.Unlock()
			var none V
			return none, notSent(err)
		}
		if s.asks == nil {
			s.asks = map[K]*storedAnswer[V]{}
		}
		a = &storedAnswer[V]{done: make(chan struct{})}
		s.asks[key] = a
	}
	s.mu.Unlock()
	if !known {
		a.val, a.err = ask()
		if errors.Is(a.err, errNotSent) {
			s.mu.Lock()
			delete(s.asks, key)
			s.mu.Unlock()
		}
		close(a.done)
		return a.val, a.err
	}
	select {
	case <-a.done:
		return a.val, a.err
	case <-ctx.Done():
		var none V
		return none, notSent(ctx.Err())
	}
}

// repoKey names a GitHub repository, whose name ignores case; a branch's
// doesn't.
type repoKey struct{ owner, repo string }

type branchKey struct {
	repoKey
	branch string
}

type commitKey struct {
	repoKey
	sha string
}

func newRepoKey(owner, repo string) repoKey {
	return repoKey{strings.ToLower(owner), strings.ToLower(repo)}
}

type forkAnswer struct {
	fork   bool
	parent string
}

// pullLookups is one verdict-only run's questions to GitHub: the answers it
// has, what it may still ask, and the units it left unchecked. It lives in
// memory for that run alone. Nothing that removes ever gets one: destroy,
// reset and cleanup make a new forge for each scan, since a stored answer
// can't stand in for their last look.
type pullLookups struct {
	budget AskBudget
	forks  answerStore[repoKey, forkAnswer]
	heads  answerStore[branchKey, workspace.HeadPR]
	// commits are the answers about a commit's pull requests.
	commits answerStore[commitKey, []workspace.CommitPull]

	mu         sync.Mutex
	notChecked []string
}

func newPullLookups(limit int) *pullLookups {
	return &pullLookups{budget: AskBudget{Limit: limit}}
}

// off makes the run ask GitHub nothing.
func (l *pullLookups) off() {
	l.budget.mu.Lock()
	defer l.budget.mu.Unlock()
	l.budget.Stop = LookupsOff
}

// forge is the run's forge for one unit. token is resolved on the unit's
// first request, under the unit's own time, so a unit that asks nothing new
// doesn't start gh.
func (l *pullLookups) forge(unit string, token func() string) workspace.Forge {
	return &unitForge{lookups: l, unit: unit, client: sync.OnceValue(func() *github.APIClient {
		return BudgetedClient(token(), &l.budget)
	})}
}

// LookupStop is what a run that stopped asking says about itself.
type LookupStop struct {
	Reason string // one of clidoc.LookupStopReasons
	Limit  int
	// NotChecked names the units with a branch whose pull request wasn't
	// looked up because of the stop, in the order the run came to them.
	NotChecked []string
}

// stop is the run's stop, nil when it never stopped or was off from the start.
func (l *pullLookups) stop() *LookupStop {
	reason := l.budget.Stopped()
	if reason == "" || reason == LookupsOff {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return &LookupStop{Reason: reason, Limit: l.budget.Limit, NotChecked: slices.Clone(l.notChecked)}
}

// unitForge is a run's forge as one unit's scan sees it.
type unitForge struct {
	lookups *pullLookups
	unit    string
	client  func() *github.APIClient
}

func (f *unitForge) HeadPR(ctx context.Context, owner, repo, branch string) (workspace.HeadPR, error) {
	l := f.lookups
	key := branchKey{newRepoKey(owner, repo), branch}
	pr, err := l.heads.get(ctx, key, func() (workspace.HeadPR, error) {
		if l.budget.Stopped() != "" {
			return workspace.HeadPR{}, workspace.ErrForgeStopped
		}
		pr, err := headPR(ctx, f, owner, repo, branch)
		return pr, l.budget.Settle(err)
	})
	f.noteStopped(err)
	return pr, err
}

func (f *unitForge) CommitPulls(ctx context.Context, owner, repo, sha string) ([]workspace.CommitPull, error) {
	l := f.lookups
	pulls, err := l.commits.get(ctx, commitKey{newRepoKey(owner, repo), sha}, func() ([]workspace.CommitPull, error) {
		if l.budget.Stopped() != "" {
			return nil, workspace.ErrForgeStopped
		}
		pulls, err := commitPulls(ctx, f.client(), owner, repo, sha)
		return pulls, l.budget.Settle(err)
	})
	f.noteStopped(err)
	return pulls, err
}

// noteStopped names the unit among those not checked when err says its
// question wasn't answered because the run had stopped asking.
func (f *unitForge) noteStopped(err error) {
	if !errors.Is(err, workspace.ErrForgeStopped) {
		return
	}
	l := f.lookups
	l.mu.Lock()
	defer l.mu.Unlock()
	if !slices.Contains(l.notChecked, f.unit) {
		l.notChecked = append(l.notChecked, f.unit)
	}
}

func (f *unitForge) RepoForkInfo(ctx context.Context, owner, repo string) (bool, string, error) {
	a, err := f.lookups.forks.get(ctx, newRepoKey(owner, repo), func() (forkAnswer, error) {
		fork, parent, err := f.client().RepoForkInfo(ctx, owner, repo)
		return forkAnswer{fork, parent}, f.lookups.budget.Settle(err)
	})
	return a.fork, a.parent, err
}

func (f *unitForge) ListPullsByHead(ctx context.Context, repoOwner, repo, headOwner, branch string) ([]github.PullByHead, error) {
	return f.client().ListPullsByHead(ctx, repoOwner, repo, headOwner, branch)
}
