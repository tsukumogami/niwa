package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/githubclient"
	"github.com/tsukumogami/niwa/internal/provision"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/wake"
	"github.com/tsukumogami/niwa/internal/watch"
)

// The wake pass's checks items. koto can't see CI, so it reads every checks
// item as unknown, and the pass decides them itself from GitHub: one
// wakeChecks lives for one pass, shared by every session the pass reads and
// by each wake's hooks, whose re-read under the instance lock answers from
// the pass's cache and never goes to the network. internal/wake stays
// forge-free, so the removal keep, which reads waits too, never reaches the
// forge.
//
// How often the token is used is bounded on the host, by constants with no
// configuration key: a pass reads the forge only when the last pass that read
// it started wakeForgeSpacing ago or more; it reads at most wakeForgePRLimit
// pull requests; it makes at most wakeForgeRequestBudget GitHub requests,
// counted by the client before each one, every page and the 403 fallback's
// included; it reads nothing while the last response showed under
// wakeRateFloorPercent of the rate limit left before its reset; and each
// request has wakeForgeRequestTimeout, all of them drawn from the pass's
// time budget. At one pass every 120 seconds the request budget is at most
// 900 requests an hour, under a fifth of the 5,000 a token gets.
//
// The spacing fails closed. A pass whose stamp is there and can't be read,
// whose stamp can't be written before its first request, or that runs
// without the pass lock because the host's files can't be locked, makes no
// GitHub request that pass, and its checks items are unknown
// spacing-unavailable; its waits reads and its wakes for other items go
// ahead.
const (
	wakeForgeSpacing        = 120 * time.Second
	wakeForgePRLimit        = 10
	wakeForgeRequestBudget  = 30
	wakeRateFloorPercent    = 20
	wakeForgeRequestTimeout = 10 * time.Second
	// wakeRateResetHorizon bounds how far ahead a remembered reset may lie
	// and still hold the pass's reads. The forge's window is an hour; a reset
	// further off than this can't be a real one, and honoring it would stop
	// the pass reading for as long as it says.
	wakeRateResetHorizon = 2 * time.Hour
)

// The pass's seams, variables so a test can set the clock, the token, the
// workspace scope, the stamp write and the pass lock.
var (
	wakeNow             = time.Now
	wakeToken           = provision.GitHubToken
	wakeWriteForgeStamp = wake.WriteForgeStamp
	wakeTryPassLock     = filelock.TryFileLock
	wakeScopeFor        = func(g *removalpass.AnswerGate, root string) (*watch.WorkspaceScope, error) {
		l := g.Load(root)
		if l.Err != nil || l.Ws == nil {
			return nil, errors.New("the workspace configuration can't be read")
		}
		return scopeFromConfig(l.Ws), nil
	}
)

// forgeMode is what the pass decided about reading the forge, once, on its
// first checks item.
type forgeMode int

const (
	forgeUndecided forgeMode = iota
	// forgeSpaced is a pass inside the spacing window: every checks item is
	// not yet read, not met and not logged.
	forgeSpaced
	forgeReading
	// forgeUnavailable is a pass that can't keep the spacing: the stamp
	// can't be read or written, or the pass runs without its lock. It makes
	// no request, and every checks item it would read is unknown
	// spacing-unavailable.
	forgeUnavailable
)

// prAnswer is one pull request's read: its state, or the unknown word its
// failure gives.
type prAnswer struct {
	state  *github.PullCheckState
	reason string
}

type scopeLoad struct {
	scope *watch.WorkspaceScope
	err   error
}

// wakeChecks decides one pass's checks items.
type wakeChecks struct {
	// mu keeps one call at a time: the pass's deliveries run at once and
	// each one's hooks decide checks items from the cache, filling the
	// scopes map and the gate's configuration cache as they go.
	mu sync.Mutex

	home   string
	gate   *removalpass.AnswerGate
	out    io.Writer
	errOut io.Writer
	start  time.Time

	mode  forgeMode
	stamp wake.ForgeStamp
	// unlocked is a pass running without the host-wide pass lock, which
	// can't keep the spacing: another pass could read at the same time.
	unlocked bool

	client *github.APIClient
	// saidAPIURL is set once the pass has printed why it built no client.
	saidAPIURL bool

	cache map[string]prAnswer
	// heads are the review pull requests' heads, as readHead read them.
	heads map[string]headAnswer
	reads int
	// requests counts the GitHub requests the client made this pass; the
	// client asks before each one and is refused past
	// wakeForgeRequestBudget.
	requests int
	scopes   map[string]scopeLoad

	// rate is the latest usable rate-limit answer this pass, nil when none.
	rate       *github.RateLimit
	wroteStart bool
}

func newWakeChecks(home string, gate *removalpass.AnswerGate, out, errOut io.Writer) *wakeChecks {
	return &wakeChecks{
		home: home, gate: gate, out: out, errOut: errOut, start: wakeNow(),
		cache: map[string]prAnswer{}, heads: map[string]headAnswer{}, scopes: map[string]scopeLoad{},
	}
}

// evaluate decides a's checks items for root's session: an item whose pull
// request's named checks have finished is marked met, with its validated
// coordinates. It returns the unknown word of the first item in the wait's
// order that couldn't be decided, or "" when every one was decided (met or
// still running), when the wait has no checks item, or when the pass is
// inside the spacing window.
func (c *wakeChecks) evaluate(ctx context.Context, root string, a *wake.Answer) string {
	if c == nil {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c == nil || !hasChecksItem(a) {
		return ""
	}
	if c.mode == forgeUndecided {
		c.decide()
	}
	if c.mode == forgeSpaced {
		return ""
	}
	first := ""
	for i := range a.Items {
		if a.Items[i].Kind != "checks" {
			continue
		}
		if why := c.item(ctx, root, &a.Items[i], true); why != "" && first == "" {
			first = why
		}
	}
	return first
}

// applyCached decides a's checks items from what this pass already read,
// making no request and logging nothing: a pull request the pass didn't read,
// or couldn't, leaves its item not met.
func (c *wakeChecks) applyCached(root string, a *wake.Answer) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c == nil || c.mode != forgeReading {
		return
	}
	for i := range a.Items {
		if a.Items[i].Kind == "checks" {
			c.item(context.Background(), root, &a.Items[i], false)
		}
	}
}

func hasChecksItem(a *wake.Answer) bool {
	for _, it := range a.Items {
		if it.Kind == "checks" {
			return true
		}
	}
	return false
}

// decide reads the stamp and settles whether this pass reads the forge. The
// spacing fails closed: a pass without the pass lock, or whose stamp is there
// and can't be read, can't tell when the last read was, so it reads nothing.
// Only a stamp that doesn't exist yet reads as no stamp.
func (c *wakeChecks) decide() {
	if c.unlocked {
		c.unavailable("this host's files can't be locked, so passes can't be kept one at a time")
		return
	}
	s, err := wake.ReadForgeStamp(c.home)
	if err != nil {
		fmt.Fprintf(c.errOut, "niwa wake: %v\n", err)
		c.unavailable("the forge stamp can't be read")
		return
	}
	c.stamp = s
	c.mode = forgeReading
	if s.ReadStartedAt != nil {
		// A stamp up to one spacing in the future also holds the read: the
		// host's clock stepped back, and reading at once would let a clock
		// change shorten the spacing. A stamp further ahead than that is
		// read as stale, so a wildly wrong one can't stop reads for long.
		if d := c.start.Sub(*s.ReadStartedAt); d < wakeForgeSpacing && d > -wakeForgeSpacing {
			c.mode = forgeSpaced
			fmt.Fprintf(c.out, "niwa wake: checks items aren't read this pass: the last pass that read the forge started under %d seconds ago\n", int(wakeForgeSpacing/time.Second))
		}
	}
}

// unavailable turns the pass's forge reads off for the rest of the pass, and
// says why.
func (c *wakeChecks) unavailable(why string) {
	c.mode = forgeUnavailable
	fmt.Fprintf(c.out, "niwa wake: checks items aren't read this pass: %s, so the forge reads can't be spaced\n", why)
}

// item decides one checks item. network says whether a pull request the
// cache lacks may be read.
func (c *wakeChecks) item(ctx context.Context, root string, it *wake.Item, network bool) string {
	owner, repo, number, ok := github.ParsePullURL(it.Ref)
	if !ok {
		return clidoc.WakeUnknownRefInvalid
	}
	scope, err := c.scope(root)
	if err != nil {
		return clidoc.WakeUnknownConfigUnreadable
	}
	if !scope.Contains(owner, repo) {
		return clidoc.WakeUnknownRepoOutsideWorkspace
	}
	if len(it.Checks) == 0 {
		return clidoc.WakeUnknownCheckNotListed
	}
	if !github.ValidCheckNames(it.Checks) {
		return clidoc.WakeUnknownChecksInvalid
	}
	key := pullKey(owner, repo, number)
	ans, hit := c.cache[key]
	if !hit {
		if !network {
			return ""
		}
		if why := c.read(ctx, key, owner, repo, number); why != "" {
			return why
		}
		ans = c.cache[key]
	}
	if ans.state == nil {
		return ans.reason
	}
	switch ans.state.Evaluate(it.Checks) {
	case github.CheckFinished:
		it.Met = true
		it.Pull = wake.PullCoords{Owner: owner, Repo: repo, Number: number}
		return ""
	case github.CheckRunning:
		return ""
	}
	return clidoc.WakeUnknownCheckNotListed
}

// scope is root's workspace scope, computed once per pass.
func (c *wakeChecks) scope(root string) (*watch.WorkspaceScope, error) {
	if l, ok := c.scopes[root]; ok {
		return l.scope, l.err
	}
	s, err := wakeScopeFor(c.gate, root)
	if err == nil && s == nil {
		err = errors.New("no workspace scope")
	}
	c.scopes[root] = scopeLoad{scope: s, err: err}
	return s, err
}

// read reads one pull request into the cache. It returns an unknown word, and
// caches nothing, when the read isn't made: the rate limit is low, the pass
// has read its pull requests or made its requests, NIWA_GITHUB_API_URL fails
// the check, there is no token, or the time budget is spent. A read the
// request budget cuts off part way is cached read-limit, never as an answer.
// A pass that can't keep the spacing makes no request at all.
func (c *wakeChecks) read(ctx context.Context, key, owner, repo string, number int) string {
	return c.request(ctx, func(rctx context.Context) {
		st, err := c.client.ReadPullChecks(rctx, owner, repo, number)
		if err != nil {
			c.cache[key] = prAnswer{reason: checksFailureWord(err)}
			return
		}
		c.cache[key] = prAnswer{state: st}
	})
}

// request makes one pull request read under every bound the pass keeps on the
// forge, counting it against wakeForgePRLimit. It returns an unknown word,
// with do not run, when a bound refuses the read. What do itself finds,
// failures included, is do's to keep.
func (c *wakeChecks) request(ctx context.Context, do func(context.Context)) string {
	if c.mode == forgeUnavailable {
		return clidoc.WakeUnknownSpacingUnavailable
	}
	if c.rateLow() {
		return clidoc.WakeUnknownRateLimited
	}
	if c.reads >= wakeForgePRLimit || c.requests >= wakeForgeRequestBudget {
		return clidoc.WakeUnknownReadLimit
	}
	// The client is made before the stamp is written: an address the check
	// refuses leaves the pass having read nothing, so it holds back neither
	// this pass's other waits nor the next pass.
	if c.client == nil {
		client, err := githubclient.New(wakeToken)
		if err != nil {
			if !c.saidAPIURL {
				c.saidAPIURL = true
				fmt.Fprintf(c.errOut, "niwa wake: %v\n", err)
			}
			return clidoc.WakeUnknownAPIURLInvalid
		}
		client.ChecksTimeout = wakeForgeRequestTimeout
		client.OnRateLimit = func(rl github.RateLimit) { c.rate = &rl }
		client.BeforeChecksRequest = func() bool {
			if c.requests >= wakeForgeRequestBudget {
				return false
			}
			c.requests++
			return true
		}
		c.client = client
	}
	if c.client.Token == "" {
		return clidoc.WakeUnknownNoToken
	}
	left := c.gate.Remaining()
	if left <= 0 {
		return clidoc.WakeUnknownTimeout
	}
	if !c.wroteStart {
		// Written before the first request, so a pass that dies mid-read
		// still spaces the next one. A stamp that can't be written can't
		// space the next pass, so this one makes no request either.
		s := c.stamp
		start := c.start.UTC()
		s.ReadStartedAt = &start
		if err := wakeWriteForgeStamp(c.home, s); err != nil {
			fmt.Fprintf(c.errOut, "niwa wake: %v\n", err)
			c.unavailable("the forge stamp can't be written")
			return clidoc.WakeUnknownSpacingUnavailable
		}
		c.wroteStart = true
	}
	rctx, cancel := context.WithTimeout(ctx, left)
	began := removalpass.AnswerNow()
	do(rctx)
	cancel()
	c.gate.Spend(removalpass.AnswerNow().Sub(began))
	c.reads++
	return ""
}

// headAnswer is one review's pull request as the pass read it: closed when
// it is merged or closed, otherwise its head commit, or the unknown word of
// the read that failed.
type headAnswer struct {
	closed bool
	sha    string
	reason string
}

// readHead reads the state and head of rec's pull request for the review's wake,
// and keeps the answer, a failure included, for cachedHead. It asks GitHub
// only when the pass hasn't read that pull request for a checks item already,
// and under the same bounds. It reports false, keeping nothing, on a pass
// inside the spacing window: the review then waits for a pass that reads.
func (c *wakeChecks) readHead(ctx context.Context, root string, rec watch.StagedRecord) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.mode == forgeUndecided {
		c.decide()
	}
	if c.mode == forgeSpaced {
		return false
	}
	key := pullKey(rec.Owner, rec.Repo, rec.Number)
	if _, ok := c.heads[key]; !ok {
		c.heads[key] = c.head(ctx, root, key, rec)
	}
	return true
}

func (c *wakeChecks) head(ctx context.Context, root, key string, rec watch.StagedRecord) headAnswer {
	scope, err := c.scope(root)
	if err != nil {
		return headAnswer{reason: clidoc.WakeUnknownConfigUnreadable}
	}
	if !scope.Contains(rec.Owner, rec.Repo) {
		return headAnswer{reason: clidoc.WakeUnknownRepoOutsideWorkspace}
	}
	if ans, ok := c.cache[key]; ok {
		if ans.state == nil {
			return headAnswer{reason: ans.reason}
		}
		return headAnswer{closed: ans.state.Closed, sha: ans.state.HeadSHA}
	}
	var got headAnswer
	if why := c.request(ctx, func(rctx context.Context) {
		head, err := c.client.ReadPullHead(rctx, rec.Owner, rec.Repo, rec.Number)
		if err != nil {
			got.reason = checksFailureWord(err)
			return
		}
		got.closed, got.sha = head.Closed, head.SHA
	}); why != "" {
		return headAnswer{reason: why}
	}
	return got
}

// cachedHead is what readHead found for rec's pull request this pass, making
// no request: closed, its head commit, or why neither is known.
func (c *wakeChecks) cachedHead(rec watch.StagedRecord) headAnswer {
	if c == nil {
		return headAnswer{reason: clidoc.WakeUnknownReadLimit}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if h, ok := c.heads[pullKey(rec.Owner, rec.Repo, rec.Number)]; ok {
		return h
	}
	return headAnswer{reason: clidoc.WakeUnknownReadLimit}
}

// pullKey is one pull request's key in the pass's caches.
func pullKey(owner, repo string, number int) string {
	return strings.ToLower(owner+"/"+repo) + "#" + strconv.Itoa(number)
}

// rateLow reports whether the last known rate-limit answer, this pass's or
// else the stamp's, left under wakeRateFloorPercent of the limit and its
// reset hasn't passed.
func (c *wakeChecks) rateLow() bool {
	rem, lim, reset := c.stamp.RateRemaining, c.stamp.RateLimit, c.stamp.RateReset
	if c.rate != nil {
		r := c.rate.Reset
		rem, lim, reset = c.rate.Remaining, c.rate.Limit, &r
	}
	if lim <= 0 || reset == nil {
		return false
	}
	now := wakeNow()
	if !now.Before(*reset) || reset.Sub(now) > wakeRateResetHorizon {
		return false
	}
	return rem*100 < lim*wakeRateFloorPercent
}

// finish writes the stamp once the pass is done: the start it wrote before
// its first read, and the latest rate-limit answer. A pass that made no read
// and heard no rate leaves the stamp as it was.
func (c *wakeChecks) finish() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c == nil || (!c.wroteStart && c.rate == nil) {
		return
	}
	s := c.stamp
	if c.wroteStart {
		start := c.start.UTC()
		s.ReadStartedAt = &start
	}
	if c.rate != nil {
		reset := c.rate.Reset.UTC()
		s.RateRemaining, s.RateLimit, s.RateReset = c.rate.Remaining, c.rate.Limit, &reset
	}
	if err := wakeWriteForgeStamp(c.home, s); err != nil {
		fmt.Fprintf(c.errOut, "niwa wake: %v\n", err)
	}
}

// checksFailureWord is the unknown word of a failed checks read.
func checksFailureWord(err error) string {
	var ce *github.ChecksError
	if !errors.As(err, &ce) {
		return clidoc.WakeUnknownResponseUnreadable
	}
	switch ce.Kind {
	case github.ChecksForbidden:
		return clidoc.WakeUnknownForbidden
	case github.ChecksRateLimited:
		return clidoc.WakeUnknownRateLimited
	case github.ChecksNotFound:
		return clidoc.WakeUnknownNotFound
	case github.ChecksServerError:
		return clidoc.WakeUnknownServerError
	case github.ChecksTimeout:
		return clidoc.WakeUnknownTimeout
	case github.ChecksBudgetSpent:
		return clidoc.WakeUnknownReadLimit
	}
	return clidoc.WakeUnknownResponseUnreadable
}
