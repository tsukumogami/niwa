package cli

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/provision"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// forkForgeServer fakes GitHub for a repository acme/widget that is a fork of
// upstream/widget. Asked about its own pull requests, the fork has none: the
// PR for the branch lives, merged, in the parent. That is the answer a lookup
// against the fork gets, and it's wrong. Requests are recorded.
func forkForgeServer(t *testing.T) (*httptest.Server, func() []string) {
	t.Helper()
	srv, requests, _ := forkParentServer(t, http.StatusOK,
		`[{"number": 5, "state": "closed", "merged_at": "2026-09-01T00:00:00Z", "head": {"ref": "feat", "sha": "x"}}]`)
	return srv, requests
}

// forkParentServer is forkForgeServer with the parent's pull request list
// and status chosen. It also records the query the parent was asked.
func forkParentServer(t *testing.T, status int, parentBody string) (*httptest.Server, func() []string, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var paths, queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		if r.URL.Path == "/repos/upstream/widget/pulls" {
			queries = append(queries, r.URL.Query().Get("head")+" "+r.URL.Query().Get("state"))
		}
		mu.Unlock()
		switch r.URL.Path {
		case "/repos/acme/widget":
			_, _ = io.WriteString(w, `{"fork": true, "parent": {"full_name": "upstream/widget"}}`)
		case "/repos/acme/widget/pulls":
			_, _ = io.WriteString(w, `[]`)
		case "/repos/upstream/widget/pulls":
			w.WriteHeader(status)
			_, _ = io.WriteString(w, parentBody)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, func() []string {
			mu.Lock()
			defer mu.Unlock()
			return append([]string(nil), paths...)
		}, func() []string {
			mu.Lock()
			defer mu.Unlock()
			return append([]string(nil), queries...)
		}
}

// forkFixture builds an instance whose repo's origin is the GitHub fork
// acme/widget, reached through insteadOf at a local bare repo, with a branch
// feat pushed to it. It returns the instance dir, the clone, and a second
// clone of the remote.
func forkFixture(t *testing.T) (instanceDir, repo, other string) {
	t.Helper()
	root := destroyTestSetup(t, []string{"alpha"})
	instanceDir = filepath.Join(root, "alpha")
	repo = filepath.Join(instanceDir, "myrepo")
	scanInitGitRepoForCLITest(t, repo)
	bare := repo + ".bare"
	const ghURL = "https://github.com/acme/widget.git"
	gitRunForCLITest(t, repo, "config", "url."+bare+".insteadOf", ghURL)
	gitRunForCLITest(t, repo, "remote", "set-url", "origin", ghURL)

	gitRunForCLITest(t, repo, "checkout", "-q", "-b", "feat")
	if err := os.WriteFile(filepath.Join(repo, "f.txt"), []byte("work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRunForCLITest(t, repo, "add", "f.txt")
	gitRunForCLITest(t, repo, "commit", "-q", "-m", "work")
	gitRunForCLITest(t, repo, "push", "-q", "-u", "origin", "feat")
	gitRunForCLITest(t, repo, "checkout", "-q", "main")

	other = filepath.Join(t.TempDir(), "other")
	gitRunForCLITest(t, filepath.Dir(other), "clone", "-q", bare, other)
	return instanceDir, repo, other
}

// plainScanGit builds the scan's git calls as git from PATH with the
// inherited environment, adding the flags WithGitCommand's builder adds
// itself. Unlike the destroy's own builder it follows the repository's
// insteadOf, which is how these fixtures reach a github.com remote.
func plainScanGit(ctx context.Context, dir string, env []string, args ...string) (*exec.Cmd, error) {
	argv := append([]string{"-C", dir}, args...)
	switch {
	case len(args) == 0:
	case args[0] == "status":
		argv = append(argv, "--ignore-submodules=all", "--untracked-files=all")
	case args[0] == "log", args[0] == "stash" && len(args) > 1 && args[1] == "list":
		argv = append(argv, "--no-show-signature")
	}
	cmd := exec.CommandContext(ctx, "git", argv...)
	cmd.Env = append(os.Environ(), env...)
	return cmd, nil
}

// plainScanFetch fetches every branch of the repository's remote, at the
// URL git resolves for it in that repository, into a fresh bare store under
// t.TempDir(), and returns the store's objects directory.
func plainScanFetch(t *testing.T) workspace.RemoteFetchFunc {
	return func(ctx context.Context, dir, remote string, _ []string) (string, error) {
		url, err := exec.CommandContext(ctx, "git", "-C", dir, "remote", "get-url", remote).Output()
		if err != nil {
			return "", err
		}
		store := filepath.Join(t.TempDir(), "store.git")
		if out, err := exec.CommandContext(ctx, "git", "init", "-q", "--bare", store).CombinedOutput(); err != nil {
			return "", fmt.Errorf("git init: %v: %s", err, out)
		}
		fetch := exec.CommandContext(ctx, "git", "-C", store, "fetch", "-q", "--no-tags",
			strings.TrimSpace(string(url)), "+refs/heads/*:refs/heads/*")
		if out, err := fetch.CombinedOutput(); err != nil {
			return "", fmt.Errorf("git fetch: %v: %s", err, out)
		}
		return filepath.Join(store, "objects"), nil
	}
}

func scanWithDestroyForge(t *testing.T, instanceDir, apiURL string) workspace.InstanceScan {
	t.Helper()
	t.Setenv("NIWA_GITHUB_API_URL", apiURL)
	t.Setenv("GITHUB_TOKEN", "test-token")
	s, err := workspace.ScanInstance(instanceDir,
		workspace.WithForge(removalpass.NewDestroyForge(provision.GitHubToken)), workspace.WithNetworkTimeout(10*time.Second),
		workspace.WithGitCommand(plainScanGit), workspace.WithRemoteFetch(plainScanFetch(t)))
	if err != nil {
		t.Fatalf("ScanInstance: %v", err)
	}
	return s
}

// A fork's branch is never passed on the strength of the fork's own (empty)
// PR list: its pull requests are looked up in the parent.
func TestDestroyForge_ForkRemoteNeverPassesOnForkLookup(t *testing.T) {
	t.Run("live branch, parent PR merged: held as unlanded", func(t *testing.T) {
		srv, requests := forkForgeServer(t)
		instanceDir, _, _ := forkFixture(t)

		s := scanWithDestroyForge(t, instanceDir, srv.URL)
		var found *workspace.Loss
		for _, r := range s.Repos {
			for i, l := range r.Losses {
				if l.Branch == "feat" {
					found = &r.Losses[i]
				}
			}
		}
		if found == nil {
			t.Fatalf("expected feat to be blocked, got %+v", s.Repos)
		}
		if found.Kind != workspace.LossUnlanded || !strings.Contains(found.Detail, "its PR #5 merged") {
			t.Errorf("finding %+v, want unlanded naming the parent's merged PR", *found)
		}
		for _, p := range requests() {
			if p == "/repos/acme/widget/pulls" {
				t.Errorf("the fork's own PR list was consulted: %v", requests())
			}
		}
	})

	t.Run("squash-merged into the default branch: passes by content, forge not consulted", func(t *testing.T) {
		srv, requests := forkForgeServer(t)
		instanceDir, _, other := forkFixture(t)
		gitRunForCLITest(t, other, "merge", "-q", "--squash", "origin/feat")
		gitRunForCLITest(t, other, "commit", "-q", "-m", "squash feat")
		gitRunForCLITest(t, other, "push", "-q", "origin", "main")

		s := scanWithDestroyForge(t, instanceDir, srv.URL)
		if s.HasLoss() {
			t.Fatalf("expected no findings, got %+v", s.Repos)
		}
		if got := requests(); len(got) != 0 {
			t.Errorf("forge consulted for a branch the content test passes: %v", got)
		}
	})
}

func TestClassifyHeadPulls(t *testing.T) {
	merged := func(n int) github.PullByHead {
		return github.PullByHead{Number: n, State: "closed", MergedAt: "2026-09-01T00:00:00Z"}
	}
	closed := func(n int) github.PullByHead { return github.PullByHead{Number: n, State: "closed"} }
	open := func(n int) github.PullByHead { return github.PullByHead{Number: n, State: "open"} }

	cases := []struct {
		name  string
		pulls []github.PullByHead
		want  workspace.HeadPR
	}{
		{"none", nil, workspace.HeadPR{State: workspace.HeadPRNone}},
		{"open", []github.PullByHead{open(3)}, workspace.HeadPR{State: workspace.HeadPROpen, Number: 3}},
		{"merged", []github.PullByHead{merged(7)}, workspace.HeadPR{State: workspace.HeadPRMerged, Number: 7}},
		{"closed", []github.PullByHead{closed(2)}, workspace.HeadPR{State: workspace.HeadPRClosed, Number: 2}},
		// A branch name reused after an earlier merge: the open PR keeps it alive.
		{"open beats merged", []github.PullByHead{merged(7), open(12)}, workspace.HeadPR{State: workspace.HeadPROpen, Number: 12}},
		{"merged beats closed", []github.PullByHead{closed(9), merged(4)}, workspace.HeadPR{State: workspace.HeadPRMerged, Number: 4}},
		{"latest merged named", []github.PullByHead{merged(4), merged(8)}, workspace.HeadPR{State: workspace.HeadPRMerged, Number: 8}},
	}
	for _, c := range cases {
		if got := removalpass.ClassifyHeadPulls(c.pulls); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %+v, want %+v", c.name, got, c.want)
		}
	}
}

// forkBranchFindings scans a fork instance whose parent answers parentBody
// (status) for pull requests, and returns the finding for the branch feat, or
// nil when it passes, with the queries the parent was asked.
func forkBranchFinding(t *testing.T, status int, parentBody func(tip string) string, mutate func(instanceDir, repo, other string)) (*workspace.Loss, []string, []string) {
	t.Helper()
	instanceDir, repo, other := forkFixture(t)
	tip := strings.TrimSpace(gitOutForCLITest(t, repo, "rev-parse", "feat"))
	if mutate != nil {
		mutate(instanceDir, repo, other)
	}
	srv, requests, queries := forkParentServer(t, status, parentBody(tip))
	s := scanWithDestroyForge(t, instanceDir, srv.URL)
	for _, r := range s.Repos {
		for i, l := range r.Losses {
			if l.Branch == "feat" {
				return &r.Losses[i], requests(), queries()
			}
		}
	}
	return nil, requests(), queries()
}

func openPR(sha string) string {
	return `[{"number": 8, "state": "open", "merged_at": null, "head": {"ref": "feat", "sha": "` + sha + `"}}]`
}

// A fork's branch is judged by the pull request the parent holds for it,
// asked with the fork owner as the head's owner.
func TestDestroyForge_ForkBranchIsJudgedByTheParentsPullRequest(t *testing.T) {
	t.Run("an open pull request at the local tip passes", func(t *testing.T) {
		found, requests, queries := forkBranchFinding(t, http.StatusOK, openPR, nil)
		if found != nil {
			t.Fatalf("finding %+v, want the branch to pass", *found)
		}
		if len(queries) != 1 || queries[0] != "acme:feat all" {
			t.Errorf("the parent was asked %q, want one query for head acme:feat, state all", queries)
		}
		for _, p := range requests {
			if p == "/repos/acme/widget/pulls" {
				t.Errorf("the fork's own PR list was consulted: %v", requests)
			}
		}
	})

	t.Run("an open pull request at a commit that contains the tip passes", func(t *testing.T) {
		var later string
		found, _, _ := forkBranchFinding(t, http.StatusOK, func(string) string { return openPR(later) },
			func(_, repo, other string) {
				// The live branch moved on, so the pull request's head is a
				// descendant of the local tip.
				gitRunForCLITest(t, other, "checkout", "-q", "-B", "feat", "origin/feat")
				if err := os.WriteFile(filepath.Join(other, "g.txt"), []byte("more\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				gitRunForCLITest(t, other, "add", "g.txt")
				gitRunForCLITest(t, other, "commit", "-q", "-m", "more")
				gitRunForCLITest(t, other, "push", "-q", "origin", "feat")
				later = strings.TrimSpace(gitOutForCLITest(t, other, "rev-parse", "HEAD"))
				gitRunForCLITest(t, repo, "fetch", "-q", "origin")
			})
		if found != nil {
			t.Fatalf("finding %+v, want the branch to pass", *found)
		}
	})

	t.Run("an open pull request whose head lacks the tip is held", func(t *testing.T) {
		var mainSHA string
		found, _, _ := forkBranchFinding(t, http.StatusOK, func(string) string { return openPR(mainSHA) },
			func(_, repo, _ string) { mainSHA = strings.TrimSpace(gitOutForCLITest(t, repo, "rev-parse", "main")) })
		if found == nil || found.Kind != workspace.LossUnlanded || !strings.Contains(found.Detail, "its open PR #8 doesn't contain these commits") {
			t.Fatalf("finding %+v, want unlanded naming the open PR", found)
		}
	})

	t.Run("an open pull request whose head isn't in the clone couldn't be checked", func(t *testing.T) {
		found, _, _ := forkBranchFinding(t, http.StatusOK, func(string) string {
			return openPR("0123456789abcdef0123456789abcdef01234567")
		}, nil)
		if found == nil || found.Kind != workspace.LossUnverified {
			t.Fatalf("finding %+v, want unverified", found)
		}
	})

	t.Run("a merged or closed pull request is held", func(t *testing.T) {
		for name, body := range map[string]string{
			"merged": `[{"number": 5, "state": "closed", "merged_at": "2026-09-01T00:00:00Z", "head": {"ref": "feat", "sha": "x"}}]`,
			"closed": `[{"number": 6, "state": "closed", "merged_at": null, "head": {"ref": "feat", "sha": "x"}}]`,
		} {
			found, _, _ := forkBranchFinding(t, http.StatusOK, func(string) string { return body }, nil)
			if found == nil || found.Kind != workspace.LossUnlanded {
				t.Errorf("%s: finding %+v, want unlanded", name, found)
			}
		}
	})

	t.Run("no pull request in the parent is never a pass", func(t *testing.T) {
		found, _, _ := forkBranchFinding(t, http.StatusOK, func(string) string { return `[]` }, nil)
		if found == nil || found.Kind != workspace.LossUnverified || !strings.Contains(found.Detail, "no pull request from acme:feat") {
			t.Fatalf("finding %+v, want unverified saying no pull request was found", found)
		}
	})

	t.Run("a failed parent lookup is never a pass", func(t *testing.T) {
		found, _, _ := forkBranchFinding(t, http.StatusInternalServerError, func(string) string { return `{}` }, nil)
		if found == nil || found.Kind != workspace.LossUnverified || !strings.Contains(found.Detail, "is a fork of upstream/widget") {
			t.Fatalf("finding %+v, want unverified naming the fork", found)
		}
	})
}
