package functional

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/cucumber/godog"
)

// retask_umask_steps_test.go holds the steps for a retask on a host whose
// umask is 002, where niwa#712 was reported: Claude Code leaves a session's
// job directory and its tmp writable by group there, and its worker process
// outlives a stop while it writes its exit hand-off. A wake before that
// process exits starts a copy, whatever the modes are.

// theProcessUmaskIs sets the umask the scenario's commands inherit, and puts
// the previous one back when the scenario ends.
func theProcessUmaskIs(ctx context.Context, mask string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	var m int
	if _, err := fmt.Sscanf(mask, "%o", &m); err != nil {
		return ctx, fmt.Errorf("umask %q: %w", mask, err)
	}
	prev := syscall.Umask(m)
	s.cleanups = append(s.cleanups, func() { syscall.Umask(prev) })
	return ctx, nil
}

// theCopyRuleClaudeStubRunsWorkersThatOutliveAStop gives every worker the
// stub starts a real process that runs on for the given seconds after its
// stop.
func theCopyRuleClaudeStubRunsWorkersThatOutliveAStop(ctx context.Context, seconds string) (context.Context, error) {
	_, rs, err := retaskState(ctx)
	if err != nil {
		return ctx, err
	}
	if err := rs.stub.SetKnob("PROCESS", "real"); err != nil {
		return ctx, err
	}
	return ctx, rs.stub.SetKnob("LINGER", seconds)
}

func (rs *retaskScenario) jobDir(s *testState) string {
	return filepath.Join(s.homeDir, ".claude", "jobs", rs.handle)
}

// theRetaskWorkersJobDirectoryHoldsATmpDirectory creates the tmp directory
// Claude Code keeps in a session's job directory, under the current umask.
func theRetaskWorkersJobDirectoryHoldsATmpDirectory(ctx context.Context) (context.Context, error) {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return ctx, err
	}
	return ctx, os.Mkdir(filepath.Join(rs.jobDir(s), "tmp"), 0o777)
}

// theRetaskWorkersJobDirectoryAndItsTmpAreMode checks both modes.
func theRetaskWorkersJobDirectoryAndItsTmpAreMode(ctx context.Context, mode string) error {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	var want os.FileMode
	if _, err := fmt.Sscanf(mode, "%o", &want); err != nil {
		return fmt.Errorf("mode %q: %w", mode, err)
	}
	dir := rs.jobDir(s)
	for _, p := range []string{dir, filepath.Join(dir, "tmp")} {
		info, err := os.Lstat(p)
		if err != nil {
			return err
		}
		if got := info.Mode().Perm(); got != want {
			return fmt.Errorf("%s is mode %o, want %o", p, got, want)
		}
	}
	return nil
}

// registerRetaskUmaskSteps wires the steps above. Called from
// initializeScenario.
func registerRetaskUmaskSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^the process umask is (\d+)$`, theProcessUmaskIs)
	ctx.Step(`^the copy-rule claude stub runs workers that outlive a stop by (\d+) seconds?$`, theCopyRuleClaudeStubRunsWorkersThatOutliveAStop)
	ctx.Step(`^the retask worker's job directory holds a tmp directory$`, theRetaskWorkersJobDirectoryHoldsATmpDirectory)
	ctx.Step(`^the retask worker's job directory and its tmp are mode (\d+)$`, theRetaskWorkersJobDirectoryAndItsTmpAreMode)
}
