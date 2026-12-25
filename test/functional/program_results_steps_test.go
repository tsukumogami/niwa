package functional

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/cucumber/godog"

	"github.com/tsukumogami/niwa/internal/testutil/claudestub"
)

// program_results_steps_test.go holds the steps for the documents niwa prints
// under --json (docs/guides/program-results.md): stop, cleanup, workspace
// list, workspace check, sessions, and --json on dispatch, retask and resume.
// The worker steps run against the copy-rule claude stub the retask steps
// install, and read the worker its dispatch recorded from s.retask.

// rootRealPath is the workspace root with symlinks resolved, the form the
// documents print.
func rootRealPath(s *testState) string {
	if resolved, err := filepath.EvalSymlinks(s.workspaceRoot); err == nil {
		return resolved
	}
	return s.workspaceRoot
}

// fillWorkerPlaceholders replaces the worker's identifiers in command:
// {instance}, {session-id}, {short-id} and {dispatch-id}.
func fillWorkerPlaceholders(rs *retaskScenario, command string) string {
	return strings.NewReplacer(
		"{instance}", rs.instanceName,
		"{session-id}", rs.sessionID,
		"{short-id}", rs.handle,
		"{dispatch-id}", rs.dispatchID,
	).Replace(command)
}

// iRunOnTheWorker runs command from the workspace root with the worker's
// identifiers filled in.
func iRunOnTheWorker(ctx context.Context, command string) (context.Context, error) {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return ctx, err
	}
	return ctx, runNiwa(s, s.workspaceRoot, fillWorkerPlaceholders(rs, command))
}

// iRunOnTheWorkerUnderAPTY is iRunOnTheWorker under a pseudo-terminal, for a
// command such as niwa retire that only a person at a terminal may run. The
// pty's single surface carries stdout and stderr together.
func iRunOnTheWorkerUnderAPTY(ctx context.Context, command string) (context.Context, error) {
	_, rs, err := retaskState(ctx)
	if err != nil {
		return ctx, err
	}
	return iRunUnderPTYWithInput(ctx, fillWorkerPlaceholders(rs, command), "")
}

// iRunOnTheWorkerWithNoTerminal is iRunOnTheWorker as a desktop app or a
// scheduled job runs a command, with no controlling terminal.
func iRunOnTheWorkerWithNoTerminal(ctx context.Context, command string) (context.Context, error) {
	_, rs, err := retaskState(ctx)
	if err != nil {
		return ctx, err
	}
	return iRunWithNoControllingTerminal(ctx, fillWorkerPlaceholders(rs, command))
}

// theUnattendedLogNamesTheWorker checks that ~/.niwa/unattended.log holds one
// line for each command listed, in order, each on the worker's instance and
// saying the caller had no terminal. An empty list means there is no log.
func theUnattendedLogNamesTheWorker(ctx context.Context, commands string) error {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	b, err := os.ReadFile(filepath.Join(s.homeDir, ".niwa", "unattended.log"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var got []string
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if line == "" {
			continue
		}
		var use struct{ Command, Target, Evidence string }
		if err := json.Unmarshal([]byte(line), &use); err != nil {
			return fmt.Errorf("unattended.log line %q: %w", line, err)
		}
		if filepath.Base(use.Target) != filepath.Base(rs.instancePath) || !strings.Contains(use.Evidence, "no controlling terminal") {
			return fmt.Errorf("unattended.log line %q, want the worker's instance and no controlling terminal", line)
		}
		got = append(got, use.Command)
	}
	if strings.Join(got, ", ") != commands {
		return fmt.Errorf("unattended.log holds the commands %q, want %q", strings.Join(got, ", "), commands)
	}
	return nil
}

// iRunOnTheWorkerAtATerminal is iRunOnTheWorker with a pty as standard input,
// for a command a person runs at a terminal, whose --json document must stay
// alone on standard output.
func iRunOnTheWorkerAtATerminal(ctx context.Context, command string) (context.Context, error) {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return ctx, err
	}
	run, err := runAtATerminal(ctx, s, fillWorkerPlaceholders(rs, command))
	if err != nil {
		return ctx, err
	}
	s.stdout, s.stderr, s.exitCode = run.stdout, run.stderr, run.exitCode
	return ctx, nil
}

// iRunOnTheWorkspaceRoot runs command from the workspace root with {root}
// replaced by the root's real path.
func iRunOnTheWorkspaceRoot(ctx context.Context, command string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	return ctx, runNiwa(s, s.workspaceRoot, strings.ReplaceAll(command, "{root}", rootRealPath(s)))
}

// oneDocument parses stdout as the contract says it is written: exactly one
// JSON object, schema its first key, followed by one newline and nothing else.
func oneDocument(stdout string) (map[string]any, error) {
	if !strings.HasSuffix(stdout, "\n") || strings.Count(stdout, "\n") != 1 {
		return nil, fmt.Errorf("stdout is not one line ending in a newline:\n%s", stdout)
	}
	dec := json.NewDecoder(strings.NewReader(stdout))
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("stdout is not a JSON object: %w\n%s", err, stdout)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("stdout holds more than one JSON value:\n%s", stdout)
	}
	keys := json.NewDecoder(strings.NewReader(stdout))
	if _, err := keys.Token(); err != nil {
		return nil, err
	}
	if first, err := keys.Token(); err != nil || first != "schema" {
		return nil, fmt.Errorf("the document's first key is %v, want schema:\n%s", first, stdout)
	}
	return doc, nil
}

// lastDocument parses the last command's stdout with oneDocument.
func lastDocument(ctx context.Context) (*testState, map[string]any, error) {
	s := getState(ctx)
	if s == nil {
		return nil, nil, fmt.Errorf("no test state")
	}
	doc, err := oneDocument(s.stdout)
	if err != nil {
		return s, nil, fmt.Errorf("%w\nstderr:\n%s", err, s.stderr)
	}
	return s, doc, nil
}

// field walks a dotted path through nested objects.
func field(doc map[string]any, path string) (any, bool) {
	var cur any = doc
	for _, part := range strings.Split(path, ".") {
		// A numeric part indexes an array.
		if arr, ok := cur.([]any); ok {
			i, err := strconv.Atoi(part)
			if err != nil || i < 0 || i >= len(arr) {
				return nil, false
			}
			cur = arr[i]
			continue
		}
		obj, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		if cur, ok = obj[part]; !ok {
			return nil, false
		}
	}
	return cur, true
}

// stringField returns the string at path, refusing a missing or non-string
// value.
func stringField(doc map[string]any, path string) (string, error) {
	v, ok := field(doc, path)
	if !ok {
		return "", fmt.Errorf("the document has no %s: %v", path, doc)
	}
	str, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("the document's %s is %v, not a string", path, v)
	}
	return str, nil
}

func theOutputIsOneJSONDocumentOfKind(ctx context.Context, kind string) error {
	_, doc, err := lastDocument(ctx)
	if err != nil {
		return err
	}
	if got, _ := doc["schema"].(string); got != kind {
		return fmt.Errorf("the document's schema is %q, want %q: %v", got, kind, doc)
	}
	return nil
}

func theJSONFieldIs(ctx context.Context, path, want string) error {
	_, doc, err := lastDocument(ctx)
	if err != nil {
		return err
	}
	got, err := stringField(doc, path)
	if err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("the document's %s is %q, want %q", path, got, want)
	}
	return nil
}

func theJSONFieldIsBool(ctx context.Context, path, want string) error {
	_, doc, err := lastDocument(ctx)
	if err != nil {
		return err
	}
	v, ok := field(doc, path)
	if !ok {
		return fmt.Errorf("the document has no %s: %v", path, doc)
	}
	if b, ok := v.(bool); !ok || fmt.Sprint(b) != want {
		return fmt.Errorf("the document's %s is %v, want %s", path, v, want)
	}
	return nil
}

func theJSONFieldIsABoolean(ctx context.Context, path string) error {
	_, doc, err := lastDocument(ctx)
	if err != nil {
		return err
	}
	v, ok := field(doc, path)
	if !ok {
		return fmt.Errorf("the document has no %s: %v", path, doc)
	}
	if _, ok := v.(bool); !ok {
		return fmt.Errorf("the document's %s is %v, not a boolean", path, v)
	}
	return nil
}

// theJSONFieldIsTheWorkers compares a field with an identifier the worker's
// dispatch recorded.
func theJSONFieldIsTheWorkers(ctx context.Context, path, which string) error {
	_, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	want := map[string]string{
		"session id":    rs.sessionID,
		"short id":      rs.handle,
		"instance name": rs.instanceName,
		"dispatch id":   rs.dispatchID,
	}[which]
	return theJSONFieldIs(ctx, path, want)
}

func theJSONFieldIsTheWorkspaceRootsRealPath(ctx context.Context, path string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	return theJSONFieldIs(ctx, path, rootRealPath(s))
}

// theDocumentNamesTheWorker checks the session object of a dispatch document
// against the worker the dispatch started, as its session record and niwa
// list recorded it.
func theDocumentNamesTheWorker(ctx context.Context) error {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	doc, err := oneDocument(s.stdout)
	if err != nil {
		return err
	}
	for path, want := range map[string]string{
		"session.dispatch_id":   rs.dispatchID,
		"session.session_id":    rs.sessionID,
		"session.short_id":      rs.handle,
		"session.instance_name": rs.instanceName,
		"session.agent":         "claude",
	} {
		got, err := stringField(doc, path)
		if err != nil {
			return err
		}
		if got != want {
			return fmt.Errorf("the document's %s is %q, want %q", path, got, want)
		}
	}
	for path, want := range map[string]string{
		"session.instance_path":  rs.instancePath,
		"session.workspace_root": rootRealPath(s),
	} {
		got, err := stringField(doc, path)
		if err != nil {
			return err
		}
		if resolved, err := filepath.EvalSymlinks(got); err == nil {
			got = resolved
		}
		if got != want {
			return fmt.Errorf("the document's %s resolves to %q, want %q", path, got, want)
		}
	}
	return nil
}

// theRefusalReasonIs checks the last command printed a niwa.refusal/v1
// document with the reason word.
func theRefusalReasonIs(ctx context.Context, reason string) error {
	_, doc, err := lastDocument(ctx)
	if err != nil {
		return err
	}
	if got, _ := doc["schema"].(string); got != "niwa.refusal/v1" {
		return fmt.Errorf("the document's schema is %q, want niwa.refusal/v1: %v", got, doc)
	}
	if got, _ := doc["reason"].(string); got != reason {
		return fmt.Errorf("the refusal's reason is %q, want %q: %v", got, reason, doc)
	}
	return nil
}

// theCleanupRecordsAre checks the records array names each listed record
// once with its outcome, and nothing else, and that every kept record says
// why.
func theCleanupRecordsAre(ctx context.Context, table *godog.Table) error {
	_, doc, err := lastDocument(ctx)
	if err != nil {
		return err
	}
	raw, ok := doc["records"].([]any)
	if !ok {
		return fmt.Errorf("the document has no records array: %v", doc)
	}
	got := map[string]map[string]any{}
	for _, r := range raw {
		rec, ok := r.(map[string]any)
		if !ok {
			return fmt.Errorf("a records entry is not an object: %v", r)
		}
		name, _ := rec["name"].(string)
		if _, dup := got[name]; dup {
			return fmt.Errorf("the records name %q twice: %v", name, raw)
		}
		got[name] = rec
	}
	if len(table.Rows) < 2 {
		return fmt.Errorf("the table lists no records")
	}
	if want := len(table.Rows) - 1; len(got) != want {
		return fmt.Errorf("the records hold %d entries, want %d: %v", len(got), want, raw)
	}
	for _, row := range table.Rows[1:] {
		name, outcome := row.Cells[0].Value, row.Cells[1].Value
		rec, ok := got[name]
		if !ok {
			return fmt.Errorf("the records have no %s entry: %v", name, raw)
		}
		if o, _ := rec["outcome"].(string); o != outcome {
			return fmt.Errorf("the %s record's outcome is %q, want %q", name, o, outcome)
		}
		if outcome == "kept" {
			if reason, _ := rec["reason"].(string); reason == "" {
				return fmt.Errorf("the kept %s record carries no reason: %v", name, rec)
			}
		}
	}
	return nil
}

// theClaudeStubHasRecordedStopCallsForTheWorker counts every claude stop the
// stub logged, and those that carry the worker's short id: both must be n.
func theClaudeStubHasRecordedStopCallsForTheWorker(ctx context.Context, n int) error {
	_, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	calls, err := rs.stub.Calls()
	if err != nil {
		return err
	}
	all, worker := claudestub.Count(calls, "stop"), claudestub.Count(calls, "stop", rs.handle)
	if all != n || worker != n {
		return fmt.Errorf("the stub logged %d stop calls, %d of them for %s, want %d:\n%s", all, worker, rs.handle, n, claudestub.Quote(calls))
	}
	return nil
}

func theClaudeStubHasRecordedNoRmCall(ctx context.Context) error {
	_, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	calls, err := rs.stub.Calls()
	if err != nil {
		return err
	}
	if n := claudestub.Count(calls, "rm"); n != 0 {
		return fmt.Errorf("the stub logged %d rm calls, want none:\n%s", n, claudestub.Quote(calls))
	}
	return nil
}

func theClaudeStubListsTheWorker(ctx context.Context, still string) error {
	_, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	shorts, err := rs.stub.JobEntries()
	if err != nil {
		return err
	}
	listed := false
	for _, short := range shorts {
		if short == rs.handle {
			listed = true
		}
	}
	if want := still == "still lists"; listed != want {
		return fmt.Errorf("the stub's job entries are %q; want %s listed: %v", shorts, rs.handle, want)
	}
	return nil
}

// theWorkersInstanceDirectoryAndSessionRecord checks both exist, or both are
// gone.
func theWorkersInstanceDirectoryAndSessionRecord(ctx context.Context, state string) error {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	record := filepath.Join(s.workspaceRoot, ".niwa", "sessions", rs.sessionID+".json")
	for _, path := range []string{rs.instancePath, record} {
		_, err := os.Stat(path)
		switch {
		case state == "exist" && err != nil:
			return fmt.Errorf("%s should exist: %w", path, err)
		case state == "are gone" && !errors.Is(err, os.ErrNotExist):
			return fmt.Errorf("%s should be gone (stat: %v)", path, err)
		}
	}
	return nil
}

// aRegisteredWorkspaceWhoseFolderHasBeenDeleted registers name at a folder
// under the sandbox and removes the folder, leaving a stale registry entry.
func aRegisteredWorkspaceWhoseFolderHasBeenDeleted(ctx context.Context, name string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	folder := filepath.Join(s.sandbox, "deleted-"+name)
	ctx, err := iRegisterWorkspaceAt(ctx, name, folder)
	if err != nil {
		return ctx, err
	}
	return ctx, os.RemoveAll(folder)
}

func theWorkspaceListRowHasState(ctx context.Context, name, state string) error {
	_, doc, err := lastDocument(ctx)
	if err != nil {
		return err
	}
	rows, _ := doc["workspaces"].([]any)
	var found []map[string]any
	for _, r := range rows {
		if row, ok := r.(map[string]any); ok && row["name"] == name {
			found = append(found, row)
		}
	}
	if len(found) != 1 {
		return fmt.Errorf("the listing holds %d rows named %q, want 1: %v", len(found), name, rows)
	}
	if got, _ := found[0]["state"].(string); got != state {
		return fmt.Errorf("the %q row's state is %q, want %q", name, got, state)
	}
	return nil
}

// theSessionListingHoldsEachSessionRecordOnce reads the workspace's session
// records, wants n of them, and wants the listing to hold each record's
// session id in exactly one row. Every row must carry a session id, a
// workspace root and an exists word.
func theSessionListingHoldsEachSessionRecordOnce(ctx context.Context, n int) error {
	s, doc, err := lastDocument(ctx)
	if err != nil {
		return err
	}
	files, err := sessionMappingFiles(s)
	if err != nil {
		return err
	}
	if len(files) != n {
		return fmt.Errorf("the workspace holds %d session records, want %d", len(files), n)
	}
	rows, _ := doc["sessions"].([]any)
	counts := map[string]int{}
	for _, r := range rows {
		row, ok := r.(map[string]any)
		if !ok {
			return fmt.Errorf("a sessions row is not an object: %v", r)
		}
		sid, err := stringField(row, "session.session_id")
		if err != nil {
			return err
		}
		if root, err := stringField(row, "session.workspace_root"); err != nil || root == "" {
			return fmt.Errorf("the row for %s carries no workspace_root: %v", sid, row)
		}
		switch exists, _ := row["exists"].(string); exists {
		case "yes", "no", "unknown":
		default:
			return fmt.Errorf("the row for %s has exists %q", sid, exists)
		}
		counts[sid]++
	}
	for name := range files {
		sid := strings.TrimSuffix(name, ".json")
		if counts[sid] != 1 {
			return fmt.Errorf("the listing holds session %s %d times, want once: %v", sid, counts[sid], rows)
		}
	}
	return nil
}

// goldenTestdata is internal/cli/testdata, relative to this package's
// directory, where go test runs the suite.
const goldenTestdata = "../../internal/cli/testdata"

// theRunMatchesTheGoldenFile compares the last run with a golden file the
// unit tests pinned for a run without --json: the exit code and stdout must
// equal it, and stderr must hold its text. The unit harness captures only
// the command's own output, so stderr is checked for the golden text rather
// than for equality.
func theRunMatchesTheGoldenFile(ctx context.Context, name string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	data, err := os.ReadFile(filepath.Join(goldenTestdata, filepath.FromSlash(name)))
	if err != nil {
		return err
	}
	text := strings.ReplaceAll(string(data), "$ROOT", rootRealPath(s))
	head, rest, ok := strings.Cut(text, "-- stdout --\n")
	if !ok {
		return fmt.Errorf("golden file %s has no stdout section", name)
	}
	stdout, stderr, ok := strings.Cut(rest, "-- stderr --\n")
	if !ok {
		return fmt.Errorf("golden file %s has no stderr section", name)
	}
	var code int
	if _, err := fmt.Sscanf(head, "exit: %d", &code); err != nil {
		return fmt.Errorf("golden file %s: reading its exit code: %w", name, err)
	}
	if s.exitCode != code {
		return fmt.Errorf("exit code %d, golden file %s says %d\nstderr:\n%s", s.exitCode, name, code, s.stderr)
	}
	if s.stdout != stdout {
		return fmt.Errorf("stdout differs from golden file %s:\n got %q\nwant %q", name, s.stdout, stdout)
	}
	if !strings.Contains(s.stderr, stderr) {
		return fmt.Errorf("stderr doesn't hold golden file %s's text:\n got %q\nwant %q", name, s.stderr, stderr)
	}
	return nil
}

// registerProgramResultsSteps wires the program-result steps. Called from
// initializeScenario.
func registerProgramResultsSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^I run "([^"]*)" on the worker$`, iRunOnTheWorker)
	ctx.Step(`^I run "([^"]*)" on the worker under a pty$`, iRunOnTheWorkerUnderAPTY)
	ctx.Step(`^I run "([^"]*)" on the worker at a terminal$`, iRunOnTheWorkerAtATerminal)
	ctx.Step(`^I run "([^"]*)" on the worker with no terminal$`, iRunOnTheWorkerWithNoTerminal)
	ctx.Step(`^the unattended log names the worker for "([^"]*)"$`, theUnattendedLogNamesTheWorker)
	ctx.Step(`^I run "([^"]*)" on the workspace root$`, iRunOnTheWorkspaceRoot)
	ctx.Step(`^the output is one JSON document of kind "([^"]*)"$`, theOutputIsOneJSONDocumentOfKind)
	ctx.Step(`^the JSON field "([^"]*)" is "([^"]*)"$`, theJSONFieldIs)
	ctx.Step(`^the JSON field "([^"]*)" is (true|false)$`, theJSONFieldIsBool)
	ctx.Step(`^the JSON field "([^"]*)" is a boolean$`, theJSONFieldIsABoolean)
	ctx.Step(`^the JSON field "([^"]*)" is the worker's (session id|short id|instance name|dispatch id)$`, theJSONFieldIsTheWorkers)
	ctx.Step(`^the JSON field "([^"]*)" is the workspace root's real path$`, theJSONFieldIsTheWorkspaceRootsRealPath)
	ctx.Step(`^the document names the worker$`, theDocumentNamesTheWorker)
	ctx.Step(`^the refusal reason is "([^"]*)"$`, theRefusalReasonIs)
	ctx.Step(`^the cleanup records are:$`, theCleanupRecordsAre)
	ctx.Step(`^the claude stub has recorded exactly (\d+) stop calls? for the worker$`, theClaudeStubHasRecordedStopCallsForTheWorker)
	ctx.Step(`^the claude stub has recorded no rm call$`, theClaudeStubHasRecordedNoRmCall)
	ctx.Step(`^the claude stub (still lists|no longer lists) the worker$`, theClaudeStubListsTheWorker)
	ctx.Step(`^the worker's instance directory and session record (exist|are gone)$`, theWorkersInstanceDirectoryAndSessionRecord)
	ctx.Step(`^a registered workspace "([^"]*)" whose folder has been deleted$`, aRegisteredWorkspaceWhoseFolderHasBeenDeleted)
	ctx.Step(`^the workspace list row "([^"]*)" has state "([^"]*)"$`, theWorkspaceListRowHasState)
	ctx.Step(`^the session listing holds each of the workspace's (\d+) session records exactly once$`, theSessionListingHoldsEachSessionRecordOnce)
	ctx.Step(`^the run matches the golden file "([^"]*)"$`, theRunMatchesTheGoldenFile)
}
