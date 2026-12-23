package functional

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"

	"github.com/cucumber/godog"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The over command's contract, answered by stub commands: small sh scripts
// the scenario writes into the sandbox HOME, where the workspace's
// [session.over] command names them. Nothing here needs any program beyond
// /bin/sh and the suite's own fakes.

// overCommandScript is where the scenarios put the over command, under the
// sandbox HOME. The feature's [session.over] command is "$HOME/over-command".
const overCommandScript = "over-command"

func registerOverCommandSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^the over command is a script that runs:$`, theOverCommandIsAScriptThatRuns)
	ctx.Step(`^I remember the dispatch instance as "([^"]*)"$`, iRememberTheDispatchInstanceAs)
	ctx.Step(`^the instance remembered as "([^"]*)" still exists$`, theRememberedInstanceStillExists)
	ctx.Step(`^the instance remembered as "([^"]*)" no longer exists$`, theRememberedInstanceNoLongerExists)
	ctx.Step(`^the dispatch instance carries a retire mark$`, theDispatchInstanceCarriesARetireMark)
	ctx.Step(`^the dispatch instance carries no retire mark$`, theDispatchInstanceCarriesNoRetireMark)
	ctx.Step(`^the instance remembered as "([^"]*)" carries no retire mark$`, theRememberedInstanceCarriesNoRetireMark)
	ctx.Step(`^repo "([^"]*)" of the dispatch instance has an unpushed commit$`, repoOfTheDispatchInstanceHasAnUnpushedCommit)
	ctx.Step(`^the listed unit of the dispatch instance has (\w+) (.+)$`, theListedUnitOfTheDispatchInstanceHas)
	ctx.Step(`^the listed unit of the instance remembered as "([^"]*)" has (\w+) (.+)$`, theListedUnitOfTheRememberedInstanceHas)
	ctx.Step(`^the listed unit of the instance remembered as "([^"]*)" leaves out (\w+)$`, theListedUnitOfTheRememberedInstanceLeavesOut)
}

// overListedUnit finds the instance at path in the last output, a niwa
// list --json array, and returns its unit object.
func overListedUnit(s *testState, path string) (map[string]any, error) {
	var records []struct {
		Path string         `json:"path"`
		Unit map[string]any `json:"unit"`
	}
	if err := json.Unmarshal([]byte(s.stdout), &records); err != nil {
		return nil, fmt.Errorf("the output isn't a niwa list --json array: %w\n%s", err, s.stdout)
	}
	for _, r := range records {
		if workspace.CanonicalPath(r.Path) != workspace.CanonicalPath(path) {
			continue
		}
		if r.Unit == nil {
			return nil, fmt.Errorf("instance %s has no unit object\n%s", path, s.stdout)
		}
		return r.Unit, nil
	}
	return nil, fmt.Errorf("niwa list --json has no instance at %s\n%s", path, s.stdout)
}

// unitFieldIs compares one field of the listed unit with a JSON literal.
func unitFieldIs(s *testState, path, name, literal string) error {
	unit, err := overListedUnit(s, path)
	if err != nil {
		return err
	}
	var want any
	if err := json.Unmarshal([]byte(literal), &want); err != nil {
		return fmt.Errorf("%s isn't a JSON value: %w", literal, err)
	}
	got, ok := unit[name]
	if !ok {
		return fmt.Errorf("the unit has no %s, want %s: %v", name, literal, unit)
	}
	if !reflect.DeepEqual(got, want) {
		return fmt.Errorf("the unit's %s is %v, want %s: %v", name, got, literal, unit)
	}
	return nil
}

func theListedUnitOfTheDispatchInstanceHas(ctx context.Context, name, literal string) error {
	inst, err := lastDispatchInstance(ctx)
	if err != nil {
		return err
	}
	return unitFieldIs(getState(ctx), inst, name, literal)
}

func theListedUnitOfTheRememberedInstanceHas(ctx context.Context, instance, name, literal string) error {
	s, p, err := rememberedInstance(ctx, instance)
	if err != nil {
		return err
	}
	return unitFieldIs(s, p, name, literal)
}

func theListedUnitOfTheRememberedInstanceLeavesOut(ctx context.Context, instance, name string) error {
	s, p, err := rememberedInstance(ctx, instance)
	if err != nil {
		return err
	}
	unit, err := overListedUnit(s, p)
	if err != nil {
		return err
	}
	if v, ok := unit[name]; ok {
		return fmt.Errorf("the unit has %s %v, want none: %v", name, v, unit)
	}
	return nil
}

// theOverCommandIsAScriptThatRuns writes the doc string as the body of an
// executable sh script at $HOME/over-command.
func theOverCommandIsAScriptThatRuns(ctx context.Context, body *godog.DocString) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, errors.New("no test state")
	}
	path := filepath.Join(s.homeDir, overCommandScript)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body.Content+"\n"), 0o755); err != nil {
		return ctx, fmt.Errorf("writing the over command: %w", err)
	}
	return ctx, nil
}

func iRememberTheDispatchInstanceAs(ctx context.Context, name string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, errors.New("no test state")
	}
	if s.lastDispatchInstancePath == "" {
		return ctx, errors.New("no dispatch instance recorded")
	}
	if s.overInstances == nil {
		s.overInstances = map[string]string{}
	}
	s.overInstances[name] = s.lastDispatchInstancePath
	return ctx, nil
}

func rememberedInstance(ctx context.Context, name string) (*testState, string, error) {
	s := getState(ctx)
	if s == nil {
		return nil, "", errors.New("no test state")
	}
	p, ok := s.overInstances[name]
	if !ok {
		return nil, "", fmt.Errorf("no dispatch instance remembered as %q", name)
	}
	return s, p, nil
}

func theRememberedInstanceStillExists(ctx context.Context, name string) error {
	s, p, err := rememberedInstance(ctx, name)
	if err != nil {
		return err
	}
	if _, err := os.Stat(p); err != nil {
		return fmt.Errorf("instance %q (%s) should still exist: %w\nstderr:\n%s", name, p, err, s.stderr)
	}
	return nil
}

func theRememberedInstanceNoLongerExists(ctx context.Context, name string) error {
	s, p, err := rememberedInstance(ctx, name)
	if err != nil {
		return err
	}
	if _, err := os.Stat(p); err == nil {
		return fmt.Errorf("instance %q (%s) still exists\nstderr:\n%s", name, p, s.stderr)
	}
	return nil
}

// retireMarkPresent reports whether <instance>/.niwa/retired.json is there.
func retireMarkPresent(instance string) (bool, error) {
	_, err := os.Lstat(filepath.Join(instance, ".niwa", "retired.json"))
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, fs.ErrNotExist):
		return false, nil
	}
	return false, err
}

func lastDispatchInstance(ctx context.Context) (string, error) {
	s := getState(ctx)
	if s == nil {
		return "", errors.New("no test state")
	}
	if s.lastDispatchInstancePath == "" {
		return "", errors.New("no dispatch instance recorded")
	}
	return s.lastDispatchInstancePath, nil
}

func theDispatchInstanceCarriesARetireMark(ctx context.Context) error {
	inst, err := lastDispatchInstance(ctx)
	if err != nil {
		return err
	}
	present, err := retireMarkPresent(inst)
	if err != nil {
		return err
	}
	if !present {
		return fmt.Errorf("%s has no .niwa/retired.json", inst)
	}
	return nil
}

// theDispatchInstanceCarriesNoRetireMark serves the over-command and the
// verdict-only over scenarios alike, so it finds the instance the way both
// do: the recorded dispatch instance, or the one under the workspace root.
func theDispatchInstanceCarriesNoRetireMark(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return errors.New("no test state")
	}
	inst, err := dispatchInstanceForStep(s)
	if err != nil {
		return err
	}
	return noRetireMark(inst)
}

func theRememberedInstanceCarriesNoRetireMark(ctx context.Context, name string) error {
	_, p, err := rememberedInstance(ctx, name)
	if err != nil {
		return err
	}
	return noRetireMark(p)
}

func noRetireMark(instance string) error {
	present, err := retireMarkPresent(instance)
	if err != nil {
		return err
	}
	if present {
		data, _ := os.ReadFile(filepath.Join(instance, ".niwa", "retired.json"))
		return fmt.Errorf("%s carries .niwa/retired.json, want none:\n%s", instance, data)
	}
	return nil
}

// repoOfTheDispatchInstanceHasAnUnpushedCommit commits a new file in the
// dispatch instance's checkout without pushing it.
func repoOfTheDispatchInstanceHasAnUnpushedCommit(ctx context.Context, repo string) (context.Context, error) {
	inst, err := lastDispatchInstance(ctx)
	if err != nil {
		return ctx, err
	}
	dir := filepath.Join(inst, filepath.FromSlash(repo))
	if info, err := os.Stat(filepath.Join(dir, ".git")); err != nil || !info.IsDir() {
		return ctx, fmt.Errorf("the dispatch instance has no checkout at %s", repo)
	}
	if err := os.WriteFile(filepath.Join(dir, "unpushed.txt"), []byte("work nobody pushed\n"), 0o644); err != nil {
		return ctx, err
	}
	if out, err := fixtureGitCommit(dir, "add", "unpushed.txt"); err != nil {
		return ctx, fmt.Errorf("git add: %w\n%s", err, out)
	}
	if out, err := fixtureGitCommit(dir, "commit", "--quiet", "-m", "unpushed work"); err != nil {
		return ctx, fmt.Errorf("git commit: %w\n%s", err, out)
	}
	return ctx, nil
}
