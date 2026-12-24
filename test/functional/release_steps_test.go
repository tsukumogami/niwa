package functional

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/cucumber/godog"
	"github.com/tsukumogami/niwa/internal/release"
)

// registerReleaseSteps wires the steps the release scenarios use: a branch
// pushed and then squash-merged on the local git server, with the pull
// request's last head kept at refs/pull/<n>/head, and a fake GitHub API
// that answers the release check's pull request reads and compare calls
// from that bare repository and logs every request.
func registerReleaseSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^repo "([^"]*)" of the dispatch instance has its origin at source repo "([^"]*)"$`, repoHasItsOriginAtSourceRepo)
	ctx.Step(`^a fake forge serves source repo "([^"]*)" as "([^"]*)"$`, aFakeForgeServes)
	ctx.Step(`^branch "([^"]*)" of repo "([^"]*)" in the dispatch instance is pushed and squash-merged as pull request (\d+)$`, branchIsPushedAndSquashMerged)
	ctx.Step(`^pull request (\d+) is open with branch "([^"]*)" of repo "([^"]*)" in the dispatch instance as its head$`, pullRequestIsOpen)
	ctx.Step(`^the fake forge saw a read of pull request (\d+) and (\d+) compare calls?$`, theFakeForgeSaw)
	ctx.Step(`^branch "([^"]*)" of repo "([^"]*)" in the dispatch instance is deleted, with "([^"]*)" checked out$`, branchIsDeleted)
	ctx.Step(`^the change of the lost commit "([^"]*)" in repo "([^"]*)" of the dispatch instance is pushed as branch "([^"]*)", with "([^"]*)" checked out after$`, lostChangeIsPushed)
	ctx.Step(`^the output names the worker's instance$`, theOutputNamesTheWorkersInstance)
	ctx.Step(`^the https git server serves "([^"]*)" holding the fake forge's branches$`, theServerServesTheForgesBranches)
	ctx.Step(`^branch "([^"]*)" of repo "([^"]*)" in the dispatch instance moves on by one commit$`, branchMovesOn)
	ctx.Step(`^branch "([^"]*)" of repo "([^"]*)" in the dispatch instance moves back one commit$`, branchMovesBack)
	ctx.Step(`^pull request (\d+) is merged into branch "([^"]*)" with branch "([^"]*)" of repo "([^"]*)" in the dispatch instance as its head$`, pullRequestIsMergedInto)
	ctx.Step(`^pull request (\d+) is merged into main with main as its head$`, pullRequestIsMergedWithMainAsHead)
	ctx.Step(`^the fake forge answers a compare naming a commit it doesn't know with 422$`, theFakeForgeAnswers422)
	ctx.Step(`^the fake forge answers a read of pull request (\d+) with status (\d+)$`, theFakeForgeAnswersPullWithStatus)
	ctx.Step(`^I note the commit of branch "([^"]*)" of repo "([^"]*)" in the dispatch instance$`, iNoteTheCommit)
	ctx.Step(`^the output contains the noted commit$`, theOutputContainsTheNotedCommit)
	ctx.Step(`^the output is one "([^"]*)" document whose "([^"]*)" is "([^"]*)"$`, theOutputIsOneDocumentWhose)
	ctx.Step(`^pull request (\d+) is merged into main with branch "([^"]*)" of repo "([^"]*)" in the dispatch instance as its head, pushed to the forge$`, pullRequestIsMergedWithBranchAsHead)
	ctx.Step(`^the fake forge saw no request$`, theFakeForgeSawNoRequest)
	ctx.Step(`^I run "([^"]*)" in the worker's instance$`, iRunInTheWorkersInstance)
	ctx.Step(`^I run "([^"]*)" on the worker with "([^"]*)" set to "([^"]*)"$`, iRunOnTheWorkerWithEnv)
	ctx.Step(`^branch "([^"]*)" of repo "([^"]*)" in the dispatch instance is left only on the detached HEAD of worktree "([^"]*)"$`, branchIsLeftOnADetachedHead)
	ctx.Step(`^branch "([^"]*)" of repo "([^"]*)" in the dispatch instance is left only on the detached HEADs of worktrees "([^"]*)" and "([^"]*)"$`, branchIsLeftOnTwoDetachedHeads)
	ctx.Step(`^a worktree of repo "([^"]*)" in the dispatch instance is made at the tip of branch "([^"]*)" of repo "([^"]*)" and its directory removed$`, aGoneWorktreeAtTheTipOf)
	ctx.Step(`^I run "([^"]*)" on the worker, naming the gone worktree$`, iRunOnTheWorkerNamingTheGoneWorktree)
	ctx.Step(`^I run "([^"]*)" in the worker's instance, naming the gone worktree$`, iRunInTheWorkersInstanceNamingTheGoneWorktree)
	ctx.Step(`^the worker's instance directory is gone$`, theWorkersInstanceDirectoryIsGone)
	ctx.Step(`^a stale release file is left for instance "([^"]*)"$`, aStaleReleaseFileIsLeft)
	ctx.Step(`^the release file of instance "([^"]*)" is gone$`, theReleaseFileIsGone)
	ctx.After(func(ctx context.Context, _ *godog.Scenario, err error) (context.Context, error) {
		if f, ok := ctx.Value(fakeForgeKey{}).(*fakeForge); ok {
			f.srv.Close()
		}
		return ctx, err
	})
}

type fakeForgeKey struct{}

// fakeForge is a GitHub API that knows one repository, backed by a bare
// repository on the local git server.
type fakeForge struct {
	srv      *httptest.Server
	bare     string // the bare repository's path
	fullName string // owner/repo

	mu    sync.Mutex
	pulls map[int]fakePull
	log   []string
	// unknown422 answers a compare naming a commit the bare repository
	// doesn't hold with 422, as GitHub does for some unknown commits,
	// instead of 404.
	unknown422 bool
	// pullStatus answers a read of the pull request it names with that
	// status and no body, ahead of anything else the forge knows of it.
	pullStatus map[int]int
}

type fakePull struct {
	merged  bool
	baseSHA string
	headSHA string
	// baseRef is the branch the pull request merged into; empty is main.
	baseRef string
}

func forgeFrom(ctx context.Context) (*fakeForge, error) {
	f, ok := ctx.Value(fakeForgeKey{}).(*fakeForge)
	if !ok {
		return nil, fmt.Errorf("no fake forge is running")
	}
	return f, nil
}

var (
	forgePullRe    = regexp.MustCompile(`^/repos/([^/]+/[^/]+)/pulls/(\d+)$`)
	forgeCompareRe = regexp.MustCompile(`^/repos/([^/]+/[^/]+)/compare/([0-9a-f]{40})\.\.\.([0-9a-f]{40})$`)
)

func (f *fakeForge) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.log = append(f.log, r.Method+" "+r.URL.Path)
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if m := forgePullRe.FindStringSubmatch(r.URL.Path); m != nil && m[1] == f.fullName {
		n, _ := strconv.Atoi(m[2])
		f.mu.Lock()
		p, ok := f.pulls[n]
		status := f.pullStatus[n]
		f.mu.Unlock()
		if status != 0 {
			http.Error(w, `{"message":"forced by the test"}`, status)
			return
		}
		if !ok {
			http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
			return
		}
		baseRef := p.baseRef
		if baseRef == "" {
			baseRef = "main"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"number": n,
			"merged": p.merged,
			"base": map[string]any{
				"ref": baseRef,
				"sha": p.baseSHA,
				"repo": map[string]any{
					"full_name":      f.fullName,
					"default_branch": "main",
				},
			},
			"head": map[string]any{"sha": p.headSHA},
		})
		return
	}
	if m := forgeCompareRe.FindStringSubmatch(r.URL.Path); m != nil && m[1] == f.fullName {
		base, head := m[2], m[3]
		f.mu.Lock()
		unknownStatus, unknownBody := http.StatusNotFound, `{"message":"Not Found"}`
		if f.unknown422 {
			unknownStatus, unknownBody = http.StatusUnprocessableEntity, `{"message":"No common ancestor"}`
		}
		f.mu.Unlock()
		if _, err := proofGit(f.bare, "cat-file", "-e", base+"^{commit}"); err != nil {
			http.Error(w, unknownBody, unknownStatus)
			return
		}
		if _, err := proofGit(f.bare, "cat-file", "-e", head+"^{commit}"); err != nil {
			http.Error(w, unknownBody, unknownStatus)
			return
		}
		status := "diverged"
		switch {
		case base == head:
			status = "identical"
		case isAncestorIn(f.bare, base, head):
			status = "ahead"
		case isAncestorIn(f.bare, head, base):
			status = "behind"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"status": status})
		return
	}
	http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
}

func isAncestorIn(dir, a, b string) bool {
	_, err := proofGit(dir, "merge-base", "--is-ancestor", a, b)
	return err == nil
}

func bareRepoPath(s *testState, source string) (string, error) {
	u, ok := s.repoURLs[source]
	if !ok {
		return "", fmt.Errorf("no source repo %q", source)
	}
	p, ok := strings.CutPrefix(u, "file://")
	if !ok {
		return "", fmt.Errorf("source repo %q is not a file URL: %s", source, u)
	}
	return p, nil
}

// repoHasItsOriginAtSourceRepo points the clone's origin at the bare
// repository itself. The scan's network calls read the clone's own origin
// with no global git configuration, so the sandbox's insteadOf that cloned
// it doesn't reach them.
func repoHasItsOriginAtSourceRepo(ctx context.Context, repo, source string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	dir, err := instanceRepo(ctx, repo)
	if err != nil {
		return ctx, err
	}
	u, ok := s.repoURLs[source]
	if !ok {
		return ctx, fmt.Errorf("no source repo %q", source)
	}
	_, err = proofGit(dir, "remote", "set-url", "origin", u)
	return ctx, err
}

func aFakeForgeServes(ctx context.Context, source, fullName string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	bare, err := bareRepoPath(s, source)
	if err != nil {
		return ctx, err
	}
	f := &fakeForge{bare: bare, fullName: fullName, pulls: map[int]fakePull{}, pullStatus: map[int]int{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.handle))
	s.envOverrides["NIWA_GITHUB_API_URL"] = f.srv.URL
	s.envOverrides["GITHUB_TOKEN"] = "fake-forge-token"
	s.envOverrides["GH_TOKEN"] = ""
	return context.WithValue(ctx, fakeForgeKey{}, f), nil
}

// branchIsPushedAndSquashMerged makes the shape a squash merge leaves: the
// branch gets a commit that writes a line and is pushed with an upstream; a
// later commit on the pull request rewrites the same line; main gets the
// pull request squashed into one commit; the remote branch is deleted. The
// branch's own commit is then in no remote branch, and main doesn't hold its
// content, but it is an ancestor of the pull request's last head.
func branchIsPushedAndSquashMerged(ctx context.Context, branch, repo string, n int) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	f, err := forgeFrom(ctx)
	if err != nil {
		return ctx, err
	}
	dir, err := instanceRepo(ctx, repo)
	if err != nil {
		return ctx, err
	}
	if err := os.WriteFile(filepath.Join(dir, "squashed.txt"), []byte("first version\n"), 0o644); err != nil {
		return ctx, err
	}
	for _, args := range [][]string{
		{"checkout", "-q", "-b", branch},
		{"add", "squashed.txt"},
		{"commit", "-q", "-m", "first version"},
		{"push", "-q", "-u", "origin", branch},
	} {
		if _, err := proofGit(dir, args...); err != nil {
			return ctx, err
		}
	}
	baseSHA, err := proofGit(f.bare, "rev-parse", "refs/heads/main")
	if err != nil {
		return ctx, err
	}

	scratch, err := os.MkdirTemp(s.tmpDir, "squash-")
	if err != nil {
		return ctx, err
	}
	if _, err := proofGit(scratch, "clone", "-q", "file://"+f.bare, "work"); err != nil {
		return ctx, err
	}
	work := filepath.Join(scratch, "work")
	if _, err := proofGit(work, "checkout", "-q", branch); err != nil {
		return ctx, err
	}
	if err := os.WriteFile(filepath.Join(work, "squashed.txt"), []byte("second version\n"), 0o644); err != nil {
		return ctx, err
	}
	if _, err := proofGit(work, "commit", "-q", "-am", "second version"); err != nil {
		return ctx, err
	}
	headSHA, err := proofGit(work, "rev-parse", "HEAD")
	if err != nil {
		return ctx, err
	}
	for _, args := range [][]string{
		{"push", "-q", "origin", fmt.Sprintf("HEAD:refs/pull/%d/head", n)},
		{"checkout", "-q", "main"},
		{"merge", "-q", "--squash", headSHA},
		{"commit", "-q", "-m", fmt.Sprintf("squashed pull request %d", n)},
		{"push", "-q", "origin", "main"},
		{"push", "-q", "origin", "--delete", branch},
	} {
		if _, err := proofGit(work, args...); err != nil {
			return ctx, err
		}
	}
	f.mu.Lock()
	f.pulls[n] = fakePull{merged: true, baseSHA: baseSHA, headSHA: headSHA}
	f.mu.Unlock()
	return ctx, nil
}

// pullRequestIsOpen adds an unmerged pull request whose head is the
// branch's tip.
func pullRequestIsOpen(ctx context.Context, n int, branch, repo string) (context.Context, error) {
	f, err := forgeFrom(ctx)
	if err != nil {
		return ctx, err
	}
	dir, err := instanceRepo(ctx, repo)
	if err != nil {
		return ctx, err
	}
	head, err := proofGit(dir, "rev-parse", "refs/heads/"+branch)
	if err != nil {
		return ctx, err
	}
	base, err := proofGit(f.bare, "rev-parse", "refs/heads/main")
	if err != nil {
		return ctx, err
	}
	f.mu.Lock()
	f.pulls[n] = fakePull{merged: false, baseSHA: base, headSHA: head}
	f.mu.Unlock()
	return ctx, nil
}

// theFakeForgeSaw checks the forge's request log, from its last reset:
// exactly one read of pull request n and count compare calls. The log is
// cleared after the check.
func theFakeForgeSaw(ctx context.Context, n, count int) error {
	f, err := forgeFrom(ctx)
	if err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	pullPath := fmt.Sprintf("GET /repos/%s/pulls/%d", f.fullName, n)
	reads, compares := 0, 0
	for _, l := range f.log {
		switch {
		case l == pullPath:
			reads++
		case strings.HasPrefix(l, "GET /repos/"+f.fullName+"/compare/"):
			compares++
		}
	}
	if reads != 1 || compares != count {
		return fmt.Errorf("the fake forge saw %d reads of pull request %d and %d compare calls, want 1 and %d:\n%s", reads, n, compares, count, strings.Join(f.log, "\n"))
	}
	f.log = nil
	return nil
}

func branchIsDeleted(ctx context.Context, branch, repo, keep string) (context.Context, error) {
	dir, err := instanceRepo(ctx, repo)
	if err != nil {
		return ctx, err
	}
	if _, err := proofGit(dir, "checkout", "-q", keep); err != nil {
		return ctx, err
	}
	_, err = proofGit(dir, "branch", "-q", "-D", branch)
	return ctx, err
}

// lostChangeIsPushed finds the commit with the given subject in the log of
// HEAD, makes its change again on main and pushes that as branch to the
// repository the proof remote serves. The remote then has the change and none
// of the commits it was made on, and the clone gains no local branch.
func lostChangeIsPushed(ctx context.Context, subject, repo, branch, after string) (context.Context, error) {
	dir, err := instanceRepo(ctx, repo)
	if err != nil {
		return ctx, err
	}
	ids, err := proofGit(dir, "log", "-g", "--format=%H", "--fixed-strings", "--grep="+subject, "HEAD")
	if err != nil {
		return ctx, err
	}
	id, _, _ := strings.Cut(strings.TrimSpace(ids), "\n")
	if id == "" {
		return ctx, fmt.Errorf("the log of HEAD has no commit %q", subject)
	}
	g, err := gitServerFrom(ctx)
	if err != nil {
		return ctx, err
	}
	served, err := g.repoDir("acme/myapp.git")
	if err != nil {
		return ctx, err
	}
	for _, args := range [][]string{
		{"checkout", "-q", "--detach", "origin/main"},
		{"cherry-pick", id},
		{"push", "-q", served, "HEAD:refs/heads/" + branch},
		// A push by path moves no tracking branch; a push to proof would.
		{"update-ref", "refs/remotes/proof/" + branch, "HEAD"},
		{"checkout", "-q", after},
	} {
		if _, err := proofGit(dir, args...); err != nil {
			return ctx, err
		}
	}
	return ctx, nil
}

func theOutputNamesTheWorkersInstance(ctx context.Context) error {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	if !strings.Contains(s.stdout, "instance "+rs.instanceName) {
		return fmt.Errorf("the output doesn't name instance %s:\n%s", rs.instanceName, s.stdout)
	}
	return nil
}

// theServerServesTheForgesBranches copies the fake forge's branches, and
// nothing else, into a repository the https git server serves at path. The
// forge keeps each pull request's last head at refs/pull/<n>/head, which a
// proof remote's listing would show and hold the squash-merged branch by
// ancestry; the copy leaves them out, as a remote that doesn't advertise
// them would.
func theServerServesTheForgesBranches(ctx context.Context, path string) error {
	g, err := gitServerFrom(ctx)
	if err != nil {
		return err
	}
	f, err := forgeFrom(ctx)
	if err != nil {
		return err
	}
	dir, err := g.repoDir(path)
	if err != nil {
		return err
	}
	_, err = proofGit(f.bare, "push", "-q", dir, "refs/heads/*:refs/heads/*")
	return err
}

// branchMovesOn checks branch out and commits a change on it.
func branchMovesOn(ctx context.Context, branch, repo string) (context.Context, error) {
	dir, err := instanceRepo(ctx, repo)
	if err != nil {
		return ctx, err
	}
	if _, err := proofGit(dir, "checkout", "-q", branch); err != nil {
		return ctx, err
	}
	if err := os.WriteFile(filepath.Join(dir, "moved-on.txt"), []byte("later work\n"), 0o644); err != nil {
		return ctx, err
	}
	for _, args := range [][]string{{"add", "moved-on.txt"}, {"commit", "-q", "-m", "later work"}} {
		if _, err := proofGit(dir, args...); err != nil {
			return ctx, err
		}
	}
	return ctx, nil
}

// branchMovesBack checks branch out and resets it to its parent commit.
func branchMovesBack(ctx context.Context, branch, repo string) (context.Context, error) {
	dir, err := instanceRepo(ctx, repo)
	if err != nil {
		return ctx, err
	}
	for _, args := range [][]string{{"checkout", "-q", branch}, {"reset", "-q", "--hard", "HEAD~1"}} {
		if _, err := proofGit(dir, args...); err != nil {
			return ctx, err
		}
	}
	return ctx, nil
}

// pullRequestIsMergedInto adds a merged pull request whose base is
// baseRef, not the repository's default branch, and whose last head is the
// branch's tip.
func pullRequestIsMergedInto(ctx context.Context, n int, baseRef, branch, repo string) (context.Context, error) {
	f, err := forgeFrom(ctx)
	if err != nil {
		return ctx, err
	}
	dir, err := instanceRepo(ctx, repo)
	if err != nil {
		return ctx, err
	}
	head, err := proofGit(dir, "rev-parse", "refs/heads/"+branch)
	if err != nil {
		return ctx, err
	}
	base, err := proofGit(f.bare, "rev-parse", "refs/heads/main~1")
	if err != nil {
		return ctx, err
	}
	f.mu.Lock()
	f.pulls[n] = fakePull{merged: true, baseSHA: base, headSHA: head, baseRef: baseRef}
	f.mu.Unlock()
	return ctx, nil
}

// pullRequestIsMergedWithMainAsHead adds a merged pull request into main
// whose last head is main's tip and whose base is main's parent. A
// squash-merged branch's own commit isn't in that head's history.
func pullRequestIsMergedWithMainAsHead(ctx context.Context, n int) (context.Context, error) {
	f, err := forgeFrom(ctx)
	if err != nil {
		return ctx, err
	}
	head, err := proofGit(f.bare, "rev-parse", "refs/heads/main")
	if err != nil {
		return ctx, err
	}
	base, err := proofGit(f.bare, "rev-parse", "refs/heads/main~1")
	if err != nil {
		return ctx, err
	}
	f.mu.Lock()
	f.pulls[n] = fakePull{merged: true, baseSHA: base, headSHA: head}
	f.mu.Unlock()
	return ctx, nil
}

func theFakeForgeAnswers422(ctx context.Context) error {
	f, err := forgeFrom(ctx)
	if err != nil {
		return err
	}
	f.mu.Lock()
	f.unknown422 = true
	f.mu.Unlock()
	return nil
}

type notedCommitKey struct{}

// iNoteTheCommit keeps the branch's commit for a later output check, which
// can run after the instance holding the branch is gone.
func iNoteTheCommit(ctx context.Context, branch, repo string) (context.Context, error) {
	dir, err := instanceRepo(ctx, repo)
	if err != nil {
		return ctx, err
	}
	oid, err := proofGit(dir, "rev-parse", "refs/heads/"+branch)
	if err != nil {
		return ctx, err
	}
	return context.WithValue(ctx, notedCommitKey{}, strings.TrimSpace(oid)), nil
}

func theOutputContainsTheNotedCommit(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	oid, ok := ctx.Value(notedCommitKey{}).(string)
	if !ok || oid == "" {
		return fmt.Errorf("no commit was noted")
	}
	if !strings.Contains(s.stdout, oid) {
		return fmt.Errorf("the output doesn't hold commit %s:\n%s", oid, s.stdout)
	}
	return nil
}

// theOutputIsOneDocumentWhose checks that standard output is one JSON
// document of schema kind, and that the value at path, dot-separated keys
// with a number indexing an array, prints as want.
func theOutputIsOneDocumentWhose(ctx context.Context, kind, path, want string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(s.stdout), &doc); err != nil {
		return fmt.Errorf("the output isn't one JSON document: %v\n%s", err, s.stdout)
	}
	if doc["schema"] != kind {
		return fmt.Errorf("schema = %v; want %s:\n%s", doc["schema"], kind, s.stdout)
	}
	var v any = doc
	for _, key := range strings.Split(path, ".") {
		switch node := v.(type) {
		case map[string]any:
			v = node[key]
		case []any:
			i, err := strconv.Atoi(key)
			if err != nil || i < 0 || i >= len(node) {
				return fmt.Errorf("%s: no element %s:\n%s", path, key, s.stdout)
			}
			v = node[i]
		default:
			return fmt.Errorf("%s: %s isn't in the document:\n%s", path, key, s.stdout)
		}
	}
	if got := fmt.Sprint(v); got != want {
		return fmt.Errorf("%s = %s; want %s:\n%s", path, got, want, s.stdout)
	}
	return nil
}

func theFakeForgeAnswersPullWithStatus(ctx context.Context, n, status int) error {
	f, err := forgeFrom(ctx)
	if err != nil {
		return err
	}
	f.mu.Lock()
	f.pullStatus[n] = status
	f.mu.Unlock()
	return nil
}

// pullRequestIsMergedWithBranchAsHead adds a merged pull request into main
// whose last head is the branch's tip, pushed to the forge's
// refs/pull/<n>/head so its compare calls know the commit, and whose base is
// main's tip.
func pullRequestIsMergedWithBranchAsHead(ctx context.Context, n int, branch, repo string) (context.Context, error) {
	f, err := forgeFrom(ctx)
	if err != nil {
		return ctx, err
	}
	dir, err := instanceRepo(ctx, repo)
	if err != nil {
		return ctx, err
	}
	head, err := proofGit(dir, "rev-parse", "refs/heads/"+branch)
	if err != nil {
		return ctx, err
	}
	head = strings.TrimSpace(head)
	if _, err := proofGit(dir, "push", "-q", "file://"+f.bare, fmt.Sprintf("%s:refs/pull/%d/head", head, n)); err != nil {
		return ctx, err
	}
	base, err := proofGit(f.bare, "rev-parse", "refs/heads/main")
	if err != nil {
		return ctx, err
	}
	f.mu.Lock()
	f.pulls[n] = fakePull{merged: true, baseSHA: strings.TrimSpace(base), headSHA: head}
	f.mu.Unlock()
	return ctx, nil
}

// theFakeForgeSawNoRequest checks the forge's request log, from its last
// reset, is empty.
func theFakeForgeSawNoRequest(ctx context.Context) error {
	f, err := forgeFrom(ctx)
	if err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.log) != 0 {
		return fmt.Errorf("the fake forge saw requests:\n%s", strings.Join(f.log, "\n"))
	}
	return nil
}

// iRunInTheWorkersInstance runs command with the worker's identifiers filled
// in from the worker's instance directory, as a session working there would.
// The dispatch variables stay stripped, so only the working directory places
// the command inside the instance.
func iRunInTheWorkersInstance(ctx context.Context, command string) (context.Context, error) {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return ctx, err
	}
	return ctx, runNiwa(s, rs.instancePath, fillWorkerPlaceholders(rs, command))
}

// iRunOnTheWorkerWithEnv runs command from the workspace root, as "on the
// worker" does, with one variable set for this command only: a dispatched
// session's NIWA_DISPATCH_ID, say, which the suite otherwise strips.
func iRunOnTheWorkerWithEnv(ctx context.Context, command, name, value string) (context.Context, error) {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return ctx, err
	}
	prev, had := s.envOverrides[name]
	s.envOverrides[name] = fillWorkerPlaceholders(rs, value)
	defer func() {
		if had {
			s.envOverrides[name] = prev
		} else {
			delete(s.envOverrides, name)
		}
	}()
	return ctx, runNiwa(s, s.workspaceRoot, fillWorkerPlaceholders(rs, command))
}

// branchIsLeftOnADetachedHead adds a linked worktree at <instance>/<wt>
// detached at the branch's tip, then deletes the branch and prunes the
// remote-tracking refs of branches the remote no longer has, so that
// worktree's detached HEAD alone holds the commit.
func branchIsLeftOnADetachedHead(ctx context.Context, branch, repo, wt string) (context.Context, error) {
	return branchIsLeftOnDetachedHeads(ctx, branch, repo, wt)
}

// branchIsLeftOnTwoDetachedHeads is branchIsLeftOnADetachedHead with two
// worktrees detached at the branch's tip, so a release of one can be told
// apart from a release of both.
func branchIsLeftOnTwoDetachedHeads(ctx context.Context, branch, repo, wt, wt2 string) (context.Context, error) {
	return branchIsLeftOnDetachedHeads(ctx, branch, repo, wt, wt2)
}

// branchIsLeftOnDetachedHeads adds a worktree detached at the tip of branch
// for each of wts, relative to the dispatch instance, then deletes the
// branch, with main checked out, and prunes origin's remote-tracking refs.
func branchIsLeftOnDetachedHeads(ctx context.Context, branch, repo string, wts ...string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	inst, err := dispatchInstanceForStep(s)
	if err != nil {
		return ctx, err
	}
	dir, err := instanceRepo(ctx, repo)
	if err != nil {
		return ctx, err
	}
	tip, err := proofGit(dir, "rev-parse", "refs/heads/"+branch)
	if err != nil {
		return ctx, err
	}
	var steps [][]string
	for _, wt := range wts {
		steps = append(steps, []string{"worktree", "add", "-q", "--detach", filepath.Join(inst, filepath.FromSlash(wt)), tip})
	}
	for _, args := range append(steps, [][]string{
		{"checkout", "-q", "main"},
		{"branch", "-q", "-D", branch},
		{"remote", "prune", "origin"},
	}...) {
		if _, err := proofGit(dir, args...); err != nil {
			return ctx, err
		}
	}
	return ctx, nil
}

type goneWorktreeKey struct{}

// goneWorktree is the session worktree aGoneWorktreeAtTheTipOf made: the
// id niwa worktree create printed and its branch.
type goneWorktree struct {
	id, branch string
}

// aGoneWorktreeAtTheTipOf creates a session worktree of repo in the dispatch
// instance with niwa worktree create, moves its branch to the tip of branch
// in repo dir, and removes its directory by hand, leaving its record Active.
func aGoneWorktreeAtTheTipOf(ctx context.Context, repo, branch, dirRepo string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	inst, err := dispatchInstanceForStep(s)
	if err != nil {
		return ctx, err
	}
	dir, err := instanceRepo(ctx, dirRepo)
	if err != nil {
		return ctx, err
	}
	tip, err := proofGit(dir, "rev-parse", "refs/heads/"+branch)
	if err != nil {
		return ctx, err
	}
	if err := runNiwa(s, inst, fmt.Sprintf("niwa worktree create %s release-gone", repo)); err != nil {
		return ctx, err
	}
	if s.exitCode != 0 {
		return ctx, fmt.Errorf("niwa worktree create exit=%d\nstdout:\n%s\nstderr:\n%s", s.exitCode, s.stdout, s.stderr)
	}
	m := sessionCreateRE.FindStringSubmatch(s.stdout)
	if m == nil {
		return ctx, fmt.Errorf("could not parse worktree create output: %q", s.stdout)
	}
	id, wt := strings.TrimSpace(m[1]), strings.TrimSpace(m[2])
	if _, err := proofGit(wt, "reset", "-q", "--hard", tip); err != nil {
		return ctx, err
	}
	name, err := proofGit(wt, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return ctx, err
	}
	if err := os.RemoveAll(wt); err != nil {
		return ctx, err
	}
	return context.WithValue(ctx, goneWorktreeKey{}, goneWorktree{id: id, branch: name}), nil
}

// fillGoneWorktree fills {worktree-id} and {worktree-branch} with the gone
// worktree's id and branch, and the worker's placeholders.
func fillGoneWorktree(ctx context.Context, rs *retaskScenario, command string) (string, error) {
	g, ok := ctx.Value(goneWorktreeKey{}).(goneWorktree)
	if !ok {
		return "", fmt.Errorf("no gone worktree was made")
	}
	command = strings.NewReplacer("{worktree-id}", g.id, "{worktree-branch}", g.branch).Replace(command)
	return fillWorkerPlaceholders(rs, command), nil
}

func iRunOnTheWorkerNamingTheGoneWorktree(ctx context.Context, command string) (context.Context, error) {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return ctx, err
	}
	cmd, err := fillGoneWorktree(ctx, rs, command)
	if err != nil {
		return ctx, err
	}
	return ctx, runNiwa(s, s.workspaceRoot, cmd)
}

func iRunInTheWorkersInstanceNamingTheGoneWorktree(ctx context.Context, command string) (context.Context, error) {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return ctx, err
	}
	cmd, err := fillGoneWorktree(ctx, rs, command)
	if err != nil {
		return ctx, err
	}
	return ctx, runNiwa(s, rs.instancePath, cmd)
}

func theWorkersInstanceDirectoryIsGone(ctx context.Context) error {
	_, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	if _, err := os.Stat(rs.instancePath); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%s should be gone (stat: %v)", rs.instancePath, err)
	}
	return nil
}

// aStaleReleaseFileIsLeft writes a release file for instance in niwa's host
// store, as an earlier instance of that name would have left it.
func aStaleReleaseFileIsLeft(ctx context.Context, instance string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	p := release.FilePath(s.homeDir, s.workspaceRoot, instance)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(`{"schema":"stale"}`+"\n"), 0o600)
}

func theReleaseFileIsGone(ctx context.Context, instance string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	p := release.FilePath(s.homeDir, s.workspaceRoot, instance)
	if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("release file %s should be gone (stat: %v)", p, err)
	}
	return nil
}
