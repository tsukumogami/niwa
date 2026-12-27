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
	"syscall"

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

// readLastLaunch reads that launch back. A dispatch passes its settings
// document itself; a session niwa watch stages gets the path of a file.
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
	settings := []byte(l.argv[i+1])
	if file := l.argv[i+1]; filepath.IsAbs(file) {
		if settings, err = os.ReadFile(file); err != nil {
			return l, fmt.Errorf("the last launch's settings file %s can't be read: %w", file, err)
		}
	}
	var doc struct {
		Env map[string]string `json:"env"`
	}
	if err := json.Unmarshal(settings, &doc); err != nil {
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

// writeLaunchEnvDocument writes the --environment document naming path and
// plugins.
func writeLaunchEnvDocument(s *testState, path, plugins []string) error {
	doc, err := json.Marshal(map[string][]string{"path": path, "plugin_dirs": plugins})
	if err != nil {
		return err
	}
	return os.WriteFile(launchEnvDocumentPath(s), doc, 0o644)
}

// launchEnvPlugin makes the plugin directory name under the scenario's
// launch-environment root, its manifest holding manifest, and returns it.
func launchEnvPlugin(s *testState, name, manifest string) (string, error) {
	dir := filepath.Join(launchEnvRoot(s), name)
	if err := os.MkdirAll(filepath.Join(dir, ".claude-plugin"), 0o755); err != nil {
		return "", err
	}
	return dir, os.WriteFile(filepath.Join(dir, ".claude-plugin", "plugin.json"), []byte(manifest), 0o644)
}

// aLaunchEnvironmentThatIs writes an --environment document niwa can't use,
// of the named kind, with whatever directories it names. The two kinds
// that rest on a mode niwa can't read skip the scenario as root, which reads
// them anyway.
func aLaunchEnvironmentThatIs(ctx context.Context, kind string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	root := launchEnvRoot(s)
	if err := os.MkdirAll(root, 0o755); err != nil {
		return ctx, err
	}
	docPath := launchEnvDocumentPath(s)
	raw := func(body string) error { return os.WriteFile(docPath, []byte(body), 0o644) }
	dir := func(name string, mode os.FileMode) (string, error) {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(p, 0o755); err != nil {
			return "", err
		}
		return p, os.Chmod(p, mode)
	}
	var err error
	switch kind {
	case "a file that can't be read":
		if os.Geteuid() == 0 {
			return ctx, skipBecause("a mode-000 file is still readable to root")
		}
		if err = raw(`{"path": []}`); err == nil {
			err = os.Chmod(docPath, 0)
		}
	case "a FIFO":
		err = syscall.Mkfifo(docPath, 0o600)
	case "an empty file":
		err = raw("")
	case "invalid JSON":
		err = raw(`{"path": [`)
	case "a JSON array":
		err = raw(`["/usr/bin"]`)
	case "a document with an unknown field":
		err = raw(`{"path": [], "hooks": []}`)
	case "a document with a field of the wrong type":
		err = raw(`{"path": "/usr/bin"}`)
	case "a document over 64 KiB":
		err = raw(`{"path": []}` + strings.Repeat(" ", 64<<10))
	case "an empty entry":
		err = writeLaunchEnvDocument(s, []string{""}, nil)
	case "a relative entry":
		err = writeLaunchEnvDocument(s, []string{"relative/bin"}, nil)
	case "an entry holding a colon":
		err = writeLaunchEnvDocument(s, []string{"/opt/tools/bin:/opt/more"}, nil)
	case "an entry holding a NUL byte":
		err = writeLaunchEnvDocument(s, []string{"/opt/tools\x00bin"}, nil)
	case "an entry holding an escape sequence":
		err = writeLaunchEnvDocument(s, nil, []string{"/opt/tools\x1b[2J"})
	case "an entry holding a DEL character":
		err = writeLaunchEnvDocument(s, nil, []string{"/opt/tools\x7f"})
	case "a long entry holding a control character":
		err = writeLaunchEnvDocument(s, []string{"/" + strings.Repeat("a", 300) + "\x01"}, nil)
	case "a repeated entry":
		var bin string
		if bin, err = dir("bin", 0o755); err == nil {
			err = writeLaunchEnvDocument(s, []string{bin, bin}, nil)
		}
	case "a missing directory":
		err = writeLaunchEnvDocument(s, []string{filepath.Join(root, "gone")}, nil)
	case "a regular file":
		file := filepath.Join(root, "file")
		if err = os.WriteFile(file, nil, 0o644); err == nil {
			err = writeLaunchEnvDocument(s, []string{file}, nil)
		}
	case "a dangling symlink":
		link := filepath.Join(root, "dangling")
		if err = os.Symlink(filepath.Join(root, "nowhere"), link); err == nil {
			err = writeLaunchEnvDocument(s, []string{link}, nil)
		}
	case "a directory writable by everyone":
		var open string
		if open, err = dir("open", 0o777); err == nil {
			err = writeLaunchEnvDocument(s, []string{open}, nil)
		}
	case "a directory that can't be read":
		if os.Geteuid() == 0 {
			return ctx, skipBecause("a mode-000 directory is still readable to root")
		}
		var closed string
		if closed, err = dir("closed", 0); err == nil {
			err = writeLaunchEnvDocument(s, []string{closed}, nil)
		}
	case "a plugin directory with no manifest":
		var bare string
		if bare, err = dir("bare", 0o755); err == nil {
			err = writeLaunchEnvDocument(s, nil, []string{bare})
		}
	case "a plugin directory whose manifest gives no name":
		var unnamed string
		if unnamed, err = launchEnvPlugin(s, "unnamed", `{"version": "1"}`); err == nil {
			err = writeLaunchEnvDocument(s, nil, []string{unnamed})
		}
	case "a plugin directory whose manifest is a directory":
		p := filepath.Join(root, "manifest-dir")
		if err = os.MkdirAll(filepath.Join(p, ".claude-plugin", "plugin.json"), 0o755); err == nil {
			err = writeLaunchEnvDocument(s, nil, []string{p})
		}
	case "two plugin directories naming one plugin":
		var one, two string
		if one, err = launchEnvPlugin(s, "one", `{"name": "twin"}`); err == nil {
			if two, err = launchEnvPlugin(s, "two", `{"name": "twin"}`); err == nil {
				err = writeLaunchEnvDocument(s, nil, []string{one, two})
			}
		}
	default:
		return ctx, fmt.Errorf("unknown kind of launch environment %q", kind)
	}
	return ctx, err
}

// iDispatchWithTheLaunchEnvironmentAsJSON runs `niwa dispatch <task>
// --environment <document> --detach --json` from the workspace root, with
// --harness codex when using names the codex harness.
func iDispatchWithTheLaunchEnvironmentAsJSON(ctx context.Context, task, using string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	harness := ""
	if using != "" {
		harness = " --harness codex"
	}
	command := fmt.Sprintf("niwa dispatch %s%s --environment %s --detach --json", task, harness, launchEnvDocumentPath(s))
	if err := runNiwa(s, s.workspaceRoot, command); err != nil {
		return ctx, err
	}
	recordDispatchInstance(s, command)
	return ctx, nil
}

// theErrorOutputHoldsNoControlCharacter asserts standard error holds no
// character below U+0020 but a newline or a tab, and no U+007F: an entry
// holding one is printed escaped.
func theErrorOutputHoldsNoControlCharacter(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	for _, r := range s.stderr {
		if (r < 0x20 && r != '\n' && r != '\t') || r == 0x7f {
			return fmt.Errorf("standard error holds the raw character %U: %q", r, s.stderr)
		}
	}
	return nil
}

// theErrorOutputIsShorterThan asserts standard error is under n bytes, so a
// refusal never repeats a long input whole.
func theErrorOutputIsShorterThan(ctx context.Context, n int) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	if len(s.stderr) >= n {
		return fmt.Errorf("standard error is %d bytes, want under %d: %q", len(s.stderr), n, s.stderr)
	}
	return nil
}

// theLaunchEnvironmentsDirectoryChanges removes, or opens to everyone, the
// PATH or plugin directory the scenario's dispatch recorded.
func theLaunchEnvironmentsDirectoryChanges(ctx context.Context, which, change string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	dir := launchEnvBinDir(s)
	if which == "plugin" {
		dir = launchEnvPluginDir(s)
	}
	if change == "is removed" {
		return ctx, os.RemoveAll(dir)
	}
	return ctx, os.Chmod(dir, 0o777)
}

// theFakeClaudesLastLaunchIsForgotten removes what the fake claude wrote on
// its last --bg launch, so a later step can tell whether it launched again.
func theFakeClaudesLastLaunchIsForgotten(ctx context.Context) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	for _, name := range []string{"dispatch-launch-argv", "dispatch-launch-argv-elements", "dispatch-launch-path"} {
		if err := os.Remove(filepath.Join(s.homeDir, name)); err != nil && !os.IsNotExist(err) {
			return ctx, err
		}
	}
	return ctx, nil
}

// theFakeClaudeWasNotLaunched asserts no --bg launch, a resume or a wake,
// ran since the last launch was forgotten.
func theFakeClaudeWasNotLaunched(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	if _, err := os.Stat(filepath.Join(s.homeDir, "dispatch-launch-argv")); !os.IsNotExist(err) {
		argv, _ := os.ReadFile(filepath.Join(s.homeDir, "dispatch-launch-argv"))
		return fmt.Errorf("the fake claude was launched: %s", argv)
	}
	return nil
}

// theLaunchRecordsPathIsChanged rewrites the PATH the workspace's one launch
// record holds, in its environment or in its settings document's env
// object: "an added tail" appends ":/tmp", "a near-match" puts "-other"
// after the recorded PATH directory. The file keeps its mode.
func theLaunchRecordsPathIsChanged(ctx context.Context, where, change string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	records, err := filepath.Glob(filepath.Join(s.workspaceRoot, ".niwa-launch", "*.json"))
	if err != nil {
		return ctx, err
	}
	if len(records) != 1 {
		return ctx, fmt.Errorf("want one launch record, found %d", len(records))
	}
	data, err := os.ReadFile(records[0])
	if err != nil {
		return ctx, err
	}
	var rec map[string]any
	if err := json.Unmarshal(data, &rec); err != nil {
		return ctx, fmt.Errorf("reading the launch record: %w", err)
	}
	bin := launchEnvBinDir(s)
	alter := func(env map[string]any) error {
		path, _ := env["PATH"].(string)
		if !strings.HasPrefix(path, bin+":") {
			return fmt.Errorf("the recorded PATH %q doesn't start with %s", path, bin)
		}
		if change == "an added tail" {
			env["PATH"] = path + ":/tmp"
		} else {
			env["PATH"] = bin + "-other" + strings.TrimPrefix(path, bin)
		}
		return nil
	}
	if where == "environment" {
		env, _ := rec["env"].(map[string]any)
		if err := alter(env); err != nil {
			return ctx, err
		}
	} else {
		settings, _ := rec["settings"].(string)
		var doc map[string]any
		if err := json.Unmarshal([]byte(settings), &doc); err != nil {
			return ctx, fmt.Errorf("reading the recorded settings document: %w", err)
		}
		env, _ := doc["env"].(map[string]any)
		if err := alter(env); err != nil {
			return ctx, err
		}
		out, err := json.Marshal(doc)
		if err != nil {
			return ctx, err
		}
		rec["settings"] = string(out)
	}
	out, err := json.Marshal(rec)
	if err != nil {
		return ctx, err
	}
	return ctx, os.WriteFile(records[0], out, 0o600)
}

// registerLaunchEnvironmentSteps wires the launch-environment steps. Called
// from initializeScenario.
func registerLaunchEnvironmentSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^a launch environment that is (.+)$`, aLaunchEnvironmentThatIs)
	ctx.Step(`^I dispatch "([^"]*)" with the launch environment as JSON( using the codex harness)? from the workspace root$`, iDispatchWithTheLaunchEnvironmentAsJSON)
	ctx.Step(`^the error output holds no control character$`, theErrorOutputHoldsNoControlCharacter)
	ctx.Step(`^the error output is shorter than (\d+) bytes$`, theErrorOutputIsShorterThan)
	ctx.Step(`^the launch environment's (PATH|plugin) directory (is removed|is made writable by everyone)$`, theLaunchEnvironmentsDirectoryChanges)
	ctx.Step(`^the fake claude's last launch is forgotten$`, theFakeClaudesLastLaunchIsForgotten)
	ctx.Step(`^the fake claude was not launched$`, theFakeClaudeWasNotLaunched)
	ctx.Step(`^the launch record's PATH in its (environment|settings document) is changed by (an added tail|a near-match)$`, theLaunchRecordsPathIsChanged)
	ctx.Step(`^a launch environment naming a PATH directory and the plugin "([^"]*)"$`, aLaunchEnvironmentNamingAPathDirectoryAndAPluginDirectory)
	ctx.Step(`^I dispatch "([^"]*)" with the launch environment from the workspace root$`, iDispatchWithTheLaunchEnvironment)
	ctx.Step(`^the fake claude's last launch carried the launch environment$`, theFakeClaudesLastLaunchCarriedTheLaunchEnvironment)
	ctx.Step(`^the fake claude's last launch carried no launch environment$`, theFakeClaudesLastLaunchCarriedNoLaunchEnvironment)
	ctx.Step(`^the launch record carries the launch environment$`, theLaunchRecordCarriesTheLaunchEnvironment)
	ctx.Step(`^the launch record of session "([^"]*)" has no launch environment$`, theLaunchRecordOfSessionHasNoLaunchEnvironment)
}
