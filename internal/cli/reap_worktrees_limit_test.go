package cli

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/worktree"
)

// newSweepLimitFixture is an instance with n unchanged worktrees whose
// sessions ended long ago, in a repository the configuration puts on
// github.com. The default branch can't be read from that URL here, so each
// branch is up to what GitHub says of its pull requests.
func newSweepLimitFixture(t *testing.T, n int) (*createFlowFixture, []worktree.SessionLifecycleState, string) {
	t.Helper()
	f := newCreateFlowFixture(t)
	resetSessionCreateFlags(t)
	t.Cleanup(func() { resetSessionCreateFlags(t) })
	t.Setenv("NIWA_REAP_IDLE_GRACE", "24h")
	jobs := scratchJobsDir(t)
	toml := "[workspace]\nname = \"testws\"\n\n[groups." + f.group + "]\n\n[repos." + f.repo +
		"]\nurl = \"https://github.com/acme/" + f.repo + ".git\"\ngroup = \"" + f.group + "\"\n\n[repos." + f.repo + ".claude]\nenabled = false\n"
	if err := os.WriteFile(sessionlist.WorkspaceConfigPath(f.root), []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}
	var sts []worktree.SessionLifecycleState
	for i := 0; i < n; i++ {
		st := createHookWorktreeFor(t, f, fmt.Sprintf("swept-%d", i), otherSessionID, idleTranscript(t, 48*time.Hour))
		backdate(t, f, st, 48*time.Hour)
		sts = append(sts, st)
	}
	return f, sts, jobs
}

func assertBranchesKept(t *testing.T, f *createFlowFixture, sts []worktree.SessionLifecycleState) {
	t.Helper()
	for _, st := range sts {
		if !branchInRepo(t, f.repoPath, st.EffectiveBranchName()) {
			t.Errorf("branch %s was deleted though its pull request wasn't checked", st.EffectiveBranchName())
		}
	}
}

func TestSweepLimit_ARefusalStopsTheSweepAsking(t *testing.T) {
	for _, tc := range []struct {
		name   string
		answer http.HandlerFunc
		want   string
	}{
		{"rate limit", rateLimited, "GitHub's rate limit was reached"},
		{"credentials", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) }, "GitHub refused the login"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, sts, jobs := newSweepLimitFixture(t, 3)
			gh := newFakeGitHub(t, tc.answer)
			n, out := sweep(t, f, jobs)
			if n != len(sts) {
				t.Fatalf("removed %d unchanged worktrees, want %d\n%s", n, len(sts), out)
			}
			if got := gh.asked(); len(got) != 1 {
				t.Errorf("the sweep sent %d requests after a refusal, want 1: %q", len(got), got)
			}
			assertBranchesKept(t, f, sts)
			if c := strings.Count(out, tc.want); c != 1 {
				t.Errorf("the sweep gives the reason %d times, want once:\n%s", c, out)
			}
		})
	}
}

// A rate limit that starts between a branch's pull request list and the reads
// that prove it stops the sweep as one on the list does.
func TestSweepLimit_ARefusedProofReadStopsTheSweepAsking(t *testing.T) {
	f, sts, jobs := newSweepLimitFixture(t, 2)
	gh := newFakeGitHub(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/pulls") {
			refusing(http.StatusTooManyRequests, "slow down")(w, r)
			return
		}
		_, branch, _ := strings.Cut(r.URL.Query().Get("head"), ":")
		_, _ = fmt.Fprintf(w, `[{"number": 1, "state": "closed", "merged_at": "2026-01-02T03:04:05Z", "head": {"ref": %q}}]`, branch)
	})

	n, out := sweep(t, f, jobs)
	if n != len(sts) {
		t.Fatalf("removed %d unchanged worktrees, want %d\n%s", n, len(sts), out)
	}
	got := gh.asked()
	if len(got) != 2 || !strings.Contains(got[1], "/pulls/1") {
		t.Errorf("the sweep sent %d requests, want the first branch's list and its refused pull request read: %q", len(got), got)
	}
	assertBranchesKept(t, f, sts)
	if c := strings.Count(out, "GitHub's rate limit was reached"); c != 1 {
		t.Errorf("the sweep gives the reason %d times, want once:\n%s", c, out)
	}
}

// A refusal about one repository doesn't stop the sweep.
func TestSweepLimit_ANotFoundDoesNotStopTheSweep(t *testing.T) {
	f, sts, jobs := newSweepLimitFixture(t, 3)
	gh := newFakeGitHub(t, http.NotFound)
	_, out := sweep(t, f, jobs)
	if got := gh.asked(); len(got) != len(sts) {
		t.Errorf("the sweep sent %d requests, want one a branch: %q", len(got), got)
	}
	assertBranchesKept(t, f, sts)
	if strings.Contains(out, "stopped asking") {
		t.Errorf("the sweep says it stopped:\n%s", out)
	}
}

func TestSweepLimit_APassHasALimit(t *testing.T) {
	prev := sweepRequestLimit
	sweepRequestLimit = 2
	t.Cleanup(func() { sweepRequestLimit = prev })
	f, sts, jobs := newSweepLimitFixture(t, 4)
	gh := newFakeGitHub(t, noPullRequests)

	n, out := sweep(t, f, jobs)
	if n != len(sts) {
		t.Fatalf("removed %d unchanged worktrees, want %d\n%s", n, len(sts), out)
	}
	if got := gh.asked(); len(got) != 2 {
		t.Errorf("the sweep sent %d requests, want its limit of 2: %q", len(got), got)
	}
	assertBranchesKept(t, f, sts)
	if c := strings.Count(out, "the limit of 2 requests to GitHub was reached"); c != 1 {
		t.Errorf("the sweep names its limit %d times, want once:\n%s", c, out)
	}
}

// Each page of a branch's pull requests is a request of its own, so one
// branch with many can't take the sweep past its limit.
func TestSweepLimit_EveryPageCounts(t *testing.T) {
	prev := sweepRequestLimit
	sweepRequestLimit = 3
	t.Cleanup(func() { sweepRequestLimit = prev })
	f, sts, jobs := newSweepLimitFixture(t, 2)
	fullPage := "[" + strings.Repeat(`{"number": 1, "state": "closed", "head": {"ref": "other"}},`, 99) +
		`{"number": 1, "state": "closed", "head": {"ref": "other"}}]`
	gh := newFakeGitHub(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "9" {
			_, _ = io.WriteString(w, `[]`)
			return
		}
		_, _ = io.WriteString(w, fullPage)
	})

	_, out := sweep(t, f, jobs)
	if got := gh.asked(); len(got) != 3 {
		t.Errorf("the sweep sent %d requests, want its limit of 3: %q", len(got), got)
	}
	assertBranchesKept(t, f, sts)
	if c := strings.Count(out, "the limit of 3 requests to GitHub was reached"); c != 1 {
		t.Errorf("the sweep names its limit %d times, want once:\n%s", c, out)
	}
}

// The limit and the stop are the sweep's own: `niwa worktree destroy` makes
// its proof as before, whatever an earlier one met.
func TestSweepLimit_WorktreeDestroyStillAsks(t *testing.T) {
	prev := sweepRequestLimit
	sweepRequestLimit = 0
	t.Cleanup(func() { sweepRequestLimit = prev })
	f, sts, _ := newSweepLimitFixture(t, 2)
	gh := newFakeGitHub(t, rateLimited)
	sessionDestroyForce = false
	for _, st := range sts {
		cmd, _, errb := newCallerCmd()
		if err := destroyOneWorktree(cmd, f.root, st.SessionID); err != nil {
			t.Fatalf("destroyOneWorktree = %v\n%s", err, errb)
		}
		if !strings.Contains(errb.String(), "GitHub pull request list returned status 403") {
			t.Errorf("the warning changed:\n%s", errb)
		}
	}
	if got := gh.asked(); len(got) != len(sts) {
		t.Errorf("two destroys sent %d requests, want one each: %q", len(got), got)
	}
	assertBranchesKept(t, f, sts)
}
