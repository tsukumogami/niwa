package functional

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cucumber/godog"
)

// launch_environment_steps_test.go holds the steps for `niwa dispatch
// --environment`: a caller hands the worker PATH directories, put first on
// its PATH, and plugin directories, each passed as its own --plugin-dir pair
// after the settings document. The fake claude records its argv elements and
// its PATH on every --bg launch, so the steps read what the worker got.

// launchEnvRoot is where the scenario's launch-environment directories live.
// Every step derives the same paths from the sandboxed home, so none has to
// be carried between steps.
func launchEnvRoot(s *testState) string {
	return filepath.Join(s.homeDir, "launch-env")
}

func launchEnvBinDir(s *testState) string {
	return filepath.Join(launchEnvRoot(s), "bin")
}

func launchEnvPluginDir(s *testState) string {
	return filepath.Join(launchEnvRoot(s), "plugin")
}

func launchEnvDocumentPath(s *testState) string {
	return filepath.Join(launchEnvRoot(s), "environment.json")
}

// aLaunchEnvironmentNamingAPathDirectoryAndAPluginDirectory makes one PATH
// directory and one plugin directory whose manifest names the plugin, and
// writes the --environment document naming both.
func aLaunchEnvironmentNamingAPathDirectoryAndAPluginDirectory(ctx context.Context, plugin string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	bin, pluginDir := launchEnvBinDir(s), launchEnvPluginDir(s)
	for _, dir := range []string{bin, filepath.Join(pluginDir, ".claude-plugin")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return ctx, err
		}
	}
	manifest, err := json.Marshal(map[string]string{"name": plugin})
	if err != nil {
		return ctx, err
	}
	if err := os.WriteFile(filepath.Join(pluginDir, ".claude-plugin", "plugin.json"), manifest, 0o644); err != nil {
		return ctx, err
	}
	doc, err := json.Marshal(map[string][]string{"path": {bin}, "plugin_dirs": {pluginDir}})
	if err != nil {
		return ctx, err
	}
	return ctx, os.WriteFile(launchEnvDocumentPath(s), doc, 0o644)
}

// iDispatchWithTheLaunchEnvironment runs `niwa dispatch <task> --environment
// <document> --detach` from the workspace root. The document's path is
// absolute and built here, since a feature line can't know the sandbox.
func iDispatchWithTheLaunchEnvironment(ctx context.Context, task string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	command := fmt.Sprintf("niwa dispatch %s --environment %s --detach", task, launchEnvDocumentPath(s))
	if err := runNiwa(s, s.workspaceRoot, command); err != nil {
		return ctx, err
	}
	recordDispatchInstance(s, command)
	return ctx, nil
}

// niwaPath is the PATH every niwa the scenario runs starts with.
func niwaPath(s *testState) string {
	path := ""
	for _, kv := range s.buildEnv() {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			path = v
		}
	}
	return path
}

// lastLaunch is the fake claude's most recent --bg launch: its argv elements,
// its PATH, and the settings document's env object.
type lastLaunch struct {
	argv        []string
	path        string
	settingsEnv map[string]string
}

func readLastLaunch(s *testState) (lastLaunch, error) {
	var l lastLaunch
	data, err := os.ReadFile(filepath.Join(s.homeDir, "dispatch-launch-argv-elements"))
	if err != nil {
		return l, fmt.Errorf("reading the fake claude's last launch: %w", err)
	}
	for _, el := range bytes.Split(bytes.TrimSuffix(data, []byte{0}), []byte{0}) {
		l.argv = append(l.argv, string(el))
	}
	path, err := os.ReadFile(filepath.Join(s.homeDir, "dispatch-launch-path"))
	if err != nil {
		return l, fmt.Errorf("reading the fake claude's last PATH: %w", err)
	}
	l.path = string(path)
	i := slices.Index(l.argv, "--settings")
	if i < 0 || i+1 >= len(l.argv) {
		return l, fmt.Errorf("the last launch passed no settings document: %q", l.argv)
	}
	var doc struct {
		Env map[string]string `json:"env"`
	}
	if err := json.Unmarshal([]byte(l.argv[i+1]), &doc); err != nil {
		return l, fmt.Errorf("the settings document isn't JSON: %w", err)
	}
	l.settingsEnv = doc.Env
	return l, nil
}

// theFakeClaudesLastLaunchCarriedTheLaunchEnvironment asserts the plugin
// directory is passed once, as its own element after --plugin-dir, after the
// settings document, and that the worker's PATH, in its process environment
// and in the settings document, is the PATH directory, ":", then niwa's PATH.
func theFakeClaudesLastLaunchCarriedTheLaunchEnvironment(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	l, err := readLastLaunch(s)
	if err != nil {
		return err
	}
	pluginDir := launchEnvPluginDir(s)
	flags := 0
	at := -1
	for i, el := range l.argv {
		if el == "--plugin-dir" {
			flags++
			at = i
		}
	}
	if flags != 1 || at+1 >= len(l.argv) || l.argv[at+1] != pluginDir {
		return fmt.Errorf("want one --plugin-dir followed by %s, got %q", pluginDir, l.argv)
	}
	if settings := slices.Index(l.argv, "--settings"); at < settings+2 {
		return fmt.Errorf("--plugin-dir is not after the settings document: %q", l.argv)
	}
	want := launchEnvBinDir(s) + ":" + niwaPath(s)
	if l.path != want {
		return fmt.Errorf("the worker's PATH is %q, want %q", l.path, want)
	}
	if got := l.settingsEnv["PATH"]; got != want {
		return fmt.Errorf("the settings document's env.PATH is %q, want %q", got, want)
	}
	return nil
}

// theFakeClaudesLastLaunchCarriedNoLaunchEnvironment asserts a dispatch
// without --environment passes no --plugin-dir, leaves PATH out of the
// settings document, and hands the worker niwa's own PATH.
func theFakeClaudesLastLaunchCarriedNoLaunchEnvironment(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	l, err := readLastLaunch(s)
	if err != nil {
		return err
	}
	if slices.Contains(l.argv, "--plugin-dir") {
		return fmt.Errorf("a plain dispatch passed --plugin-dir: %q", l.argv)
	}
	if v, ok := l.settingsEnv["PATH"]; ok {
		return fmt.Errorf("a plain dispatch put PATH %q in the settings document", v)
	}
	if want := niwaPath(s); l.path != want {
		return fmt.Errorf("a plain dispatch's worker PATH is %q, want niwa's %q", l.path, want)
	}
	return nil
}

// theLaunchRecordCarriesTheLaunchEnvironment asserts the workspace's one
// launch record keeps the directories as written and niwa's PATH as the base.
func theLaunchRecordCarriesTheLaunchEnvironment(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	records, err := filepath.Glob(filepath.Join(s.workspaceRoot, ".niwa-launch", "*.json"))
	if err != nil {
		return err
	}
	if len(records) != 1 {
		return fmt.Errorf("want one launch record, found %d", len(records))
	}
	data, err := os.ReadFile(records[0])
	if err != nil {
		return err
	}
	var rec struct {
		Environment *struct {
			PathDirs   []string `json:"path_dirs"`
			BasePath   string   `json:"base_path"`
			PluginDirs []string `json:"plugin_dirs"`
		} `json:"environment"`
	}
	if err := json.Unmarshal(data, &rec); err != nil {
		return fmt.Errorf("reading the launch record: %w", err)
	}
	env := rec.Environment
	if env == nil {
		return fmt.Errorf("the launch record holds no environment")
	}
	if !slices.Equal(env.PathDirs, []string{launchEnvBinDir(s)}) ||
		!slices.Equal(env.PluginDirs, []string{launchEnvPluginDir(s)}) ||
		env.BasePath != niwaPath(s) {
		return fmt.Errorf("the launch record's environment is %+v", *env)
	}
	return nil
}

// theLaunchRecordOfSessionHasNoLaunchEnvironment asserts the launch record
// of the dispatch that started the session holds no environment field at all.
func theLaunchRecordOfSessionHasNoLaunchEnvironment(ctx context.Context, sessionID string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	records, err := filepath.Glob(filepath.Join(s.workspaceRoot, ".niwa-launch", "*.json"))
	if err != nil {
		return err
	}
	for _, path := range records {
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var rec map[string]json.RawMessage
		if err := json.Unmarshal(data, &rec); err != nil {
			return fmt.Errorf("reading the launch record %s: %w", path, err)
		}
		var id string
		if err := json.Unmarshal(rec["session_id"], &id); err != nil || id != sessionID {
			continue
		}
		if env, ok := rec["environment"]; ok {
			return fmt.Errorf("the launch record of session %s holds environment %s", sessionID, env)
		}
		return nil
	}
	return fmt.Errorf("no launch record for session %s among %d", sessionID, len(records))
}

// registerLaunchEnvironmentSteps wires the launch-environment steps. Called
// from initializeScenario.
func registerLaunchEnvironmentSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^a launch environment naming a PATH directory and the plugin "([^"]*)"$`, aLaunchEnvironmentNamingAPathDirectoryAndAPluginDirectory)
	ctx.Step(`^I dispatch "([^"]*)" with the launch environment from the workspace root$`, iDispatchWithTheLaunchEnvironment)
	ctx.Step(`^the fake claude's last launch carried the launch environment$`, theFakeClaudesLastLaunchCarriedTheLaunchEnvironment)
	ctx.Step(`^the fake claude's last launch carried no launch environment$`, theFakeClaudesLastLaunchCarriedNoLaunchEnvironment)
	ctx.Step(`^the launch record carries the launch environment$`, theLaunchRecordCarriesTheLaunchEnvironment)
	ctx.Step(`^the launch record of session "([^"]*)" has no launch environment$`, theLaunchRecordOfSessionHasNoLaunchEnvironment)
}
