package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// The checks read against a fake forge. Every request goes to an httptest
// server through NIWA_GITHUB_API_URL, with a fixed fake token.

const checksHead = "0123456789abcdef0123456789abcdef01234567"

// checksFake is a fake forge for one pull request, acme/app#7. Each field is
// what a path answers; a nil handler answers 404. It records every path it
// was asked, query included.
type checksFake struct {
	mu       sync.Mutex
	paths    []string
	pull     http.HandlerFunc
	runs     http.HandlerFunc
	status   http.HandlerFunc
	actions  http.HandlerFunc
	jobs     http.HandlerFunc
	srv      *httptest.Server
	rateSeen []RateLimit
}

func newChecksFake(t *testing.T) *checksFake {
	t.Helper()
	f := &checksFake{
		pull:   jsonAnswer(`{"state":"open","head":{"sha":"` + checksHead + `"}}`),
		runs:   jsonAnswer(`{"total_count":0,"check_runs":[]}`),
		status: jsonAnswer(`{"state":"pending","statuses":[]}`),
	}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.paths = append(f.paths, r.URL.RequestURI())
		f.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer gho_fake_wake_checks" {
			http.Error(w, `{"message":"no token"}`, http.StatusUnauthorized)
			return
		}
		var h http.HandlerFunc
		p := r.URL.Path
		switch {
		case p == "/repos/acme/app/pulls/7":
			h = f.pull
		case p == "/repos/acme/app/commits/"+checksHead+"/check-runs":
			h = f.runs
		case p == "/repos/acme/app/commits/"+checksHead+"/status":
			h = f.status
		case p == "/repos/acme/app/actions/runs":
			h = f.actions
		case strings.HasPrefix(p, "/repos/acme/app/actions/runs/") && strings.HasSuffix(p, "/jobs"):
			h = f.jobs
		}
		if h == nil {
			http.NotFound(w, r)
			return
		}
		h(w, r)
	}))
	t.Cleanup(f.srv.Close)
	t.Setenv("NIWA_GITHUB_API_URL", f.srv.URL)
	return f
}

func (f *checksFake) client() *APIClient {
	c := NewAPIClient("gho_fake_wake_checks")
	c.OnRateLimit = func(rl RateLimit) { f.rateSeen = append(f.rateSeen, rl) }
	return c
}

func (f *checksFake) asked(prefix string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, p := range f.paths {
		if strings.HasPrefix(p, prefix) {
			n++
		}
	}
	return n
}

func jsonAnswer(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}
}

func statusAnswer(code int, body string, headers ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		for i := 0; i+1 < len(headers); i += 2 {
			w.Header().Set(headers[i], headers[i+1])
		}
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	}
}

// runsOf is a check-runs page holding name:status pairs.
func runsOf(pairs ...string) http.HandlerFunc {
	runs := []map[string]string{}
	for i := 0; i+1 < len(pairs); i += 2 {
		runs = append(runs, map[string]string{"name": pairs[i], "status": pairs[i+1], "conclusion": "failure"})
	}
	data, _ := json.Marshal(map[string]any{"total_count": len(runs), "check_runs": runs})
	return jsonAnswer(string(data))
}

func (f *checksFake) evaluate(t *testing.T, names ...string) CheckOutcome {
	t.Helper()
	got, err := f.client().PullChecks(context.Background(), "acme", "app", 7, names)
	if err != nil {
		t.Fatalf("PullChecks: %v", err)
	}
	return got
}

func (f *checksFake) failure(t *testing.T) ChecksFailure {
	t.Helper()
	_, err := f.client().PullChecks(context.Background(), "acme", "app", 7, []string{"build"})
	var ce *ChecksError
	if !errors.As(err, &ce) {
		t.Fatalf("PullChecks error = %v, want a *ChecksError", err)
	}
	return ce.Kind
}

// Every named check completed, one with a failing conclusion, is finished.
func TestPullChecksEveryNamedCheckComplete(t *testing.T) {
	f := newChecksFake(t)
	f.runs = runsOf("build", "completed", "lint", "completed", "other", "in_progress")
	if got := f.evaluate(t, "build", "lint"); got != CheckFinished {
		t.Fatalf("outcome = %v, want finished", got)
	}
	if f.asked("/repos/acme/app/commits/"+checksHead+"/check-runs?filter=latest&per_page=100&page=1") != 1 {
		t.Errorf("paths = %v, want the latest check runs read", f.paths)
	}
}

func TestPullChecksOneStillRunning(t *testing.T) {
	f := newChecksFake(t)
	f.runs = runsOf("build", "completed", "lint", "in_progress")
	if got := f.evaluate(t, "build", "lint"); got != CheckRunning {
		t.Fatalf("outcome = %v, want running", got)
	}
}

// A check only the combined status names is complete once its state isn't
// pending.
func TestPullChecksNamedByTheCombinedStatus(t *testing.T) {
	for state, want := range map[string]CheckOutcome{"success": CheckFinished, "failure": CheckFinished, "error": CheckFinished, "pending": CheckRunning} {
		t.Run(state, func(t *testing.T) {
			f := newChecksFake(t)
			f.status = jsonAnswer(`{"state":"` + state + `","statuses":[{"context":"ci/legacy","state":"` + state + `"}]}`)
			if got := f.evaluate(t, "ci/legacy"); got != want {
				t.Fatalf("outcome = %v, want %v", got, want)
			}
		})
	}
}

// A merged or closed pull request has finished whatever its checks, and no
// check is read.
func TestPullChecksClosedPullRequest(t *testing.T) {
	for _, body := range []string{`{"state":"closed","merged":true,"head":{"sha":"` + checksHead + `"}}`, `{"state":"closed","merged":false}`} {
		f := newChecksFake(t)
		f.pull = jsonAnswer(body)
		if got := f.evaluate(t, "build"); got != CheckFinished {
			t.Fatalf("%s: outcome = %v, want finished", body, got)
		}
		if n := f.asked("/repos/acme/app/commits/"); n != 0 {
			t.Errorf("%s: %d check reads for a closed pull request", body, n)
		}
	}
}

func TestPullChecksNameNoSourceLists(t *testing.T) {
	f := newChecksFake(t)
	f.runs = runsOf("lint", "completed")
	f.status = jsonAnswer(`{"state":"success","statuses":[{"context":"ci/x","state":"success"}]}`)
	if got := f.evaluate(t, "build"); got != CheckUnlisted {
		t.Fatalf("outcome = %v, want unlisted", got)
	}
	// Names match exactly: case and a prefix don't count.
	f.runs = runsOf("Build", "completed", "build (ubuntu)", "completed")
	if got := f.evaluate(t, "build"); got != CheckUnlisted {
		t.Fatalf("outcome for near names = %v, want unlisted", got)
	}
	if got := f.evaluate(t); got != CheckUnlisted {
		t.Fatalf("outcome for no names = %v, want unlisted", got)
	}
}

// forbiddenNotAccessible is the 403 a token that can't read check runs gets.
var forbiddenNotAccessible = statusAnswer(http.StatusForbidden, `{"message":"Resource not accessible by integration"}`)

func actionsRuns(statuses ...string) http.HandlerFunc {
	runs := []map[string]any{}
	for i, s := range statuses {
		runs = append(runs, map[string]any{"id": i + 1, "status": s})
	}
	data, _ := json.Marshal(map[string]any{"total_count": len(runs), "workflow_runs": runs})
	return jsonAnswer(string(data))
}

func jobsOf(pairs ...string) http.HandlerFunc {
	jobs := []map[string]string{}
	for i := 0; i+1 < len(pairs); i += 2 {
		jobs = append(jobs, map[string]string{"name": pairs[i], "status": pairs[i+1]})
	}
	data, _ := json.Marshal(map[string]any{"total_count": len(jobs), "jobs": jobs})
	return jsonAnswer(string(data))
}

// The 403 fallback reads the Actions runs at the head and their jobs.
func TestPullChecksFallback(t *testing.T) {
	t.Run("job finished", func(t *testing.T) {
		f := newChecksFake(t)
		f.runs, f.actions, f.jobs = forbiddenNotAccessible, actionsRuns("completed"), jobsOf("build", "completed")
		if got := f.evaluate(t, "build"); got != CheckFinished {
			t.Fatalf("outcome = %v, want finished", got)
		}
		if f.asked("/repos/acme/app/actions/runs?head_sha="+checksHead) != 1 || f.asked("/repos/acme/app/actions/runs/1/jobs?filter=latest") != 1 {
			t.Errorf("paths = %v", f.paths)
		}
		if f.asked("/repos/acme/app/commits/"+checksHead+"/status") != 1 {
			t.Errorf("the combined status wasn't read on the fallback: %v", f.paths)
		}
	})
	t.Run("job in an in-progress run", func(t *testing.T) {
		f := newChecksFake(t)
		f.runs, f.actions, f.jobs = forbiddenNotAccessible, actionsRuns("in_progress"), jobsOf("build", "in_progress")
		if got := f.evaluate(t, "build"); got != CheckRunning {
			t.Fatalf("outcome = %v, want running", got)
		}
	})
	t.Run("absent while a run is in progress", func(t *testing.T) {
		f := newChecksFake(t)
		f.runs, f.actions, f.jobs = forbiddenNotAccessible, actionsRuns("queued"), jobsOf()
		if got := f.evaluate(t, "build"); got != CheckRunning {
			t.Fatalf("outcome = %v, want running", got)
		}
	})
	t.Run("absent with every run completed", func(t *testing.T) {
		f := newChecksFake(t)
		f.runs, f.actions, f.jobs = forbiddenNotAccessible, actionsRuns("completed"), jobsOf("lint", "completed")
		if got := f.evaluate(t, "build"); got != CheckUnlisted {
			t.Fatalf("outcome = %v, want unlisted", got)
		}
	})
	t.Run("jobs of at most ten runs", func(t *testing.T) {
		f := newChecksFake(t)
		var st []string
		for i := 0; i < 15; i++ {
			st = append(st, "completed")
		}
		f.runs, f.actions, f.jobs = forbiddenNotAccessible, actionsRuns(st...), jobsOf("build", "completed")
		f.evaluate(t, "build")
		if n := f.asked("/repos/acme/app/actions/runs/"); n != maxFallbackRuns {
			t.Errorf("%d jobs reads, want %d", n, maxFallbackRuns)
		}
	})
}

// AllChecks asks about every check at the head: finished once at least one is
// listed and none is unfinished, whatever the conclusions.
func TestPullChecksAllChecks(t *testing.T) {
	status := func(state string) http.HandlerFunc {
		return jsonAnswer(`{"state":"` + state + `","statuses":[{"context":"ci/legacy","state":"` + state + `"}]}`)
	}
	for _, tc := range []struct {
		name string
		set  func(f *checksFake)
		want CheckOutcome
	}{
		{"every run completed, conclusions failing", func(f *checksFake) {
			f.runs = runsOf("build", "completed", "lint", "completed")
		}, CheckFinished},
		{"one in progress", func(f *checksFake) {
			f.runs = runsOf("build", "completed", "lint", "in_progress")
		}, CheckRunning},
		{"one queued", func(f *checksFake) {
			f.runs = runsOf("build", "queued")
		}, CheckRunning},
		{"a completed run and a later unfinished one of the same name", func(f *checksFake) {
			f.runs = runsOf("build", "completed", "build", "in_progress")
		}, CheckRunning},
		{"an unfinished run and a later completed one of the same name", func(f *checksFake) {
			f.runs = runsOf("build", "in_progress", "build", "completed")
		}, CheckRunning},
		{"runs completed, a status pending", func(f *checksFake) {
			f.runs, f.status = runsOf("build", "completed"), status("pending")
		}, CheckRunning},
		{"only a failed status", func(f *checksFake) { f.status = status("failure") }, CheckFinished},
		{"nothing listed", func(f *checksFake) {}, CheckUnlisted},
		{"merged with a check running", func(f *checksFake) {
			f.pull = jsonAnswer(`{"state":"closed","merged":true}`)
			f.runs = runsOf("build", "in_progress")
		}, CheckFinished},
		{"unfinished on page 2", func(f *checksFake) {
			f.runs = func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("page") != "1" {
					runsOf("last", "queued")(w, r)
					return
				}
				var pairs []string
				for i := 0; i < 100; i++ {
					pairs = append(pairs, fmt.Sprintf("job-%d", i), "completed")
				}
				runsOf(pairs...)(w, r)
			}
		}, CheckRunning},
		{"fallback, all completed", func(f *checksFake) {
			f.runs, f.actions, f.jobs = forbiddenNotAccessible, actionsRuns("completed"), jobsOf("build", "completed")
		}, CheckFinished},
		{"fallback, jobs completed and a run in progress", func(f *checksFake) {
			f.runs, f.actions, f.jobs = forbiddenNotAccessible, actionsRuns("completed", "in_progress"), jobsOf("build", "completed")
		}, CheckRunning},
		{"fallback, a job unfinished", func(f *checksFake) {
			f.runs, f.actions, f.jobs = forbiddenNotAccessible, actionsRuns("completed"), jobsOf("build", "queued")
		}, CheckRunning},
		{"fallback, nothing listed", func(f *checksFake) {
			f.runs, f.actions = forbiddenNotAccessible, actionsRuns()
		}, CheckUnlisted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newChecksFake(t)
			tc.set(f)
			if got := f.evaluate(t, AllChecks); got != tc.want {
				t.Fatalf("outcome = %v, want %v", got, tc.want)
			}
		})
	}
}

// AllChecks beside another name is invalid and finishes nothing, even where
// a check is really called that.
func TestAllChecksStandsAlone(t *testing.T) {
	for _, names := range [][]string{{"*", "build"}, {"build", "*"}, {"*", "*"}} {
		if ValidCheckNames(names) {
			t.Errorf("%q is valid", names)
		}
		f := newChecksFake(t)
		f.runs = runsOf("build", "completed", "*", "completed")
		if got := f.evaluate(t, names...); got != CheckUnlisted {
			t.Errorf("%q: outcome = %v, want unlisted", names, got)
		}
	}
	for _, names := range [][]string{nil, {"*"}, {"build"}, {"build", "lint*"}} {
		if !ValidCheckNames(names) {
			t.Errorf("%q is invalid", names)
		}
	}
}

// Every failure maps to its kind and leaves the item unknown.
func TestPullChecksFailures(t *testing.T) {
	for _, tc := range []struct {
		name string
		set  func(f *checksFake)
		want ChecksFailure
	}{
		{"rate-limit 403", func(f *checksFake) {
			f.runs = statusAnswer(http.StatusForbidden, `{"message":"API rate limit exceeded"}`, "X-RateLimit-Remaining", "0", "X-RateLimit-Limit", "5000", "X-RateLimit-Reset", "1900000000")
		}, ChecksRateLimited},
		{"429", func(f *checksFake) { f.pull = statusAnswer(http.StatusTooManyRequests, `{}`) }, ChecksRateLimited},
		{"plain 403", func(f *checksFake) {
			f.runs = statusAnswer(http.StatusForbidden, `{"message":"Must have admin rights"}`)
		}, ChecksForbidden},
		{"401", func(f *checksFake) { f.pull = statusAnswer(http.StatusUnauthorized, `{}`) }, ChecksForbidden},
		{"404", func(f *checksFake) { f.pull = nil }, ChecksNotFound},
		{"422", func(f *checksFake) { f.status = statusAnswer(http.StatusUnprocessableEntity, `{}`) }, ChecksNotFound},
		{"500", func(f *checksFake) { f.runs = statusAnswer(http.StatusInternalServerError, `oops`) }, ChecksServerError},
		{"502 on the fallback", func(f *checksFake) {
			f.runs, f.actions = forbiddenNotAccessible, statusAnswer(http.StatusBadGateway, ``)
		}, ChecksServerError},
		{"malformed JSON", func(f *checksFake) { f.runs = jsonAnswer(`{"check_runs":[`) }, ChecksUnreadable},
		{"no check_runs key", func(f *checksFake) { f.runs = jsonAnswer(`{"total_count":0}`) }, ChecksUnreadable},
		{"open with no head", func(f *checksFake) { f.pull = jsonAnswer(`{"state":"open"}`) }, ChecksUnreadable},
		{"open with a short head", func(f *checksFake) { f.pull = jsonAnswer(`{"state":"open","head":{"sha":"abc"}}`) }, ChecksUnreadable},
		{"no state", func(f *checksFake) { f.pull = jsonAnswer(`{}`) }, ChecksUnreadable},
		{"run id not positive", func(f *checksFake) {
			f.runs, f.actions = forbiddenNotAccessible, jsonAnswer(`{"workflow_runs":[{"id":0,"status":"completed"}]}`)
		}, ChecksUnreadable},
		{"over the size cap", func(f *checksFake) {
			f.runs = jsonAnswer(`{"check_runs":[],"pad":"` + strings.Repeat("x", maxChecksPage) + `"}`)
		}, ChecksUnreadable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newChecksFake(t)
			tc.set(f)
			if got := f.failure(t); got != tc.want {
				t.Fatalf("failure = %v, want %v", got, tc.want)
			}
		})
	}
}

// A request past its own timeout is a timeout, and so is one past the
// caller's deadline.
func TestPullChecksTimeout(t *testing.T) {
	f := newChecksFake(t)
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	f.runs = func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-block:
		case <-r.Context().Done():
		}
	}
	c := f.client()
	c.ChecksTimeout = 50 * time.Millisecond
	_, err := c.PullChecks(context.Background(), "acme", "app", 7, []string{"build"})
	var ce *ChecksError
	if !errors.As(err, &ce) || ce.Kind != ChecksTimeout {
		t.Fatalf("error = %v, want a timeout", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	c.ChecksTimeout = 0
	_, err = c.PullChecks(ctx, "acme", "app", 7, []string{"build"})
	if !errors.As(err, &ce) || ce.Kind != ChecksTimeout {
		t.Fatalf("error past the caller's deadline = %v, want a timeout", err)
	}
}

// A full page is followed by the next; the name on page 2 counts.
func TestPullChecksPagination(t *testing.T) {
	f := newChecksFake(t)
	f.runs = func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "1" {
			var pairs []string
			for i := 0; i < 100; i++ {
				pairs = append(pairs, fmt.Sprintf("job-%d", i), "completed")
			}
			runsOf(pairs...)(w, r)
			return
		}
		runsOf("build", "completed")(w, r)
	}
	if got := f.evaluate(t, "build"); got != CheckFinished {
		t.Fatalf("outcome = %v, want finished", got)
	}
	if n := f.asked("/repos/acme/app/commits/" + checksHead + "/check-runs"); n != 2 {
		t.Fatalf("%d check-runs pages read, want 2", n)
	}
}

// A list stops after 10 pages: an 11th is never asked.
func TestPullChecksTenPageStop(t *testing.T) {
	f := newChecksFake(t)
	var pairs []string
	for i := 0; i < 100; i++ {
		pairs = append(pairs, fmt.Sprintf("job-%d", i), "completed")
	}
	f.runs = runsOf(pairs...)
	if got := f.evaluate(t, "build"); got != CheckUnlisted {
		t.Fatalf("outcome = %v, want unlisted", got)
	}
	if n := f.asked("/repos/acme/app/commits/" + checksHead + "/check-runs"); n != 10 {
		t.Fatalf("%d check-runs pages read, want 10", n)
	}
	if n := f.asked("/repos/acme/app/commits/" + checksHead + "/check-runs?filter=latest&per_page=100&page=11"); n != 0 {
		t.Fatal("an 11th page was asked")
	}
}

// OnRateLimit hears parsed headers, and nothing for missing or non-integral
// ones.
func TestPullChecksReportsTheRateLimit(t *testing.T) {
	f := newChecksFake(t)
	f.pull = func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-RateLimit-Remaining", "4000")
		w.Header().Set("X-RateLimit-Limit", "5000")
		w.Header().Set("X-RateLimit-Reset", "1900000000")
		jsonAnswer(`{"state":"open","head":{"sha":"`+checksHead+`"}}`)(w, r)
	}
	f.runs = func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-RateLimit-Remaining", "soon")
		w.Header().Set("X-RateLimit-Limit", "5000")
		w.Header().Set("X-RateLimit-Reset", "1900000000")
		runsOf("build", "completed")(w, r)
	}
	f.evaluate(t, "build")
	if len(f.rateSeen) != 1 {
		t.Fatalf("rate limits heard = %+v, want one", f.rateSeen)
	}
	if rl := f.rateSeen[0]; rl.Remaining != 4000 || rl.Limit != 5000 || !rl.Reset.Equal(time.Unix(1900000000, 0)) {
		t.Fatalf("rate limit = %+v", rl)
	}
}

func TestParseRateLimit(t *testing.T) {
	h := func(rem, lim, reset string) http.Header {
		x := http.Header{}
		if rem != "" {
			x.Set("X-RateLimit-Remaining", rem)
		}
		if lim != "" {
			x.Set("X-RateLimit-Limit", lim)
		}
		if reset != "" {
			x.Set("X-RateLimit-Reset", reset)
		}
		return x
	}
	if _, ok := parseRateLimit(h("1", "5000", "1900000000")); !ok {
		t.Error("good headers didn't parse")
	}
	for _, x := range []http.Header{h("", "5000", "1"), h("1", "", "1"), h("1", "5000", ""), h("1.5", "5000", "1"), h("1", "0", "1"), h("-1", "5000", "1"), h("6000", "5000", "1")} {
		if rl, ok := parseRateLimit(x); ok {
			t.Errorf("headers %v parsed as %+v", x, rl)
		}
	}
}

func TestParsePullURL(t *testing.T) {
	owner, repo, n, ok := ParsePullURL("https://github.com/acme/app/pull/7")
	if !ok || owner != "acme" || repo != "app" || n != 7 {
		t.Fatalf("good ref = %q %q %d %v", owner, repo, n, ok)
	}
	if _, _, n, ok := ParsePullURL("https://github.com/acme/my.app_x-1/pull/123456789"); !ok || n != 123456789 {
		t.Fatalf("good ref with punctuation: %d %v", n, ok)
	}
	for _, ref := range []string{
		"",
		"0123456789abcdef0123456789abcdef01234567",
		"https://github.com/acme/app/pull/7?x=1",
		"https://github.com/acme/app/pull/7#discussion",
		"https://github.com/acme/app/pull/7/",
		"https://github.com/acme/app/pull/7/files",
		"https://github.com/acme/app/pull/0",
		"https://github.com/acme/app/pull/07",
		"https://github.com/acme/app/pull/1234567890",
		"https://github.com/acme/app/pull/-1",
		"https://github.com/acme/app/pull/x",
		"https://github.com/acme/app/pulls/7",
		"https://github.com/acme/app/issues/7",
		"https://gitlab.com/acme/app/pull/7",
		"https://GitHub.com/acme/app/pull/7",
		"https://github.com.evil.example/acme/app/pull/7",
		"http://github.com/acme/app/pull/7",
		"https://github.com:443/acme/app/pull/7",
		"https://user@github.com/acme/app/pull/7",
		"https://github.com/../app/pull/7",
		"https://github.com/acme/../pull/7",
		"https://github.com/acme%2Fapp/x/pull/7",
		"https://github.com/ac me/app/pull/7",
		"https://github.com/acme\\app/pull/7",
		"https://github.com/acme/app/pull/7\n",
		"https://github.com//app/pull/7",
		"https://github.com/acme/app/pull/7 ",
	} {
		if o, r, n, ok := ParsePullURL(ref); ok {
			t.Errorf("ParsePullURL(%q) = %q %q %d, want a refusal", ref, o, r, n)
		}
	}
}

// The error never carries what the forge said.
func TestChecksErrorCarriesNoBody(t *testing.T) {
	f := newChecksFake(t)
	f.runs = statusAnswer(http.StatusForbidden, `{"message":"secret-ish body text"}`)
	_, err := f.client().PullChecks(context.Background(), "acme", "app", 7, []string{"build"})
	if err == nil || strings.Contains(err.Error(), "secret-ish") || strings.Contains(err.Error(), f.srv.URL) {
		t.Fatalf("error = %v", err)
	}
}

// BeforeChecksRequest is asked before every request, fallback included, and
// the client makes no request it refuses: a read cut off part way fails with
// ChecksBudgetSpent and returns no state, and one with budget enough answers.
func TestPullChecksStopsAtTheBudget(t *testing.T) {
	// The fallback with three runs: the pull request, the refused check runs,
	// the runs list, three jobs reads and the status.
	const whole = 7
	for budget := 0; budget <= whole; budget++ {
		t.Run(fmt.Sprintf("budget %d", budget), func(t *testing.T) {
			f := newChecksFake(t)
			f.runs, f.actions, f.jobs = forbiddenNotAccessible, actionsRuns("completed", "completed", "completed"), jobsOf("build", "completed")
			c := f.client()
			asked := 0
			c.BeforeChecksRequest = func() bool {
				asked++
				return asked <= budget
			}
			st, err := c.ReadPullChecks(context.Background(), "acme", "app", 7)
			f.mu.Lock()
			made := len(f.paths)
			f.mu.Unlock()
			if budget == whole {
				if err != nil || st == nil || st.Evaluate([]string{"build"}) != CheckFinished {
					t.Fatalf("a read within the budget: state %+v, error %v", st, err)
				}
				if made != whole {
					t.Fatalf("%d requests, want %d", made, whole)
				}
				return
			}
			var ce *ChecksError
			if !errors.As(err, &ce) || ce.Kind != ChecksBudgetSpent || st != nil {
				t.Fatalf("a read past the budget: state %+v, error %v; want no state and ChecksBudgetSpent", st, err)
			}
			if made != budget {
				t.Fatalf("%d requests made with a budget of %d", made, budget)
			}
			if asked != budget+1 {
				t.Fatalf("the budget was asked %d times, want %d (it stops at the first refusal)", asked, budget+1)
			}
		})
	}
}
