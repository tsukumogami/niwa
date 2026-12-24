package functional

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/cucumber/godog"

	"github.com/tsukumogami/niwa/internal/testutil/claudestub"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// Steps for a follow-up niwa retask sends to a staged niwa watch review.

func registerReviewFollowupSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^I retask the staged review of "([^"]*)" by its (handle|session id|short id) with "([^"]*)"$`, iRetaskTheStagedReview)
	ctx.Step(`^I retask the staged review of "([^"]*)" by its (handle|session id|short id) with --json and "([^"]*)"$`, iRetaskTheStagedReviewJSON)
	ctx.Step(`^the transcript of the staged review of "([^"]*)" ends with "([^"]*)"$`, theReviewTranscriptEndsWith)
	ctx.Step(`^the staged record of "([^"]*)" is byte for byte what it was before the retask$`, theStagedRecordIsUnchangedSinceTheRetask)
	ctx.Step(`^the instance lock of the staged review of "([^"]*)" is held by the test$`, theReviewInstanceLockIsHeld)
	ctx.Step(`^the options Claude Code saved for the staged review of "([^"]*)" gain "([^"]*)"$`, theReviewSavedOptionsGain)
	ctx.Step(`^the staged review of "([^"]*)" was launched in the mode "([^"]*)" and its settings name it$`, theReviewRunsInTheMode)
	ctx.Step(`^the options Claude Code saved for the staged review of "([^"]*)" lose the permission mode$`, theReviewSavedOptionsLoseTheMode)
	ctx.Step(`^the settings of the staged review of "([^"]*)" are edited$`, theReviewSettingsAreEdited)
	ctx.Step(`^the staged record of "([^"]*)" holds no launch options digest$`, theStagedRecordHoldsNoLaunchDigest)
	ctx.Step(`^the staged record of "([^"]*)" holds a launch options digest$`, theStagedRecordHoldsALaunchDigest)
	ctx.Step(`^the process of the staged review of "([^"]*)" has ended with its job entry kept$`, theReviewProcessHasEnded)
	ctx.Step(`^the fake GitHub's pull requests have a new head$`, theFakeGitHubsHeadMoves)
	ctx.Step(`^the fake GitHub's pull requests have their first head again$`, theFakeGitHubsHeadMovesBack)
	ctx.Step(`^the transcript of the staged review of "([^"]*)" ends with the wake turn for wait "([^"]*)" met at "([^"]*)"$`, theReviewTranscriptEndsWithTheWakeTurn)
	ctx.Step(`^the last wake run woke the staged review of "([^"]*)" (\d+) times?$`, theLastWakeRunWokeTheReview)
}

// theReviewProcessHasEnded takes the review session's process away and keeps
// its job entry, as a background session whose turn is over ends.
func theReviewProcessHasEnded(ctx context.Context, request string) error {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	rec, err := findStagedReview(s, request)
	if err != nil {
		return err
	}
	short, err := reviewName(rec, "short id")
	if err != nil {
		return err
	}
	return rs.stub.SetAlive(short, false, "")
}

func theFakeGitHubsHeadMoves(ctx context.Context) error {
	s := getState(ctx)
	if s == nil || s.reviewFake == nil {
		return fmt.Errorf("no fake GitHub is serving")
	}
	s.reviewFake.moveHead(strings.Repeat("ab", 20))
	return nil
}

func theFakeGitHubsHeadMovesBack(ctx context.Context) error {
	s := getState(ctx)
	if s == nil || s.reviewFake == nil {
		return fmt.Errorf("no fake GitHub is serving")
	}
	first, _ := s.reviewFake.heads()
	s.reviewFake.moveHead(first)
	return nil
}

func theReviewTranscriptEndsWithTheWakeTurn(ctx context.Context, request, waitID, at string) error {
	return theReviewTranscriptEndsWith(ctx, request, wakeTurn(waitID, at))
}

// theLastWakeRunWokeTheReview counts the resumes of the review's session the
// last wake run made.
func theLastWakeRunWokeTheReview(ctx context.Context, request string, want int) error {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	rec, err := findStagedReview(s, request)
	if err != nil {
		return err
	}
	calls, err := rs.stub.Calls()
	if err != nil {
		return err
	}
	n := 0
	for _, c := range calls[rs.mark:] {
		if claudestub.HasPrefix(c, "--bg", "--resume", rec.SessionID) {
			n++
		}
	}
	if n != want {
		return fmt.Errorf("the last wake run resumed review session %s %d times, want %d\nstdout:\n%s\nstderr:\n%s\ncalls:\n%s",
			rec.SessionID, n, want, s.stdout, s.stderr, claudestub.Quote(calls[rs.mark:]))
	}
	return nil
}

// followupSnapshots holds, per scenario, each staged record's bytes as the
// last retask step found them.
var followupSnapshots sync.Map // *testState -> map[string][]byte

func stagedRecordPath(s *testState, handle string) string {
	return filepath.Join(s.workspaceRoot, ".niwa", "watch", handle+".json")
}

func reviewName(rec stagedReviewRecord, by string) (string, error) {
	switch by {
	case "handle":
		return rec.Handle, nil
	case "session id":
		return rec.SessionID, nil
	case "short id":
		if len(rec.SessionID) < 8 {
			return "", fmt.Errorf("the staged record of %s holds no session id", rec.Handle)
		}
		return rec.SessionID[:8], nil
	}
	return "", fmt.Errorf("unknown name %q", by)
}

func iRetaskTheStagedReview(ctx context.Context, request, by, text string) (context.Context, error) {
	return ctx, retaskTheStagedReview(ctx, request, by, text, false)
}

func iRetaskTheStagedReviewJSON(ctx context.Context, request, by, text string) (context.Context, error) {
	return ctx, retaskTheStagedReview(ctx, request, by, text, true)
}

// retaskTheStagedReview marks the stub's call log, snapshots the staged
// record, and runs niwa retask naming the review, the text as one argument.
func retaskTheStagedReview(ctx context.Context, request, by, text string, jsonOut bool) error {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	rec, err := findStagedReview(s, request)
	if err != nil {
		return err
	}
	// A record with no session id is named by its handle.
	name := rec.Handle
	if by != "handle" || rec.SessionID != "" {
		if name, err = reviewName(rec, by); err != nil {
			return err
		}
	}
	data, err := os.ReadFile(stagedRecordPath(s, rec.Handle))
	if err != nil {
		return err
	}
	snaps, _ := followupSnapshots.LoadOrStore(s, map[string][]byte{})
	snaps.(map[string][]byte)[rec.Handle] = data
	calls, err := rs.stub.Calls()
	if err != nil {
		return err
	}
	rs.mark = len(calls)
	args := []string{"retask"}
	if jsonOut {
		args = append(args, "--json")
	}
	args = append(args, name, text)
	return runNiwaElements(s, s.workspaceRoot, args)
}

func theReviewTranscriptEndsWith(ctx context.Context, request, last string) error {
	s, _, err := retaskState(ctx)
	if err != nil {
		return err
	}
	rec, err := findStagedReview(s, request)
	if err != nil {
		return err
	}
	prompts, err := claudestub.TranscriptPrompts(s.transcriptPath(rec.InstancePath, rec.SessionID))
	if err != nil {
		return err
	}
	if len(prompts) == 0 || wakeTask(prompts[len(prompts)-1]) != last {
		return fmt.Errorf("review session %s's transcript holds %q, want it to end with %q", rec.SessionID, prompts, last)
	}
	return nil
}

func theStagedRecordIsUnchangedSinceTheRetask(ctx context.Context, request string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	rec, err := findStagedReview(s, request)
	if err != nil {
		return err
	}
	snaps, ok := followupSnapshots.Load(s)
	if !ok {
		return fmt.Errorf("no retask step snapshotted the staged record")
	}
	before, ok := snaps.(map[string][]byte)[rec.Handle]
	if !ok {
		return fmt.Errorf("no retask step snapshotted %s", rec.Handle)
	}
	after, err := os.ReadFile(stagedRecordPath(s, rec.Handle))
	if err != nil {
		return err
	}
	if !bytes.Equal(before, after) {
		return fmt.Errorf("the staged record of %s changed:\nbefore %s\nafter  %s", request, before, after)
	}
	return nil
}

func theReviewInstanceLockIsHeld(ctx context.Context, request string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	rec, err := findStagedReview(s, request)
	if err != nil {
		return err
	}
	release, err := workspace.TryFileLock(workspace.InstanceLockPath(s.homeDir, rec.InstancePath), "functional test (pid 1)")
	if err != nil {
		return fmt.Errorf("taking the instance lock: %w", err)
	}
	ts := tombstoneStateOf(s)
	ts.releases = append(ts.releases, release)
	return nil
}

// theReviewSavedOptionsGain appends flag to the respawnFlags Claude Code's
// job state holds for the review session, as an option added after staging.
func theReviewSavedOptionsGain(ctx context.Context, request, flag string) error {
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
	path := filepath.Join(s.homeDir, ".claude", "jobs", rec.SessionID[:8], "state.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("decoding %s: %w", path, err)
	}
	flags, _ := doc["respawnFlags"].([]any)
	if len(flags) == 0 {
		return fmt.Errorf("the job state of %s holds no saved options", request)
	}
	doc["respawnFlags"] = append(flags, flag)
	out, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	return os.WriteFile(path, out, 0o644)
}

// reviewJobState reads the job state Claude Code keeps for request's review
// session, and returns it with its path and the review's instance.
func reviewJobState(ctx context.Context, request string) (path, inst string, doc map[string]any, err error) {
	s := getState(ctx)
	if s == nil {
		return "", "", nil, fmt.Errorf("no test state")
	}
	rec, err := findStagedReview(s, request)
	if err != nil {
		return "", "", nil, err
	}
	if len(rec.SessionID) < 8 {
		return "", "", nil, fmt.Errorf("the staged record of %s holds no session id", request)
	}
	path = filepath.Join(s.homeDir, ".claude", "jobs", rec.SessionID[:8], "state.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return "", "", nil, err
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return "", "", nil, fmt.Errorf("decoding %s: %w", path, err)
	}
	return path, rec.InstancePath, doc, nil
}

// theReviewRunsInTheMode checks the review's saved options and its instance
// settings both name mode, and that the settings hold the tool list's hook.
func theReviewRunsInTheMode(ctx context.Context, request, mode string) error {
	_, inst, doc, err := reviewJobState(ctx, request)
	if err != nil {
		return err
	}
	flags, _ := doc["respawnFlags"].([]any)
	i := slices.Index(flags, any("--permission-mode"))
	if i < 0 || i+1 >= len(flags) || flags[i+1] != any(mode) {
		return fmt.Errorf("the options saved for %s don't set --permission-mode %s", request, mode)
	}
	data, err := os.ReadFile(filepath.Join(inst, ".claude", "settings.json"))
	if err != nil {
		return err
	}
	var settings struct {
		Permissions struct {
			DefaultMode string `json:"defaultMode"`
		} `json:"permissions"`
	}
	if err := json.Unmarshal(data, &settings); err != nil {
		return err
	}
	if settings.Permissions.DefaultMode != mode {
		return fmt.Errorf("the settings of %s name the mode %q, want %q", request, settings.Permissions.DefaultMode, mode)
	}
	if !strings.Contains(string(data), "watch guard-tools") {
		return fmt.Errorf("the settings of %s hold no tool list", request)
	}
	return nil
}

// theReviewSavedOptionsLoseTheMode removes the --permission-mode pair from the
// options saved for the review.
func theReviewSavedOptionsLoseTheMode(ctx context.Context, request string) error {
	path, _, doc, err := reviewJobState(ctx, request)
	if err != nil {
		return err
	}
	flags, _ := doc["respawnFlags"].([]any)
	i := slices.Index(flags, any("--permission-mode"))
	if i < 0 || i+1 >= len(flags) {
		return fmt.Errorf("the options saved for %s hold no --permission-mode pair", request)
	}
	doc["respawnFlags"] = slices.Delete(flags, i, i+2)
	out, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	return os.WriteFile(path, out, 0o644)
}

// theReviewSettingsAreEdited adds a permission rule to the review instance's
// .claude/settings.json, as a hand edit after staging.
func theReviewSettingsAreEdited(ctx context.Context, request string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	rec, err := findStagedReview(s, request)
	if err != nil {
		return err
	}
	path := filepath.Join(rec.InstancePath, ".claude", "settings.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("decoding %s: %w", path, err)
	}
	doc["permissions"] = map[string]any{"allow": []any{"Bash(gh pr review:*)"}}
	out, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	return os.WriteFile(path, out, 0o600)
}

func theStagedRecordHoldsNoLaunchDigest(ctx context.Context, request string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	rec, err := findStagedReview(s, request)
	if err != nil {
		return ctx, err
	}
	return ctx, editStagedRecord(s, rec.Handle, func(doc map[string]any) {
		delete(doc, "launch_options_digest")
	})
}

func theStagedRecordHoldsALaunchDigest(ctx context.Context, request string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	rec, err := findStagedReview(s, request)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(stagedRecordPath(s, rec.Handle))
	if err != nil {
		return err
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		return err
	}
	d, _ := doc["launch_options_digest"].(string)
	if !strings.HasPrefix(d, "sha256:") {
		return fmt.Errorf("the staged record of %s holds launch options digest %q, want one", request, d)
	}
	return nil
}
