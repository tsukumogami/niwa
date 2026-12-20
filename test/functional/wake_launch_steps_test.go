package functional

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/cucumber/godog"
)

// wakeLaunchLines checks lines, one per launch as a fake claude records them
// ("<KOTO_WAKE_WATCHER> <KOTO_WAKE_WATCHER_ON>"), against want launches each
// naming niwa and the scenario home's wake switch.
func wakeLaunchLines(s *testState, lines []string, want int) error {
	if len(lines) != want {
		return fmt.Errorf("recorded %d launches, want %d: %q", len(lines), want, lines)
	}
	expect := "niwa " + filepath.Join(s.homeDir, ".niwa", "wake", "on")
	for i, l := range lines {
		if l != expect {
			return fmt.Errorf("launch %d ran with wake variables %q, want %q", i+1, l, expect)
		}
	}
	return nil
}

// theCopyRuleStubRecordedWakeLaunches reads the copy-rule stub's per-launch
// record of the two wake variables.
func theCopyRuleStubRecordedWakeLaunches(ctx context.Context, want int) error {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	lines, err := rs.stub.LaunchWakeVars()
	if err != nil {
		return err
	}
	return wakeLaunchLines(s, lines, want)
}

// theDispatchFakeRecordedWakeLaunches reads the dispatch fake's per-launch
// record of the two wake variables.
func theDispatchFakeRecordedWakeLaunches(ctx context.Context, want int) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	data, err := os.ReadFile(filepath.Join(s.homeDir, "launch-wake-vars"))
	if err != nil {
		return err
	}
	return wakeLaunchLines(s, strings.Split(strings.TrimRight(string(data), "\n"), "\n"), want)
}

// theWakeNeededStampExists checks ~/.niwa/wake/needed is a regular file.
func theWakeNeededStampExists(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	fi, err := os.Lstat(filepath.Join(s.homeDir, ".niwa", "wake", "needed"))
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("~/.niwa/wake/needed is %v, not a regular file", fi.Mode())
	}
	return nil
}

// registerWakeLaunchSteps wires the wake launch-variable steps. Called from
// initializeScenario.
func registerWakeLaunchSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^the copy-rule claude stub recorded (\d+) launches, each with KOTO_WAKE_WATCHER=niwa and the home's wake switch$`, theCopyRuleStubRecordedWakeLaunches)
	ctx.Step(`^the fake claude recorded (\d+) launch(?:es)?, each with KOTO_WAKE_WATCHER=niwa and the home's wake switch$`, theDispatchFakeRecordedWakeLaunches)
	ctx.Step(`^the wake needed stamp exists$`, theWakeNeededStampExists)
}
