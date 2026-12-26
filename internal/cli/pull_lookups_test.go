package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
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
	prev := removalpass.VerdictRequestLimit
	removalpass.VerdictRequestLimit = n
	t.Cleanup(func() { removalpass.VerdictRequestLimit = prev })
}

// The help names the limit the package ships.
func TestPullLookups_TheHelpNamesTheShippedLimit(t *testing.T) {
	if want := fmt.Sprintf("at most %d requests", removalpass.VerdictRequestLimit); !strings.Contains(reapCmd.Long, want) {
		t.Errorf("reap's help doesn't say %q", want)
	}
}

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
	var doc removalpass.VerdictsDoc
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

// A branch no remote branch holds any more, as after a merge, is kept by the
// scan when the run stopped before its commit's question was answered.
func TestPullLookups_AStopWithTheRemoteBranchDeletedKeepsByTheScan(t *testing.T) {
	f := newForgeFixture(t)
	f.addInstance(t, "test-ws-a", "widget", "feat-x")
	passGit(t, filepath.Join(filepath.Dir(f.root), "remote", "widget.git"), "update-ref", "-d", "refs/heads/feat-x")
	newFakeGitHub(t, rateLimited)
	requireStoppedKeep(t, f, "scan", "unpushed")
}

// A branch that was never pushed is kept by the scan too, as work only this
// clone has.
func TestPullLookups_AStopWithABranchNeverPushedKeepsByTheScan(t *testing.T) {
	f := newForgeFixture(t)
	f.addInstance(t, "test-ws-a", "widget")
	clone := filepath.Join(f.root, "test-ws-a", "tools", "widget")
	passGit(t, clone, "checkout", "-q", "-b", "mine")
	writeTestFile(t, filepath.Join(clone, "mine.txt"), "mine\n")
	passGit(t, clone, "add", "mine.txt")
	passGit(t, clone, "commit", "-q", "-m", "mine")
	newFakeGitHub(t, rateLimited)
	requireStoppedKeep(t, f, "scan", "local-only")
}

// A run can stop between a branch's two questions: GitHub has said that the
// pull request from the live remote branch merged, and not yet whether one
// holds the commit.
func TestPullLookups_AStopBetweenTheTwoQuestionsKeeps(t *testing.T) {
	setVerdictLimit(t, 2)
	f := newForgeFixture(t)
	f.addInstance(t, "test-ws-a", "widget", "feat-x")
	newFakeGitHub(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/pulls") {
			_, _ = io.WriteString(w, `[{"number": 7, "state": "closed", "merged_at": "2026-01-02T03:04:05Z", "head": {"ref": "feat-x"}}]`)
			return
		}
		_, _ = io.WriteString(w, `{"fork": false}`)
	})
	if got := requireStoppedKeep(t, f, "forge", "unlanded"); strings.Contains(got, "aren't in what merged") {
		t.Errorf("the finding says what wasn't checked: %s", got)
	}
}

// requireStoppedKeep judges with a run that stops, and wants test-ws-a named
// and kept by one check, answered held for one item of the kind. It returns
// what the check says.
func requireStoppedKeep(t *testing.T, f *forgeFixture, check, kind string) string {
	t.Helper()
	res := f.judge(t)
	u := verdictByName(t, res.Verdicts, "test-ws-a")
	if len(u.Verdict.Checks) != 1 {
		t.Fatalf("checks %+v, want one", u.Verdict.Checks)
	}
	c := u.Verdict.Checks[0]
	if string(c.Name) != check || removalpass.VerdictAnswer(u.Verdict) != clidoc.AnswerHeld || len(c.Items) != 1 || string(c.Items[0].Kind) != kind ||
		!strings.Contains(c.Evidence, "whether a merged pull request holds these commits wasn't checked on GitHub") {
		t.Errorf("the instance is kept by %+v, want %s with %s", c, check, kind)
	}
	if s := res.LookupStop; s == nil || !slices.Equal(s.NotChecked, []string{"test-ws-a"}) {
		t.Errorf("stop = %+v, want test-ws-a named", s)
	}
	return c.Evidence
}

// An instance whose commit the run has already read about needs no question of
// its own: it goes, and is named because its branch wasn't looked up.
func TestPullLookups_AStoredAnswerAboutTheCommitOutlivesTheStop(t *testing.T) {
	setVerdictLimit(t, 3)
	f := newForgeFixture(t)
	f.addInstance(t, "test-ws-a", "widget", "feat-x")
	bare := filepath.Join(filepath.Dir(f.root), "remote", "widget.git")
	passGit(t, bare, "update-ref", "refs/heads/feat-y", "refs/heads/feat-x")
	passGit(t, bare, "update-ref", "refs/pull/7/head", "refs/heads/feat-x")
	f.addInstance(t, "test-ws-b", "widget", "feat-y")
	// Each clone knows only its own branch.
	for inst, other := range map[string]string{"test-ws-a": "feat-y", "test-ws-b": "feat-x"} {
		passGit(t, filepath.Join(f.root, inst, "tools", "widget"), "update-ref", "-d", "refs/remotes/origin/"+other)
	}
	newFakeGitHub(t, func(w http.ResponseWriter, r *http.Request) {
		const merged = `"number": 7, "merged_at": "2026-01-02T03:04:05Z"`
		switch {
		case strings.Contains(r.URL.Path, "/commits/"):
			_, _ = io.WriteString(w, `[{`+merged+`, "base": {"ref": "main", "repo": {"full_name": "acme/widget", "default_branch": "main"}}}]`)
		case strings.HasSuffix(r.URL.Path, "/pulls"):
			_, _ = fmt.Fprintf(w, `[{%s, "state": "closed", "head": {"ref": %q}}]`, merged, strings.TrimPrefix(r.URL.Query().Get("head"), "acme:"))
		default:
			_, _ = io.WriteString(w, `{"fork": false}`)
		}
	})
	res := f.judge(t)
	for _, n := range []string{"test-ws-a", "test-ws-b"} {
		if u := verdictByName(t, res.Verdicts, n); removalpass.VerdictAnswer(u.Verdict) != clidoc.AnswerRemoved {
			t.Errorf("%s was kept: %+v", n, u.Verdict.Checks)
		}
	}
	if s := res.LookupStop; s == nil || s.Reason != clidoc.LookupStopLimit || len(s.NotChecked) != 1 {
		t.Errorf("stop = %+v, want one instance named", s)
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
		env := removalpass.NewRemovalEnv(f.root, enginebase.HomeDir(), os.Getenv("PATH"))
		defer env.Close()
		worktrees := removalpass.NewDestroyWorktrees(context.Background(), f.root, inst, false)
		defer worktrees.Close()
		res := removalpass.RunDestroyScan(context.Background(), env, f.root, inst, worktrees, release.Set{}, false)
		if res.Err != nil {
			t.Fatal(res.Err)
		}
		return strings.Join(res.Scan.LossLines(), "\n")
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
