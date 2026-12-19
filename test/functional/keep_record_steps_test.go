package functional

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/tsukumogami/niwa/internal/removal"
)

// registerKeepRecordSteps wires the steps the keep record scenarios use: a
// keep record written into an instance, a brief time between two files of a
// job directory, and the over command's call log.
func registerKeepRecordSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^the dispatch instance carries a keep record written "([^"]*)" ago with members:$`, theDispatchInstanceCarriesAKeepRecord)
	ctx.Step(`^instance "([^"]*)" carries a keep record written "([^"]*)" ago with members:$`, theInstanceCarriesAKeepRecord)
	ctx.Step(`^I remember the keep record of the dispatch instance$`, iRememberTheKeepRecord)
	ctx.Step(`^the keep record of the dispatch instance is unchanged$`, theKeepRecordIsUnchanged)
	ctx.Step(`^the dispatch instance's keep record gains a brief written now$`, theKeepRecordGainsABriefWrittenNow)
	ctx.Step(`^a file "([^"]*)" is written in the job directory of session "([^"]*)"$`, aFileIsWrittenInTheJobDirectory)
	ctx.Step(`^the over command is a script that logs each call and exits (\d+)$`, theOverCommandLogsEachCall)
	ctx.Step(`^the over command was called (\d+) times?$`, theOverCommandWasCalled)
	ctx.Step(`^I run "([^"]*)" inside the dispatch instance$`, iRunInsideTheDispatchInstance)
	ctx.Step(`^a link "([^"]*)" in the dispatch instance points at "([^"]*)" under the home directory$`, aLinkInTheDispatchInstancePointsAt)
	ctx.Step(`^the file "([^"]*)" under the home directory still holds "([^"]*)"$`, theHomeFileStillHolds)
}

// overCallLog is where the logging over command appends one line a call.
const overCallLog = "over-calls.log"

// keepRecordKey keys the bytes of the keep record a step remembered.
type keepRecordKey struct{}

// writeKeepRecord writes inst's .niwa/keep.json: a niwa.keep/v1 record for
// the instance written ago before now, with the doc string's JSON object
// merged over it.
func writeKeepRecord(inst, ago string, body *godog.DocString) error {
	d, err := time.ParseDuration(ago)
	if err != nil {
		return fmt.Errorf("parsing %q as a duration: %w", ago, err)
	}
	at := time.Now().Add(-d).UTC()
	r := map[string]any{
		"schema":     removal.KeepSchema,
		"instance":   filepath.Base(inst),
		"written":    at.Format(time.DateOnly),
		"written_at": at.Format(time.RFC3339Nano),
	}
	if body != nil && strings.TrimSpace(body.Content) != "" {
		var extra map[string]any
		if err := json.Unmarshal([]byte(body.Content), &extra); err != nil {
			return fmt.Errorf("the members aren't a JSON object: %w", err)
		}
		for k, v := range extra {
			r[k] = v
		}
	}
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(inst, removal.KeepRecordPath), b, 0o644)
}

func theDispatchInstanceCarriesAKeepRecord(ctx context.Context, ago string, body *godog.DocString) error {
	inst, err := lastDispatchInstance(ctx)
	if err != nil {
		return err
	}
	return writeKeepRecord(inst, ago, body)
}

func theInstanceCarriesAKeepRecord(ctx context.Context, name, ago string, body *godog.DocString) error {
	s := getState(ctx)
	if s == nil {
		return errors.New("no test state")
	}
	return writeKeepRecord(filepath.Join(s.workspaceRoot, name), ago, body)
}

func iRememberTheKeepRecord(ctx context.Context) (context.Context, error) {
	inst, err := lastDispatchInstance(ctx)
	if err != nil {
		return ctx, err
	}
	b, err := os.ReadFile(filepath.Join(inst, removal.KeepRecordPath))
	if err != nil {
		return ctx, err
	}
	return context.WithValue(ctx, keepRecordKey{}, b), nil
}

func theKeepRecordIsUnchanged(ctx context.Context) error {
	want, ok := ctx.Value(keepRecordKey{}).([]byte)
	if !ok {
		return errors.New("no keep record was remembered")
	}
	inst, err := lastDispatchInstance(ctx)
	if err != nil {
		return err
	}
	got, err := os.ReadFile(filepath.Join(inst, removal.KeepRecordPath))
	if err != nil {
		return fmt.Errorf("the keep record is gone: %w", err)
	}
	if string(got) != string(want) {
		return fmt.Errorf("the keep record changed:\n%s\nwant\n%s", got, want)
	}
	return nil
}

// theKeepRecordGainsABriefWrittenNow sets the keep record's brief time to
// now, with a pause before and after so a file written before the step and
// one written after it fall clearly on either side, inode change time
// included.
func theKeepRecordGainsABriefWrittenNow(ctx context.Context) error {
	inst, err := lastDispatchInstance(ctx)
	if err != nil {
		return err
	}
	path := filepath.Join(inst, removal.KeepRecordPath)
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var r map[string]any
	if err := json.Unmarshal(b, &r); err != nil {
		return err
	}
	time.Sleep(1100 * time.Millisecond)
	r["brief"] = map[string]any{"written_at": time.Now().UTC().Format(time.RFC3339Nano)}
	time.Sleep(1100 * time.Millisecond)
	if b, err = json.Marshal(r); err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}

func aFileIsWrittenInTheJobDirectory(ctx context.Context, name, sessionID string) error {
	s := getState(ctx)
	if s == nil {
		return errors.New("no test state")
	}
	p := filepath.Join(jobDirOf(s, sessionID), name)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(name+"\n"), 0o600)
}

// theOverCommandLogsEachCall writes $HOME/over-command as a script that
// appends the unit it was asked about to $HOME/over-calls.log and exits code.
func theOverCommandLogsEachCall(ctx context.Context, code int) error {
	s := getState(ctx)
	if s == nil {
		return errors.New("no test state")
	}
	body := fmt.Sprintf("#!/bin/sh\necho \"$NIWA_REMOVE_PATH\" >> \"$HOME/%s\"\nexit %d\n", overCallLog, code)
	return os.WriteFile(filepath.Join(s.homeDir, overCommandScript), []byte(body), 0o755)
}

func theOverCommandWasCalled(ctx context.Context, n int) error {
	s := getState(ctx)
	if s == nil {
		return errors.New("no test state")
	}
	b, err := os.ReadFile(filepath.Join(s.homeDir, overCallLog))
	if errors.Is(err, os.ErrNotExist) {
		b, err = nil, nil
	}
	if err != nil {
		return err
	}
	lines := strings.Count(string(b), "\n")
	if lines != n {
		return fmt.Errorf("the over command was called %d times, want %d:\n%s", lines, n, b)
	}
	return nil
}

func iRunInsideTheDispatchInstance(ctx context.Context, command string) error {
	inst, err := lastDispatchInstance(ctx)
	if err != nil {
		return err
	}
	return runNiwa(getState(ctx), inst, command)
}

func aLinkInTheDispatchInstancePointsAt(ctx context.Context, name, target string) error {
	inst, err := lastDispatchInstance(ctx)
	if err != nil {
		return err
	}
	return os.Symlink(filepath.Join(getState(ctx).homeDir, target), filepath.Join(inst, name))
}

func theHomeFileStillHolds(ctx context.Context, name, want string) error {
	s := getState(ctx)
	if s == nil {
		return errors.New("no test state")
	}
	b, err := os.ReadFile(filepath.Join(s.homeDir, name))
	if err != nil {
		return err
	}
	if string(b) != want {
		return fmt.Errorf("%s holds %q, want %q", name, b, want)
	}
	return nil
}
