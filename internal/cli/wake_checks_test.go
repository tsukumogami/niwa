package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/provision"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/wake"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The wake pass's checks items, end to end through runWakePass and passCore,
// against a fake forge. No test reads the real token or reaches GitHub: the
// fixture sets GH_TOKEN to a fixed fake value, blanks GITHUB_TOKEN (which the
// resolver reads first), and points NIWA_GITHUB_API_URL at an httptest
// server; the no-token test replaces the resolver instead of emptying both,
// since the resolver would then ask gh.

const (
	checksFakeToken      = "gho_fake_wake_checks"
	passSecondSession    = "4b1c0000-4444-4444-8444-444444444444"
	checksTestPullRef    = "https://github.com/acme/app/pull/7"
	checksTestOutsideRef = "https://github.com/other/elsewhere/pull/9"
)

// checksForge is a fake GitHub for acme/app's pull requests. Each pull
// request n is open at head sha(n) unless closed[n], and its check runs list
// one run named build whose status is runs[n] ("" lists none). code, when
// set, answers every request with that status, with headers. rate, when set,
// is sent on every answer as the three rate-limit headers.
type checksForge struct {
	mu      sync.Mutex
	paths   []string
	closed  map[int]bool
	runs    map[int]string
	code    int
	body    string
	headers map[string]string
	rate    []string
	srv     *httptest.Server
	// noRuns lists no check runs at all, as GitHub does just after a push.
	noRuns bool
	// fallbackRuns, when set, refuses every check-runs read with the 403
	// that sends the read to the fallback, lists that many completed
	// Actions runs at each head, and lists one job, build, in progress, in
	// each run.
	fallbackRuns int
}

func checksSHA(n int) string { return fmt.Sprintf("%040x", n) }

func newChecksForge(t *testing.T) *checksForge {
	t.Helper()
	g := &checksForge{closed: map[int]bool{}, runs: map[int]string{}}
	g.srv = httptest.NewServer(http.HandlerFunc(g.serve))
	t.Cleanup(g.srv.Close)
	t.Setenv("NIWA_GITHUB_API_URL", g.srv.URL)
	return g
}

func (g *checksForge) serve(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.paths = append(g.paths, r.URL.Path)
	if r.Header.Get("Authorization") != "Bearer "+checksFakeToken {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if len(g.rate) == 3 {
		w.Header().Set("X-RateLimit-Remaining", g.rate[0])
		w.Header().Set("X-RateLimit-Limit", g.rate[1])
		w.Header().Set("X-RateLimit-Reset", g.rate[2])
	}
	for k, v := range g.headers {
		w.Header().Set(k, v)
	}
	if g.code != 0 {
		w.WriteHeader(g.code)
		_, _ = w.Write([]byte(g.body))
		return
	}
	if g.body != "" {
		_, _ = w.Write([]byte(g.body))
		return
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	// repos/acme/app/pulls/<n> or repos/acme/app/commits/<sha>/<what>
	if len(parts) < 5 || parts[0] != "repos" || parts[1] != "acme" || parts[2] != "app" {
		http.NotFound(w, r)
		return
	}
	if g.fallbackRuns > 0 {
		switch {
		case len(parts) == 6 && parts[3] == "commits" && parts[5] == "check-runs":
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, `{"message":"Resource not accessible by integration"}`)
			return
		case len(parts) == 5 && parts[3] == "actions" && parts[4] == "runs":
			runs := make([]string, g.fallbackRuns)
			for i := range runs {
				runs[i] = fmt.Sprintf(`{"id":%d,"status":"completed"}`, i+1)
			}
			fmt.Fprintf(w, `{"total_count":%d,"workflow_runs":[%s]}`, len(runs), strings.Join(runs, ","))
			return
		case len(parts) == 7 && parts[3] == "actions" && parts[4] == "runs" && parts[6] == "jobs":
			fmt.Fprint(w, `{"total_count":1,"jobs":[{"name":"build","status":"in_progress"}]}`)
			return
		}
	}
	switch {
	case len(parts) == 5 && parts[3] == "pulls":
		n, _ := strconv.Atoi(parts[4])
		state := "open"
		if g.closed[n] {
			state = "closed"
		}
		fmt.Fprintf(w, `{"state":%q,"head":{"sha":%q}}`, state, checksSHA(n))
	case len(parts) == 6 && parts[3] == "commits" && parts[5] == "check-runs":
		if g.noRuns {
			fmt.Fprint(w, `{"total_count":0,"check_runs":[]}`)
			return
		}
		n, _ := strconv.ParseInt(parts[4], 16, 64)
		if st := g.runs[int(n)]; st != "" {
			fmt.Fprintf(w, `{"total_count":1,"check_runs":[{"name":"build","status":%q}]}`, st)
			return
		}
		fmt.Fprint(w, `{"total_count":1,"check_runs":[{"name":"lint","status":"completed"}]}`)
	case len(parts) == 6 && parts[3] == "commits" && parts[5] == "status":
		fmt.Fprint(w, `{"state":"pending","statuses":[]}`)
	default:
		http.NotFound(w, r)
	}
}

// asked counts the requests whose path starts with prefix.
func (g *checksForge) asked(prefix string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	n := 0
	for _, p := range g.paths {
		if strings.HasPrefix(p, prefix) {
			n++
		}
	}
	return n
}

func (g *checksForge) total() int { return g.asked("/") }

// askedExactly counts the requests whose path is path.
func (g *checksForge) askedExactly(path string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	n := 0
	for _, p := range g.paths {
		if p == path {
			n++
		}
	}
	return n
}

// checksPassFixture is a wake pass fixture whose workspace declares
// acme/app, whose waits command answers each session from the items file a
// test writes, and whose forge is a checksForge. Its clock starts at a fixed
// time and run moves it past the spacing window after each pass.
type checksPassFixture struct {
	*wakePassFixture
	forge *checksForge
	clock time.Time
}

func newChecksPassFixture(t *testing.T) *checksPassFixture {
	t.Helper()
	t.Setenv("GH_TOKEN", checksFakeToken)
	t.Setenv("GITHUB_TOKEN", "")
	f := &checksPassFixture{wakePassFixture: newWakePassFixture(t), clock: time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)}
	f.forge = newChecksForge(t)
	script := f.script(t, "waits-checks.sh", `req=$(cat)
sid=$(printf '%s' "$req" | sed -n 's/.*"session_id":"\([^"]*\)".*/\1/p')
echo "$sid" >> .niwa/answers/waits-ran
items='[]'
if [ -f ".niwa/answers/items-$sid" ]; then items=$(cat ".niwa/answers/items-$sid"); fi
printf '{"v":1,"wait":{"id":"w-1","harness_session":"%s","activity_hook":"seen","items":%s,"ended_at":null}}\n' "$sid" "$items"
`)
	f.writeConfig(t, "[[sources]]\norg = \"acme\"\nrepos = [\"app\"]\n\n"+answersTable("waits", script))
	oldNow, oldToken, oldScope, oldAnswerNow := wakeNow, wakeToken, wakeScopeFor, removalpass.AnswerNow
	t.Cleanup(func() {
		wakeNow, wakeToken, wakeScopeFor, removalpass.AnswerNow = oldNow, oldToken, oldScope, oldAnswerNow
	})
	wakeNow = func() time.Time { return f.clock }
	wakeToken = func() string {
		if v := os.Getenv("GH_TOKEN"); v != checksFakeToken || os.Getenv("GITHUB_TOKEN") != "" {
			t.Fatalf("the test's token environment changed")
		}
		return provision.GitHubToken()
	}
	return f
}

// items sets the wait items the waits command answers for sid.
func (f *checksPassFixture) items(t *testing.T, sid string, items ...string) {
	t.Helper()
	body := "[" + strings.Join(items, ",") + "]"
	if err := os.WriteFile(filepath.Join(f.root, ".niwa", "answers", "items-"+sid), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func checksItem(ref string, names ...string) string {
	quoted := make([]string, len(names))
	for i, n := range names {
		quoted[i] = strconv.Quote(n)
	}
	return fmt.Sprintf(`{"kind":"checks","ref":%q,"checks":[%s],"met":"unknown"}`, ref, strings.Join(quoted, ","))
}

// run runs one pass and moves the clock past the spacing window.
func (f *checksPassFixture) run(t *testing.T) string {
	t.Helper()
	out := f.wakePassFixture.run(t)
	f.clock = f.clock.Add(wakeForgeSpacing + time.Second)
	return out
}

func (f *checksPassFixture) waitsRan(t *testing.T) bool {
	t.Helper()
	_, err := os.Stat(filepath.Join(f.root, ".niwa", "answers", "waits-ran"))
	return err == nil
}

func unknownLine(sid, word string) string {
	return sid + ": wait w-1 has a checks item niwa can't read: " + word
}

// A wait whose only met item is a finished checks item is woken through the
// same path as a met time item, with a turn naming the pull request and no
// check name. The hooks' re-reads under the lock answer from the pass's
// cache: the pull request is read once.
func TestWakeChecksFinishedItemWakes(t *testing.T) {
	f := newChecksPassFixture(t)
	f.turnOn(t)
	f.items(t, answerTestSession, checksItem(checksTestPullRef, "build"))
	f.forge.runs[7] = "completed"
	out := f.run(t)
	if f.sent != 1 {
		t.Fatalf("%d turns sent, want 1; output %q", f.sent, out)
	}
	if want := "niwa wake: wait w-1 has a met item.\nMet: checks acme/app#7"; f.prompts[0] != want {
		t.Fatalf("turn = %q, want %q", f.prompts[0], want)
	}
	rec := f.record(t)
	if rec.State != wake.StateDelivered || rec.WaitID != passWait || len(rec.Met) != 1 || rec.Met[0] != "checks" {
		t.Fatalf("record = %+v", rec)
	}
	if got := logEvents(t, f.home); len(got) != 1 || got[0] != "delivered:" {
		t.Fatalf("log = %v", got)
	}
	if n := f.forge.asked("/repos/acme/app/pulls/7"); n != 1 {
		t.Fatalf("the pull request was read %d times, want 1 (the hooks' re-reads use the cache)", n)
	}
	// The next pass finds the wait settled and reads nothing.
	before := f.forge.total()
	f.run(t)
	if f.sent != 1 || f.forge.total() != before {
		t.Fatalf("a settled wait: sent %d, requests %d -> %d", f.sent, before, f.forge.total())
	}
}

// A merged or closed pull request has finished whatever its checks.
func TestWakeChecksClosedPullRequestWakes(t *testing.T) {
	f := newChecksPassFixture(t)
	f.turnOn(t)
	f.items(t, answerTestSession, checksItem(checksTestPullRef, "build"))
	f.forge.closed[7] = true
	f.run(t)
	if f.sent != 1 {
		t.Fatalf("%d turns sent, want 1", f.sent)
	}
}

// An item naming * waits on every check: held while one is unfinished, woken
// once none is.
func TestWakeChecksAllChecks(t *testing.T) {
	f := newChecksPassFixture(t)
	f.turnOn(t)
	f.items(t, answerTestSession, checksItem(checksTestPullRef, "*"))
	f.forge.runs[7] = "in_progress"
	if out := f.run(t); f.sent != 0 || strings.Contains(out, "can't read") {
		t.Fatalf("while a check runs: sent %d, output %q", f.sent, out)
	}
	f.forge.runs[7] = "completed"
	out := f.run(t)
	if f.sent != 1 {
		t.Fatalf("%d turns sent, want 1; output %q", f.sent, out)
	}
	if want := "niwa wake: wait w-1 has a met item.\nMet: checks acme/app#7"; f.prompts[0] != want {
		t.Fatalf("turn = %q, want %q", f.prompts[0], want)
	}
}

// A wait recorded just after a push finds no check listed. It's unknown on
// that pass and read again on the next ones, so it still ends once the checks
// register and finish.
func TestWakeChecksAllChecksListedLater(t *testing.T) {
	f := newChecksPassFixture(t)
	f.turnOn(t)
	f.items(t, answerTestSession, checksItem(checksTestPullRef, "*"))
	f.forge.noRuns = true
	for i := 0; i < 2; i++ {
		out := f.run(t)
		if f.sent != 0 || !strings.Contains(out, unknownLine(answerTestSession, clidoc.WakeUnknownCheckNotListed)) {
			t.Fatalf("pass %d with nothing listed: sent %d, output %q", i+1, f.sent, out)
		}
	}
	f.forge.noRuns = false
	f.forge.runs[7] = "queued"
	if out := f.run(t); f.sent != 0 || strings.Contains(out, "can't read") {
		t.Fatalf("once a check is queued: sent %d, output %q", f.sent, out)
	}
	f.forge.runs[7] = "completed"
	if out := f.run(t); f.sent != 1 {
		t.Fatalf("once the checks finished: %d turns sent, want 1; output %q", f.sent, out)
	}
	if n := f.forge.asked("/repos/acme/app/pulls/7"); n != 4 {
		t.Fatalf("the pull request was read %d times over 4 passes, want 4", n)
	}
}

// * beside another name is refused before any request.
func TestWakeChecksAllChecksMixed(t *testing.T) {
	f := newChecksPassFixture(t)
	f.turnOn(t)
	f.items(t, answerTestSession, checksItem(checksTestPullRef, "*", "build"))
	f.forge.runs[7] = "completed"
	out := f.run(t)
	if !strings.Contains(out, unknownLine(answerTestSession, clidoc.WakeUnknownChecksInvalid)) {
		t.Fatalf("output = %q", out)
	}
	if f.sent != 0 || f.forge.total() != 0 {
		t.Fatalf("sent %d, requests %d", f.sent, f.forge.total())
	}
}

// A check still running isn't unknown: nothing is sent and nothing logged.
func TestWakeChecksRunningLogsNothing(t *testing.T) {
	f := newChecksPassFixture(t)
	f.turnOn(t)
	f.items(t, answerTestSession, checksItem(checksTestPullRef, "build"))
	f.forge.runs[7] = "in_progress"
	out := f.run(t)
	if f.sent != 0 || len(f.cores) != 0 {
		t.Fatalf("sent %d, cores %v", f.sent, f.cores)
	}
	if strings.Contains(out, "can't read") {
		t.Fatalf("output = %q", out)
	}
	if got := logEvents(t, f.home); len(got) != 0 {
		t.Fatalf("log = %v", got)
	}
}

// A ref that fails the strict parse is unknown ref-invalid, with no request.
func TestWakeChecksStrictRef(t *testing.T) {
	for _, ref := range []string{
		"0123456789abcdef0123456789abcdef01234567",
		"https://github.com/acme/app/pull/7?x=1",
		"https://github.com/acme/app/pull/7#top",
		"https://github.com/acme/app/pull/7/files",
		"https://github.com/acme/app/pull/0",
		"https://example.com/acme/app/pull/7",
		"https://github.com/acme/app/commit/7",
	} {
		t.Run(ref, func(t *testing.T) {
			f := newChecksPassFixture(t)
			f.items(t, answerTestSession, checksItem(ref, "build"))
			out := f.run(t)
			if !strings.Contains(out, unknownLine(answerTestSession, clidoc.WakeUnknownRefInvalid)) {
				t.Fatalf("output = %q", out)
			}
			if f.forge.total() != 0 {
				t.Fatalf("%d requests made for a bad ref", f.forge.total())
			}
		})
	}
}

// A repository the workspace doesn't declare is refused before any request.
func TestWakeChecksOutsideTheWorkspace(t *testing.T) {
	f := newChecksPassFixture(t)
	f.items(t, answerTestSession, checksItem(checksTestOutsideRef, "build"))
	out := f.run(t)
	if !strings.Contains(out, unknownLine(answerTestSession, clidoc.WakeUnknownRepoOutsideWorkspace)) {
		t.Fatalf("output = %q", out)
	}
	if f.forge.total() != 0 {
		t.Fatalf("%d requests made for a repository outside the workspace", f.forge.total())
	}
}

// Two sessions waiting on one pull request cost one read, and the token is
// resolved once per pass.
func TestWakeChecksCachePerPass(t *testing.T) {
	f := newChecksPassFixture(t)
	writeFillInMapping(t, f.root, passSecondSession, f.inst, workspace.MappingOriginDispatch)
	f.items(t, answerTestSession, checksItem(checksTestPullRef, "build"))
	f.items(t, passSecondSession, checksItem("https://github.com/ACME/app/pull/7", "build"))
	f.forge.runs[7] = "in_progress"
	resolved := 0
	inner := wakeToken
	wakeToken = func() string { resolved++; return inner() }
	f.run(t)
	if n := f.forge.asked("/repos/acme/app/pulls/7") + f.forge.asked("/repos/ACME/app/pulls/7"); n != 1 {
		t.Fatalf("the pull request was read %d times in one pass, want 1", n)
	}
	if resolved != 1 {
		t.Fatalf("the token was resolved %d times, want 1", resolved)
	}
	// A new pass reads it again.
	f.run(t)
	if n := f.forge.asked("/repos/acme/app/pulls/7"); n != 2 {
		t.Fatalf("after two passes the pull request was read %d times, want 2", n)
	}
}

// With no token every checks item is unknown no-token, and no request is
// made. A wait with no checks item never resolves the token.
func TestWakeChecksNoToken(t *testing.T) {
	f := newChecksPassFixture(t)
	resolved := 0
	wakeToken = func() string { resolved++; return "" }
	f.items(t, answerTestSession, `{"kind":"time","at":"2999-01-01T00:00:00Z","met":false}`)
	f.run(t)
	if resolved != 0 {
		t.Fatalf("a wait with no checks item resolved the token %d times", resolved)
	}
	f.items(t, answerTestSession, checksItem(checksTestPullRef, "build"))
	out := f.run(t)
	if !strings.Contains(out, unknownLine(answerTestSession, clidoc.WakeUnknownNoToken)) {
		t.Fatalf("output = %q", out)
	}
	if f.forge.total() != 0 || resolved != 1 {
		t.Fatalf("requests %d, token resolved %d times", f.forge.total(), resolved)
	}
}

// Each reason word prints its line and logs one unknown entry, and a second
// pass meeting the same cause logs nothing new.
func TestWakeChecksEachReasonWordOnce(t *testing.T) {
	pull := checksItem(checksTestPullRef, "build")
	for _, tc := range []struct {
		word  string
		items []string
		set   func(t *testing.T, f *checksPassFixture)
	}{
		{clidoc.WakeUnknownRefInvalid, []string{checksItem("https://github.com/acme/app/pull/7/", "build")}, nil},
		{clidoc.WakeUnknownRepoOutsideWorkspace, []string{checksItem(checksTestOutsideRef, "build")}, nil},
		{clidoc.WakeUnknownConfigUnreadable, []string{pull}, func(t *testing.T, f *checksPassFixture) {
			wakeScopeFor = func(*removalpass.AnswerGate, string) (*watch.WorkspaceScope, error) {
				return nil, errors.New("the workspace configuration can't be read")
			}
		}},
		{clidoc.WakeUnknownNoToken, []string{pull}, func(t *testing.T, f *checksPassFixture) {
			wakeToken = func() string { return "" }
		}},
		{clidoc.WakeUnknownAPIURLInvalid, []string{pull}, func(t *testing.T, f *checksPassFixture) {
			t.Setenv("NIWA_GITHUB_API_URL", "http://ghe.example/api/v3")
		}},
		{clidoc.WakeUnknownRateLimited, []string{pull}, func(t *testing.T, f *checksPassFixture) {
			f.forge.code, f.forge.body = http.StatusForbidden, `{"message":"API rate limit exceeded"}`
			f.forge.headers = map[string]string{"X-RateLimit-Remaining": "0"}
		}},
		{clidoc.WakeUnknownForbidden, []string{pull}, func(t *testing.T, f *checksPassFixture) {
			f.forge.code, f.forge.body = http.StatusForbidden, `{"message":"Must have admin rights"}`
		}},
		{clidoc.WakeUnknownNotFound, []string{pull}, func(t *testing.T, f *checksPassFixture) {
			f.forge.code = http.StatusNotFound
		}},
		{clidoc.WakeUnknownServerError, []string{pull}, func(t *testing.T, f *checksPassFixture) {
			f.forge.code = http.StatusBadGateway
		}},
		{clidoc.WakeUnknownTimeout, []string{pull}, func(t *testing.T, f *checksPassFixture) {
			// Every reading of the gate's clock is a minute after the last,
			// so the waits run spends the pass's whole budget.
			var mu sync.Mutex
			at := f.clock
			removalpass.AnswerNow = func() time.Time {
				mu.Lock()
				defer mu.Unlock()
				at = at.Add(wakePassBudget)
				return at
			}
		}},
		{clidoc.WakeUnknownResponseUnreadable, []string{pull}, func(t *testing.T, f *checksPassFixture) {
			f.forge.body = `{"state":`
		}},
		{clidoc.WakeUnknownCheckNotListed, []string{pull}, nil},
		{clidoc.WakeUnknownCheckNotListed, []string{checksItem(checksTestPullRef)}, nil},
		{clidoc.WakeUnknownChecksInvalid, []string{checksItem(checksTestPullRef, "build", "*")}, nil},
		{clidoc.WakeUnknownReadLimit, readLimitItems(), func(t *testing.T, f *checksPassFixture) {
			for n := 1; n <= 11; n++ {
				f.forge.runs[n] = "in_progress"
			}
		}},
	} {
		t.Run(tc.word, func(t *testing.T) {
			f := newChecksPassFixture(t)
			f.items(t, answerTestSession, tc.items...)
			if tc.set != nil {
				tc.set(t, f)
			}
			first := f.run(t)
			second := f.run(t)
			for i, out := range []string{first, second} {
				if !strings.Contains(out, unknownLine(answerTestSession, tc.word)) {
					t.Errorf("pass %d output = %q", i+1, out)
				}
			}
			if got := logEvents(t, f.home); len(got) != 1 || got[0] != wake.EventUnknown+":"+tc.word {
				t.Fatalf("log after two passes = %v, want one unknown:%s", got, tc.word)
			}
			e := lastLogEntry(t, f.home)
			if e.WaitID != passWait || e.SessionID != answerTestSession || e.Workspace != f.root || len(e.Met) != 0 || e.Outcome != "" {
				t.Fatalf("entry = %+v", e)
			}
			if f.sent != 0 {
				t.Fatalf("%d turns sent for an unknown item", f.sent)
			}
		})
	}
}

// readLimitItems are 11 checks items on 11 pull requests, in order.
func readLimitItems() []string {
	var out []string
	for n := 1; n <= 11; n++ {
		out = append(out, checksItem(fmt.Sprintf("https://github.com/acme/app/pull/%d", n), "build"))
	}
	return out
}

func lastLogEntry(t *testing.T, home string) wake.Entry {
	t.Helper()
	entries, err := wake.ReadLog(home)
	if err != nil || len(entries) == 0 {
		t.Fatalf("log = %v, %v", entries, err)
	}
	return entries[len(entries)-1]
}

// A pass reads at most 10 pull requests; the 11th item is read-limit and no
// request is made for it.
func TestWakeChecksTenPullRequestLimit(t *testing.T) {
	f := newChecksPassFixture(t)
	f.items(t, answerTestSession, readLimitItems()...)
	for n := 1; n <= 11; n++ {
		f.forge.runs[n] = "in_progress"
	}
	f.run(t)
	if n := f.forge.asked("/repos/acme/app/pulls/"); n != wakeForgePRLimit {
		t.Fatalf("%d pull requests read, want %d", n, wakeForgePRLimit)
	}
	if n := f.forge.asked("/repos/acme/app/pulls/11"); n != 0 {
		t.Fatal("the 11th pull request was read")
	}
}

// With the first unknown item first in the wait's order giving the reason, and
// a met item keeping the session from being logged unknown at all.
func TestWakeChecksFirstUnknownInOrder(t *testing.T) {
	f := newChecksPassFixture(t)
	f.items(t, answerTestSession, checksItem(checksTestOutsideRef, "build"), checksItem("bad", "build"))
	out := f.run(t)
	if !strings.Contains(out, unknownLine(answerTestSession, clidoc.WakeUnknownRepoOutsideWorkspace)) {
		t.Fatalf("output = %q", out)
	}
	g := newChecksPassFixture(t)
	g.turnOn(t)
	g.items(t, answerTestSession, checksItem(checksTestOutsideRef, "build"), `{"kind":"time","at":"2026-01-01T00:00:00Z","met":true}`)
	out = g.run(t)
	if strings.Contains(out, "can't read") || g.sent != 1 {
		t.Fatalf("a wait with a met item: output %q, sent %d", out, g.sent)
	}
	for _, e := range logEvents(t, g.home) {
		if strings.HasPrefix(e, wake.EventUnknown) {
			t.Fatalf("a woken session was logged unknown: %v", logEvents(t, g.home))
		}
	}
}

// niwa wake status shows a line for a session whose last log entry is
// unknown, naming the session, the wait and the reason.
func TestWakeStatusShowsAnUnknownChecksItem(t *testing.T) {
	f := newChecksPassFixture(t)
	f.items(t, answerTestSession, checksItem(checksTestOutsideRef, "build"))
	f.run(t)
	var out, errOut strings.Builder
	if err := printWakeStatus(f.home, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	want := answerTestSession + ": checks unknown (repo-outside-workspace) for wait w-1 since "
	if !strings.Contains(out.String(), want) {
		t.Fatalf("status = %q, want a line starting %q", out.String(), want)
	}
	// Once a later line replaces it, the unknown line goes.
	f.turnOn(t)
	f.items(t, answerTestSession, `{"kind":"time","at":"2026-01-01T00:00:00Z","met":true}`)
	f.run(t)
	out.Reset()
	if err := printWakeStatus(f.home, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "checks unknown") {
		t.Fatalf("status after a delivery = %q", out.String())
	}
}

// A pass started while another holds the pass lock reads nothing and returns
// nil.
func TestWakePassLock(t *testing.T) {
	f := newChecksPassFixture(t)
	f.turnOn(t)
	f.items(t, answerTestSession, checksItem(checksTestPullRef, "build"))
	f.forge.runs[7] = "completed"
	if err := wake.EnsureTree(f.home); err != nil {
		t.Fatal(err)
	}
	release, err := filelock.TryFileLock(wake.PassLockPath(f.home), "test")
	if err != nil {
		t.Fatal(err)
	}
	out := f.run(t)
	if !strings.Contains(out, "niwa wake: a pass is already running; nothing was read") {
		t.Fatalf("output = %q", out)
	}
	if f.waitsRan(t) || len(f.cores) != 0 || f.forge.total() != 0 {
		t.Fatalf("a locked-out pass read: waits ran %v, cores %v, requests %d", f.waitsRan(t), f.cores, f.forge.total())
	}
	release()
	f.run(t)
	if f.sent != 1 {
		t.Fatalf("%d turns sent once the lock was free, want 1", f.sent)
	}
}

// A pass inside 120 seconds of the last pass that read the forge makes no
// forge read and logs no checks item; one 121 seconds after reads again.
func TestWakeChecksSpacing(t *testing.T) {
	f := newChecksPassFixture(t)
	f.items(t, answerTestSession, checksItem(checksTestPullRef, "build"))
	f.forge.runs[7] = "in_progress"
	t0 := f.clock
	f.wakePassFixture.run(t)
	if n := f.forge.asked("/repos/acme/app/pulls/7"); n != 1 {
		t.Fatalf("first pass read the pull request %d times", n)
	}
	stamp, err := wake.ReadForgeStamp(f.home)
	if err != nil || stamp.ReadStartedAt == nil || !stamp.ReadStartedAt.Equal(t0) {
		t.Fatalf("stamp = %+v, %v", stamp, err)
	}

	// Inside the window: an item that would be logged isn't, and nothing
	// is read.
	f.items(t, answerTestSession, checksItem(checksTestPullRef, "build"), checksItem(checksTestOutsideRef, "build"))
	f.clock = t0.Add(60 * time.Second)
	out := f.wakePassFixture.run(t)
	if f.forge.total() != 3 {
		t.Fatalf("a pass inside the window made requests: %d total", f.forge.total())
	}
	if got := logEvents(t, f.home); len(got) != 0 {
		t.Fatalf("a pass inside the window logged %v", got)
	}
	if !strings.Contains(out, "checks items aren't read this pass") || !f.waitsRan(t) {
		t.Fatalf("output = %q", out)
	}

	f.clock = t0.Add(wakeForgeSpacing + time.Second)
	f.wakePassFixture.run(t)
	if n := f.forge.asked("/repos/acme/app/pulls/7"); n != 2 {
		t.Fatalf("a pass past the window read the pull request %d times in all, want 2", n)
	}
	if got := logEvents(t, f.home); len(got) != 1 || got[0] != "unknown:"+clidoc.WakeUnknownRepoOutsideWorkspace {
		t.Fatalf("log = %v", got)
	}
}

// While the last answer left under 20% of the rate limit and its reset hasn't
// passed, the pass makes no forge read; past the reset it reads. A response
// with no rate headers, or headers that don't parse, leaves the last values.
func TestWakeChecksRateFloor(t *testing.T) {
	writeStamp := func(t *testing.T, f *checksPassFixture, rem, lim int, reset time.Time) {
		t.Helper()
		if err := wake.WriteForgeStamp(f.home, wake.ForgeStamp{RateRemaining: rem, RateLimit: lim, RateReset: &reset}); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("low before the reset", func(t *testing.T) {
		f := newChecksPassFixture(t)
		f.items(t, answerTestSession, checksItem(checksTestPullRef, "build"))
		writeStamp(t, f, 900, 5000, f.clock.Add(30*time.Minute))
		out := f.run(t)
		if !strings.Contains(out, unknownLine(answerTestSession, clidoc.WakeUnknownRateLimited)) || f.forge.total() != 0 {
			t.Fatalf("output %q, requests %d", out, f.forge.total())
		}
	})
	t.Run("low past the reset", func(t *testing.T) {
		f := newChecksPassFixture(t)
		f.items(t, answerTestSession, checksItem(checksTestPullRef, "build"))
		f.forge.runs[7] = "in_progress"
		writeStamp(t, f, 900, 5000, f.clock.Add(-time.Minute))
		f.run(t)
		if f.forge.asked("/repos/acme/app/pulls/7") != 1 {
			t.Fatalf("no read past the reset: %d requests", f.forge.total())
		}
	})
	t.Run("at the floor reads", func(t *testing.T) {
		f := newChecksPassFixture(t)
		f.items(t, answerTestSession, checksItem(checksTestPullRef, "build"))
		f.forge.runs[7] = "in_progress"
		writeStamp(t, f, 1000, 5000, f.clock.Add(30*time.Minute))
		f.run(t)
		if f.forge.asked("/repos/acme/app/pulls/7") != 1 {
			t.Fatal("a stamp at exactly 20% held the read")
		}
	})
	t.Run("a low answer holds the next pass", func(t *testing.T) {
		f := newChecksPassFixture(t)
		f.items(t, answerTestSession, checksItem(checksTestPullRef, "build"))
		f.forge.runs[7] = "in_progress"
		f.forge.rate = []string{"900", "5000", strconv.FormatInt(f.clock.Add(30*time.Minute).Unix(), 10)}
		f.run(t)
		s, err := wake.ReadForgeStamp(f.home)
		if err != nil || s.RateRemaining != 900 || s.RateLimit != 5000 || s.RateReset == nil {
			t.Fatalf("stamp = %+v, %v", s, err)
		}
		before := f.forge.total()
		out := f.run(t)
		if f.forge.total() != before || !strings.Contains(out, unknownLine(answerTestSession, clidoc.WakeUnknownRateLimited)) {
			t.Fatalf("the next pass: output %q, requests %d -> %d", out, before, f.forge.total())
		}
	})
	for name, rate := range map[string][]string{"no headers": nil, "headers that don't parse": {"many", "5000", "1900000000"}} {
		t.Run(name, func(t *testing.T) {
			f := newChecksPassFixture(t)
			f.items(t, answerTestSession, checksItem(checksTestPullRef, "build"))
			f.forge.runs[7] = "in_progress"
			f.forge.rate = rate
			reset := f.clock.Add(40 * time.Minute)
			writeStamp(t, f, 4000, 5000, reset)
			f.run(t)
			s, err := wake.ReadForgeStamp(f.home)
			if err != nil || s.RateRemaining != 4000 || s.RateLimit != 5000 || s.RateReset == nil || !s.RateReset.Equal(reset) {
				t.Fatalf("stamp = %+v, %v; want the last values kept", s, err)
			}
			if s.ReadStartedAt == nil {
				t.Fatal("the pass that read didn't record its start")
			}
		})
	}
}

// A wait whose one wake is settled makes no forge read.
func TestWakeChecksSettledWaitMakesNoRequest(t *testing.T) {
	f := newChecksPassFixture(t)
	f.turnOn(t)
	f.items(t, answerTestSession, checksItem(checksTestPullRef, "build"))
	f.forge.runs[7] = "completed"
	at := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	rec := wake.Record{SessionID: answerTestSession, WaitID: passWait, Instance: f.inst, State: wake.StateDelivered, SettledAt: &at}
	if err := wake.WriteRecord(f.home, wake.HeldInstanceLock(f.inst), rec); err != nil {
		t.Fatal(err)
	}
	f.run(t)
	if f.forge.total() != 0 || f.sent != 0 {
		t.Fatalf("a settled wait: requests %d, sent %d", f.forge.total(), f.sent)
	}
}

// The hooks' re-read, applyCached, never makes a request: a pull request the
// pass didn't read leaves its item not met.
func TestWakeChecksApplyCachedMakesNoRequest(t *testing.T) {
	f := newChecksPassFixture(t)
	f.forge.runs[7] = "completed"
	gate := newAnswerGate(f.home, wakePassBudget)
	c := newWakeChecks(f.home, gate, &strings.Builder{}, &strings.Builder{})
	c.mode = forgeReading
	a := wake.Answer{Kind: wake.InEffect, WaitID: passWait, Items: []wake.Item{{Kind: "checks", Ref: checksTestPullRef, Checks: []string{"build"}}}}
	c.applyCached(f.root, &a)
	if len(a.MetItems()) != 0 || f.forge.total() != 0 {
		t.Fatalf("applyCached: met %v, requests %d", a.MetItems(), f.forge.total())
	}
	if why := c.evaluate(context.Background(), f.root, &a); why != "" || len(a.MetItems()) != 1 {
		t.Fatalf("evaluate: %q, met %v", why, a.MetItems())
	}
	b := wake.Answer{Kind: wake.InEffect, WaitID: passWait, Items: []wake.Item{{Kind: "checks", Ref: checksTestPullRef, Checks: []string{"build"}}}}
	before := f.forge.total()
	c.applyCached(f.root, &b)
	if len(b.MetItems()) != 1 || f.forge.total() != before {
		t.Fatalf("applyCached after a read: met %v, requests %d -> %d", b.MetItems(), before, f.forge.total())
	}
	if p := b.MetItems()[0].Pull; p != (wake.PullCoords{Owner: "acme", Repo: "app", Number: 7}) {
		t.Fatalf("pull = %+v", p)
	}
}

// The evaluator never puts the token, a body or a header into what it
// prints or logs.
func TestWakeChecksPrintsNoForgeText(t *testing.T) {
	f := newChecksPassFixture(t)
	f.items(t, answerTestSession, checksItem(checksTestPullRef, "build"))
	f.forge.code, f.forge.body = http.StatusForbidden, `{"message":"body-text-marker"}`
	f.forge.headers = map[string]string{"X-Marker": "header-text-marker"}
	out := f.run(t)
	data, err := os.ReadFile(wake.LogPath(f.home))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{out, string(data)} {
		for _, bad := range []string{checksFakeToken, "body-text-marker", "header-text-marker", f.forge.srv.URL} {
			if strings.Contains(s, bad) {
				t.Fatalf("%q carries %q", s, bad)
			}
		}
	}
}

// budgetSession is the nth of the sessions the request budget test maps.
func budgetSession(n int) string { return fmt.Sprintf("4b1c0000-5555-4555-8555-%012d", n) }

// A pass makes at most 30 GitHub requests, the fallback's included. On the
// fallback with three runs a pull request costs seven (the pull request, the
// refused check runs, the runs list, three jobs reads and the status), so 10
// sessions on 10 pull requests read four whole, run out part way through the
// fifth, and leave the rest unread. Every session whose pull request wasn't
// read to the end is unknown read-limit, logged once across two passes; the
// four read to the end are running and log nothing.
func TestWakeChecksRequestBudget(t *testing.T) {
	f := newChecksPassFixture(t)
	f.forge.fallbackRuns = 3
	const sessions = 10
	for n := 1; n <= sessions; n++ {
		sid := budgetSession(n)
		writeFillInMapping(t, f.root, sid, f.inst, workspace.MappingOriginDispatch)
		f.items(t, sid, checksItem(fmt.Sprintf("https://github.com/acme/app/pull/%d", n), "build"))
	}
	var outs []string
	for pass := 1; pass <= 2; pass++ {
		before := f.forge.total()
		outs = append(outs, f.run(t))
		if made := f.forge.total() - before; made > wakeForgeRequestBudget {
			t.Fatalf("pass %d made %d requests, want at most %d", pass, made, wakeForgeRequestBudget)
		}
	}

	// Which pull requests were read whole, part way, and not at all, by the
	// first pass's requests.
	whole, partial := 0, 0
	for n := 1; n <= sessions; n++ {
		pulled := f.forge.askedExactly(fmt.Sprintf("/repos/acme/app/pulls/%d", n)) > 0
		status := f.forge.asked("/repos/acme/app/commits/"+checksSHA(n)+"/status") > 0
		switch {
		case pulled && status:
			whole++
		case pulled:
			partial++
		}
	}
	if whole != 4 || partial != 1 {
		t.Fatalf("%d pull requests read whole and %d part way, want 4 and 1", whole, partial)
	}

	entries, err := wake.ReadLog(f.home)
	if err != nil {
		t.Fatal(err)
	}
	logged := map[string]int{}
	for _, e := range entries {
		if e.Event != wake.EventUnknown || e.Reason != clidoc.WakeUnknownReadLimit {
			t.Fatalf("log line %+v, want only unknown read-limit", e)
		}
		logged[e.SessionID]++
	}
	if len(logged) != sessions-whole {
		t.Fatalf("%d sessions logged read-limit, want %d: %v", len(logged), sessions-whole, logged)
	}
	for sid, n := range logged {
		if n != 1 {
			t.Fatalf("session %s logged read-limit %d times across two passes, want once", sid, n)
		}
		for i, out := range outs {
			if !strings.Contains(out, unknownLine(sid, clidoc.WakeUnknownReadLimit)) {
				t.Fatalf("pass %d output doesn't name %s as read-limit: %q", i+1, sid, out)
			}
		}
	}
	if f.sent != 0 {
		t.Fatalf("%d turns sent while every check is running", f.sent)
	}
}

// The spacing fails closed. A stamp that is there and can't be read, a stamp
// that can't be written before the first request, and a host whose files
// can't be locked each make a pass send no request: the session waiting on
// a finished checks item isn't woken, and is unknown spacing-unavailable,
// logged once across two passes and shown by niwa wake status, while a
// session whose met item is a time item is woken as usual.
func TestWakeChecksSpacingFailsClosed(t *testing.T) {
	writeStampPath := func(t *testing.T, f *checksPassFixture, body string) {
		t.Helper()
		if err := wake.EnsureTree(f.home); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(wake.ForgeStampPath(f.home), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name string
		set  func(t *testing.T, f *checksPassFixture)
	}{
		{"a directory at the stamp", func(t *testing.T, f *checksPassFixture) {
			if err := wake.EnsureTree(f.home); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(wake.ForgeStampPath(f.home), 0o700); err != nil {
				t.Fatal(err)
			}
		}},
		{"garbage in the stamp", func(t *testing.T, f *checksPassFixture) {
			writeStampPath(t, f, "not a stamp")
		}},
		{"a stamp of another schema", func(t *testing.T, f *checksPassFixture) {
			writeStampPath(t, f, `{"schema":"niwa.other/v1"}`)
		}},
		{"a stamp that can't be written", func(t *testing.T, f *checksPassFixture) {
			wakeWriteForgeStamp = func(string, wake.ForgeStamp) error {
				return errors.New("writing the forge stamp: no space left on device")
			}
		}},
		{"locking unsupported", func(t *testing.T, f *checksPassFixture) {
			wakeTryPassLock = func(string, string) (func(), error) {
				return nil, filelock.ErrLockUnsupported
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newChecksPassFixture(t)
			oldWrite, oldLock := wakeWriteForgeStamp, wakeTryPassLock
			t.Cleanup(func() { wakeWriteForgeStamp, wakeTryPassLock = oldWrite, oldLock })
			f.turnOn(t)
			writeFillInMapping(t, f.root, passSecondSession, f.inst, workspace.MappingOriginDispatch)
			f.items(t, answerTestSession, checksItem(checksTestPullRef, "build"))
			f.items(t, passSecondSession, `{"kind":"time","at":"2026-01-01T00:00:00Z","met":true}`, checksItem(checksTestPullRef, "build"))
			// Were the forge read, this would wake the first session too.
			f.forge.runs[7] = "completed"
			tc.set(t, f)
			before, _ := os.ReadFile(wake.ForgeStampPath(f.home))

			var outs []string
			for pass := 0; pass < 2; pass++ {
				outs = append(outs, f.run(t))
			}
			if n := f.forge.total(); n != 0 {
				t.Fatalf("%d requests made to the forge, want none", n)
			}
			for i, out := range outs {
				if !strings.Contains(out, unknownLine(answerTestSession, clidoc.WakeUnknownSpacingUnavailable)) {
					t.Fatalf("pass %d output = %q", i+1, out)
				}
				if !strings.Contains(out, "niwa wake: checks items aren't read this pass: ") {
					t.Fatalf("pass %d doesn't say why the checks aren't read: %q", i+1, out)
				}
			}
			if f.sent != 1 || len(f.cores) != 1 || f.cores[0] != passSecondSession {
				t.Fatalf("sent %d, cores %v; want the time item's session woken once", f.sent, f.cores)
			}
			unknown := 0
			for _, e := range lastEntries(t, f.home) {
				if e.Event == wake.EventUnknown {
					unknown++
					if e.SessionID != answerTestSession || e.Reason != clidoc.WakeUnknownSpacingUnavailable {
						t.Fatalf("unknown entry = %+v", e)
					}
				}
			}
			if unknown != 1 {
				t.Fatalf("%d unknown lines after two passes, want 1: %v", unknown, logEvents(t, f.home))
			}
			var status, errOut strings.Builder
			if err := printWakeStatus(f.home, &status, &errOut); err != nil {
				t.Fatal(err)
			}
			if want := answerTestSession + ": checks unknown (spacing-unavailable) for wait w-1 since "; !strings.Contains(status.String(), want) {
				t.Fatalf("status = %q, want a line starting %q", status.String(), want)
			}
			// A stamp the pass couldn't read is left as it was.
			if after, _ := os.ReadFile(wake.ForgeStampPath(f.home)); string(after) != string(before) {
				t.Fatalf("the stamp changed from %q to %q", before, after)
			}
		})
	}
}

func lastEntries(t *testing.T, home string) []wake.Entry {
	t.Helper()
	entries, err := wake.ReadLog(home)
	if err != nil {
		t.Fatal(err)
	}
	return entries
}
