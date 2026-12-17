package functional

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/cucumber/godog"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/reviewhead"
	"github.com/tsukumogami/niwa/internal/watch"
)

// Steps for the review-head scenarios: they read the staged record a watch
// pass wrote to find a review's instance and session, then check, damage and
// extend the review-head record and the review instance's pr-clone.

func registerReviewHeadSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^I note the staged review of "([^"]*)"$`, iNoteTheStagedReview)
	ctx.Step(`^the review-head record of the noted review holds the pull-request head of "([^"]*)"$`, theReviewHeadRecordHoldsPRHead)
	ctx.Step(`^the review-head record of the noted review exists with mode 0600$`, theReviewHeadRecordExists)
	ctx.Step(`^the noted review's session is deleted from the Agent View$`, theNotedReviewsSessionIsDeleted)
	ctx.Step(`^the noted review instance still exists$`, theNotedReviewInstanceStillExists)
	ctx.Step(`^the noted review instance is gone$`, theNotedReviewInstanceIsGone)
	ctx.Step(`^the noted review instance is aged past the backstop TTL$`, theNotedReviewInstanceIsAged)
	ctx.Step(`^the reviewer commits in the noted review's pr-clone$`, theReviewerCommitsInPRClone)
	ctx.Step(`^the output names the reviewer's commit$`, theOutputNamesTheReviewersCommit)
	ctx.Step(`^the noted review's review-head record is deleted$`, theReviewHeadRecordIsDeleted)
	ctx.Step(`^the noted review's review-head record is replaced with garbage$`, theReviewHeadRecordIsGarbage)
	ctx.Step(`^the workspace's review-heads path is a regular file$`, theReviewHeadsPathIsAFile)
	ctx.Step(`^no review instance's pr-clone holds the pull-request head of "([^"]*)"$`, noPRCloneHoldsPRHead)
}

type notedReview struct {
	instance string
	session  string
	commit   string // the reviewer's commit, once made
}

var notedReviews sync.Map // *testState -> *notedReview

func noted(ctx context.Context) (*testState, *notedReview, error) {
	s := getState(ctx)
	if s == nil {
		return nil, nil, fmt.Errorf("no test state")
	}
	v, ok := notedReviews.Load(s)
	if !ok {
		return s, nil, fmt.Errorf("no staged review noted")
	}
	return s, v.(*notedReview), nil
}

func iNoteTheStagedReview(ctx context.Context, request string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	dir := filepath.Join(s.workspaceRoot, ".niwa", "watch")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ctx, fmt.Errorf("reading the staged records: %w", err)
	}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		rec, err := watch.LoadStagedRecord(s.workspaceRoot, strings.TrimSuffix(e.Name(), ".json"))
		if err != nil {
			continue
		}
		if fmt.Sprintf("%s/%s#%d", rec.Owner, rec.Repo, rec.Number) != request {
			continue
		}
		if rec.InstancePath == "" || rec.SessionID == "" {
			return ctx, fmt.Errorf("staged record for %s has instance %q session %q", request, rec.InstancePath, rec.SessionID)
		}
		notedReviews.Store(s, &notedReview{instance: rec.InstancePath, session: rec.SessionID})
		s.cleanups = append(s.cleanups, func() { notedReviews.Delete(s) })
		return ctx, nil
	}
	return ctx, fmt.Errorf("no staged record for %s under %s", request, dir)
}

func reviewHeadFile(s *testState, n *notedReview) string {
	return reviewhead.FilePath(s.homeDir, s.workspaceRoot, filepath.Base(n.instance))
}

func theReviewHeadRecordHoldsPRHead(ctx context.Context, ownerRepo string) error {
	s, n, err := noted(ctx)
	if err != nil {
		return err
	}
	url, ok := s.repoURLs[ownerRepo]
	if !ok {
		return fmt.Errorf("no source repo %q", ownerRepo)
	}
	out, err := fixtureGitBare(strings.TrimPrefix(url, "file://"), "rev-parse", "refs/heads/main")
	if err != nil {
		return fmt.Errorf("reading the head: %w\n%s", err, out)
	}
	want := strings.TrimSpace(string(out))
	path := reviewHeadFile(s, n)
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("reading the review-head record: %w", err)
	}
	var doc struct {
		Schema string `json:"schema"`
		Heads  []struct {
			Repo   string `json:"repo"`
			Commit string `json:"commit"`
		} `json:"heads"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("decoding %s: %w", path, err)
	}
	if doc.Schema != "niwa.review-heads/v1" || len(doc.Heads) != 1 ||
		doc.Heads[0].Repo != "pr-clone" || doc.Heads[0].Commit != want {
		return fmt.Errorf("want one head pr-clone at %s, got:\n%s", want, data)
	}
	return nil
}

func theReviewHeadRecordExists(ctx context.Context) error {
	s, n, err := noted(ctx)
	if err != nil {
		return err
	}
	fi, err := os.Stat(reviewHeadFile(s, n))
	if err != nil {
		return fmt.Errorf("the review-head record: %w", err)
	}
	if fi.Mode().Perm() != 0o600 {
		return fmt.Errorf("the review-head record has mode %v, want 0600", fi.Mode().Perm())
	}
	return nil
}

func theNotedReviewsSessionIsDeleted(ctx context.Context) (context.Context, error) {
	_, n, err := noted(ctx)
	if err != nil {
		return ctx, err
	}
	return theDispatchSessionIsDeleted(ctx, n.session)
}

func theNotedReviewInstanceStillExists(ctx context.Context) error {
	_, n, err := noted(ctx)
	if err != nil {
		return err
	}
	if _, err := os.Stat(n.instance); err != nil {
		return fmt.Errorf("the review instance should still exist: %w", err)
	}
	return nil
}

func theNotedReviewInstanceIsGone(ctx context.Context) error {
	s, n, err := noted(ctx)
	if err != nil {
		return err
	}
	if _, err := os.Stat(n.instance); err == nil {
		return fmt.Errorf("the review instance %s should be gone\nstdout:\n%s\nstderr:\n%s", n.instance, s.stdout, s.stderr)
	}
	return nil
}

func theReviewerCommitsInPRClone(ctx context.Context) error {
	_, n, err := noted(ctx)
	if err != nil {
		return err
	}
	clone := filepath.Join(n.instance, "pr-clone")
	if out, err := fixtureGitCommit(clone, "commit", "--allow-empty", "-m", "reviewer note"); err != nil {
		return fmt.Errorf("committing in %s: %w\n%s", clone, err, out)
	}
	out, err := fixtureGitWorkTree(clone, "rev-parse", "HEAD")
	if err != nil {
		return fmt.Errorf("reading HEAD: %w\n%s", err, out)
	}
	n.commit = strings.TrimSpace(string(out))
	return nil
}

func theOutputNamesTheReviewersCommit(ctx context.Context) error {
	s, n, err := noted(ctx)
	if err != nil {
		return err
	}
	if n.commit == "" {
		return fmt.Errorf("no reviewer commit made")
	}
	if !strings.Contains(s.stdout+s.stderr, n.commit) {
		return fmt.Errorf("the output doesn't name %s:\n%s\n%s", n.commit, s.stdout, s.stderr)
	}
	return nil
}

func theReviewHeadRecordIsDeleted(ctx context.Context) error {
	s, n, err := noted(ctx)
	if err != nil {
		return err
	}
	return os.Remove(reviewHeadFile(s, n))
}

func theReviewHeadRecordIsGarbage(ctx context.Context) error {
	s, n, err := noted(ctx)
	if err != nil {
		return err
	}
	path := reviewHeadFile(s, n)
	if err := os.WriteFile(path, []byte("not json at all\n"), 0o600); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}

// theReviewHeadsPathIsAFile makes the review-heads directory unmakeable by
// putting a regular file where it goes, in the workspace's host key directory.
func theReviewHeadsPathIsAFile(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	dir := hostdir.ReviewHeadsDir(s.homeDir, s.workspaceRoot)
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return err
	}
	return os.WriteFile(dir, []byte("in the way\n"), 0o600)
}

func noPRCloneHoldsPRHead(ctx context.Context, ownerRepo string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	url, ok := s.repoURLs[ownerRepo]
	if !ok {
		return fmt.Errorf("no source repo %q", ownerRepo)
	}
	out, err := fixtureGitBare(strings.TrimPrefix(url, "file://"), "rev-parse", "refs/heads/main")
	if err != nil {
		return fmt.Errorf("reading the head: %w\n%s", err, out)
	}
	head := strings.TrimSpace(string(out))
	matches, _ := filepath.Glob(filepath.Join(s.workspaceRoot, "*", "pr-clone"))
	for _, clone := range matches {
		if _, err := fixtureGitWorkTree(clone, "cat-file", "-e", head+"^{commit}"); err == nil {
			return fmt.Errorf("%s holds the pull-request head %s", clone, head)
		}
	}
	return nil
}

// theNotedReviewInstanceIsAged backdates the instance directory past the
// dispatch backstop's TTL. A review instance has no session mapping, so reap
// reaches it through the backstop, which spares an instance younger than the
// TTL.
func theNotedReviewInstanceIsAged(ctx context.Context) error {
	_, n, err := noted(ctx)
	if err != nil {
		return err
	}
	_ = os.Remove(filepath.Join(n.instance, ".niwa", "dispatch-pending"))
	old := time.Now().Add(-2 * time.Hour)
	return os.Chtimes(n.instance, old, old)
}
