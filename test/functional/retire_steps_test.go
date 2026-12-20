package functional

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"syscall"

	"github.com/cucumber/godog"
)

// callerTerminalVar makes a dispatch read its caller as having a controlling
// terminal. Only the niwa_functional build reads it.
const callerTerminalVar = "NIWA_TEST_CALLER_TERMINAL"

// iRunWithNoControllingTerminal runs the command from the workspace root in a
// new session, so it has no controlling terminal even when the suite runs
// from one, and without buildEnv's word that a dispatch's caller has one.
// That is how caller placement tells a caller it can't place as a person
// from one at a terminal.
func iRunWithNoControllingTerminal(ctx context.Context, command string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	args := strings.Fields(command)
	if len(args) > 0 && args[0] == "niwa" {
		args[0] = s.binPath
	}
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = s.workspaceRoot
	cmd.Env = append(s.buildEnv(), callerTerminalVar+"=")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	s.stdout, s.stderr, s.shellPwd = stdout.String(), stderr.String(), ""
	s.exitCode = 0
	if err != nil {
		exitErr, ok := err.(*exec.ExitError)
		if !ok {
			return ctx, fmt.Errorf("command execution failed: %w", err)
		}
		s.exitCode = exitErr.ExitCode()
	}
	recordDispatchInstance(s, command)
	return ctx, nil
}

// registerRetireSteps wires the niwa retire steps into the scenario context.
func registerRetireSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^I run "([^"]*)" from the workspace root with no controlling terminal$`, iRunWithNoControllingTerminal)
}
