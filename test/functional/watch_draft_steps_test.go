package functional

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/cucumber/godog"
)

// Steps for niwa watch draft and for niwa sessions naming a staged review:
// commands that name a review by its handle, session id or short id, drafts
// that are hostile or aren't regular files, a review staged in two registered
// workspaces, and the same reads made with no network.

func registerWatchDraftSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^I run "([^"]*)" naming the staged review of "([^"]*)"$`, iRunNamingTheStagedReview)
	ctx.Step(`^I run "([^"]*)" naming the staged review of "([^"]*)" at a terminal$`, iRunNamingTheStagedReviewAtATerminal)
	ctx.Step(`^the staged review of "([^"]*)" has written a draft holding escape sequences, a carriage return, a bell and bidi and zero-width marks$`, theStagedReviewHasWrittenAHostileDraft)
	ctx.Step(`^the output is exactly:$`, theOutputIsExactly)
	ctx.Step(`^the draft of the staged review of "([^"]*)" is replaced by (a symlink to a file outside the instance|a FIFO|a directory)$`, theDraftIsReplacedBy)
	ctx.Step(`^the staged record of "([^"]*)" is copied into a second registered workspace$`, theStagedRecordIsCopiedIntoASecondWorkspace)
	ctx.Step(`^the error output names both registered workspaces$`, theErrorOutputNamesBothWorkspaces)
	ctx.Step(`^the output's first line says the draft is out of date, naming the first head and the moved head$`, theOutputSaysTheDraftIsOutOfDate)
	ctx.Step(`^the JSON field "([^"]*)" is null$`, theJSONFieldIsNull)
	ctx.Step(`^the JSON field "([^"]*)" is the (first|moved) head$`, theJSONFieldIsTheHead)
	ctx.Step(`^the JSON field "([^"]*)" is the session id of the staged review of "([^"]*)"$`, theJSONFieldIsTheReviewSessionID)
	ctx.Step(`^a network namespace with only loopback can be made here$`, aNetworkNamespaceCanBeMadeHere)
	ctx.Step(`^each of these commands naming the staged review of "([^"]*)" prints the same with no network as it does normally:$`, eachCommandPrintsTheSameWithNoNetwork)
}

// draftRunBound is the longest a command naming a review may run. A read
// that blocks (a FIFO opened for reading, say) is killed here, and the
// scenario's own bound then fails it.
const draftRunBound = 60 * time.Second

// reviewPlaceholders fills {handle}, {session-id} and {short-id} in command
// from request's staged record. A placeholder the record has no value for
// is an error, so a command never runs with an empty name.
func reviewPlaceholders(s *testState, request, command string) (string, error) {
	rec, err := findStagedReview(s, request)
	if err != nil {
		return "", err
	}
	shortID, err := stagedShortID(s, rec.Handle)
	if err != nil {
		return "", err
	}
	for ph, v := range map[string]string{"{handle}": rec.Handle, "{session-id}": rec.SessionID, "{short-id}": shortID} {
		if strings.Contains(command, ph) && v == "" {
			return "", fmt.Errorf("the staged record of %s has no value for %s", request, ph)
		}
	}
	return strings.NewReplacer("{handle}", rec.Handle, "{session-id}", rec.SessionID, "{short-id}", shortID).Replace(command), nil
}

// stagedShortID reads the short id of handle's staged record, which the
// steps' record type leaves out.
func stagedShortID(s *testState, handle string) (string, error) {
	path := filepath.Join(s.workspaceRoot, ".niwa", "watch", handle+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	var doc struct {
		ShortID string `json:"short_id"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return "", fmt.Errorf("decoding %s: %w", path, err)
	}
	return doc.ShortID, nil
}

// niwaArgv is command as an argv for the scenario's niwa binary.
func niwaArgv(s *testState, command string) ([]string, error) {
	args := strings.Fields(command)
	if len(args) == 0 || args[0] != "niwa" {
		return nil, fmt.Errorf("want a niwa command, got %q", command)
	}
	args[0] = s.binPath
	return args, nil
}

// boundedRun is what one bounded run of a command gave.
type boundedRun struct {
	stdout, stderr string
	exitCode       int
	took           time.Duration
}

// runBounded runs argv from cwd with env, killed at bound. A run that hit
// the bound is an error.
func runBounded(cwd string, env, argv []string, bound time.Duration) (boundedRun, error) {
	return runBoundedWithStdin(cwd, env, argv, bound, nil)
}

// runBoundedWithStdin is runBounded with stdin as the command's standard
// input; nil is the null device.
func runBoundedWithStdin(cwd string, env, argv []string, bound time.Duration, stdin io.Reader) (boundedRun, error) {
	ctx, cancel := context.WithTimeout(context.Background(), bound)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = cwd
	cmd.Env = env
	cmd.Stdin = stdin
	cmd.WaitDelay = 5 * time.Second
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	start := time.Now()
	err := cmd.Run()
	run := boundedRun{stdout: stdout.String(), stderr: stderr.String(), took: time.Since(start)}
	if ctx.Err() != nil {
		return run, fmt.Errorf("%s did not finish within %s:\nstdout:\n%s\nstderr:\n%s", strings.Join(argv, " "), bound, run.stdout, run.stderr)
	}
	if err != nil {
		exitErr, ok := err.(*exec.ExitError)
		if !ok {
			return run, fmt.Errorf("running %s: %w", strings.Join(argv, " "), err)
		}
		run.exitCode = exitErr.ExitCode()
	}
	return run, nil
}

// iRunNamingTheStagedReview runs command from the workspace root with the
// review's identifiers filled in, bounded so a read that blocks fails the
// scenario instead of hanging the suite.
func iRunNamingTheStagedReview(ctx context.Context, command, request string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	filled, err := reviewPlaceholders(s, request, command)
	if err != nil {
		return ctx, err
	}
	argv, err := niwaArgv(s, filled)
	if err != nil {
		return ctx, err
	}
	run, err := runBounded(s.workspaceRoot, s.buildEnv(), argv, draftRunBound)
	s.stdout, s.stderr, s.exitCode, s.lastRunDuration = run.stdout, run.stderr, run.exitCode, run.took
	s.shellPwd = ""
	return ctx, err
}

// iRunNamingTheStagedReviewAtATerminal is iRunNamingTheStagedReview with a
// pty as standard input, for a read such as --last-message that only a
// person at a terminal may make. Standard output and standard error stay
// apart.
func iRunNamingTheStagedReviewAtATerminal(ctx context.Context, command, request string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	filled, err := reviewPlaceholders(s, request, command)
	if err != nil {
		return ctx, err
	}
	run, err := runAtATerminal(ctx, s, filled)
	if err != nil {
		return ctx, err
	}
	s.stdout, s.stderr, s.exitCode = run.stdout, run.stderr, run.exitCode
	return ctx, nil
}

// hostileDraft is a draft a session that read author content could write:
// a colour escape around a word, a CR before the newline, a bell, an OSC
// title sequence, a right-to-left override and a zero-width space.
const hostileDraft = "\x1b[1;31mLooks\x1b[0m good.\r\n\u202eShip\u200b it.\x07\x1b]0;owned\x07\n"

// theStagedReviewHasWrittenAHostileDraft writes hostileDraft where the
// review's record says its draft goes.
func theStagedReviewHasWrittenAHostileDraft(ctx context.Context, request string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	path, err := stagedDraftPath(s, request)
	if err != nil {
		return ctx, err
	}
	if err := os.WriteFile(path, []byte(hostileDraft), 0o644); err != nil {
		return ctx, fmt.Errorf("writing the draft: %w", err)
	}
	return ctx, nil
}

// stagedDraftPath is where request's staged record says its draft goes.
func stagedDraftPath(s *testState, request string) (string, error) {
	rec, err := findStagedReview(s, request)
	if err != nil {
		return "", err
	}
	if rec.DraftPath != "" {
		return rec.DraftPath, nil
	}
	return filepath.Join(rec.InstancePath, "watch-review-draft.md"), nil
}

// theOutputIsExactly compares stdout with the doc string and one newline.
func theOutputIsExactly(ctx context.Context, body *godog.DocString) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	if want := body.Content + "\n"; s.stdout != want {
		return fmt.Errorf("stdout = %q, want %q\nstderr:\n%s", s.stdout, want, s.stderr)
	}
	return nil
}

// theDraftIsReplacedBy removes the review's draft, if any, and puts what
// kind names at its path: a symlink to a regular file outside the instance
// (one that holds text, so a read that followed the link would print it),
// a FIFO with no writer, or an empty directory.
func theDraftIsReplacedBy(ctx context.Context, request, kind string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	path, err := stagedDraftPath(s, request)
	if err != nil {
		return ctx, err
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return ctx, fmt.Errorf("removing the draft: %w", err)
	}
	switch kind {
	case "a symlink to a file outside the instance":
		outside := filepath.Join(s.sandbox, "outside-draft.md")
		if err := os.WriteFile(outside, []byte("OUTSIDE-THE-INSTANCE\n"), 0o644); err != nil {
			return ctx, err
		}
		err = os.Symlink(outside, path)
	case "a FIFO":
		err = syscall.Mkfifo(path, 0o644)
	case "a directory":
		err = os.Mkdir(path, 0o755)
	}
	if err != nil {
		return ctx, fmt.Errorf("putting %s at the draft's path: %w", kind, err)
	}
	return ctx, nil
}

// secondWorkspaceRoots holds the root of each scenario's second registered
// workspace, keyed by the scenario's state.
var secondWorkspaceRoots sync.Map

// theStagedRecordIsCopiedIntoASecondWorkspace makes a second workspace
// outside the first, registers it in the machine config and copies
// request's staged record into its staged store unchanged, so the review's
// handle, session id and short id each name a review in both.
func theStagedRecordIsCopiedIntoASecondWorkspace(ctx context.Context, request string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	rec, err := findStagedReview(s, request)
	if err != nil {
		return ctx, err
	}
	data, err := os.ReadFile(filepath.Join(s.workspaceRoot, ".niwa", "watch", rec.Handle+".json"))
	if err != nil {
		return ctx, err
	}
	root := filepath.Join(s.sandbox, "second-workspace")
	if err := os.MkdirAll(filepath.Join(root, ".niwa", "watch"), 0o755); err != nil {
		return ctx, err
	}
	if err := os.WriteFile(filepath.Join(root, ".niwa", "workspace.toml"), []byte("[workspace]\nname = \"second\"\n"), 0o644); err != nil {
		return ctx, err
	}
	if err := os.WriteFile(filepath.Join(root, ".niwa", "watch", rec.Handle+".json"), data, 0o600); err != nil {
		return ctx, err
	}
	entry := fmt.Sprintf("[second]\nsource = %q\nroot = %q\n", filepath.Join(root, ".niwa", "workspace.toml"), root)
	merged, err := mergeMachineConfig(s, entry, "registry")
	if err != nil {
		return ctx, err
	}
	if !merged {
		return ctx, fmt.Errorf("the machine config could not be merged with the second workspace's registry entry")
	}
	secondWorkspaceRoots.Store(s, root)
	s.cleanups = append(s.cleanups, func() { secondWorkspaceRoots.Delete(s) })
	return ctx, nil
}

// theErrorOutputNamesBothWorkspaces checks stderr names the scenario's
// workspace root and the second workspace's, each as given or resolved.
func theErrorOutputNamesBothWorkspaces(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	v, ok := secondWorkspaceRoots.Load(s)
	if !ok {
		return fmt.Errorf("no second workspace was registered")
	}
	for _, root := range []string{s.workspaceRoot, v.(string)} {
		names := strings.Contains(s.stderr, root)
		if real, err := filepath.EvalSymlinks(root); err == nil && strings.Contains(s.stderr, real) {
			names = true
		}
		if !names {
			return fmt.Errorf("stderr doesn't name the workspace at %s:\n%s", root, s.stderr)
		}
	}
	return nil
}

// theOutputSaysTheDraftIsOutOfDate checks stdout's first line begins "draft
// is out of date:" and names the head the fake GitHub started with and the
// one it serves now.
func theOutputSaysTheDraftIsOutOfDate(ctx context.Context) error {
	s := getState(ctx)
	if s == nil || s.reviewFake == nil {
		return fmt.Errorf("no review fake GitHub to read heads from")
	}
	first, moved := s.reviewFake.heads()
	if first == moved {
		return fmt.Errorf("the fake GitHub's head never moved")
	}
	line, _, _ := strings.Cut(s.stdout, "\n")
	if !strings.HasPrefix(line, "draft is out of date:") || !strings.Contains(line, first) || !strings.Contains(line, moved) {
		return fmt.Errorf("first line %q doesn't say the draft is out of date naming %s and %s", line, first, moved)
	}
	return nil
}

func theJSONFieldIsNull(ctx context.Context, path string) error {
	_, doc, err := lastDocument(ctx)
	if err != nil {
		return err
	}
	v, ok := field(doc, path)
	if !ok {
		return fmt.Errorf("the document has no %s: %v", path, doc)
	}
	if v != nil {
		return fmt.Errorf("the document's %s is %v, want null", path, v)
	}
	return nil
}

func theJSONFieldIsTheHead(ctx context.Context, path, which string) error {
	s := getState(ctx)
	if s == nil || s.reviewFake == nil {
		return fmt.Errorf("no review fake GitHub to read heads from")
	}
	first, moved := s.reviewFake.heads()
	if which == "first" {
		return theJSONFieldIs(ctx, path, first)
	}
	if moved == first {
		return fmt.Errorf("the fake GitHub's head never moved")
	}
	return theJSONFieldIs(ctx, path, moved)
}

func theJSONFieldIsTheReviewSessionID(ctx context.Context, path, request string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	rec, err := findStagedReview(s, request)
	if err != nil {
		return err
	}
	if rec.SessionID == "" {
		return fmt.Errorf("the staged record of %s holds no session id", request)
	}
	return theJSONFieldIs(ctx, path, rec.SessionID)
}

// netnsRoutes holds the way each scenario runs a command in a network
// namespace with only loopback, keyed by the scenario's state.
var netnsRoutes sync.Map

// netnsRoute builds the argv that runs argv, with env, in a new network
// namespace.
type netnsRoute func(env, argv []string) []string

// unshareRoute is an unprivileged user namespace that owns a new network
// namespace: niwa runs as the namespace's root, mapped to the caller.
func unshareRoute(env, argv []string) []string {
	return append([]string{"unshare", "-r", "-n", "--"}, argv...)
}

// sudoRoute makes the network namespace as root and drops back to the
// caller's uid, gid and groups before niwa starts, with env as the whole
// environment, since sudo replaces the caller's.
func sudoRoute(env, argv []string) []string {
	out := []string{
		"sudo", "-n", "unshare", "--net", "setpriv",
		"--reuid=" + strconv.Itoa(os.Getuid()), "--regid=" + strconv.Itoa(os.Getgid()), "--init-groups",
		"env", "-i",
	}
	out = append(out, env...)
	return append(out, argv...)
}

// aNetworkNamespaceCanBeMadeHere finds a way to run a command with no
// network: an unprivileged user namespace first, and only on a CI runner,
// root through sudo with no password. With neither the scenario skips.
func aNetworkNamespaceCanBeMadeHere(ctx context.Context) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	if runtime.GOOS != "linux" {
		return ctx, skipBecause("network namespaces exist only on linux")
	}
	if _, err := exec.LookPath("unshare"); err != nil {
		return ctx, skipBecause("unshare is not on PATH")
	}
	routes := []netnsRoute{unshareRoute}
	if os.Getenv("CI") == "true" {
		routes = append(routes, sudoRoute)
	}
	env := s.buildEnv()
	for _, route := range routes {
		run, err := runBounded(s.sandbox, env, route(env, []string{"true"}), 20*time.Second)
		if err == nil && run.exitCode == 0 {
			netnsRoutes.Store(s, route)
			s.cleanups = append(s.cleanups, func() { netnsRoutes.Delete(s) })
			return ctx, nil
		}
	}
	return ctx, skipBecause("no network namespace with only loopback can be made here")
}

// eachCommandPrintsTheSameWithNoNetwork runs each command of the table,
// its review identifiers filled in, from the workspace root twice: once as
// every other step runs it and once in a network namespace that holds only
// loopback, with the same environment and the same binary. Each must exit 0
// both times with the same standard output.
func eachCommandPrintsTheSameWithNoNetwork(ctx context.Context, request string, table *godog.Table) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	v, ok := netnsRoutes.Load(s)
	if !ok {
		return ctx, fmt.Errorf("no network namespace route: the scenario needs the step that makes one")
	}
	route := v.(netnsRoute)
	env := s.buildEnv()
	for _, row := range table.Rows {
		command := row.Cells[0].Value
		filled, err := reviewPlaceholders(s, request, command)
		if err != nil {
			return ctx, err
		}
		argv, err := niwaArgv(s, filled)
		if err != nil {
			return ctx, err
		}
		normal, err := runBounded(s.workspaceRoot, env, argv, draftRunBound)
		if err != nil {
			return ctx, err
		}
		offline, err := runBounded(s.workspaceRoot, env, route(env, argv), draftRunBound)
		if err != nil {
			return ctx, err
		}
		if normal.exitCode != 0 || offline.exitCode != 0 {
			return ctx, fmt.Errorf("%s: exit %d normally and %d with no network, want 0 both times\nnormal stderr:\n%s\noffline stderr:\n%s",
				command, normal.exitCode, offline.exitCode, normal.stderr, offline.stderr)
		}
		if normal.stdout == "" {
			return ctx, fmt.Errorf("%s printed nothing", command)
		}
		if normal.stdout != offline.stdout {
			return ctx, fmt.Errorf("%s printed differently with no network:\nnormally:\n%s\nwith no network:\n%s\noffline stderr:\n%s",
				command, normal.stdout, offline.stdout, offline.stderr)
		}
	}
	return ctx, nil
}
