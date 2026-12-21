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

// Steps for niwa watch review edit: a draft fed on standard input, a stub
// editor that saves a draft, the characters the allowlist refuses, and the
// digest an edit moves.

func registerWatchReviewEditSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^I run "([^"]*)" naming the staged review of "([^"]*)" with the edited draft "([^"]*)" on stdin$`, iRunWithTheEditedDraft)
	ctx.Step(`^I run "([^"]*)" naming the staged review of "([^"]*)" with a draft holding (.+) on stdin$`, iRunWithARefusedDraft)
	ctx.Step(`^the stub editor saves the draft "([^"]*)" for "([^"]*)"$`, theStubEditorSaves)
	ctx.Step(`^the stub editor was given a private copy in niwa's host store, outside the instance of "([^"]*)", and the copy is gone$`, theStubEditorWasGivenAPrivateCopy)
	ctx.Step(`^I note the digest$`, iNoteTheDigest)
	ctx.Step(`^the digest (moved|is unchanged) since the noted one$`, theDigestMoved)
	ctx.Step(`^the instance draft of "([^"]*)" still holds the body "([^"]*)"$`, theInstanceDraftStillHolds)
}

// unescapeBody turns the two-character \n of a feature file into a newline.
func unescapeBody(body string) string { return strings.ReplaceAll(body, `\n`, "\n") }

// editedDraft is the draft the steps feed: the body given, suggesting
// REQUEST_CHANGES, with the same line comment jsonDraft writes.
func editedDraft(commit, body string) map[string]any {
	doc := jsonDraft(commit, body)
	doc["verdict"] = "REQUEST_CHANGES"
	return doc
}

func runReviewCommandWithStdin(s *testState, command, request string, doc map[string]any) error {
	data, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	filled, err := reviewPlaceholders(s, request, command)
	if err != nil {
		return err
	}
	argv, err := niwaArgv(s, filled)
	if err != nil {
		return err
	}
	run, err := runBoundedWithStdin(s.workspaceRoot, s.buildEnv(), argv, draftRunBound, strings.NewReader(string(data)))
	s.stdout, s.stderr, s.exitCode, s.lastRunDuration = run.stdout, run.stderr, run.exitCode, run.took
	s.shellPwd = ""
	return err
}

func iRunWithTheEditedDraft(ctx context.Context, command, request, body string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	rec, err := findStagedReview(s, request)
	if err != nil {
		return ctx, err
	}
	return ctx, runReviewCommandWithStdin(s, command, request, editedDraft(rec.DispatchedSHA, unescapeBody(body)))
}

// refusedDraft is a draft holding what kind names. Each character sits at
// line 2, column 3 of the body.
func refusedDraft(commit, kind string) (map[string]any, error) {
	doc := editedDraft(commit, "")
	at := func(r string) { doc["body"] = "Fine.\nab" + r + "c" }
	switch kind {
	case "a control character":
		at("\x07")
	case "an escape sequence":
		at("\x1b[2J")
	case "a carriage return":
		at("\r")
	case "a bidi override":
		at("\u202e")
	case "a bidi isolate":
		at("\u2066")
	case "a zero-width space":
		at("\u200b")
	case "a byte order mark":
		at("\ufeff")
	case "a tag character":
		at("\U000E0041")
	case "a variation selector":
		at("\ufe0f")
	case "a private-use character":
		at("\ue000")
	case "a body over the size cap":
		doc["body"] = strings.Repeat("x", 65537)
	case "more comments than a review takes":
		var comments []any
		for i := 0; i < 101; i++ {
			comments = append(comments, map[string]any{"path": "README.md", "line": 1, "side": "RIGHT", "body": "One."})
		}
		doc["body"], doc["comments"] = "Fine.", comments
	case "a comment with a bidi override":
		doc["body"] = "Fine."
		doc["comments"] = []any{map[string]any{"path": "README.md", "line": 1, "side": "RIGHT", "body": "Fine.\nab\u202ec"}}
	default:
		return nil, fmt.Errorf("unknown kind of draft %q", kind)
	}
	return doc, nil
}

func iRunWithARefusedDraft(ctx context.Context, command, request, kind string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	rec, err := findStagedReview(s, request)
	if err != nil {
		return ctx, err
	}
	doc, err := refusedDraft(rec.DispatchedSHA, kind)
	if err != nil {
		return ctx, err
	}
	return ctx, runReviewCommandWithStdin(s, command, request, doc)
}

func editorMark(s *testState) string { return filepath.Join(s.sandbox, "stub-editor-given") }

// theStubEditorSaves makes $EDITOR a script that notes the path it was
// given and saves the draft over it.
func theStubEditorSaves(ctx context.Context, body, request string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	rec, err := findStagedReview(s, request)
	if err != nil {
		return ctx, err
	}
	src := filepath.Join(s.sandbox, "stub-editor-draft.json")
	if err := putJSONDraft(src, editedDraft(rec.DispatchedSHA, unescapeBody(body))); err != nil {
		return ctx, err
	}
	script := filepath.Join(s.sandbox, "stub-editor")
	text := "#!/bin/sh\nprintf '%s' \"$1\" > '" + editorMark(s) + "'\ncat '" + src + "' > \"$1\"\n"
	if err := os.WriteFile(script, []byte(text), 0o755); err != nil {
		return ctx, err
	}
	s.envOverrides["EDITOR"] = script
	return ctx, nil
}

func theStubEditorWasGivenAPrivateCopy(ctx context.Context, request string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	rec, err := findStagedReview(s, request)
	if err != nil {
		return err
	}
	given, err := os.ReadFile(editorMark(s))
	if err != nil {
		return fmt.Errorf("the stub editor didn't run: %w", err)
	}
	path := string(given)
	store, err := filepath.Glob(filepath.Join(s.homeDir, ".niwa", "w-*", "review-drafts"))
	if err != nil || len(store) != 1 {
		return fmt.Errorf("the host store is %v (%v), want one review-drafts directory", store, err)
	}
	if filepath.Dir(filepath.Dir(path)) != store[0] {
		return fmt.Errorf("the editor was given %s, not a copy in a directory under %s", path, store[0])
	}
	if strings.HasPrefix(path, rec.InstancePath+string(filepath.Separator)) {
		return fmt.Errorf("the editor's copy %s is inside the instance", path)
	}
	if _, err := os.Lstat(filepath.Dir(path)); !os.IsNotExist(err) {
		return fmt.Errorf("the editor's directory %s is still there (%v)", filepath.Dir(path), err)
	}
	return nil
}

func notedDigestPath(s *testState) string { return filepath.Join(s.sandbox, "noted-digest") }

func iNoteTheDigest(ctx context.Context) error {
	s, doc, err := lastDocument(ctx)
	if err != nil {
		return err
	}
	digest, _ := doc["digest"].(string)
	if digest == "" {
		return fmt.Errorf("the document holds no digest")
	}
	return os.WriteFile(notedDigestPath(s), []byte(digest), 0o600)
}

func theDigestMoved(ctx context.Context, how string) error {
	s, doc, err := lastDocument(ctx)
	if err != nil {
		return err
	}
	noted, err := os.ReadFile(notedDigestPath(s))
	if err != nil {
		return fmt.Errorf("no digest was noted: %w", err)
	}
	digest, _ := doc["digest"].(string)
	if digest == "" {
		return fmt.Errorf("the document holds no digest")
	}
	if moved := digest != string(noted); moved != (how == "moved") {
		return fmt.Errorf("the digest is %s and the noted one %s; want it %s", digest, noted, how)
	}
	return nil
}

func theInstanceDraftStillHolds(ctx context.Context, request, body string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	rec, err := findStagedReview(s, request)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(filepath.Join(rec.InstancePath, jsonDraftName))
	if err != nil {
		return err
	}
	var doc struct {
		Body string `json:"body"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return err
	}
	if doc.Body != body {
		return fmt.Errorf("the instance draft holds %q, want %q", doc.Body, body)
	}
	return nil
}
