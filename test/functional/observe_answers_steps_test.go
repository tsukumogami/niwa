package functional

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/cucumber/godog"
)

// The steps of session-watcher-answers.feature: a workspace's answer
// commands, written under the scenario's workspace root, and the answer
// fields on the decision lines they give.

func registerObserveAnswersSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^an executable "([^"]*)" in the workspace root holds:$`, anExecutableInTheWorkspaceRoot)
	ctx.Step(`^a file "([^"]*)" in the workspace root holds "([^"]*)"$`, aFileInTheWorkspaceRoot)
	ctx.Step(`^no file "([^"]*)" is in the workspace root$`, noFileInTheWorkspaceRoot)
	ctx.Step(`^the newest decision for session "([^"]*)" names the command "([^"]*)" with detail "([^"]*)"$`, theNewestDecisionNamesTheAnswer)
}

// workspaceFile writes content to rel under the scenario's workspace root.
func workspaceFile(ctx context.Context, rel, content string, mode os.FileMode) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	path := filepath.Join(s.workspaceRoot, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		return err
	}
	return os.Chmod(path, mode)
}

func anExecutableInTheWorkspaceRoot(ctx context.Context, rel string, body *godog.DocString) error {
	return workspaceFile(ctx, rel, body.Content+"\n", 0o755)
}

func aFileInTheWorkspaceRoot(ctx context.Context, rel, content string) error {
	return workspaceFile(ctx, rel, content+"\n", 0o644)
}

// noFileInTheWorkspaceRoot checks that nothing is at rel, so a command that
// would have left it there never ran.
func noFileInTheWorkspaceRoot(ctx context.Context, rel string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	path := filepath.Join(s.workspaceRoot, rel)
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%s is there (%v)", path, err)
	}
	return nil
}

// theNewestDecisionNamesTheAnswer checks the answer fields of the newest
// decision line a pass after the restart wrote for the session: the command
// that gave the leave and its detail, with a question named.
func theNewestDecisionNamesTheAnswer(ctx context.Context, sessionID, command, detail string) error {
	s, o, err := observeState(ctx)
	if err != nil {
		return err
	}
	d, _, out, err := sessionDecisions(s, o, sessionID)
	if err != nil {
		return err
	}
	if d == nil {
		return fmt.Errorf("no pass after the restart decided for session %s:\n%s", sessionID, out)
	}
	if q, _ := d["question"].(string); q == "" || d["command"] != command || d["detail"] != detail {
		return fmt.Errorf("the newest decision for session %s is %v, want command %q and detail %q with a question:\n%s", sessionID, d, command, detail, out)
	}
	return nil
}
