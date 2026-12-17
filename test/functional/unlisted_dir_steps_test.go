package functional

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/cucumber/godog"
)

// Steps for the unlisted-directory scenarios: a whole-workspace destroy judges
// every directory under the root that niwa doesn't list as an instance.

func registerUnlistedDirSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^a clone of repo "([^"]*)" is made at "([^"]*)" under workspace root "([^"]*)"$`, aCloneIsMadeUnderTheRoot)
	ctx.Step(`^a commit nothing else holds is made in the clone at "([^"]*)" under workspace root "([^"]*)"$`, anUnpushedCommitIsMadeUnderTheRoot)
	ctx.Step(`^a file "([^"]*)" is written under workspace root "([^"]*)" with content "([^"]*)"$`, aFileIsWrittenUnderTheRoot)
	ctx.Step(`^a clone of repo "([^"]*)" holding an unpushed commit is made outside the workspace and linked at "([^"]*)" under workspace root "([^"]*)"$`, aLinkedOutsideCloneIsMade)
	ctx.Step(`^the clone made outside the workspace still holds its unpushed commit$`, theOutsideCloneStillHoldsItsCommit)
	ctx.Step(`^no entry under workspace root "([^"]*)" has a holding name$`, noEntryHasAHoldingName)
}

type outsideCloneKey struct{}

func rootPath(ctx context.Context, workspace, rel string) (string, error) {
	s := getState(ctx)
	if s == nil {
		return "", fmt.Errorf("no test state")
	}
	return filepath.Join(s.workspaceRoot, workspace, rel), nil
}

func aCloneIsMadeUnderTheRoot(ctx context.Context, repo, rel, workspace string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	url, ok := s.repoURLs[repo]
	if !ok {
		return fmt.Errorf("no repo %q was set up", repo)
	}
	dest, err := rootPath(ctx, workspace, rel)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	_, err = proofGit(filepath.Dir(dest), "clone", "-q", url, dest)
	return err
}

func anUnpushedCommitIsMadeUnderTheRoot(ctx context.Context, rel, workspace string) error {
	dir, err := rootPath(ctx, workspace, rel)
	if err != nil {
		return err
	}
	return commitUnpushedIn(dir)
}

func commitUnpushedIn(dir string) error {
	if err := os.WriteFile(filepath.Join(dir, "work.txt"), []byte("mine\n"), 0o644); err != nil {
		return err
	}
	if _, err := proofGit(dir, "add", "work.txt"); err != nil {
		return err
	}
	_, err := proofGit(dir, "commit", "-q", "-m", "unpushed work")
	return err
}

func aFileIsWrittenUnderTheRoot(ctx context.Context, rel, workspace, content string) error {
	p, err := rootPath(ctx, workspace, rel)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(strings.ReplaceAll(content, `\n`, "\n")), 0o644)
}

func aLinkedOutsideCloneIsMade(ctx context.Context, repo, link, workspace string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	url, ok := s.repoURLs[repo]
	if !ok {
		return ctx, fmt.Errorf("no repo %q was set up", repo)
	}
	outside := filepath.Join(s.tmpDir, "outside-clone")
	if _, err := proofGit(s.tmpDir, "clone", "-q", url, outside); err != nil {
		return ctx, err
	}
	if err := commitUnpushedIn(outside); err != nil {
		return ctx, err
	}
	dest, err := rootPath(ctx, workspace, link)
	if err != nil {
		return ctx, err
	}
	if err := os.Symlink(outside, dest); err != nil {
		return ctx, err
	}
	return context.WithValue(ctx, outsideCloneKey{}, outside), nil
}

func theOutsideCloneStillHoldsItsCommit(ctx context.Context) error {
	outside, ok := ctx.Value(outsideCloneKey{}).(string)
	if !ok {
		return fmt.Errorf("no clone was made outside the workspace")
	}
	if _, err := os.Stat(filepath.Join(outside, "work.txt")); err != nil {
		return fmt.Errorf("the linked clone's file is gone: %v", err)
	}
	log, err := proofGit(outside, "log", "--oneline", "-1")
	if err != nil {
		return err
	}
	if !strings.Contains(log, "unpushed work") {
		return fmt.Errorf("the linked clone's last commit is %q", log)
	}
	return nil
}

func noEntryHasAHoldingName(ctx context.Context, workspace string) error {
	root, err := rootPath(ctx, workspace, "")
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".niwa-holding-") {
			return fmt.Errorf("%s is left under the root", e.Name())
		}
	}
	return nil
}
