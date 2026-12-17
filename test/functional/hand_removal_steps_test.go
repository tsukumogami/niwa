package functional

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/cucumber/godog"
)

// Steps for the hand-removal scenarios: an unforced niwa destroy refuses an
// instance with the same check name and evidence niwa reap keeps it with.

func registerHandRemovalSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^I note the "([a-z ]+)" check line of the error output$`, iNoteTheCheckLine)
	ctx.Step(`^the error output has the noted check line in a kept-unit line$`, theErrorOutputHasTheNotedLineInAKeptLine)
	ctx.Step(`^I run niwa destroy on the noted review instance from the workspace root$`, iDestroyTheNotedReviewInstance)
	ctx.Step(`^the directory "([^"]*)" of the worker's instance is removed$`, theWorkersDirectoryIsRemoved)
	ctx.Step(`^a clean session worktree "([^"]*)" of repo "([^"]*)" is made in the dispatch instance$`, aCleanSessionWorktreeIsMade)
	ctx.Step(`^a file "([^"]*)" is removed from the dispatch instance$`, aFileIsRemovedFromTheDispatchInstance)
	ctx.Step(`^a stash is made in the noted review's pr-clone$`, aStashIsMadeInThePRClone)
	ctx.Step(`^an untracked file is made in the noted review's pr-clone$`, anUntrackedFileIsMadeInThePRClone)
}

type notedCheckLineKey struct{}

// iNoteTheCheckLine keeps the first "<check> check: <evidence>" line of the
// last command's error output, without its indentation.
func iNoteTheCheckLine(ctx context.Context, check string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	prefix := check + " check: "
	for _, line := range strings.Split(s.stderr, "\n") {
		if t := strings.TrimSpace(line); strings.HasPrefix(t, prefix) {
			return context.WithValue(ctx, notedCheckLineKey{}, t), nil
		}
	}
	return ctx, fmt.Errorf("the error output has no %q line:\n%s", prefix, s.stderr)
}

// theErrorOutputHasTheNotedLineInAKeptLine checks reap's kept line for the
// unit ends in the line destroy printed, byte for byte.
func theErrorOutputHasTheNotedLineInAKeptLine(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	noted, ok := ctx.Value(notedCheckLineKey{}).(string)
	if !ok {
		return fmt.Errorf("no check line was noted")
	}
	for _, line := range strings.Split(s.stderr, "\n") {
		if strings.HasPrefix(line, "niwa: kept ") && strings.HasSuffix(line, ": "+noted) {
			return nil
		}
	}
	return fmt.Errorf("no kept-unit line ends in %q:\n%s", noted, s.stderr)
}

func iDestroyTheNotedReviewInstance(ctx context.Context) (context.Context, error) {
	s, n, err := noted(ctx)
	if err != nil {
		return ctx, err
	}
	return ctx, runNiwa(s, s.workspaceRoot, "niwa destroy "+filepath.Base(n.instance))
}

func aStashIsMadeInThePRClone(ctx context.Context) error {
	_, n, err := noted(ctx)
	if err != nil {
		return err
	}
	clone := filepath.Join(n.instance, "pr-clone")
	if err := os.WriteFile(filepath.Join(clone, ".gitkeep"), []byte("edited\n"), 0o644); err != nil {
		return err
	}
	if out, err := fixtureGitCommit(clone, "stash", "push", "-m", "reviewer stash"); err != nil {
		return fmt.Errorf("stashing in %s: %w\n%s", clone, err, out)
	}
	return nil
}

// theWorkersDirectoryIsRemoved deletes a directory of the worker's instance,
// as a person told to copy files out and delete them would.
func theWorkersDirectoryIsRemoved(ctx context.Context, rel string) error {
	_, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	return os.RemoveAll(filepath.Join(rs.instancePath, filepath.FromSlash(rel)))
}

// aCleanSessionWorktreeIsMade adds a linked worktree of the repo at
// .niwa/worktrees/<name> in the dispatch instance, on a new branch at the
// clone's HEAD, which holds nothing the clone's origin lacks.
func aCleanSessionWorktreeIsMade(ctx context.Context, name, repo string) error {
	p, err := instancePathFor(ctx, repo)
	if err != nil {
		return err
	}
	inst, err := instancePathFor(ctx, ".")
	if err != nil {
		return err
	}
	wt := filepath.Join(inst, ".niwa", "worktrees", name)
	if err := os.MkdirAll(filepath.Dir(wt), 0o755); err != nil {
		return err
	}
	_, err = gitIn(p, "worktree", "add", "-q", "-b", "session-"+name, wt)
	return err
}

func aFileIsRemovedFromTheDispatchInstance(ctx context.Context, rel string) error {
	p, err := instancePathFor(ctx, rel)
	if err != nil {
		return err
	}
	return os.Remove(p)
}

func anUntrackedFileIsMadeInThePRClone(ctx context.Context) error {
	_, n, err := noted(ctx)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(n.instance, "pr-clone", "review-notes.txt"), []byte("notes\n"), 0o644)
}
