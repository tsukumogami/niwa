package functional

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/cucumber/godog"
)

// registerDestroyRegistrySteps holds the steps that check what a destroy or
// niwa config unset registry left in the scenario's machine config. Every
// path is under the scenario's own home.
func registerDestroyRegistrySteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^the registry has no workspace "([^"]*)"$`, theRegistryHasNoWorkspace)
	ctx.Step(`^the niwa machine config contains the text:$`, theNiwaMachineConfigContainsTheText)
}

// theRegistryHasNoWorkspace asserts the machine config holds no
// [registry.<name>] entry.
func theRegistryHasNoWorkspace(ctx context.Context, name string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	body, err := os.ReadFile(machineConfigPath(s))
	if err != nil {
		return fmt.Errorf("reading machine config: %w", err)
	}
	var doc struct {
		Registry map[string]any `toml:"registry"`
	}
	if _, err := toml.Decode(string(body), &doc); err != nil {
		return fmt.Errorf("decoding machine config: %w", err)
	}
	if _, ok := doc.Registry[name]; ok {
		return fmt.Errorf("registry still has an entry for %q:\n%s", name, body)
	}
	return nil
}

// theNiwaMachineConfigContainsTheText asserts the machine config holds the
// docstring verbatim, so a comment or a key niwa has no field for is shown to
// have kept its bytes.
func theNiwaMachineConfigContainsTheText(ctx context.Context, want *godog.DocString) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	body, err := os.ReadFile(machineConfigPath(s))
	if err != nil {
		return fmt.Errorf("reading machine config: %w", err)
	}
	if !strings.Contains(string(body), want.Content) {
		return fmt.Errorf("machine config lacks:\n%s\nconfig:\n%s", want.Content, body)
	}
	return nil
}
