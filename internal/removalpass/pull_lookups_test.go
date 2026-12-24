package removalpass

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// fakeGitHub records every request it gets and answers through answer.
type fakeGitHub struct {
	mu       sync.Mutex
	requests []string
	auth     []string
}

func newFakeGitHub(t *testing.T, answer http.HandlerFunc) *fakeGitHub {
	t.Helper()
	g := &fakeGitHub{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		g.requests = append(g.requests, r.URL.Path+" "+r.URL.Query().Get("head"))
		g.auth = append(g.auth, r.Header.Get("Authorization"))
		g.mu.Unlock()
		answer(w, r)
	}))
	t.Cleanup(srv.Close)
	prev := RemovalAPIURL
	RemovalAPIURL = func() string { return srv.URL }
	t.Cleanup(func() { RemovalAPIURL = prev })
	return g
}

func (g *fakeGitHub) asked() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.requests...)
}

// noPullRequests answers as GitHub does for a repository that is no fork and
// has no pull request from any branch, so every pushed branch is safe.
func noPullRequests(w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(r.URL.Path, "/pulls") {
		_, _ = io.WriteString(w, `[]`)
		return
	}
	_, _ = io.WriteString(w, `{"fork": false}`)
}

// rateLimited answers as GitHub does past the primary rate limit.
func rateLimited(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("X-RateLimit-Limit", "5000")
	w.Header().Set("X-RateLimit-Remaining", "0")
	w.WriteHeader(http.StatusForbidden)
	_, _ = io.WriteString(w, `{"message": "API rate limit exceeded for user ID 1."}`)
}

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

func testToken() string { return "test-token" }

// Every request counts toward the shipped limit, refusals for one repository
// included.
func TestPullLookups_TheShippedLimit(t *testing.T) {
	gh := newFakeGitHub(t, refusing(404, "Not Found"))
	l := newPullLookups(VerdictRequestLimit)
	for i := 0; i < 400; i++ {
		if _, err := l.forge("ws-a", testToken).HeadPR(context.Background(), "acme", fmt.Sprintf("repo%d", i), "feat-x"); err == nil {
			t.Fatal("a refused lookup gave an answer")
		}
	}
	if got := len(gh.asked()); got != 300 {
		t.Errorf("sent %d requests, want 300", got)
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
	l := newPullLookups(VerdictRequestLimit)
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
			l := newPullLookups(VerdictRequestLimit)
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
	l := newPullLookups(VerdictRequestLimit)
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
	l := newPullLookups(VerdictRequestLimit)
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
	l := newPullLookups(VerdictRequestLimit)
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
