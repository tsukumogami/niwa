package functional

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/cucumber/godog"
)

// registerAdmissionSteps wires the steps the launch-admission scenarios use
// beyond the generic ones.
func registerAdmissionSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^I record the workspace root entries$`, iRecordTheWorkspaceRootEntries)
	ctx.Step(`^the workspace root entries are unchanged$`, theWorkspaceRootEntriesAreUnchanged)
	ctx.Step(`^the stderr starts with "([^"]*)"$`, theStderrStartsWith)
	ctx.Step(`^the workspace config gains:$`, theWorkspaceConfigGains)
	ctx.Step(`^the niwa machine config sets global admission disk_floor_gib to (\d+) once$`, theMachineConfigSetsTheFloorOnce)
	ctx.Step(`^the niwa machine config sets no launch floor$`, theMachineConfigSetsNoLaunchFloor)
	ctx.Step(`^the niwa machine config holds no global admission disk_floor_gib$`, theMachineConfigHoldsNoLaunchFloor)
	ctx.Step(`^the stderr contains these lines in order, each at column 0:$`, theStderrContainsLinesAtColumnZero)
}

// theMachineConfigSetsNoLaunchFloor removes global.admission.disk_floor_gib
// from the machine config, and the admission table when that leaves it empty.
// A scenario that tests a workspace floor needs it: the sandbox seeds a machine
// floor, and the machine floor outranks the workspace one. It decodes and
// re-encodes the file as TOML, like mergeMachineConfig, so other keys stay.
func theMachineConfigSetsNoLaunchFloor(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	data, err := os.ReadFile(machineConfigPath(s))
	if err != nil {
		return fmt.Errorf("reading machine config: %w", err)
	}
	cfg := map[string]any{}
	if _, err := toml.Decode(string(data), &cfg); err != nil {
		return fmt.Errorf("machine config does not decode: %w\n%s", err, data)
	}
	if global, ok := cfg["global"].(map[string]any); ok {
		if adm, ok := global["admission"].(map[string]any); ok {
			delete(adm, "disk_floor_gib")
			if len(adm) == 0 {
				delete(global, "admission")
			}
		}
	}
	var buf bytes.Buffer
	if err := toml.NewEncoder(&buf).Encode(cfg); err != nil {
		return fmt.Errorf("encoding machine config: %w", err)
	}
	return writeMachineConfig(s, buf.String())
}

// theMachineConfigHoldsNoLaunchFloor asserts the machine config sets no
// global.admission.disk_floor_gib. It proves the clearing step worked, so a
// later change to the seed can't make a workspace-floor scenario pass for the
// wrong reason.
func theMachineConfigHoldsNoLaunchFloor(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	data, err := os.ReadFile(machineConfigPath(s))
	if err != nil {
		return fmt.Errorf("reading machine config: %w", err)
	}
	cfg := map[string]any{}
	if _, err := toml.Decode(string(data), &cfg); err != nil {
		return fmt.Errorf("machine config does not decode: %w\n%s", err, data)
	}
	if global, ok := cfg["global"].(map[string]any); ok {
		if adm, ok := global["admission"].(map[string]any); ok {
			if _, has := adm["disk_floor_gib"]; has {
				return fmt.Errorf("machine config still sets global.admission.disk_floor_gib\n%s", data)
			}
		}
	}
	return nil
}

// theStderrContainsLinesAtColumnZero asserts the last command's stderr holds
// the given lines one after another, each starting a line. The newline before
// the block is part of the match, so a line indented or glued onto another
// fails.
func theStderrContainsLinesAtColumnZero(ctx context.Context, body *godog.DocString) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	want := "\n" + strings.TrimRight(body.Content, "\n")
	if !strings.Contains(s.stderr, want) {
		return fmt.Errorf("stderr does not hold these lines in order at column 0:%s\nstderr was:\n%s", want, s.stderr)
	}
	return nil
}

// theMachineConfigSetsTheFloorOnce asserts the machine config decodes with
// global.admission.disk_floor_gib equal to want and holds the key only once, so
// a scenario's floor replaced the sandbox's seeded one rather than defining it
// a second time.
func theMachineConfigSetsTheFloorOnce(ctx context.Context, want int64) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	data, err := os.ReadFile(machineConfigPath(s))
	if err != nil {
		return fmt.Errorf("reading machine config: %w", err)
	}
	var cfg struct {
		Global struct {
			Admission struct {
				DiskFloorGiB int64 `toml:"disk_floor_gib"`
			} `toml:"admission"`
		} `toml:"global"`
	}
	if _, err := toml.Decode(string(data), &cfg); err != nil {
		return fmt.Errorf("machine config does not decode: %w\n%s", err, data)
	}
	if cfg.Global.Admission.DiskFloorGiB != want {
		return fmt.Errorf("global.admission.disk_floor_gib = %d, want %d\n%s", cfg.Global.Admission.DiskFloorGiB, want, data)
	}
	if n := strings.Count(string(data), "disk_floor_gib"); n != 1 {
		return fmt.Errorf("machine config holds disk_floor_gib %d times, want once\n%s", n, data)
	}
	return nil
}

// theWorkspaceConfigGains appends the given TOML to the workspace root's
// .niwa/workspace.toml, the file the launch commands read. It lets a scenario
// write a value `niwa init` would refuse, such as a negative floor, after init.
func theWorkspaceConfigGains(ctx context.Context, body *godog.DocString) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	path := filepath.Join(s.workspaceRoot, ".niwa", "workspace.toml")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("opening %s: %w", path, err)
	}
	defer f.Close()
	if _, err := f.WriteString("\n" + body.Content + "\n"); err != nil {
		return fmt.Errorf("appending to %s: %w", path, err)
	}
	return nil
}

// workspaceRootEntries lists the names directly under the workspace root,
// sorted. A new instance directory would show up as a new name.
func workspaceRootEntries(root string) ([]string, error) {
	ents, err := os.ReadDir(root)
	if err != nil {
		return nil, fmt.Errorf("reading workspace root %s: %w", root, err)
	}
	names := make([]string, 0, len(ents))
	for _, e := range ents {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	return names, nil
}

func iRecordTheWorkspaceRootEntries(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	names, err := workspaceRootEntries(s.workspaceRoot)
	if err != nil {
		return err
	}
	s.recordedRootEntries = names
	return nil
}

func theWorkspaceRootEntriesAreUnchanged(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	if s.recordedRootEntries == nil {
		return fmt.Errorf("the workspace root entries were never recorded")
	}
	now, err := workspaceRootEntries(s.workspaceRoot)
	if err != nil {
		return err
	}
	if strings.Join(now, "\n") != strings.Join(s.recordedRootEntries, "\n") {
		return fmt.Errorf("workspace root entries changed\nbefore: %v\nafter:  %v", s.recordedRootEntries, now)
	}
	return nil
}

// theStderrStartsWith asserts the last command's stderr opens with the given
// text, so no other line precedes it.
func theStderrStartsWith(ctx context.Context, prefix string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	if !strings.HasPrefix(s.stderr, prefix) {
		return fmt.Errorf("stderr does not start with %q\nstderr was:\n%s", prefix, s.stderr)
	}
	return nil
}
