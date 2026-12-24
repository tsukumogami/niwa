package cli

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// These tests run the verdict-only pass over several instances against a fake
// GitHub and count what it was asked (tsukumogami/niwa#1691).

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
	t.Setenv("NIWA_GITHUB_API_URL", srv.URL)
	t.Setenv("GITHUB_TOKEN", "test-token")
	return g
}

func (g *fakeGitHub) asked() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.requests...)
}

// askedFor counts the requests whose path and head are exactly want.
func (g *fakeGitHub) askedFor(want string) int {
	n := 0
	for _, r := range g.asked() {
		if strings.TrimSpace(r) == want {
			n++
		}
	}
	return n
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

// forgeFixture is a workspace whose instances hold clones of github.com
// repositories, reached through insteadOf at local bare ones. The removal
// rule is stubbed to let every instance go, so whatever keeps one is what the
// scan found.
type forgeFixture struct {
	passFixture
	units int
}

func newForgeFixture(t *testing.T) *forgeFixture {
	t.Helper()
	f := &forgeFixture{passFixture: newPassFixture(t)}
	t.Setenv("HOME", filepath.Dir(f.jobsDir))
	prevEval, prevScan := removalpass.EvaluateFunc, removalpass.ExtraScanOptions
	removalpass.EvaluateFunc = func(context.Context, removal.Unit, removal.Policy) removal.Verdict {
		return removal.Verdict{Kind: removal.Reap}
	}
	removalpass.ExtraScanOptions = []workspace.ScanOption{
		workspace.WithGitCommand(plainScanGit),
		workspace.WithRemoteFetch(plainScanFetch(t)),
	}
	t.Cleanup(func() { removalpass.EvaluateFunc, removalpass.ExtraScanOptions = prevEval, prevScan })
	return f
}

// addInstance adds an instance holding a clone of github.com/acme/<repo> with
// each branch checked out from the remote, or committed and pushed when the
// remote doesn't have it yet. Every branch is live on the remote and not in
// its default branch, so its pull request is what decides it.
func (f *forgeFixture) addInstance(t *testing.T, name, repo string, branches ...string) {
	t.Helper()
	f.units++
	base := filepath.Dir(f.root)
	seed := filepath.Join(base, "remote", "app.git")
	bare := filepath.Join(base, "remote", repo+".git")
	if !dirExistsForTest(bare) {
		passGit(t, base, "clone", "-q", "--bare", seed, bare)
		passGit(t, bare, "symbolic-ref", "HEAD", "refs/heads/main")
	}
	inst := makeReapInstance(t, f.root, name)
	clone := filepath.Join(inst, "tools", repo)
	passGit(t, base, "clone", "-q", bare, clone)
	url := "https://github.com/acme/" + repo + ".git"
	passGit(t, clone, "config", "url."+bare+".insteadOf", url)
	passGit(t, clone, "remote", "set-url", "origin", url)
	for _, b := range branches {
		if remoteHasBranch(bare, b) {
			passGit(t, clone, "checkout", "-q", "-B", b, "origin/"+b)
		} else {
			passGit(t, clone, "checkout", "-q", "-b", b, "origin/main")
			passGit(t, clone, "commit", "-q", "--allow-empty", "-m", "work on "+b)
			writeTestFile(t, filepath.Join(clone, "f-"+strings.ReplaceAll(b, "/", "-")), "work\n")
			passGit(t, clone, "add", "-A")
			passGit(t, clone, "commit", "-q", "-m", "files of "+b)
			passGit(t, clone, "push", "-q", "-u", "origin", b)
		}
	}
	mapEphemeral(t, f.root, fmt.Sprintf("77777777-7777-4777-8777-%012d", f.units), inst, true)
}

// judge runs the pass niwa reap --verdict-only runs.
func (f *forgeFixture) judge(t *testing.T) removalpass.PassResult {
	t.Helper()
	res, err := runPass(context.Background(), f.root, removalpass.PassVerdictOnly,
		removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now(), NoPassDeadline: true})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func dirExistsForTest(dir string) bool {
	m, err := filepath.Glob(filepath.Join(dir, "HEAD"))
	return err == nil && len(m) == 1
}

func remoteHasBranch(bare, branch string) bool {
	cmd, err := plainScanGit(context.Background(), bare, nil, "rev-parse", "-q", "--verify", "refs/heads/"+branch)
	return err == nil && cmd.Run() == nil
}

// keptUnchecked fails unless the unit was judged and kept only because a
// check couldn't run.
func keptUnchecked(t *testing.T, res removalpass.PassResult, name string) {
	t.Helper()
	u := verdictByName(t, res.Verdicts, name)
	if !u.Reached || u.Verdict.Kind != removal.Keep || removalpass.VerdictAnswer(u.Verdict) != "could-not-check" {
		t.Errorf("%s: reached %t, %v, answer %s (%s); want a keep that could not check",
			name, u.Reached, u.Verdict.Kind, removalpass.VerdictAnswer(u.Verdict), describeItems(u.Verdict.Checks))
	}
}

func TestForgeLimit_ARateLimitStopsTheRun(t *testing.T) {
	f := newForgeFixture(t)
	names := []string{"test-ws-a", "test-ws-b", "test-ws-c"}
	for i, n := range names {
		f.addInstance(t, n, fmt.Sprintf("repo%d", i), "feat-x", "feat-y")
	}
	gh := newFakeGitHub(t, rateLimited)

	text, _, err := runReapCommand(t, f.root, "--verdict-only")
	if err != nil {
		t.Fatal(err)
	}
	if got := gh.asked(); len(got) != 1 {
		t.Errorf("after a rate limit the run sends no further requests; it sent %d: %q", len(got), got)
	}
	for _, n := range names {
		if !strings.Contains(text, n+": keep\n") {
			t.Errorf("%s was not kept:\n%s", n, text)
		}
	}
	if n := strings.Count(text, "rate limit"); n != 1 {
		t.Errorf("the reason is stated %d times, want once:\n%s", n, text)
	}
	if strings.Contains(text, "status 403") {
		t.Errorf("a branch repeats the refusal:\n%s", text)
	}
}

func TestForgeLimit_OneForkRequestPerRepository(t *testing.T) {
	f := newForgeFixture(t)
	f.addInstance(t, "test-ws-a", "widget", "feat-x", "feat-y", "feat-z")
	f.addInstance(t, "test-ws-b", "widget", "feat-x", "feat-w")
	gh := newFakeGitHub(t, noPullRequests)

	res := f.judge(t)
	if n := gh.askedFor("/repos/acme/widget"); n != 1 {
		t.Errorf("the fork question went out %d times, want once: %q", n, gh.asked())
	}
	// The branch both instances hold is looked up once, like the others.
	for _, b := range []string{"feat-x", "feat-y", "feat-z", "feat-w"} {
		if n := gh.askedFor("/repos/acme/widget/pulls acme:" + b); n != 1 {
			t.Errorf("%s was looked up %d times, want once: %q", b, n, gh.asked())
		}
	}
	for _, n := range []string{"test-ws-a", "test-ws-b"} {
		if u := verdictByName(t, res.Verdicts, n); u.Verdict.Kind != removal.Reap {
			t.Errorf("%s: a reused answer kept it: %s", n, describeItems(u.Verdict.Checks))
		}
	}
}

func TestForgeLimit_AFailedLookupIsNotAskedAgain(t *testing.T) {
	f := newForgeFixture(t)
	f.addInstance(t, "test-ws-a", "widget", "feat-x")
	f.addInstance(t, "test-ws-b", "widget", "feat-x")
	removalpass.ExtraScanOptions = append(removalpass.ExtraScanOptions, workspace.WithNetworkTimeout(3*time.Second))
	release := make(chan struct{})
	gh := newFakeGitHub(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/pulls") {
			select {
			case <-release:
			case <-r.Context().Done():
			}
			return
		}
		noPullRequests(w, r)
	})
	t.Cleanup(func() { close(release) })

	res := f.judge(t)
	if n := gh.askedFor("/repos/acme/widget/pulls acme:feat-x"); n != 1 {
		t.Errorf("a branch whose lookup timed out was looked up %d times, want once", n)
	}
	keptUnchecked(t, res, "test-ws-a")
	keptUnchecked(t, res, "test-ws-b")
}

func TestForgeLimit_TheLowDiskMessageAsksNothing(t *testing.T) {
	f := newForgeFixture(t)
	f.addInstance(t, "test-ws-a", "widget", "feat-x")
	f.addInstance(t, "test-ws-b", "gadget", "feat-x")
	gh := newFakeGitHub(t, noPullRequests)

	block := wayOutBlock(f.root)
	if got := gh.asked(); len(got) != 0 {
		t.Errorf("a launch refused for low disk sent %d requests: %q", len(got), got)
	}
	for _, want := range []string{"    test-ws-a: ", "    test-ws-b: ", "pull requests weren't checked", "niwa reap --verdict-only <instance>"} {
		if !strings.Contains(block, want) {
			t.Errorf("the block doesn't contain %q:\n%s", want, block)
		}
	}
	if !strings.Contains(block, "reap keeps 2 instances:") {
		t.Errorf("an instance whose pull request wasn't looked up isn't kept:\n%s", block)
	}
}
