package functional

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/removal"
)

// registerDiscardSteps wires the steps the discard scenarios use: niwa
// discard at a terminal whose person types the code shown (or something
// else), a discard record written by hand, and the kept set's entry as time
// passes.
func registerDiscardSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^I discard "([^"]*)" at a terminal, typing the code shown$`, func(ctx context.Context, args string) error {
		return iDiscardAtATerminal(ctx, args, "", fromRoot)
	})
	ctx.Step(`^I discard "([^"]*)" at a terminal, typing "([^"]*)"$`, func(ctx context.Context, args, typed string) error {
		return iDiscardAtATerminal(ctx, args, typed, fromRoot)
	})
	ctx.Step(`^I discard "([^"]*)" from inside the dispatch instance at a terminal$`, func(ctx context.Context, args string) error {
		return iDiscardAtATerminal(ctx, args, "", fromInstance)
	})
	ctx.Step(`^I discard "([^"]*)" from a link to the workspace root at a terminal, typing the code shown$`, func(ctx context.Context, args string) error {
		return iDiscardAtATerminal(ctx, args, "", fromRootLink)
	})
	ctx.Step(`^I discard "([^"]*)" at a terminal as a dispatched session, typing any code shown$`, func(ctx context.Context, args string) error {
		return iDiscardAtATerminal(ctx, args, "", fromRoot, "NIWA_CALLER_KEY="+strings.Repeat("5", 64))
	})
	ctx.Step(`^I discard "([^"]*)" with no controlling terminal$`, iDiscardWithNoControllingTerminal)
	ctx.Step(`^the dispatch instance has no discard record$`, theDispatchInstanceHasNoDiscardRecord)
	ctx.Step(`^the dispatch instance carries a hand-written discard record naming "([^"]*)"$`, theDispatchInstanceCarriesAHandWrittenDiscardRecord)
	ctx.Step(`^"([^"]*)" in the dispatch instance is a link to "([^"]*)" under the home directory$`, aPathInTheDispatchInstanceIsALink)
	ctx.Step(`^the dispatch instance carries a keep record reviewed in 1 day naming its files "([^"]*)"$`, func(ctx context.Context, paths string) error {
		return carryKeepRecordNamingFiles(ctx, paths, map[string]any{"review": time.Now().UTC().AddDate(0, 0, 1).Format(time.DateOnly)})
	})
	ctx.Step(`^the kept set holds "([^"]*)" from the dispatch instance as discarded$`, theKeptSetHoldsDiscarded)
	ctx.Step(`^the kept set entry of the dispatch instance holds no "([^"]*)" part$`, theKeptSetEntryHoldsNoPart)
	ctx.Step(`^(\d+) days? pass(?:es)? for the kept set entry of the dispatch instance$`, daysPassForTheKeptSetEntry)
	ctx.Step(`^the listing gives the "([^"]*)" part as "([^"]*)"$`, theListingGivesThePartAs)
}

// discardArgs are niwa discard's arguments from a step's text, {instance}
// standing for the dispatch instance's name.
func discardArgs(ctx context.Context, args string) (*testState, string, []string, error) {
	s := getState(ctx)
	if s == nil {
		return nil, "", nil, errors.New("no test state")
	}
	inst, err := lastDispatchInstance(ctx)
	if err != nil {
		return nil, "", nil, err
	}
	fields := strings.Fields(strings.ReplaceAll(args, "{instance}", filepath.Base(inst)))
	return s, inst, append([]string{s.binPath, "discard"}, fields...), nil
}

// confirmPrompt finds the code a confirmation asks for in what the terminal
// showed.
var confirmPrompt = regexp.MustCompile(`type (\S+) to [^\n]*: $`)

// The directories a step runs niwa discard from: the workspace root, a symlink
// to it, or the dispatch instance.
const (
	fromRoot = iota
	fromRootLink
	fromInstance
)

// iDiscardAtATerminal runs niwa discard under a pty of its own, so it has a
// controlling terminal, and answers its confirmation as a person would: it
// waits for the prompt, then types typed, or the code the prompt shows when
// typed is empty. from is the directory it runs in, and env is set for this
// one command. The output is what the terminal showed.
func iDiscardAtATerminal(ctx context.Context, args, typed string, from int, env ...string) error {
	s, inst, argv, err := discardArgs(ctx, args)
	if err != nil {
		return err
	}
	typed = strings.ReplaceAll(typed, "{instance}", filepath.Base(inst))
	cwd := s.workspaceRoot
	switch from {
	case fromInstance:
		cwd = inst
	case fromRootLink:
		cwd += "-link"
		if err := os.Symlink(s.workspaceRoot, cwd); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
	}
	return answerAtATerminal(ctx, s, argv, typed, cwd, env...)
}

// answerAtATerminal runs argv, niwa and its arguments, in cwd under a pty of
// its own and types typed at its confirmation, or the code it shows when typed
// is empty.
func answerAtATerminal(ctx context.Context, s *testState, argv []string, typed, cwd string, env ...string) error {
	if _, err := exec.LookPath("script"); err != nil {
		return fmt.Errorf("`script` not on PATH; cannot drive a terminal: %w", err)
	}
	quoted := make([]string, len(argv))
	for i, a := range argv {
		quoted[i] = shellQuote(a)
	}
	runCtx, cancel := context.WithTimeout(ctx, ptyStepTimeout)
	defer cancel()
	cmd := scriptCommand(runCtx, "cd "+shellQuote(cwd)+" && exec "+strings.Join(quoted, " "))
	cmd.Env = append(s.buildEnv(), env...)
	pr, pw, err := os.Pipe()
	if err != nil {
		return err
	}
	defer pr.Close()
	var shown ptyTranscript
	cmd.Stdin, cmd.Stdout, cmd.Stderr = pr, &shown, &shown
	if err := cmd.Start(); err != nil {
		pw.Close()
		return err
	}
	done := make(chan struct{})
	typist := make(chan struct{})
	go func() {
		defer close(typist)
		defer pw.Close()
		for {
			if m := confirmPrompt.FindStringSubmatch(shown.String()); m != nil {
				answer := typed
				if answer == "" {
					answer = m[1]
				}
				_, _ = io.WriteString(pw, answer+"\n")
				time.Sleep(ptyInputTail)
				return
			}
			select {
			case <-done:
				return
			case <-time.After(20 * time.Millisecond):
			}
		}
	}()
	runErr := cmd.Wait()
	close(done)
	<-typist
	if runCtx.Err() != nil {
		return fmt.Errorf("niwa %s did not finish within %s; the terminal showed:\n%s", argv[1], ptyStepTimeout, shown.String())
	}
	s.stdout, s.stderr, s.shellPwd, s.exitCode = shown.String(), shown.String(), "", 0
	if runErr != nil {
		var exitErr *exec.ExitError
		if !errors.As(runErr, &exitErr) {
			return fmt.Errorf("running niwa %s: %w", argv[1], runErr)
		}
		s.exitCode = exitErr.ExitCode()
	}
	return nil
}

func iDiscardWithNoControllingTerminal(ctx context.Context, args string) (context.Context, error) {
	_, _, argv, err := discardArgs(ctx, args)
	if err != nil {
		return ctx, err
	}
	return iRunWithNoControllingTerminal(ctx, strings.Join(argv, " "))
}

// theDispatchInstanceHasNoDiscardRecord checks there is neither a
// discard.json nor a ledger entry for one.
func theDispatchInstanceHasNoDiscardRecord(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return errors.New("no test state")
	}
	inst, err := lastDispatchInstance(ctx)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(filepath.Join(inst, removal.DiscardRecordPath)); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%s is there (%v)", removal.DiscardRecordPath, err)
	}
	b, err := os.ReadFile(hostdir.LedgerPath(s.homeDir, s.workspaceRoot, filepath.Base(inst)))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if strings.Contains(string(b), removal.DiscardName) {
		return fmt.Errorf("the ledger has a discard entry:\n%s", b)
	}
	return nil
}

func theDispatchInstanceCarriesAHandWrittenDiscardRecord(ctx context.Context, p string) error {
	inst, err := lastDispatchInstance(ctx)
	if err != nil {
		return err
	}
	b, err := json.Marshal(map[string]any{
		"schema":   removal.DiscardSchema,
		"instance": filepath.Base(inst),
		"paths":    []any{map[string]any{"path": p, "owner": "dana", "written_at": time.Now().UTC()}},
	})
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(inst, removal.DiscardRecordPath), b, 0o600)
}

func aPathInTheDispatchInstanceIsALink(ctx context.Context, rel, target string) error {
	s := getState(ctx)
	if s == nil {
		return errors.New("no test state")
	}
	inst, err := lastDispatchInstance(ctx)
	if err != nil {
		return err
	}
	return os.Symlink(filepath.Join(s.homeDir, target), filepath.Join(inst, filepath.FromSlash(rel)))
}

// keptEntry is the dispatch instance's one kept-set entry, its path and
// record.
func keptEntry(ctx context.Context) (string, map[string]any, error) {
	s := getState(ctx)
	if s == nil {
		return "", nil, errors.New("no test state")
	}
	inst, err := lastDispatchInstance(ctx)
	if err != nil {
		return "", nil, err
	}
	entries, err := keptEntries(s, inst)
	if err != nil {
		return "", nil, err
	}
	if len(entries) != 1 {
		return "", nil, fmt.Errorf("the kept set holds %d entries for %s, want 1\nstderr:\n%s", len(entries), filepath.Base(inst), s.stderr)
	}
	b, err := os.ReadFile(filepath.Join(entries[0], "entry.json"))
	if err != nil {
		return "", nil, err
	}
	var rec map[string]any
	if err := json.Unmarshal(b, &rec); err != nil {
		return "", nil, fmt.Errorf("entry.json: %w", err)
	}
	return entries[0], rec, nil
}

// theKeptSetHoldsDiscarded checks rel is under the entry's discarded/ with
// the sha256 entry.json gives it there.
func theKeptSetHoldsDiscarded(ctx context.Context, rel string) error {
	dir, rec, err := keptEntry(ctx)
	if err != nil {
		return err
	}
	files, _ := rec["discarded"].([]any)
	for _, f := range files {
		m, _ := f.(map[string]any)
		if m["path"] != rel {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, "discarded", filepath.FromSlash(rel)))
		if err != nil {
			return fmt.Errorf("the moved file: %w", err)
		}
		sum := sha256.Sum256(b)
		if got := hex.EncodeToString(sum[:]); got != m["sha256"] {
			return fmt.Errorf("the moved file's sha256 is %s, the entry records %v", got, m["sha256"])
		}
		return nil
	}
	return fmt.Errorf("entry.json lists no discarded %s: %v", rel, rec["discarded"])
}

func theKeptSetEntryHoldsNoPart(ctx context.Context, part string) error {
	dir, _, err := keptEntry(ctx)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(filepath.Join(dir, part)); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("the entry holds %s/ (%v)", part, err)
	}
	return nil
}

// daysPassForTheKeptSetEntry plays days passing for the entry by moving
// every time its entry.json records, but the instance's own creation time,
// that far into the past.
func daysPassForTheKeptSetEntry(ctx context.Context, days int) error {
	dir, rec, err := keptEntry(ctx)
	if err != nil {
		return err
	}
	for _, k := range []string{"moved", "due", "first_shown_due", "discarded_due", "discarded_first_shown_due"} {
		v, _ := rec[k].(string)
		if v == "" {
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, v)
		if err != nil {
			return fmt.Errorf("entry.json's %s: %w", k, err)
		}
		rec[k] = at.AddDate(0, 0, -days).Format(time.RFC3339Nano)
	}
	b, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "entry.json"), b, 0o600)
}

// theListingGivesThePartAs checks the state niwa list --kept printed for a
// part, on the part's own line.
func theListingGivesThePartAs(ctx context.Context, part, want string) error {
	s := getState(ctx)
	if s == nil {
		return errors.New("no test state")
	}
	line := regexp.MustCompile(`(?m)^  ` + regexp.QuoteMeta(part) + `/ due \S+, ([a-z-]+)`)
	m := line.FindStringSubmatch(s.stdout)
	if m == nil {
		return fmt.Errorf("the listing has no %s/ line:\n%s", part, s.stdout)
	}
	if m[1] != want {
		return fmt.Errorf("%s/ is %s, want %s:\n%s", part, m[1], want, s.stdout)
	}
	return nil
}
