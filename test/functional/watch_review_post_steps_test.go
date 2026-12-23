package functional

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/cucumber/godog"
)

// Steps for niwa watch review open: the JSON draft a review session writes
// (the steps write it, since the review prompt doesn't ask for it yet), the
// files niwa must refuse to copy, staged records it must refuse to copy for,
// and the host store the copy lands in.

func registerWatchReviewPostSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^the GitHub token is a sentinel$`, theGitHubTokenIsASentinel)
	ctx.Step(`^the sentinel token is in no output and no file niwa keeps$`, theSentinelTokenIsNowhere)
	ctx.Step(`^Claude Code lists the session of the staged review of "([^"]*)" as (busy|not running)$`, claudeListsTheReviewAs)
	ctx.Step(`^the staged review of "([^"]*)" has written the JSON draft "([^"]*)"$`, theStagedReviewHasWrittenTheJSONDraft)
	ctx.Step(`^the JSON draft of the staged review of "([^"]*)" is (.+)$`, theJSONDraftIs)
	ctx.Step(`^the staged record of "([^"]*)" (records no commit for its draft|moved on to a newer commit|has a continuation pending)$`, theStagedRecordMovedOn)
	ctx.Step(`^the JSON field "([^"]*)" is the number (\d+)$`, theJSONFieldIsTheNumber)
	ctx.Step(`^the digest is the one sha256sum gives for "([^"]*)" with the body "([^"]*)"$`, theDigestIsTheOneSha256sumGives)
	ctx.Step(`^the captured draft of "([^"]*)" is a 0600 file in a 0700 directory of niwa's host store$`, theCapturedDraftIsPrivate)
	ctx.Step(`^no draft of "([^"]*)" is captured$`, noDraftIsCaptured)
	ctx.Step(`^I run "([^"]*)" from the instance of the staged review of "([^"]*)"$`, iRunFromTheReviewInstance)
	ctx.Step(`^I run "([^"]*)" as a staged session naming the staged review of "([^"]*)"$`, iRunAsAStagedSession)
	registerWatchReviewEditSteps(ctx)
}

const (
	sentinelToken = "SENTINEL-TOKEN-7be1"
	jsonDraftName = "watch-review-draft.json"
)

func theGitHubTokenIsASentinel(ctx context.Context) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	s.envOverrides["GITHUB_TOKEN"] = sentinelToken
	return ctx, nil
}

// theSentinelTokenIsNowhere searches the last command's output and every
// regular file under ~/.niwa and the workspace's own .niwa.
func theSentinelTokenIsNowhere(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	if s.envOverrides["GITHUB_TOKEN"] != sentinelToken {
		return fmt.Errorf("the commands don't run with the sentinel token, so its absence shows nothing")
	}
	if strings.Contains(s.stdout+s.stderr, sentinelToken) {
		return fmt.Errorf("the token was printed")
	}
	searched := 0
	for _, dir := range []string{filepath.Join(s.homeDir, ".niwa"), filepath.Join(s.workspaceRoot, ".niwa")} {
		err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() {
				return err
			}
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			searched++
			if strings.Contains(string(data), sentinelToken) {
				return fmt.Errorf("%s holds the token", p)
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	if searched == 0 {
		return fmt.Errorf("no file was searched")
	}
	return nil
}

// claudeListsTheReviewAs sets or removes the marker the fake claude lists a
// session's live process from.
func claudeListsTheReviewAs(ctx context.Context, request, status string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	rec, err := findStagedReview(s, request)
	if err != nil {
		return ctx, err
	}
	if len(rec.SessionID) < 8 {
		return ctx, fmt.Errorf("the staged record of %s holds no session id", request)
	}
	marker := filepath.Join(s.homeDir, ".claude", "jobs", rec.SessionID[:8], "running")
	if status == "busy" {
		return ctx, os.WriteFile(marker, nil, 0o644)
	}
	if err := os.Remove(marker); err != nil && !os.IsNotExist(err) {
		return ctx, err
	}
	return ctx, nil
}

// jsonDraft is a valid draft for commit with body and one line comment.
func jsonDraft(commit, body string) map[string]any {
	return map[string]any{
		"schema": "niwa.review-draft/v1", "reviewed_commit": commit, "verdict": "APPROVE", "body": body,
		"comments": []any{map[string]any{"path": "README.md", "line": 1, "side": "RIGHT", "body": "One."}},
	}
}

// putJSONDraft replaces the file at path with doc.
func putJSONDraft(path string, doc map[string]any) error {
	data, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

func theStagedReviewHasWrittenTheJSONDraft(ctx context.Context, request, body string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	rec, err := findStagedReview(s, request)
	if err != nil {
		return ctx, err
	}
	return ctx, putJSONDraft(filepath.Join(rec.InstancePath, jsonDraftName), jsonDraft(rec.DispatchedSHA, body))
}

// theJSONDraftIs puts what kind names where the review's JSON draft goes.
// Each link leads to a valid draft, so a copy that followed it would succeed.
func theJSONDraftIs(ctx context.Context, request, kind string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	rec, err := findStagedReview(s, request)
	if err != nil {
		return ctx, err
	}
	path := filepath.Join(rec.InstancePath, jsonDraftName)
	outside := filepath.Join(s.sandbox, "outside-draft.json")
	doc := jsonDraft(rec.DispatchedSHA, "Looks good.")
	switch kind {
	case "missing":
		return ctx, nil
	case "a symlink to a file outside the instance":
		if err := putJSONDraft(outside, doc); err != nil {
			return ctx, err
		}
		return ctx, os.Symlink(outside, path)
	case "a symlink to a file inside the instance":
		if err := putJSONDraft(filepath.Join(rec.InstancePath, "other.json"), doc); err != nil {
			return ctx, err
		}
		return ctx, os.Symlink("other.json", path)
	case "a hard link":
		if err := putJSONDraft(outside, doc); err != nil {
			return ctx, err
		}
		return ctx, os.Link(outside, path)
	case "a FIFO":
		return ctx, syscall.Mkfifo(path, 0o644)
	case "a directory":
		return ctx, os.Mkdir(path, 0o755)
	case "under an instance that is a symlink":
		moved := filepath.Join(s.sandbox, "moved-instance")
		if err := os.Rename(rec.InstancePath, moved); err != nil {
			return ctx, err
		}
		if err := putJSONDraft(filepath.Join(moved, jsonDraftName), doc); err != nil {
			return ctx, err
		}
		return ctx, os.Symlink(moved, rec.InstancePath)
	case "over the size cap":
		doc["body"] = strings.Repeat("x", 1<<20)
	case "not JSON":
		return ctx, os.WriteFile(path, []byte("Looks good.\n"), 0o644)
	case "a document with an unknown field":
		doc["approved_by"] = "me"
	case "a document with no reviewed_commit":
		delete(doc, "reviewed_commit")
	case "a document for another commit":
		doc["reviewed_commit"] = strings.Repeat("0", 40)
	default:
		return ctx, fmt.Errorf("unknown kind of draft %q", kind)
	}
	return ctx, putJSONDraft(path, doc)
}

// theStagedRecordMovedOn rewrites the review's staged record as change says.
func theStagedRecordMovedOn(ctx context.Context, request, change string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	rec, err := findStagedReview(s, request)
	if err != nil {
		return ctx, err
	}
	path := filepath.Join(s.workspaceRoot, ".niwa", "watch", rec.Handle+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		return ctx, err
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		return ctx, err
	}
	if doc["draft_epoch_sha"] != rec.DispatchedSHA {
		return ctx, fmt.Errorf("staging recorded draft_epoch_sha %v, want %s", doc["draft_epoch_sha"], rec.DispatchedSHA)
	}
	switch change {
	case "records no commit for its draft":
		delete(doc, "draft_epoch_sha")
	case "moved on to a newer commit":
		doc["dispatched_sha"] = strings.Repeat("a", 40)
	case "has a continuation pending":
		doc["continuation_halted"] = "busy"
	}
	if data, err = json.Marshal(doc); err != nil {
		return ctx, err
	}
	return ctx, os.WriteFile(path, data, 0o600)
}

func theJSONFieldIsTheNumber(ctx context.Context, path string, want int) error {
	_, doc, err := lastDocument(ctx)
	if err != nil {
		return err
	}
	if v, _ := field(doc, path); v != float64(want) {
		return fmt.Errorf("the document's %s is %v, want %d", path, v, want)
	}
	return nil
}

// theDigestIsTheOneSha256sumGives writes the canonical text out by hand, for
// the draft theStagedReviewHasWrittenTheJSONDraft writes, and hashes it with
// sha256sum, so niwa's own encoder is not what checks the digest.
func theDigestIsTheOneSha256sumGives(ctx context.Context, request, body string) error {
	s, doc, err := lastDocument(ctx)
	if err != nil {
		return err
	}
	if _, err := exec.LookPath("sha256sum"); err != nil {
		return skipBecause("sha256sum is not on PATH")
	}
	rec, err := findStagedReview(s, request)
	if err != nil {
		return err
	}
	text := "niwa.review-approval/v1\n" +
		`["acme/widget",7,"` + rec.DispatchedSHA + `","reviewer","COMMENT","` + body + `",` +
		`[{"path":"README.md","line":1,"side":"RIGHT","start_line":null,"start_side":null,"body":"One."}]]`
	cmd := exec.Command("sha256sum")
	cmd.Stdin = strings.NewReader(text)
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("sha256sum: %w", err)
	}
	want, _, _ := strings.Cut(string(out), " ")
	if doc["digest"] != want {
		return fmt.Errorf("the digest is %v, want %s", doc["digest"], want)
	}
	return nil
}

// capturedDrafts is every file in a review-drafts directory of niwa's host
// store.
func capturedDrafts(s *testState) ([]string, error) {
	return filepath.Glob(filepath.Join(s.homeDir, ".niwa", "w-*", "review-drafts", "*"))
}

func theCapturedDraftIsPrivate(ctx context.Context, request string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	rec, err := findStagedReview(s, request)
	if err != nil {
		return err
	}
	files, err := capturedDrafts(s)
	if err != nil {
		return err
	}
	if len(files) != 1 || filepath.Base(files[0]) != rec.Handle+".json" {
		return fmt.Errorf("the store holds %v, want only %s.json", files, rec.Handle)
	}
	for p, want := range map[string]os.FileMode{files[0]: 0o600, filepath.Dir(files[0]): 0o700} {
		fi, err := os.Lstat(p)
		if err != nil {
			return err
		}
		if fi.Mode().Perm() != want {
			return fmt.Errorf("%s has mode %o, want %o", p, fi.Mode().Perm(), want)
		}
	}
	return nil
}

func noDraftIsCaptured(ctx context.Context, request string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	files, err := capturedDrafts(s)
	if err != nil {
		return err
	}
	if len(files) != 0 {
		return fmt.Errorf("the store holds %v, want nothing for %s", files, request)
	}
	return nil
}

// runReviewCommand runs command, its review identifiers filled in, from cwd
// with extra added to the environment.
func runReviewCommand(s *testState, command, request, cwd string, extra ...string) error {
	filled, err := reviewPlaceholders(s, request, command)
	if err != nil {
		return err
	}
	argv, err := niwaArgv(s, filled)
	if err != nil {
		return err
	}
	run, err := runBounded(cwd, append(s.buildEnv(), extra...), argv, draftRunBound)
	s.stdout, s.stderr, s.exitCode, s.lastRunDuration = run.stdout, run.stderr, run.exitCode, run.took
	s.shellPwd = ""
	return err
}

func iRunFromTheReviewInstance(ctx context.Context, command, request string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	rec, err := findStagedReview(s, request)
	if err != nil {
		return ctx, err
	}
	return ctx, runReviewCommand(s, command, request, rec.InstancePath)
}

// iRunAsAStagedSession runs command with the variable a staged session
// carries, to show that it is refused.
func iRunAsAStagedSession(ctx context.Context, command, request string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	return ctx, runReviewCommand(s, command, request, s.workspaceRoot, "NIWA_STAGED_SESSION=1")
}
