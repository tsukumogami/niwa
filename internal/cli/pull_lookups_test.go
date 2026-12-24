package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// refusing answers every request with status, the headers given in pairs and a
// message.
func refusing(status int, message string, headers ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		for i := 0; i+1 < len(headers); i += 2 {
			w.Header().Set(headers[i], headers[i+1])
		}
		w.WriteHeader(status)
		_, _ = fmt.Fprintf(w, `{"message": %q}`, message)
	}
}

func setVerdictLimit(t *testing.T, n int) {
	t.Helper()
	prev := verdictRequestLimit
	verdictRequestLimit = n
	t.Cleanup(func() { verdictRequestLimit = prev })
}

func testToken() string { return "test-token" }

// A rate limit and refused credentials stop the run at the first answer,
// however GitHub words them, and nothing is let go on it.
func TestPullLookups_ARefusalOfEverythingStopsTheRun(t *testing.T) {
	for _, tc := range []struct {
		name   string
		answer http.HandlerFunc
		reason string
	}{
		{"429", refusing(429, "slow down"), clidoc.LookupStopRateLimit},
		{"403 with only Retry-After", refusing(403, "Forbidden", "X-RateLimit-Remaining", "4000", "Retry-After", "60"), clidoc.LookupStopRateLimit},
		{"403 with only the message", refusing(403, "You have exceeded a secondary rate limit.", "X-RateLimit-Remaining", "4000"), clidoc.LookupStopRateLimit},
		{"401", refusing(401, "Bad credentials"), clidoc.LookupStopCredentials},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newForgeFixture(t)
			f.addInstance(t, "test-ws-a", "repo0", "feat-x")
			f.addInstance(t, "test-ws-b", "repo1", "feat-x")
			gh := newFakeGitHub(t, tc.answer)

			res := f.judge(t)
			if got := gh.asked(); len(got) != 1 {
				t.Errorf("sent %d requests, want 1: %q", len(got), got)
			}
			if res.LookupStop == nil || res.LookupStop.Reason != tc.reason {
				t.Fatalf("stop = %+v, want reason %s", res.LookupStop, tc.reason)
			}
			// The pass takes the instances in random order.
			if got, want := slices.Sorted(slices.Values(res.LookupStop.NotChecked)), []string{"test-ws-a", "test-ws-b"}; !slices.Equal(got, want) {
				t.Errorf("not checked = %q, want %q", got, want)
			}
			keptUnchecked(t, res, "test-ws-a")
			keptUnchecked(t, res, "test-ws-b")
		})
	}
}

// A refusal about one repository, a 404 and a 403 that can't be placed keep
// that repository's instance and leave the others' lookups alone.
func TestPullLookups_ARefusalOfOneRepositoryLetsTheRunGoOn(t *testing.T) {
	for _, tc := range []struct {
		name   string
		answer http.HandlerFunc
	}{
		{"404", refusing(404, "Not Found")},
		{"no access to the repository", refusing(403, "Resource not accessible by personal access token", "X-RateLimit-Remaining", "4000")},
		{"403 that can't be placed", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(403) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newForgeFixture(t)
			f.addInstance(t, "test-ws-a", "repo0", "feat-x")
			f.addInstance(t, "test-ws-b", "repo1", "feat-x")
			gh := newFakeGitHub(t, func(w http.ResponseWriter, r *http.Request) {
				if strings.HasPrefix(r.URL.Path, "/repos/acme/repo0") {
					tc.answer(w, r)
					return
				}
				noPullRequests(w, r)
			})

			res := f.judge(t)
			keptUnchecked(t, res, "test-ws-a")
			if u := verdictByName(t, res.Verdicts, "test-ws-b"); u.Verdict.Kind != removal.Reap {
				t.Errorf("test-ws-b was kept: %s", describeItems(u.Verdict.Checks))
			}
			if res.LookupStop != nil {
				t.Errorf("the run stopped: %+v", res.LookupStop)
			}
			if n := gh.askedFor("/repos/acme/repo1/pulls acme:feat-x"); n != 1 {
				t.Errorf("the other repository was asked %d times, want once: %q", n, gh.asked())
			}
		})
	}
}

// At the limit the run stops asking and names what it left, in both forms.
func TestPullLookups_TheLimitNamesTheInstancesNotChecked(t *testing.T) {
	setVerdictLimit(t, 3)
	f := newForgeFixture(t)
	names := []string{"test-ws-a", "test-ws-b", "test-ws-c"}
	for i, n := range names {
		f.addInstance(t, n, fmt.Sprintf("repo%d", i), "feat-x")
	}
	gh := newFakeGitHub(t, noPullRequests)

	text, _, err := runReapCommand(t, f.root, "--verdict-only")
	if err != nil {
		t.Fatal(err)
	}
	if got := gh.asked(); len(got) != 3 {
		t.Errorf("sent %d requests, want the limit of 3: %q", len(got), got)
	}
	// The pass takes the instances in random order, so which two it leaves
	// varies; the output has to name the two it kept.
	verdicts, tail, _ := strings.Cut(text, "the limit of 3 requests to GitHub was reached")
	_, tail, _ = strings.Cut(tail, "\n")
	left := strings.Fields(tail)
	if len(left) != 2 {
		t.Fatalf("the output doesn't end with the two instances left:\n%s", text)
	}
	for _, n := range left {
		if !strings.Contains(verdicts, n+": keep\n") {
			t.Errorf("%s is named as not looked up but wasn't kept:\n%s", n, text)
		}
	}

	out, _, err := runReapCommand(t, f.root, "--verdict-only", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var doc verdictsDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	var kept []string
	for _, u := range doc.Units {
		if u.Verdict == "keep" {
			kept = append(kept, u.Instance)
		}
	}
	if s := doc.LookupsStopped; s == nil || s.Reason != clidoc.LookupStopLimit || len(kept) != 2 || !slices.Equal(s.NotChecked, kept) {
		t.Errorf("lookups_stopped = %+v, want reason limit and the two units kept, %q", s, kept)
	}
	res := f.judge(t)
	if res.LookupStop == nil || len(res.LookupStop.NotChecked) != 2 {
		t.Fatalf("stop = %+v, want two instances not checked", res.LookupStop)
	}
	for _, n := range res.LookupStop.NotChecked {
		keptUnchecked(t, res, n)
	}

	// A run that asked all it had to says nothing about it.
	setVerdictLimit(t, 6)
	if text, _, err = runReapCommand(t, f.root, "--verdict-only"); err != nil || strings.Contains(text, "stopped asking") {
		t.Errorf("a run at its limit with nothing left says it stopped (%v):\n%s", err, text)
	}
	if out, _, err = runReapCommand(t, f.root, "--verdict-only", "--json"); err != nil || strings.Contains(out, "lookups_stopped") {
		t.Errorf("a run at its limit with nothing left has lookups_stopped (%v):\n%s", err, out)
	}
}

// Every request counts toward the shipped limit, refusals for one repository
// included, and the help names the same number.
func TestPullLookups_TheShippedLimit(t *testing.T) {
	gh := newFakeGitHub(t, refusing(404, "Not Found"))
	l := newPullLookups(verdictRequestLimit)
	for i := 0; i < 400; i++ {
		if _, err := l.forge("ws-a", testToken).HeadPR(context.Background(), "acme", fmt.Sprintf("repo%d", i), "feat-x"); err == nil {
			t.Fatal("a refused lookup gave an answer")
		}
	}
	if got := len(gh.asked()); got != 300 {
		t.Errorf("sent %d requests, want 300", got)
	}
	if want := fmt.Sprintf("at most %d requests", verdictRequestLimit); !strings.Contains(reapCmd.Long, want) {
		t.Errorf("reap's help doesn't say %q", want)
	}
}

// Without a login GitHub's own limit of 60 an hour comes long before niwa's.
func TestPullLookups_WithoutALoginGitHubsLimitStopsTheRun(t *testing.T) {
	var n atomic.Int32
	gh := newFakeGitHub(t, func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) > 60 {
			refusing(403, "API rate limit exceeded for 192.0.2.1.", "X-RateLimit-Limit", "60", "X-RateLimit-Remaining", "0")(w, r)
			return
		}
		noPullRequests(w, r)
	})
	l := newPullLookups(verdictRequestLimit)
	answered := 0
	for i := 0; i < 100; i++ {
		_, err := l.forge("ws-a", func() string { return "" }).HeadPR(context.Background(), "acme", "widget", fmt.Sprintf("feat-%d", i))
		switch {
		case err == nil:
			answered++
		case !errors.Is(err, workspace.ErrForgeStopped):
			t.Fatalf("branch %d: %v, want the stop", i, err)
		}
	}
	// One of the 60 is the fork question.
	if got := len(gh.asked()); got != 61 || answered != 59 {
		t.Errorf("sent %d requests and answered %d branches, want 61 and 59", got, answered)
	}
	if s := l.stop(); s == nil || s.Reason != clidoc.LookupStopRateLimit {
		t.Errorf("stop = %+v, want the rate limit", s)
	}
	gh.mu.Lock()
	defer gh.mu.Unlock()
	for _, a := range gh.auth {
		if a != "" {
			t.Fatal("a request without a login carried an Authorization header")
		}
	}
}

// Everyone who waits on a question in flight gets the error it ends with, and
// one whose own time runs out stops waiting.
func TestPullLookups_AFailureInFlightReachesEveryoneWaiting(t *testing.T) {
	for _, tc := range []struct {
		name   string
		answer http.HandlerFunc
		stops  bool
	}{
		{"server error", refusing(502, "bad gateway"), false},
		{"rate limit", rateLimited, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			arrived, release := make(chan struct{}), make(chan struct{})
			var once, open sync.Once
			t.Cleanup(func() { open.Do(func() { close(release) }) })
			gh := newFakeGitHub(t, func(w http.ResponseWriter, r *http.Request) {
				once.Do(func() { close(arrived) })
				<-release
				tc.answer(w, r)
			})
			l := newPullLookups(verdictRequestLimit)
			const waiters = 8
			errs := make([]error, waiters+1)
			var wg sync.WaitGroup
			ask := func(i int) {
				wg.Go(func() {
					_, errs[i] = l.forge(fmt.Sprintf("ws-%d", i), testToken).HeadPR(context.Background(), "acme", "widget", "feat-x")
				})
			}
			ask(0)
			<-arrived
			for i := 1; i <= waiters; i++ {
				ask(i)
			}
			// GitHub hasn't answered, so this one can only be waiting. The
			// name's case differs, which is the same repository.
			ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
			defer cancel()
			if _, err := l.forge("ws-late", testToken).HeadPR(ctx, "Acme", "Widget", "feat-x"); !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("a waiter past its own time got %v", err)
			}
			open.Do(func() { close(release) })
			wg.Wait()

			for i, err := range errs {
				if err == nil || errors.Is(err, workspace.ErrForgeStopped) != tc.stops {
					t.Errorf("caller %d got %v; want an error that is the stop: %t", i, err, tc.stops)
				}
			}
			if got := gh.asked(); len(got) != 1 {
				t.Errorf("sent %d requests, want 1: %q", len(got), got)
			}
			if s := l.stop(); tc.stops && (s == nil || len(s.NotChecked) != waiters+1) {
				t.Errorf("stop = %+v, want all %d units named", s, waiters+1)
			}
		})
	}
}

// Units judged at once share one run's limit and stop without sending more.
func TestPullLookups_ConcurrentUnitsShareTheLimit(t *testing.T) {
	gh := newFakeGitHub(t, noPullRequests)
	l := newPullLookups(20)
	var wg sync.WaitGroup
	for u := 0; u < 8; u++ {
		wg.Go(func() {
			fg := l.forge(fmt.Sprintf("ws-%d", u), testToken)
			for b := 0; b < 10; b++ {
				_, _ = fg.HeadPR(context.Background(), "acme", "widget", fmt.Sprintf("feat-%d-%d", u, b))
			}
		})
	}
	wg.Wait()
	if got := len(gh.asked()); got != 20 {
		t.Errorf("sent %d requests, want exactly 20", got)
	}
}

// A lookup whose caller has no time left was never asked, so it isn't stored.
func TestPullLookups_AnUnaskedQuestionIsNotStored(t *testing.T) {
	gh := newFakeGitHub(t, noPullRequests)
	l := newPullLookups(verdictRequestLimit)
	done, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := l.forge("ws-a", testToken).HeadPR(done, "acme", "widget", "feat-x"); !errors.Is(err, context.Canceled) {
		t.Fatalf("a caller with no time left got %v", err)
	}
	if _, err := l.forge("ws-b", testToken).HeadPR(context.Background(), "acme", "widget", "feat-x"); err != nil {
		t.Fatalf("the next caller got %v", err)
	}
	if got := gh.asked(); len(got) != 2 {
		t.Errorf("sent %q, want the fork question and the list", got)
	}
}

// A unit whose time runs out while it resolves the login sends nothing, so the
// next unit asks for itself.
func TestPullLookups_TimeSpentBeforeSendingIsNotStored(t *testing.T) {
	gh := newFakeGitHub(t, noPullRequests)
	l := newPullLookups(verdictRequestLimit)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	spent := func() string { cancel(); return testToken() }
	if _, err := l.forge("ws-a", spent).HeadPR(ctx, "acme", "widget", "feat-x"); !errors.Is(err, context.Canceled) {
		t.Fatalf("a unit out of time got %v", err)
	}
	if got := gh.asked(); len(got) != 0 {
		t.Fatalf("a unit out of time sent %q", got)
	}
	if _, err := l.forge("ws-b", testToken).HeadPR(context.Background(), "acme", "widget", "feat-x"); err != nil {
		t.Errorf("the next unit got %v", err)
	}
}

// A unit that runs out of time waiting on another's fork question never asked
// about its own branch, so the next unit can.
func TestPullLookups_TimeSpentWaitingIsNotStored(t *testing.T) {
	arrived, release := make(chan struct{}), make(chan struct{})
	var once, open sync.Once
	t.Cleanup(func() { open.Do(func() { close(release) }) })
	newFakeGitHub(t, func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(arrived) })
		<-release
		noPullRequests(w, r)
	})
	l := newPullLookups(verdictRequestLimit)
	var wg sync.WaitGroup
	wg.Go(func() {
		_, _ = l.forge("ws-a", testToken).HeadPR(context.Background(), "acme", "widget", "feat-x")
	})
	<-arrived
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := l.forge("ws-b", testToken).HeadPR(ctx, "acme", "widget", "feat-y"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a waiter past its own time got %v", err)
	}
	open.Do(func() { close(release) })
	wg.Wait()
	if _, err := l.forge("ws-c", testToken).HeadPR(context.Background(), "acme", "widget", "feat-y"); err != nil {
		t.Errorf("the next unit got %v", err)
	}
}

// The look before a removal asks GitHub again, whatever a run found: the
// branch a run let go has merged since, and destroy must see that.
func TestPullLookups_TheLastLookBeforeARemovalAsksAgain(t *testing.T) {
	f := newForgeFixture(t)
	f.addInstance(t, "test-ws-a", "widget", "feat-x")
	var merged, limited atomic.Bool
	gh := newFakeGitHub(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case limited.Load():
			rateLimited(w, r)
		case merged.Load() && strings.HasSuffix(r.URL.Path, "/pulls"):
			_, _ = io.WriteString(w, `[{"number": 7, "state": "closed", "merged_at": "2026-12-01T00:00:00Z", "head": {"ref": "feat-x", "sha": "`+proofHead+`"}}]`)
		default:
			noPullRequests(w, r)
		}
	})
	if u := verdictByName(t, f.judge(t).Verdicts, "test-ws-a"); u.Verdict.Kind != removal.Reap {
		t.Fatalf("the run kept the instance: %s", describeItems(u.Verdict.Checks))
	}
	inst := filepath.Join(f.root, "test-ws-a")
	// look is the scan destroy and reset make under the instance's lock, and
	// returns what it says would be lost.
	look := func() string {
		env := newRemovalEnv(f.root, userHomeDir(), os.Getenv("PATH"))
		defer env.Close()
		worktrees := newDestroyWorktrees(context.Background(), f.root, inst, false)
		defer worktrees.close()
		res := runDestroyScan(context.Background(), env, f.root, inst, worktrees, release.Set{}, false)
		if res.err != nil {
			t.Fatal(res.err)
		}
		return strings.Join(res.scan.LossLines(), "\n")
	}
	const question = "/repos/acme/widget/pulls acme:feat-x"
	if lost := look(); lost != "" {
		t.Fatalf("a branch with no pull request is listed as a loss: %s", lost)
	}
	if n := gh.askedFor(question); n != 2 {
		t.Errorf("GitHub was asked %d times by a run and a last look, want 2", n)
	}
	merged.Store(true)
	if lost := look(); !strings.Contains(lost, "feat-x") || !strings.Contains(lost, "merged") {
		t.Errorf("the last look answered from before the branch merged: %q", lost)
	}
	// A refusal at the last look is no answer either.
	merged.Store(false)
	limited.Store(true)
	if lost := look(); !strings.Contains(lost, "feat-x") || !strings.Contains(lost, "status 403") {
		t.Errorf("a refused last look doesn't hold the branch: %q", lost)
	}
}
