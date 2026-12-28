package functional

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cucumber/godog"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// Steps for the hand-removal scenarios: an unforced niwa destroy refuses an
// instance with the same check name and evidence niwa reap keeps it with.

func registerHandRemovalSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^I note the "([a-z ]+)" check line of the error output$`, iNoteTheCheckLine)
	ctx.Step(`^the error output has the noted check line in a kept-unit line$`, theErrorOutputHasTheNotedLineInAKeptLine)
	ctx.Step(`^I run niwa destroy on the noted review instance from the workspace root$`, iDestroyTheNotedReviewInstance)
	ctx.Step(`^I clean up the dispatch instance from the workspace root with "([^"]*)"$`, iCleanUpTheDispatchInstanceFromTheWorkspaceRoot)
	ctx.Step(`^I run niwa cleanup on the noted review instance from the workspace root$`, iCleanUpTheNotedReviewInstance)
	ctx.Step(`^koto has no record of any session$`, kotoHasNoRecordOfAnySession)
	ctx.Step(`^I clean up the dispatch instance from the workspace root with "([^"]*)", typing the code it shows$`, iCleanUpTheDispatchInstanceTypingTheCode)
	ctx.Step(`^I clean up the dispatch instance with "([^"]*)" and no controlling terminal$`, iCleanUpTheDispatchInstanceWithNoControllingTerminal)
	ctx.Step(`^the error output has a line "([^"]*)" for each of "([^"]*)"$`, theErrorOutputHasALineForEach)
	ctx.Step(`^the file "([^"]*)" in the dispatch instance is made unreadable$`, theFileIsMadeUnreadable)
	ctx.Step(`^the file "([^"]*)" in the dispatch instance is made readable again$`, theFileIsMadeReadable)
	ctx.Step(`^the JSON field "([^"]*)" is the evidence of the noted check line$`, theJSONFieldIsTheNotedEvidence)
	ctx.Step(`^the removal record of the dispatch instance lists the waived items printed$`, theRemovalRecordListsTheWaivedItemsPrinted)
	ctx.Step(`^the directory "([^"]*)" of the worker's instance is removed$`, theWorkersDirectoryIsRemoved)
	ctx.Step(`^a clean session worktree "([^"]*)" of repo "([^"]*)" is made in the dispatch instance$`, aCleanSessionWorktreeIsMade)
	ctx.Step(`^a file "([^"]*)" is removed from the dispatch instance$`, aFileIsRemovedFromTheDispatchInstance)
	ctx.Step(`^a stash is made in the noted review's pr-clone$`, aStashIsMadeInThePRClone)
	ctx.Step(`^an untracked file is made in the noted review's pr-clone$`, anUntrackedFileIsMadeInThePRClone)
	ctx.Step(`^I (destroy|clean up) the dispatch instance from the workspace root under a pty$`, iRemoveTheDispatchInstanceUnderAPty)
	ctx.Step(`^I destroy the dispatch instance from inside it$`, iDestroyTheDispatchInstanceFromInsideIt)
	ctx.Step(`^the last line of the error output contains "([^"]*)"$`, theLastLineOfTheErrorOutputContains)
	ctx.Step(`^the dispatch instance is the one whose name sorts first$`, theDispatchInstanceIsTheFirstByName)
}

type notedCheckLineKey struct{}

// iNoteTheCheckLine keeps the first "<check> check: <evidence>" line of the
// last command's error output, without its indentation.
func iNoteTheCheckLine(ctx context.Context, check string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	prefix := check + " check: "
	for _, line := range strings.Split(s.stderr, "\n") {
		if t := strings.TrimSpace(line); strings.HasPrefix(t, prefix) {
			return context.WithValue(ctx, notedCheckLineKey{}, t), nil
		}
	}
	return ctx, fmt.Errorf("the error output has no %q line:\n%s", prefix, s.stderr)
}

// theErrorOutputHasTheNotedLineInAKeptLine checks reap's kept line for the
// unit ends in the line destroy printed, byte for byte.
func theErrorOutputHasTheNotedLineInAKeptLine(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	noted, ok := ctx.Value(notedCheckLineKey{}).(string)
	if !ok {
		return fmt.Errorf("no check line was noted")
	}
	for _, line := range strings.Split(s.stderr, "\n") {
		if strings.HasPrefix(line, "niwa: kept ") && strings.HasSuffix(line, ": "+noted) {
			return nil
		}
	}
	return fmt.Errorf("no kept-unit line ends in %q:\n%s", noted, s.stderr)
}

func iDestroyTheNotedReviewInstance(ctx context.Context) (context.Context, error) {
	s, n, err := noted(ctx)
	if err != nil {
		return ctx, err
	}
	return ctx, runNiwa(s, s.workspaceRoot, "niwa destroy "+filepath.Base(n.instance))
}

func aStashIsMadeInThePRClone(ctx context.Context) error {
	_, n, err := noted(ctx)
	if err != nil {
		return err
	}
	clone := filepath.Join(n.instance, "pr-clone")
	if err := os.WriteFile(filepath.Join(clone, ".gitkeep"), []byte("edited\n"), 0o644); err != nil {
		return err
	}
	if out, err := fixtureGitCommit(clone, "stash", "push", "-m", "reviewer stash"); err != nil {
		return fmt.Errorf("stashing in %s: %w\n%s", clone, err, out)
	}
	return nil
}

// theWorkersDirectoryIsRemoved deletes a directory of the worker's instance,
// as a person told to copy files out and delete them would.
func theWorkersDirectoryIsRemoved(ctx context.Context, rel string) error {
	_, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	return os.RemoveAll(filepath.Join(rs.instancePath, filepath.FromSlash(rel)))
}

// aCleanSessionWorktreeIsMade adds a linked worktree of the repo at
// .niwa/worktrees/<name> in the dispatch instance, on a new branch at the
// clone's HEAD, which holds nothing the clone's origin lacks.
func aCleanSessionWorktreeIsMade(ctx context.Context, name, repo string) error {
	p, err := instancePathFor(ctx, repo)
	if err != nil {
		return err
	}
	inst, err := instancePathFor(ctx, ".")
	if err != nil {
		return err
	}
	wt := filepath.Join(inst, ".niwa", "worktrees", name)
	if err := os.MkdirAll(filepath.Dir(wt), 0o755); err != nil {
		return err
	}
	_, err = gitIn(p, "worktree", "add", "-q", "-b", "session-"+name, wt)
	return err
}

func aFileIsRemovedFromTheDispatchInstance(ctx context.Context, rel string) error {
	p, err := instancePathFor(ctx, rel)
	if err != nil {
		return err
	}
	return os.Remove(p)
}

func anUntrackedFileIsMadeInThePRClone(ctx context.Context) error {
	_, n, err := noted(ctx)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(n.instance, "pr-clone", "review-notes.txt"), []byte("notes\n"), 0o644)
}

// iCleanUpTheDispatchInstanceFromTheWorkspaceRoot runs niwa cleanup with
// flags on the dispatch instance, named by its instance name.
func iCleanUpTheDispatchInstanceFromTheWorkspaceRoot(ctx context.Context, flags string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	if s.lastDispatchInstancePath == "" {
		return ctx, fmt.Errorf("no dispatch instance recorded to clean up")
	}
	return ctx, cleanUpAsAPerson(ctx, s, strings.TrimSpace("niwa cleanup "+flags+" "+filepath.Base(s.lastDispatchInstancePath)))
}

// kotoHasNoRecordOfAnySession makes the scenario's koto stub answer koto
// session workflows as koto does for an id it never opened an anchor for.
func kotoHasNoRecordOfAnySession(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	path := filepath.Join(s.sharedBinDir, "koto")
	stub, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	const shebang = "#!/bin/sh\n"
	body := strings.TrimPrefix(string(stub), shebang)
	return os.WriteFile(path, []byte(shebang+"if [ \"$1 $2\" = 'session workflows' ]; then exit 4; fi\n"+body), 0o755)
}

// iCleanUpTheDispatchInstanceTypingTheCode runs niwa cleanup as a person at a
// terminal who types the confirmation code it shows.
func iCleanUpTheDispatchInstanceTypingTheCode(ctx context.Context, flags string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	if s.lastDispatchInstancePath == "" {
		return ctx, fmt.Errorf("no dispatch instance recorded to clean up")
	}
	return runAtATerminalTypingTheCode(ctx, "niwa cleanup "+flags+" "+filepath.Base(s.lastDispatchInstancePath), "", nil)
}

// iCleanUpTheDispatchInstanceWithNoControllingTerminal runs niwa cleanup as a
// program with no terminal does, a desktop app say.
func iCleanUpTheDispatchInstanceWithNoControllingTerminal(ctx context.Context, flags string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	if s.lastDispatchInstancePath == "" {
		return ctx, fmt.Errorf("no dispatch instance recorded to clean up")
	}
	return iRunWithNoControllingTerminal(ctx, "niwa cleanup "+flags+" "+filepath.Base(s.lastDispatchInstancePath))
}

// cleanUpAsAPerson runs command, a niwa cleanup, from the workspace root
// under a pty: niwa cleanup acts only for a caller it places as a person at
// a terminal or as a dispatched session, and the suite's own process is
// neither. Its standard output and standard error stay apart (runAtATerminal).
func cleanUpAsAPerson(ctx context.Context, s *testState, command string) error {
	run, err := runAtATerminal(ctx, s, command)
	if err != nil {
		return err
	}
	s.stdout, s.stderr, s.exitCode = run.stdout, run.stderr, run.exitCode
	return nil
}

// iCleanUpTheNotedReviewInstance records a session record for the noted
// review, as the SessionStart hook does for a session niwa started, then runs
// niwa cleanup on that session: cleanup names its target by a session.
func iCleanUpTheNotedReviewInstance(ctx context.Context) (context.Context, error) {
	s, n, err := noted(ctx)
	if err != nil {
		return ctx, err
	}
	if err := workspace.WriteSessionMapping(s.workspaceRoot, workspace.SessionMapping{
		SessionID:    n.session,
		InstanceName: filepath.Base(n.instance),
		InstancePath: n.instance,
		Created:      time.Now(),
		Ephemeral:    true,
	}); err != nil {
		return ctx, fmt.Errorf("writing the review's session record: %w", err)
	}
	if ctx, err := theDispatchSessionIsDeleted(ctx, n.session); err != nil {
		return ctx, err
	}
	return ctx, cleanUpAsAPerson(ctx, s, "niwa cleanup "+n.session)
}

// theErrorOutputHasALineForEach checks the error output holds, for each
// comma-separated check name in checks, a line starting with prefix and the
// name and " check: ".
func theErrorOutputHasALineForEach(ctx context.Context, prefix, checks string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	for _, check := range strings.Split(checks, ",") {
		want := prefix + strings.TrimSpace(check) + " check: "
		found := false
		for _, line := range strings.Split(s.stderr, "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), want) {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("the error output has no line starting %q:\n%s", want, s.stderr)
		}
	}
	return nil
}

// theRemovalRecordListsTheWaivedItemsPrinted reads the removal records the
// run wrote under the sandbox's home and checks each "waived <check> check:
// <evidence>" line of the error output is an entry of the record's waived
// list, and each entry has been printed.
func theRemovalRecordListsTheWaivedItemsPrinted(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	files, err := filepath.Glob(filepath.Join(s.homeDir, ".niwa", "w-*", "removals", "*.json"))
	if err != nil || len(files) == 0 {
		return fmt.Errorf("no removal record under %s (%v)", s.homeDir, err)
	}
	var rec struct {
		Waived []struct {
			Check    string   `json:"check"`
			Evidence string   `json:"evidence"`
			Paths    []string `json:"paths"`
		} `json:"waived"`
	}
	data, err := os.ReadFile(files[len(files)-1])
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, &rec); err != nil {
		return fmt.Errorf("reading the removal record: %w", err)
	}
	var printed []string
	for _, line := range strings.Split(s.stderr, "\n") {
		if strings.HasPrefix(line, "waived ") {
			printed = append(printed, line)
		}
	}
	if len(printed) == 0 || len(printed) != len(rec.Waived) {
		return fmt.Errorf("%d waived lines printed, the record lists %d:\n%s\n%s", len(printed), len(rec.Waived), s.stderr, data)
	}
	for i, w := range rec.Waived {
		if w.Check == "" || w.Evidence == "" || len(w.Paths) == 0 {
			return fmt.Errorf("waived entry %d lacks a check, evidence or paths: %+v", i, w)
		}
		if want := "waived " + w.Check + " check: " + w.Evidence; printed[i] != want {
			return fmt.Errorf("waived line %d = %q, the record lists %q", i, printed[i], want)
		}
	}
	return nil
}

func theFileIsMadeUnreadable(ctx context.Context, rel string) error {
	p, err := instancePathFor(ctx, rel)
	if err != nil {
		return err
	}
	return os.Chmod(p, 0)
}

func theFileIsMadeReadable(ctx context.Context, rel string) error {
	p, err := instancePathFor(ctx, rel)
	if err != nil {
		return err
	}
	return os.Chmod(p, 0o644)
}

// theJSONFieldIsTheNotedEvidence checks the field of the last document is
// the evidence of the check line noted from an earlier run: the line without
// its "<check> check: " prefix.
func theJSONFieldIsTheNotedEvidence(ctx context.Context, path string) error {
	line, ok := ctx.Value(notedCheckLineKey{}).(string)
	if !ok {
		return fmt.Errorf("no check line was noted")
	}
	_, evidence, found := strings.Cut(line, " check: ")
	if !found {
		return fmt.Errorf("the noted line %q has no check prefix", line)
	}
	return theJSONFieldIs(ctx, path, evidence)
}

// iRemoveTheDispatchInstanceUnderAPty runs niwa destroy or niwa cleanup on
// the dispatch instance at a pseudo-terminal. Both streams come back as the
// error output, the terminal's one surface.
func iRemoveTheDispatchInstanceUnderAPty(ctx context.Context, verb string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	if s.lastDispatchInstancePath == "" {
		return ctx, fmt.Errorf("no dispatch instance recorded")
	}
	command := "niwa destroy "
	if verb == "clean up" {
		command = "niwa cleanup "
	}
	run, err := runUnderPTY(ctx, s, command+filepath.Base(s.lastDispatchInstancePath), "")
	if err != nil {
		return ctx, err
	}
	s.stdout, s.stderr, s.exitCode = run.stdout, run.stderr, run.exitCode
	return ctx, nil
}

// iDestroyTheDispatchInstanceFromInsideIt runs niwa destroy with no argument
// from the dispatch instance's own directory.
func iDestroyTheDispatchInstanceFromInsideIt(ctx context.Context) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	if s.lastDispatchInstancePath == "" {
		return ctx, fmt.Errorf("no dispatch instance recorded")
	}
	return ctx, runNiwa(s, s.lastDispatchInstancePath, "niwa destroy")
}

// theLastLineOfTheErrorOutputContains checks the last non-empty line of the
// error output, a terminal's carriage returns dropped.
func theLastLineOfTheErrorOutputContains(ctx context.Context, want string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	lines := strings.Split(strings.ReplaceAll(strings.TrimSpace(s.stderr), "\r", ""), "\n")
	last := strings.TrimSpace(lines[len(lines)-1])
	if !strings.Contains(last, want) {
		return fmt.Errorf("the last line of the error output is %q, want it to contain %q:\n%s", last, want, s.stderr)
	}
	return nil
}

// theDispatchInstanceIsTheFirstByName points the dispatch instance at the
// instance whose name sorts first: the one the destroy picker lists first.
func theDispatchInstanceIsTheFirstByName(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	matches, err := filepath.Glob(filepath.Join(s.workspaceRoot, "*", ".niwa", "instance.json"))
	if err != nil || len(matches) == 0 {
		return fmt.Errorf("no instances under %s (%v)", s.workspaceRoot, err)
	}
	best, bestName := "", ""
	for _, m := range matches {
		data, err := os.ReadFile(m)
		if err != nil {
			return err
		}
		var st struct {
			InstanceName string `json:"instance_name"`
		}
		if err := json.Unmarshal(data, &st); err != nil || st.InstanceName == "" {
			return fmt.Errorf("reading %s: %v", m, err)
		}
		if best == "" || st.InstanceName < bestName {
			best, bestName = filepath.Dir(filepath.Dir(m)), st.InstanceName
		}
	}
	s.lastDispatchInstancePath = best
	return nil
}
