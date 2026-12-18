package functional

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/cucumber/godog"
)

// Steps for the review session role scenarios: a staged review lists as a
// pr-reviewer row in niwa sessions, built from its staged record, and the
// watch pass brings the row's facts up to date.

func registerWatchSessionRolesSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^the staged review of "([^"]*)" has finished its turn$`, theStagedReviewHasFinishedItsTurn)
	ctx.Step(`^the staged review of "([^"]*)" has written a draft$`, theStagedReviewHasWrittenADraft)
	ctx.Step(`^the fake GitHub is stopped$`, theFakeGitHubIsStopped)
	ctx.Step(`^the fake GitHub moves every PR's head to "([^"]*)"$`, theFakeGitHubMovesEveryHead)
	ctx.Step(`^a staged review record for "([^"]*)" written before review facts were kept$`, anOldShapeStagedReviewRecord)
	ctx.Step(`^the sessions JSON has a pr-reviewer row for "([^"]*)" with:$`, theSessionsJSONHasAReviewRow)
	ctx.Step(`^the sessions JSON has (\d+) rows? with session_role "none" and no review$`, theSessionsJSONHasRowsWithNoRole)
}

// stagedReviewRecord is the part of a staged record the steps read.
type stagedReviewRecord struct {
	Handle        string `json:"handle"`
	Owner         string `json:"owner"`
	Repo          string `json:"repo"`
	Number        int    `json:"number"`
	DraftPath     string `json:"draft_path"`
	InstancePath  string `json:"instance_path"`
	DispatchedSHA string `json:"dispatched_sha"`
	SessionID     string `json:"session_id"`
}

// findStagedReview reads the staged record of request (owner/repo#n) from
// the workspace root's staged store.
func findStagedReview(s *testState, request string) (stagedReviewRecord, error) {
	dir := filepath.Join(s.workspaceRoot, ".niwa", "watch")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return stagedReviewRecord{}, fmt.Errorf("reading the staged store: %w", err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return stagedReviewRecord{}, err
		}
		var rec stagedReviewRecord
		if json.Unmarshal(data, &rec) != nil {
			continue
		}
		if fmt.Sprintf("%s/%s#%d", rec.Owner, rec.Repo, rec.Number) == request {
			return rec, nil
		}
	}
	return stagedReviewRecord{}, fmt.Errorf("no staged record for %s in %s", request, dir)
}

// theStagedReviewHasFinishedItsTurn rewrites the review session's job entry
// as Claude Code leaves a background session that ended its turn: done,
// idle, nothing in flight, still rooted in the instance.
func theStagedReviewHasFinishedItsTurn(ctx context.Context, request string) (context.Context, error) {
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
	dir := filepath.Join(s.homeDir, ".claude", "jobs", rec.SessionID[:8])
	state, err := json.Marshal(map[string]any{
		"sessionId": rec.SessionID, "template": "bg", "state": "done", "tempo": "idle",
		"cwd": rec.InstancePath, "inFlight": map[string]any{"tasks": 0},
	})
	if err != nil {
		return ctx, err
	}
	if err := os.WriteFile(filepath.Join(dir, "state.json"), state, 0o644); err != nil {
		return ctx, fmt.Errorf("rewriting the job entry: %w", err)
	}
	return ctx, nil
}

// theStagedReviewHasWrittenADraft writes a draft where the review's record
// says its draft goes.
func theStagedReviewHasWrittenADraft(ctx context.Context, request string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	rec, err := findStagedReview(s, request)
	if err != nil {
		return ctx, err
	}
	path := rec.DraftPath
	if path == "" {
		path = filepath.Join(rec.InstancePath, "watch-review-draft.md")
	}
	if err := os.WriteFile(path, []byte("Looks good.\n"), 0o644); err != nil {
		return ctx, fmt.Errorf("writing the draft: %w", err)
	}
	return ctx, nil
}

func theFakeGitHubIsStopped(ctx context.Context) (context.Context, error) {
	s := getState(ctx)
	if s == nil || s.reviewFake == nil {
		return ctx, fmt.Errorf("no review fake GitHub is running")
	}
	s.reviewFake.srv.Close()
	return ctx, nil
}

func theFakeGitHubMovesEveryHead(ctx context.Context, head string) (context.Context, error) {
	s := getState(ctx)
	if s == nil || s.reviewFake == nil {
		return ctx, fmt.Errorf("no review fake GitHub is running")
	}
	s.reviewFake.moveHead(head)
	return ctx, nil
}

// anOldShapeStagedReviewRecord writes a staged review record holding only
// the fields records had before review facts were kept, for an instance
// that is gone.
func anOldShapeStagedReviewRecord(ctx context.Context, request string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	ownerRepo, num, ok := strings.Cut(request, "#")
	owner, repo, ok2 := strings.Cut(ownerRepo, "/")
	if !ok || !ok2 {
		return ctx, fmt.Errorf("want owner/repo#n, got %q", request)
	}
	handle := fmt.Sprintf("watch_%s_%s_%s", owner, repo, num)
	inst := filepath.Join(s.workspaceRoot, "gone-review")
	rec := fmt.Sprintf(`{
  "handle": %q,
  "owner": %q,
  "repo": %q,
  "number": %s,
  "url": "https://github.com/%s/%s/pull/%s",
  "draft_path": %q,
  "instance_path": %q,
  "dispatched_sha": "0123456789abcdef0123456789abcdef01234567",
  "state": "fresh"
}
`, handle, owner, repo, num, owner, repo, num, filepath.Join(inst, "watch-review-draft.md"), inst)
	dir := filepath.Join(s.workspaceRoot, ".niwa", "watch")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ctx, err
	}
	if err := os.WriteFile(filepath.Join(dir, handle+".json"), []byte(rec), 0o644); err != nil {
		return ctx, err
	}
	return ctx, nil
}

// sessionsListRows decodes the sessions of the last niwa.session.list/v1
// document.
func sessionsListRows(s *testState) ([]map[string]any, error) {
	var doc struct {
		Schema   string           `json:"schema"`
		Sessions []map[string]any `json:"sessions"`
	}
	if err := json.Unmarshal([]byte(s.stdout), &doc); err != nil {
		return nil, fmt.Errorf("decoding the sessions JSON: %w\n%s", err, s.stdout)
	}
	if doc.Schema != "niwa.session.list/v1" {
		return nil, fmt.Errorf("schema %q:\n%s", doc.Schema, s.stdout)
	}
	return doc.Sessions, nil
}

// theSessionsJSONHasAReviewRow checks the one pr-reviewer row for request:
// each table row names a field of its review object (or dispatch_role, or
// mode.value / mode.set_by) and the value it must hold. "<present>" accepts
// any non-empty value.
func theSessionsJSONHasAReviewRow(ctx context.Context, request string, table *godog.Table) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	rows, err := sessionsListRows(s)
	if err != nil {
		return err
	}
	var found map[string]any
	for _, r := range rows {
		review, _ := r["review"].(map[string]any)
		if r["session_role"] == "pr-reviewer" && review != nil && review["request"] == request {
			if found != nil {
				return fmt.Errorf("%s lists more than once:\n%s", request, s.stdout)
			}
			found = r
		}
	}
	if found == nil {
		return fmt.Errorf("no pr-reviewer row for %s:\n%s", request, s.stdout)
	}
	review := found["review"].(map[string]any)
	mode, _ := found["mode"].(map[string]any)
	for _, row := range table.Rows {
		field, want := row.Cells[0].Value, row.Cells[1].Value
		var got any
		switch {
		case field == "dispatch_role":
			got = found["dispatch_role"]
		case strings.HasPrefix(field, "mode."):
			got = mode[strings.TrimPrefix(field, "mode.")]
		default:
			got = review[field]
		}
		gotS := fmt.Sprint(got)
		if got == nil {
			gotS = ""
		}
		if want == "<present>" {
			if gotS == "" {
				return fmt.Errorf("%s: %s is empty:\n%s", request, field, s.stdout)
			}
			continue
		}
		if gotS != want {
			return fmt.Errorf("%s: %s = %q, want %q:\n%s", request, field, gotS, want, s.stdout)
		}
	}
	return nil
}

func theSessionsJSONHasRowsWithNoRole(ctx context.Context, n int) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	rows, err := sessionsListRows(s)
	if err != nil {
		return err
	}
	count := 0
	for _, r := range rows {
		if r["session_role"] == "none" {
			if r["review"] != nil {
				return fmt.Errorf("a row with no role has a review object:\n%s", s.stdout)
			}
			count++
		} else if r["session_role"] != "pr-reviewer" {
			return fmt.Errorf("a row has session_role %v:\n%s", r["session_role"], s.stdout)
		}
	}
	if count != n {
		return fmt.Errorf("%d rows with session_role none, want %d:\n%s", count, n, s.stdout)
	}
	return nil
}
