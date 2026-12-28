package functional

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/cucumber/godog"
)

const (
	initChoicesHookSession     = "acacacac-acac-4cac-8cac-acacacacacac"
	initChoicesDispatchSession = "bcbcbcbc-bcbc-4cbc-8cbc-bcbcbcbcbcbc"
)

func registerInitChoicesSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^(niwa create|niwa dispatch|a SessionStart hook) makes the workspace's only instance$`, aRouteMakesTheOnlyInstance)
	ctx.Step(`^I run "([^"]*)" in the workspace's only instance$`, iRunInTheOnlyInstance)
	ctx.Step(`^the only instance's file "([^"]*)" has "([^"]*)" and not "([^"]*)"$`, theOnlyInstancesFileHasAndNot)
	ctx.Step(`^the instance "([^"]*)" was made before create recorded "([^"]*)"$`, theInstanceWasMadeBeforeCreateRecorded)
	ctx.Step(`^this machine has (a|no) copy of a workspace overlay$`, thisMachineHasACopyOfAnOverlay)
}

// aRouteMakesTheOnlyInstance makes an instance the way route does, with the
// suite's stand-in for claude where a session is involved.
func aRouteMakesTheOnlyInstance(ctx context.Context, route string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	var err error
	switch route {
	case "niwa create":
		err = runNiwa(s, s.workspaceRoot, "niwa create")
	case "niwa dispatch":
		if ctx, err = aFakeClaudeForDispatchWithSession(ctx, initChoicesDispatchSession); err == nil {
			err = runNiwa(s, s.workspaceRoot, "niwa dispatch work --detach")
		}
	case "a SessionStart hook":
		if ctx, err = aBackgroundJobStateForSession(ctx, initChoicesHookSession); err == nil {
			ctx, err = iPipeASessionStartHookForSession(ctx, initChoicesHookSession)
		}
	default:
		err = fmt.Errorf("unknown route %q", route)
	}
	if err != nil {
		return ctx, err
	}
	_, err = onlyInstance(s)
	return ctx, err
}

// onlyInstance returns the directory of the workspace's one instance.
func onlyInstance(s *testState) (string, error) {
	found, err := filepath.Glob(filepath.Join(s.workspaceRoot, "*", ".niwa", "instance.json"))
	if err != nil {
		return "", err
	}
	if len(found) != 1 {
		return "", fmt.Errorf("the workspace has %d instances, want 1: %v\n%s%s", len(found), found, s.stdout, s.stderr)
	}
	return filepath.Dir(filepath.Dir(found[0])), nil
}

func iRunInTheOnlyInstance(ctx context.Context, command string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	dir, err := onlyInstance(s)
	if err != nil {
		return ctx, err
	}
	return ctx, runNiwa(s, dir, command)
}

// theOnlyInstancesFileHasAndNot takes both keys in one step: the one that has
// to be there shows the file was written from the layers that count.
func theOnlyInstancesFileHasAndNot(ctx context.Context, relPath, has, not string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	dir, err := onlyInstance(s)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(filepath.Join(dir, relPath))
	if err != nil {
		return err
	}
	if !strings.Contains(string(data), has) {
		return fmt.Errorf("%s hasn't got %s:\n%s", relPath, has, data)
	}
	if strings.Contains(string(data), not) {
		return fmt.Errorf("%s has %s, which the workspace left out:\n%s", relPath, not, data)
	}
	return nil
}

// theInstanceWasMadeBeforeCreateRecorded takes the workspace's choice out of the
// instance's state, which is how a niwa that didn't copy it left the state. It
// fails when the choice isn't there, so the step can't stop meaning anything.
func theInstanceWasMadeBeforeCreateRecorded(ctx context.Context, instance, flag string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	key, ok := map[string]string{"--skip-global": "skip_global", "--no-overlay": "no_overlay"}[flag]
	if !ok {
		return fmt.Errorf("unknown flag %q", flag)
	}
	path := filepath.Join(s.workspaceRoot, instance, ".niwa", "instance.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var state map[string]json.RawMessage
	if err := json.Unmarshal(data, &state); err != nil {
		return fmt.Errorf("parsing %s: %w", path, err)
	}
	if string(state[key]) != "true" {
		return fmt.Errorf("the state of %s has %s = %q, want true", instance, key, state[key])
	}
	delete(state, key)
	if data, err = json.Marshal(state); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

func thisMachineHasACopyOfAnOverlay(ctx context.Context, which string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	entries, err := os.ReadDir(filepath.Join(s.homeDir, ".config", "niwa", "overlays"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if (len(entries) > 0) != (which == "a") {
		return fmt.Errorf("the overlays folder has %d entries, want %s copy", len(entries), which)
	}
	return nil
}
