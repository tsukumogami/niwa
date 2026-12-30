package functional

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/cucumber/godog"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/testutil/holderstub"
)

// Steps for niwa watch discard given one staged review.

func registerWatchDiscardSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^I discard the staged review of "([^"]*)" by its (handle|session id|short id) with "([^"]*)"$`, iDiscardTheStagedReview)
	ctx.Step(`^I discard the staged review of "([^"]*)" at a terminal, answering "([^"]*)"$`, iDiscardTheStagedReviewAnswering)
	ctx.Step(`^I discard the staged review of "([^"]*)" with standard error sent to a file$`, iDiscardTheStagedReviewWithStderrToAFile)
	ctx.Step(`^I (clean up|discard) the noted review by its handle$`, iRunOnTheNotedReview)
	ctx.Step(`^the noted review is whole$`, theNotedReviewIsWhole)
	ctx.Step(`^nothing is left of the noted review$`, nothingIsLeftOfTheNotedReview)
	ctx.Step(`^the noted review's instance, mapping and staged record are left, and its session is gone$`, theNotedReviewLostOnlyItsSession)
	ctx.Step(`^the noted review's instance can be deleted again$`, theNotedReviewsInstanceCanBeDeletedAgain)
	ctx.Step(`^the noted review's session was removed in claude agents$`, theNotedReviewsSessionWasRemoved)
	ctx.Step(`^the staged record of "([^"]*)" names an instance outside the workspace$`, theStagedRecordNamesAnInstanceElsewhere)
	ctx.Step(`^the discard document lists:$`, theDiscardDocumentLists)
	ctx.Step(`^Claude Code keeps no process records$`, claudeCodeKeepsNoProcessRecords)
	ctx.Step(`^I run niwa (stop|destroy) on the noted review's instance$`, iRunOnTheNotedReviewsInstance)

	var other *holderstub.Process
	quit := func() {
		if other != nil {
			other.End()
			other = nil
		}
	}
	ctx.Step(`^another program has the noted review's session open$`, func(ctx context.Context) error {
		s, n, err := noted(ctx)
		if err != nil {
			return err
		}
		dir := filepath.Join(s.homeDir, ".claude", "sessions")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		other, err = holderstub.Start(holderstub.Holder{
			SessionsDir: dir, Session: n.session, Kind: "interactive", Entrypoint: "sdk-ts", Dir: s.homeDir,
		})
		return err
	})
	ctx.Step(`^the other program quits$`, func() { quit() })
	ctx.After(func(ctx context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		quit()
		return ctx, nil
	})
}

// iDiscardTheStagedReview runs niwa watch discard <flags> -- <name>.
func iDiscardTheStagedReview(ctx context.Context, request, by, flags string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	rec, err := findStagedReview(s, request)
	if err != nil {
		return err
	}
	name, err := reviewName(rec, by)
	if err != nil {
		return err
	}
	args := append([]string{"watch", "discard"}, strings.Fields(flags)...)
	return runNiwaElements(s, s.workspaceRoot, append(args, "--", name))
}

func iDiscardTheStagedReviewAnswering(ctx context.Context, request, answer string) error {
	return discardWith(ctx, request, func(s *testState, command string) (ptyRun, error) {
		return runUnderPTY(ctx, s, command, answer+`\n`)
	})
}

// iDiscardTheStagedReviewWithStderrToAFile runs the command with a terminal
// on its standard input alone.
func iDiscardTheStagedReviewWithStderrToAFile(ctx context.Context, request string) error {
	return discardWith(ctx, request, func(s *testState, command string) (ptyRun, error) {
		return runAtATerminal(ctx, s, command)
	})
}

func discardWith(ctx context.Context, request string, do func(*testState, string) (ptyRun, error)) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	rec, err := findStagedReview(s, request)
	if err != nil {
		return err
	}
	run, err := do(s, "niwa watch discard "+rec.Handle)
	if err != nil {
		return err
	}
	s.stdout, s.stderr, s.exitCode = run.stdout, run.stderr, run.exitCode
	return nil
}

func iRunOnTheNotedReview(ctx context.Context, what string) error {
	s, n, err := noted(ctx)
	if err != nil {
		return err
	}
	args := []string{"watch", "discard", "--yes", "--", n.handle}
	if what == "clean up" {
		args = []string{"cleanup", n.handle}
	}
	return runNiwaElements(s, s.workspaceRoot, args)
}

func iRunOnTheNotedReviewsInstance(ctx context.Context, command string) error {
	s, n, err := noted(ctx)
	if err != nil {
		return err
	}
	return runNiwaElements(s, s.workspaceRoot, []string{command, filepath.Base(n.instance)})
}

// claudeCodeKeepsNoProcessRecords removes the scenario's own folder of them,
// and has the stub leave it out from here on.
func claudeCodeKeepsNoProcessRecords(ctx context.Context) error {
	s, _, err := noted(ctx)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(s.retask.stub.State, "no-process-records"), nil, 0o600); err != nil {
		return err
	}
	return os.RemoveAll(filepath.Join(s.homeDir, ".claude", "sessions"))
}

// notedReviewParts says which of the noted review's parts are on disk.
func notedReviewParts(ctx context.Context) (map[string]bool, error) {
	s, n, err := noted(ctx)
	if err != nil {
		return nil, err
	}
	parts := map[string]bool{}
	for part, path := range map[string]string{
		"session":  filepath.Join(s.homeDir, ".claude", "jobs", n.session[:8]),
		"instance": n.instance,
		"mapping":  notedReviewMappingPath(s, n),
		"record":   stagedRecordPath(s, n.handle),
	} {
		_, err := os.Lstat(path)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		parts[part] = err == nil
	}
	return parts, nil
}

func checkNotedParts(ctx context.Context, want map[string]bool) error {
	parts, err := notedReviewParts(ctx)
	if err != nil {
		return err
	}
	for part, there := range parts {
		if there != want[part] {
			return fmt.Errorf("the noted review's %s is there: %v, want %v (all parts: %v)", part, there, want[part], parts)
		}
	}
	return nil
}

func theNotedReviewIsWhole(ctx context.Context) error {
	return checkNotedParts(ctx, map[string]bool{"session": true, "instance": true, "mapping": true, "record": true})
}

func nothingIsLeftOfTheNotedReview(ctx context.Context) error {
	return checkNotedParts(ctx, nil)
}

func theNotedReviewLostOnlyItsSession(ctx context.Context) error {
	return checkNotedParts(ctx, map[string]bool{"instance": true, "mapping": true, "record": true})
}

// theNotedReviewsInstanceCanBeDeletedAgain lifts the read-only fault a
// scenario's plant command made, and stops the command from running again.
func theNotedReviewsInstanceCanBeDeletedAgain(ctx context.Context) error {
	s, n, err := noted(ctx)
	if err != nil {
		return err
	}
	s.envOverrides["NIWA_TEST_REMOVAL_PLANT_CMD"] = ""
	makeWritable(n.instance)
	return nil
}

// theNotedReviewsSessionWasRemoved removes the session from the stub, its
// listing row and its job directory, as a person does in claude agents.
func theNotedReviewsSessionWasRemoved(ctx context.Context) error {
	s, n, err := noted(ctx)
	if err != nil {
		return err
	}
	_, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	short := n.session[:8]
	if err := rs.stub.SetAlive(short, false, "idle"); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, filepath.Join(rs.stub.BinDir, "claude"), "rm", short)
	cmd.Env = append(append(os.Environ(), rs.stub.Env()...), "HOME="+s.homeDir)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("the stub's claude rm: %w\n%s", err, out)
	}
	return nil
}

func theStagedRecordNamesAnInstanceElsewhere(ctx context.Context, request string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	rec, err := findStagedReview(s, request)
	if err != nil {
		return err
	}
	elsewhere := filepath.Join(s.sandbox, "elsewhere")
	if err := os.MkdirAll(elsewhere, 0o755); err != nil {
		return err
	}
	return editStagedRecord(s, rec.Handle, func(doc map[string]any) { doc["instance_path"] = elsewhere })
}

// theDiscardDocumentLists checks the niwa.watch.discard/v1 document on
// standard output: one table row per review, with its request, its outcome,
// the step that kept it and a piece of the reason.
func theDiscardDocumentLists(ctx context.Context, table *godog.Table) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	var doc clidoc.WatchDiscard
	if err := json.Unmarshal([]byte(s.stdout), &doc); err != nil {
		return fmt.Errorf("the output isn't one document: %w\n%s", err, s.stdout)
	}
	if doc.Schema != clidoc.KindWatchDiscard || len(doc.Reviews) != len(table.Rows)-1 {
		return fmt.Errorf("schema %q with %d reviews, want %q with %d\n%s", doc.Schema, len(doc.Reviews), clidoc.KindWatchDiscard, len(table.Rows)-1, s.stdout)
	}
	for _, row := range table.Rows[1:] {
		request, outcome, step, reason := row.Cells[0].Value, row.Cells[1].Value, row.Cells[2].Value, row.Cells[3].Value
		found := false
		for _, r := range doc.Reviews {
			if r.Request == request {
				found = r.Outcome == outcome && r.Step == step && strings.Contains(r.Reason, reason) && (reason != "" || r.Reason == "")
			}
		}
		if !found {
			return fmt.Errorf("no review %s %s at %q for %q\n%s", request, outcome, step, reason, s.stdout)
		}
	}
	return nil
}
