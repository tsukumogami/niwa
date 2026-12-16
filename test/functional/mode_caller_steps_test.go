package functional

import (
	"context"
	"fmt"
	"strings"

	"github.com/cucumber/godog"
)

// The steps of mode-set-caller.feature. niwa mode set and niwa wait clear
// place their caller, so a person's call runs at a real terminal (a pty from
// `script`, see steps_pty_test.go), the way niwa observe arm's does; they
// share its runners. Neither command shows a code, so nothing is typed.

func registerModeCallerSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^I run "([^"]*)" at a terminal$`, iRunAtATerminalTypingTheCode)
	ctx.Step(`^I run "([^"]*)" at a terminal under an agent process with its variables removed$`, iRunAtATerminalUnderAnAgentProcess)
	ctx.Step(`^the output's document records the caller as a person$`, theDocumentRecordsAPerson)
	ctx.Step(`^the output's document says set_by person$`, theDocumentSaysSetByPerson)
	ctx.Step(`^the output's document says cleared true$`, theDocumentSaysCleared)
}

func outputHas(ctx context.Context, want string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	if !strings.Contains(s.stdout, want) {
		return fmt.Errorf("output doesn't contain %s:\n%s", want, s.stdout)
	}
	return nil
}

func theDocumentRecordsAPerson(ctx context.Context) error {
	return outputHas(ctx, `"attribution":{"kind":"person"`)
}

func theDocumentSaysSetByPerson(ctx context.Context) error {
	return outputHas(ctx, `"set_by":"person"`)
}

func theDocumentSaysCleared(ctx context.Context) error {
	return outputHas(ctx, `"cleared":true`)
}
