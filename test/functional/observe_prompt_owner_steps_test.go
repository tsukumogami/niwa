package functional

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/cucumber/godog"
	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/testutil/claudestub"
)

// The steps of session-watcher-prompt-owner.feature: an armed host's watcher
// over a worker dispatched with a plugin directory, which leaves the worker's
// permission prompt alone when the plugin installs a PermissionRequest hook,
// or when the plugin or the launch record can't be read.

func registerObservePromptOwnerSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^a worker plugin directory (with|without) a PermissionRequest hook$`, aWorkerPluginDirectory)
	ctx.Step(`^I dispatch the retask worker with the worker plugin directory$`, iDispatchTheRetaskWorkerWithThePluginDirectory)
	ctx.Step(`^the worker plugin directory's (hooks file stops parsing|directory is removed)$`, theWorkerPluginDirectoryBreaks)
	ctx.Step(`^the retask worker's launch record is removed$`, theRetaskWorkersLaunchRecordIsRemoved)
	ctx.Step(`^the retask worker stands on a question dialog$`, theRetaskWorkerStandsOnAQuestionDialog)
	ctx.Step(`^the session watcher's latest decision for the retask worker carries would "([^"]*)"$`, theLatestDecisionCarriesWould)
	ctx.Step(`^the retask worker was never stopped or woken$`, theRetaskWorkerWasNeverStoppedOrWoken)
	ctx.Step(`^the session watcher's last reading of the retask worker is class "([^"]*)" and would have done "([^"]*)"$`, theLastReadingOfTheWorkerIs)
}

// workerPluginDir is the scenario's plugin directory, outside the workspace.
func workerPluginDir(s *testState) string {
	return filepath.Join(s.tmpDir, "prompt-owner", "plugin")
}

// workerEnvironmentPath is the --environment document naming it.
func workerEnvironmentPath(s *testState) string {
	return filepath.Join(s.tmpDir, "prompt-owner", "environment.json")
}

// promptOwnerHooks is a hooks.json laid out the way a tool that holds each
// permission request open on a card of its own writes it: one
// PermissionRequest command hook for every tool. The command never runs
// against the stub.
const promptOwnerHooks = `{
  "hooks": {
    "PermissionRequest": [
      {"matcher": "*", "hooks": [{"type": "command", "timeout": 2760, "command": "exit 0"}]}
    ]
  }
}
`

// otherOwnerHooks installs a hook of another event only.
const otherOwnerHooks = `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"exit 0"}]}]}}` + "\n"

// aWorkerPluginDirectory writes a plugin directory, with a manifest and a
// hooks.json that does or doesn't install a PermissionRequest hook, and the
// --environment document naming it.
func aWorkerPluginDirectory(ctx context.Context, which string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	dir := workerPluginDir(s)
	for _, sub := range []string{".claude-plugin", "hooks"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			return ctx, err
		}
	}
	if err := os.WriteFile(filepath.Join(dir, ".claude-plugin", "plugin.json"), []byte(`{"name":"prompt-owner"}`+"\n"), 0o644); err != nil {
		return ctx, err
	}
	hooks := otherOwnerHooks
	if which == "with" {
		hooks = promptOwnerHooks
	}
	if err := os.WriteFile(filepath.Join(dir, "hooks", "hooks.json"), []byte(hooks), 0o644); err != nil {
		return ctx, err
	}
	doc, err := json.Marshal(map[string][]string{"plugin_dirs": {dir}})
	if err != nil {
		return ctx, err
	}
	return ctx, os.WriteFile(workerEnvironmentPath(s), doc, 0o644)
}

func iDispatchTheRetaskWorkerWithThePluginDirectory(ctx context.Context) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	return iDispatchTheRetaskWorkerWith(ctx, "niwa dispatch --detach --environment "+workerEnvironmentPath(s)+" TASK-ONE")
}

// theWorkerPluginDirectoryBreaks makes the plugin directory unreadable to the
// observer after the dispatch: its hooks.json stops parsing, or the whole
// directory goes.
func theWorkerPluginDirectoryBreaks(ctx context.Context, how string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	dir := workerPluginDir(s)
	if how == "directory is removed" {
		return os.RemoveAll(dir)
	}
	return os.WriteFile(filepath.Join(dir, "hooks", "hooks.json"), []byte("{"), 0o644)
}

// theRetaskWorkersLaunchRecordIsRemoved deletes the worker's launch record,
// so its plugin directories can't be read at all.
func theRetaskWorkersLaunchRecordIsRemoved(ctx context.Context) error {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	if rs.dispatchID == "" {
		return fmt.Errorf("the scenario knows no dispatch id for the worker")
	}
	return os.Remove(filepath.Join(s.workspaceRoot, ".niwa-launch", rs.dispatchID+".json"))
}

func theLatestDecisionCarriesWould(ctx context.Context, would string) error {
	s, o, err := observeState(ctx)
	if err != nil {
		return err
	}
	_, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	d, _, out, err := sessionDecisions(s, o, rs.sessionID)
	if err != nil {
		return err
	}
	if d == nil || d["would"] != would {
		return fmt.Errorf("the latest decision for the worker is %v, want would %q:\n%s", d, would, out)
	}
	return nil
}

// theRetaskWorkerWasNeverStoppedOrWoken checks the stub saw no stop of the
// worker and no wake of its session, and that its ledger holds no observe
// entry.
func theRetaskWorkerWasNeverStoppedOrWoken(ctx context.Context) error {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	calls, err := rs.stub.Calls()
	if err != nil {
		return err
	}
	if n := claudestub.Count(calls, "stop", rs.handle); n != 0 {
		return fmt.Errorf("the stub saw %d stops of %s, want none:\n%s", n, rs.handle, claudestub.Quote(calls))
	}
	if n := claudestub.Count(calls, "--bg", "--resume", rs.sessionID); n != 0 {
		return fmt.Errorf("the stub saw %d wakes of %s, want none:\n%s", n, rs.sessionID, claudestub.Quote(calls))
	}
	path := filepath.Join(s.workspaceRoot, ".niwa-launch", "session-state", rs.sessionID+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if strings.Contains(string(data), `"observe"`) {
		return fmt.Errorf("the worker's ledger holds an observe entry: %s", data)
	}
	return nil
}

// theLastReadingOfTheWorkerIs checks the session line: the worker is still
// recorded on its dialog with the class table's would-have action.
func theLastReadingOfTheWorkerIs(ctx context.Context, class, would string) error {
	s, _, err := observeState(ctx)
	if err != nil {
		return err
	}
	_, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	if err := runNiwa(s, s.workspaceRoot, "niwa observe log"); err != nil {
		return err
	}
	if s.exitCode != 0 {
		return fmt.Errorf("niwa observe log exited %d: %s", s.exitCode, s.stderr)
	}
	var last map[string]any
	for _, l := range strings.Split(strings.TrimSpace(s.stdout), "\n") {
		var m map[string]any
		if json.Unmarshal([]byte(l), &m) == nil && m["kind"] == "session" && m["session"] == rs.sessionID {
			last = m
		}
	}
	if last == nil || last["class"] != class || last["would"] != would {
		return fmt.Errorf("the last reading of the worker is %v, want class %q and would %q:\n%s", last, class, would, s.stdout)
	}
	return nil
}

// theRetaskWorkerStandsOnAQuestionDialog puts the worker on a question
// dialog: the stub reports it waiting, and its transcript's last turn ends
// on an AskUserQuestion call with no result, as the permission-prompt step
// does with a Bash call.
func theRetaskWorkerStandsOnAQuestionDialog(ctx context.Context) error {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	if err := rs.stub.SetWaitingOn(rs.handle, "input needed"); err != nil {
		return err
	}
	path := sessionattach.TranscriptPath(s.homeDir, rs.instancePath, rs.sessionID)
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString(`{"type":"assistant","uuid":"turn-question","message":{"role":"assistant","stop_reason":"tool_use","content":[{"type":"tool_use","id":"toolu_q","name":"AskUserQuestion","input":{}}]}}` + "\n")
	return err
}
