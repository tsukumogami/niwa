package functional

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"github.com/cucumber/godog"
)

// Steps for the review session role scenarios: a staged review lists as a
// pr-reviewer row in niwa sessions, built from its staged record, and the
// watch pass brings the row's facts up to date.

func registerWatchSessionRolesSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^the staged review of "([^"]*)" has finished its turn$`, theStagedReviewHasFinishedItsTurn)
	ctx.Step(`^the staged review of "([^"]*)" is still working on its turn$`, theStagedReviewIsStillWorking)
	ctx.Step(`^the staged record of "([^"]*)" holds no session id$`, theStagedRecordHoldsNoSessionID)
	ctx.Step(`^a stub process is running in the instance of the staged review of "([^"]*)"$`, aStubProcessRunsInTheReviewInstance)
	ctx.Step(`^the stub process in the review's instance has ended$`, theStubProcessHasEnded)
	ctx.Step(`^stand-ins that log their arguments are first on PATH for "([^"]*)"$`, standInsThatLogArgumentsAreFirstOnPath)
	ctx.Step(`^the stand-ins logged "([^"]*)" and no process was given "([^"]*)"$`, theStandInsLoggedNoProcessGiven)
	ctx.Step(`^the staged review of "([^"]*)" has written a draft$`, theStagedReviewHasWrittenADraft)
	ctx.Step(`^the fake GitHub is stopped$`, theFakeGitHubIsStopped)
	ctx.Step(`^source repo "([^"]*)" gains a commit on main and the fake GitHub moves every PR's head to it$`, theSourceRepoGainsACommitEveryHeadMovesTo)
	ctx.Step(`^a staged review record for "([^"]*)" written before review facts were kept$`, anOldShapeStagedReviewRecord)
	ctx.Step(`^the staged record of "([^"]*)" is rewritten as it was kept before review facts$`, theStagedRecordIsRewrittenInTheOldShape)
	ctx.Step(`^the sessions JSON has a pr-reviewer row for "([^"]*)" with:$`, theSessionsJSONHasAReviewRow)
	ctx.Step(`^the sessions JSON has (\d+) rows? with session_role "none" and no review$`, theSessionsJSONHasRowsWithNoRole)
	ctx.Step(`^the sessions JSON has (\d+) rows? in all$`, theSessionsJSONHasRowsInAll)
	ctx.Step(`^the sessions table has (\d+) rows?$`, theSessionsTableHasRows)
	ctx.Step(`^the sessions table row holding "([^"]*)" has ROLE "([^"]*)"$`, theSessionsTableRowHasRole)
	registerWatchDraftSteps(ctx)
	registerWatchReviewPostSteps(ctx)
	registerReviewFollowupSteps(ctx)
	registerReviewNeedSteps(ctx)
	registerWatchDiscardSteps(ctx)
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
	return ctx, rewriteReviewJob(ctx, request, map[string]any{
		"state": "done", "tempo": "idle", "inFlight": map[string]any{"tasks": 0},
	})
}

// theStagedReviewIsStillWorking rewrites the review session's job entry as
// Claude Code shows a background session in the middle of a turn: running,
// active, one task in flight. It holds the resumed turn open until a later
// step finishes it.
func theStagedReviewIsStillWorking(ctx context.Context, request string) (context.Context, error) {
	return ctx, rewriteReviewJob(ctx, request, map[string]any{
		"state": "running", "tempo": "active", "inFlight": map[string]any{"tasks": 1},
	})
}

// rewriteReviewJob writes the job entry of request's review session with the
// given activity fields, still rooted in the instance.
func rewriteReviewJob(ctx context.Context, request string, activity map[string]any) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	rec, err := findStagedReview(s, request)
	if err != nil {
		return err
	}
	if len(rec.SessionID) < 8 {
		return fmt.Errorf("the staged record of %s holds no session id", request)
	}
	dir := filepath.Join(s.homeDir, ".claude", "jobs", rec.SessionID[:8])
	doc := map[string]any{"sessionId": rec.SessionID, "template": "bg", "cwd": rec.InstancePath}
	// The options Claude Code saved with the job stay as they were: a
	// session's activity changes, its saved options don't, and the review
	// guard compares them with the digest the stage recorded.
	if prev, err := os.ReadFile(filepath.Join(dir, "state.json")); err == nil {
		var old map[string]any
		if json.Unmarshal(prev, &old) == nil {
			if flags, ok := old["respawnFlags"]; ok {
				doc["respawnFlags"] = flags
			}
		}
	}
	for k, v := range activity {
		doc[k] = v
	}
	state, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "state.json"), state, 0o644); err != nil {
		return fmt.Errorf("rewriting the job entry: %w", err)
	}
	return nil
}

// theStagedRecordHoldsNoSessionID removes the session id and short id from
// request's staged record, as a pass leaves a review whose launch gave it no
// session id to capture.
func theStagedRecordHoldsNoSessionID(ctx context.Context, request string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	rec, err := findStagedReview(s, request)
	if err != nil {
		return ctx, err
	}
	return ctx, editStagedRecord(s, rec.Handle, func(doc map[string]any) {
		delete(doc, "session_id")
		delete(doc, "short_id")
	})
}

// editStagedRecord rewrites the staged record of handle through edit.
func editStagedRecord(s *testState, handle string, edit func(map[string]any)) error {
	path := filepath.Join(s.workspaceRoot, ".niwa", "watch", handle+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("decoding %s: %w", path, err)
	}
	edit(doc)
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(out, '\n'), 0o600)
}

// standInLogName is the file, in the scenario's sandbox, each argument-logging
// stand-in appends one line to per run: its name, then each argument, each
// after a unit separator.
const standInLogName = "stand-in-args.log"

// standInScript logs its name and arguments, then runs the next program of
// the same name on PATH after its own directory. A caller that runs the
// program with an environment of its own and no PATH, as niwa runs koto with
// exactly HOME, KOTO_HOME and KOTO_WORKFLOWS_DIR, leaves nothing to search,
// so the stand-in then runs the program that came next on the scenario's PATH
// when it was installed.
const standInScript = `#!/bin/sh
{
  printf '%%s' %q
  for a in "$@"; do printf '\037%%s' "$a"; done
  printf '\n'
} >> %q
IFS=:
for d in $PATH; do
  [ "$d" = %q ] && continue
  [ -x "$d/"%q ] && exec "$d/"%q "$@"
done
[ -x %q ] && exec %q "$@"
echo "stand-in: no "%q" after the stand-ins on PATH" >&2
exit 127
`

// standInsThatLogArgumentsAreFirstOnPath puts a stand-in for each named
// program found on the scenario's PATH into a directory placed first on it.
// Each logs its arguments and runs the real program, so a later step can see
// every argument the pass gave the programs it started. A name not on PATH
// gets no stand-in, so a missing program stays missing. Each stand-in keeps
// the program that comes next on PATH now, for a caller that runs it with no
// PATH.
func standInsThatLogArgumentsAreFirstOnPath(ctx context.Context, names string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	var path string
	for _, kv := range s.buildEnv() {
		if strings.HasPrefix(kv, "PATH=") {
			path = strings.TrimPrefix(kv, "PATH=")
		}
	}
	dir := filepath.Join(s.sandbox, "arg-stand-ins")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ctx, err
	}
	logPath := filepath.Join(s.sandbox, standInLogName)
	for _, name := range strings.Split(names, ",") {
		name = strings.TrimSpace(name)
		next := ""
		for _, d := range filepath.SplitList(path) {
			if d == dir || !filepath.IsAbs(d) {
				continue
			}
			if fi, err := os.Stat(filepath.Join(d, name)); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
				next = filepath.Join(d, name)
				break
			}
		}
		if next == "" {
			continue
		}
		script := fmt.Sprintf(standInScript, name, logPath, dir, name, name, next, next, name)
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
			return ctx, err
		}
	}
	if s.pathPrefix == "" {
		s.pathPrefix = dir
	} else {
		s.pathPrefix = dir + string(os.PathListSeparator) + s.pathPrefix
	}
	return ctx, nil
}

// theStandInsLoggedNoProcessGiven checks the stand-ins' log: each of the
// comma-separated names ran at least once, and no logged argument holds
// sentinel.
func theStandInsLoggedNoProcessGiven(ctx context.Context, names, sentinel string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	data, err := os.ReadFile(filepath.Join(s.sandbox, standInLogName))
	if err != nil {
		return fmt.Errorf("reading the stand-ins' log: %w", err)
	}
	ran := map[string]bool{}
	for _, line := range strings.Split(string(data), "\n") {
		if line == "" {
			continue
		}
		name, _, _ := strings.Cut(line, "\037")
		ran[name] = true
	}
	if strings.Contains(string(data), sentinel) {
		return fmt.Errorf("a process the pass started was given %q:\n%s", sentinel, data)
	}
	for _, name := range strings.Split(names, ",") {
		if name = strings.TrimSpace(name); !ran[name] {
			return fmt.Errorf("the stand-in for %s never ran; logged:\n%s", name, strings.ReplaceAll(string(data), "\037", " "))
		}
	}
	return nil
}

// reviewStubProcs holds each scenario's stub process running in a review's
// instance, keyed by the scenario's state.
var reviewStubProcs sync.Map

// aStubProcessRunsInTheReviewInstance starts a process whose working
// directory is the review's instance, the way a review session with no id
// niwa can name shows it is still working.
func aStubProcessRunsInTheReviewInstance(ctx context.Context, request string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	rec, err := findStagedReview(s, request)
	if err != nil {
		return ctx, err
	}
	cmd := exec.Command("sleep", "120")
	cmd.Dir = rec.InstancePath
	if err := cmd.Start(); err != nil {
		return ctx, fmt.Errorf("starting a stub process in %s: %w", rec.InstancePath, err)
	}
	reviewStubProcs.Store(s, cmd)
	s.cleanups = append(s.cleanups, func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		reviewStubProcs.Delete(s)
	})
	return ctx, nil
}

func theStubProcessHasEnded(ctx context.Context) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	v, ok := reviewStubProcs.Load(s)
	if !ok {
		return ctx, fmt.Errorf("no stub process is running in a review's instance")
	}
	cmd := v.(*exec.Cmd)
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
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

// theSourceRepoGainsACommitEveryHeadMovesTo pushes one new commit to the
// source repo's main on the local git server, so a review woken on it can
// fetch it, and makes the fake GitHub serve it as every PR's head.
func theSourceRepoGainsACommitEveryHeadMovesTo(ctx context.Context, name string) (context.Context, error) {
	s := getState(ctx)
	if s == nil || s.reviewFake == nil {
		return ctx, fmt.Errorf("no review fake GitHub is running")
	}
	url, ok := s.repoURLs[name]
	if !ok {
		return ctx, fmt.Errorf("no source repo %q on the local git server", name)
	}
	work, err := os.MkdirTemp(s.gitServer.root, "review-head-*")
	if err != nil {
		return ctx, err
	}
	defer os.RemoveAll(work)
	if out, err := fixtureGit(s.gitServer.root, "clone", "--quiet", url, work); err != nil {
		return ctx, fmt.Errorf("cloning %s: %w\n%s", name, err, out)
	}
	if out, err := fixtureGitWorkTree(work, "checkout", "--quiet", "-B", "main", "refs/remotes/origin/main"); err != nil {
		return ctx, fmt.Errorf("git checkout main: %w\n%s", err, out)
	}
	if err := commitAndPush(work, "main", "review-head-moves"); err != nil {
		return ctx, err
	}
	head, err := revParse(work, "HEAD")
	if err != nil {
		return ctx, err
	}
	s.reviewFake.moveHead(head)
	return ctx, nil
}

// reviewFactKeys are the keys a staged review record gained when review
// facts began to be kept.
var reviewFactKeys = []string{
	"session_role", "title", "drafted_commit", "head_commit", "delivered_at",
	"mode", "mode_set_by", "need", "need_reason",
}

// theStagedRecordIsRewrittenInTheOldShape removes every review-fact key from
// request's staged record, leaving the record a pass wrote before those facts
// were kept, its session and instance unchanged.
func theStagedRecordIsRewrittenInTheOldShape(ctx context.Context, request string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	rec, err := findStagedReview(s, request)
	if err != nil {
		return ctx, err
	}
	return ctx, editStagedRecord(s, rec.Handle, func(doc map[string]any) {
		for _, k := range reviewFactKeys {
			delete(doc, k)
		}
	})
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
// any non-empty value; "<the first head>" is the head the fake GitHub
// started with, and "<the moved head>" the one it serves now.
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
		if want == "<the first head>" || want == "<the moved head>" {
			if s.reviewFake == nil {
				return fmt.Errorf("%s: no review fake GitHub to read heads from", request)
			}
			first, moved := s.reviewFake.heads()
			if want == "<the first head>" {
				want = first
			} else {
				if moved == first {
					return fmt.Errorf("%s: the fake GitHub's head never moved", request)
				}
				want = moved
			}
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

// theSessionsJSONHasRowsInAll counts every row of the sessions JSON.
func theSessionsJSONHasRowsInAll(ctx context.Context, n int) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	rows, err := sessionsListRows(s)
	if err != nil {
		return err
	}
	if len(rows) != n {
		return fmt.Errorf("%d rows, want %d:\n%s", len(rows), n, s.stdout)
	}
	return nil
}

// sessionsTableRows returns the rows of the text listing's session table:
// the lines after its SESSION header. "No sessions." is no row.
func sessionsTableRows(s *testState) ([]string, error) {
	var rows []string
	header := false
	for _, l := range strings.Split(s.stdout, "\n") {
		f := strings.Fields(l)
		switch {
		case len(f) == 0:
			continue
		case f[0] == "SESSION":
			if len(f) < 2 || f[1] != "ROLE" {
				return nil, fmt.Errorf("the session table's header has no ROLE after SESSION: %q", l)
			}
			header = true
		case header:
			rows = append(rows, l)
		}
	}
	if !header && !strings.Contains(s.stdout, "No sessions.") {
		return nil, fmt.Errorf("no session table in the output:\n%s", s.stdout)
	}
	return rows, nil
}

// theSessionsTableHasRows counts the text listing's session rows.
func theSessionsTableHasRows(ctx context.Context, n int) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	rows, err := sessionsTableRows(s)
	if err != nil {
		return err
	}
	if len(rows) != n {
		return fmt.Errorf("%d session rows, want %d:\n%s", len(rows), n, s.stdout)
	}
	return nil
}

// theSessionsTableRowHasRole finds the one session row holding text and
// checks its ROLE cell, the column after SESSION.
func theSessionsTableRowHasRole(ctx context.Context, text, role string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	rows, err := sessionsTableRows(s)
	if err != nil {
		return err
	}
	var found []string
	for _, r := range rows {
		if strings.Contains(r, text) {
			found = append(found, r)
		}
	}
	if len(found) != 1 {
		return fmt.Errorf("%d session rows hold %q, want 1:\n%s", len(found), text, s.stdout)
	}
	if f := strings.Fields(found[0]); len(f) < 2 || f[1] != role {
		return fmt.Errorf("row %q has ROLE %v, want %q", found[0], f, role)
	}
	return nil
}
