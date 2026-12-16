package functional

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/cucumber/godog"
)

// The restore steps: the retask worker's instance is destroyed or reset
// from the workspace root, its root authority copy is corrupted, and the
// steps read what came back into the instance.

func registerAuthorityChangeRestoreSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^I destroy the worker's instance from the workspace root$`, iDestroyTheWorkersInstance)
	ctx.Step(`^I reset the worker's instance from the workspace root$`, iResetTheWorkersInstance)
	ctx.Step(`^the worker's instance is gone$`, theWorkersInstanceIsGone)
	ctx.Step(`^the worker's root authority copy is corrupted$`, theWorkersRootAuthorityCopyIsCorrupted)
	ctx.Step(`^the worker's instance record is byte-identical to the root copy$`, theWorkersInstanceRecordIsByteIdenticalToTheRootCopy)
	ctx.Step(`^the worker's authority record holds (\d+) changes? adding "([^"]*)"$`, theWorkersAuthorityRecordHoldsChangesAdding)
	ctx.Step(`^the worker's instance has no authority record$`, theWorkersInstanceHasNoAuthorityRecord)
	ctx.Step(`^the restore warning names the worker's dispatch once$`, theRestoreWarningNamesTheWorkersDispatchOnce)
}

func iDestroyTheWorkersInstance(ctx context.Context) (context.Context, error) {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return ctx, err
	}
	return ctx, runNiwa(s, s.workspaceRoot, "niwa destroy --force "+rs.instanceName)
}

func iResetTheWorkersInstance(ctx context.Context) (context.Context, error) {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return ctx, err
	}
	return ctx, runNiwa(s, s.workspaceRoot, "niwa reset --force "+rs.instanceName)
}

func theWorkersInstanceIsGone(ctx context.Context) error {
	_, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(rs.instancePath); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("the instance %s is still there (stat err %v)", rs.instancePath, err)
	}
	return nil
}

func theWorkersRootAuthorityCopyIsCorrupted(ctx context.Context) error {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	return os.WriteFile(authorityRecordPaths(s, rs)[1], []byte("{\"schema\": \"niwa.authority.record/v1\", \"record\": tru"), 0o600)
}

func theWorkersInstanceRecordIsByteIdenticalToTheRootCopy(ctx context.Context) error {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	paths := authorityRecordPaths(s, rs)
	inst, err := os.ReadFile(paths[0])
	if err != nil {
		return fmt.Errorf("the instance record: %w\n%s", err, s.stderr)
	}
	root, err := os.ReadFile(paths[1])
	if err != nil {
		return err
	}
	if string(inst) != string(root) {
		return fmt.Errorf("the instance record differs from the root copy:\ninstance\n%s\nroot\n%s", inst, root)
	}
	return nil
}

// theWorkersAuthorityRecordHoldsChangesAdding checks both copies hold n
// history entries, the first adding added.
func theWorkersAuthorityRecordHoldsChangesAdding(ctx context.Context, n int, added string) error {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	for _, p := range authorityRecordPaths(s, rs) {
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		c, err := readRecordChange(data)
		if err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		if len(c.History) != n {
			return fmt.Errorf("%s: %d history entries, want %d", p, len(c.History), n)
		}
		if len(c.History[0].Added) != 1 || c.History[0].Added[0] != added {
			return fmt.Errorf("%s: the first change added %v, want [%s]", p, c.History[0].Added, added)
		}
	}
	return nil
}

func theWorkersInstanceHasNoAuthorityRecord(ctx context.Context) error {
	_, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	p := filepath.Join(rs.instancePath, ".niwa", "authority.json")
	if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("the instance holds an authority record at %s (stat err %v)", p, err)
	}
	return nil
}

func theRestoreWarningNamesTheWorkersDispatchOnce(ctx context.Context) error {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	want := "the authority record of dispatch " + rs.dispatchID + " wasn't restored"
	if got := strings.Count(s.stderr, want); got != 1 {
		return fmt.Errorf("stderr holds %q %d times, want 1:\n%s", want, got, s.stderr)
	}
	return nil
}
