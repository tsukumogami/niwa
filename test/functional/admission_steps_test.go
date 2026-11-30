package functional

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/cucumber/godog"
)

// registerAdmissionSteps wires the steps the launch-admission scenarios use
// beyond the generic ones.
func registerAdmissionSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^I record the workspace root entries$`, iRecordTheWorkspaceRootEntries)
	ctx.Step(`^the workspace root entries are unchanged$`, theWorkspaceRootEntriesAreUnchanged)
	ctx.Step(`^the stderr starts with "([^"]*)"$`, theStderrStartsWith)
	ctx.Step(`^the stderr contains these lines in order, each at column 0:$`, theStderrContainsLinesAtColumnZero)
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
