package cli

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// envTestPluginDir makes a plugin directory under root whose manifest names
// the plugin name.
func envTestPluginDir(t *testing.T, root, dir, name string) string {
	t.Helper()
	p := filepath.Join(root, dir)
	if err := os.MkdirAll(filepath.Join(p, ".claude-plugin"), 0o755); err != nil {
		t.Fatal(err)
	}
	manifest, err := json.Marshal(map[string]string{"name": name})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p, ".claude-plugin", "plugin.json"), manifest, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// envTestDir makes a plain directory under root.
func envTestDir(t *testing.T, root, dir string) string {
	t.Helper()
	p := filepath.Join(root, dir)
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// envTestDocument writes doc as the --environment file and returns its path.
func envTestDocument(t *testing.T, doc string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "env.json")
	if err := os.WriteFile(p, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func envTestJSON(t *testing.T, path, plugins []string) string {
	t.Helper()
	b, err := json.Marshal(map[string][]string{"path": path, "plugin_dirs": plugins})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestResolveLaunchEnvironment_AcceptsADocument: a document naming one PATH
// directory and one plugin directory comes back with each entry as written
// and the plugin's name read from its manifest.
func TestResolveLaunchEnvironment_AcceptsADocument(t *testing.T) {
	root := t.TempDir()
	bin := envTestDir(t, root, "bin")
	plugin := envTestPluginDir(t, root, "plugin", "demo")
	src := envTestDocument(t, envTestJSON(t, []string{bin}, []string{plugin}))

	got, err := resolveLaunchEnvironment(src, nil, agent.AgentClaude, claudeLaunchSpec())
	if err != nil {
		t.Fatalf("a usable document was refused: %v", err)
	}
	if got == nil {
		t.Fatal("a usable document resolved to no environment")
	}
	if !slices.Equal(got.PathDirs, []string{bin}) || !slices.Equal(got.PluginDirs, []string{plugin}) {
		t.Errorf("got path %q plugins %q, want %q and %q", got.PathDirs, got.PluginDirs, bin, plugin)
	}
	if !slices.Equal(got.PluginNames, []string{"demo"}) {
		t.Errorf("plugin names %q, want [demo]", got.PluginNames)
	}
}

// TestResolveLaunchEnvironment_ReadsStandardInput: "-" reads the document
// from standard input.
func TestResolveLaunchEnvironment_ReadsStandardInput(t *testing.T) {
	bin := envTestDir(t, t.TempDir(), "bin")
	got, err := resolveLaunchEnvironment("-", strings.NewReader(envTestJSON(t, []string{bin}, nil)), agent.AgentClaude, claudeLaunchSpec())
	if err != nil {
		t.Fatalf("a document on standard input was refused: %v", err)
	}
	if got == nil || !slices.Equal(got.PathDirs, []string{bin}) {
		t.Errorf("got %+v, want path [%s]", got, bin)
	}
}

// TestResolveLaunchEnvironment_NothingToCarry: no flag, and a document whose
// lists are both empty, give no environment, so the launch is unchanged.
func TestResolveLaunchEnvironment_NothingToCarry(t *testing.T) {
	if got, err := resolveLaunchEnvironment("", nil, agent.AgentClaude, claudeLaunchSpec()); got != nil || err != nil {
		t.Errorf("no flag: got %+v, %v; want nil, nil", got, err)
	}
	src := envTestDocument(t, `{"path": [], "plugin_dirs": []}`)
	if got, err := resolveLaunchEnvironment(src, nil, agent.AgentClaude, claudeLaunchSpec()); got != nil || err != nil {
		t.Errorf("empty lists: got %+v, %v; want nil, nil", got, err)
	}
}

// TestResolveLaunchEnvironment_Refusals: every input niwa can't use is
// refused with the environment-unusable word, and the message names what
// was wrong.
func TestResolveLaunchEnvironment_Refusals(t *testing.T) {
	root := t.TempDir()
	bin := envTestDir(t, root, "bin")
	plugin := envTestPluginDir(t, root, "plugin", "demo")
	twin := envTestPluginDir(t, root, "twin", "demo")
	noManifest := envTestDir(t, root, "bare")
	unnamed := envTestDir(t, root, "unnamed")
	if err := os.MkdirAll(filepath.Join(unnamed, ".claude-plugin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(unnamed, ".claude-plugin", "plugin.json"), []byte(`{"version":"1"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	open := envTestDir(t, root, "open")
	if err := os.Chmod(open, 0o777); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(root, "fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	dangling := filepath.Join(root, "dangling")
	if err := os.Symlink(filepath.Join(root, "nowhere"), dangling); err != nil {
		t.Fatal(err)
	}
	manifestDir := envTestDir(t, root, "manifest-dir")
	if err := os.MkdirAll(filepath.Join(manifestDir, ".claude-plugin", "plugin.json"), 0o755); err != nil {
		t.Fatal(err)
	}
	long := "/" + strings.Repeat("a", 2*launchplan.MaxQuotedEntryRunes) + "\x01tail"

	doc := func(path, plugins []string) string { return envTestDocument(t, envTestJSON(t, path, plugins)) }
	tests := []struct {
		name   string
		source string
		agent  agent.Agent
		want   string
	}{
		{"missing file", filepath.Join(root, "nope.json"), agent.AgentClaude, "can't read"},
		{"a FIFO", fifo, agent.AgentClaude, "not a regular file"},
		{"empty document", envTestDocument(t, "  \n"), agent.AgentClaude, "empty"},
		{"invalid JSON", envTestDocument(t, `{"path": [`), agent.AgentClaude, "JSON object"},
		{"not an object", envTestDocument(t, `["/bin"]`), agent.AgentClaude, "JSON object"},
		{"unknown field", envTestDocument(t, `{"path": [], "hooks": []}`), agent.AgentClaude, "hooks"},
		{"wrong type", envTestDocument(t, `{"path": "/bin"}`), agent.AgentClaude, "list of strings"},
		{"two values", envTestDocument(t, `{} {}`), agent.AgentClaude, "more than one"},
		{"key in another case", envTestDocument(t, `{"PATH": []}`), agent.AgentClaude, `key "PATH" must be spelled exactly path or plugin_dirs`},
		{"repeated key", envTestDocument(t, `{"plugin_dirs": [], "plugin_dirs": []}`), agent.AgentClaude, "gives plugin_dirs more than once"},
		{"oversized", envTestDocument(t, `{"path": []}`+strings.Repeat(" ", maxEnvironmentBytes)), agent.AgentClaude, "larger than"},
		{"codex", doc([]string{bin}, nil), agent.AgentCodex, "can't carry"},
		{"empty entry", doc([]string{""}, nil), agent.AgentClaude, "empty entry"},
		{"relative entry", doc([]string{"relative/bin"}, nil), agent.AgentClaude, `"relative/bin" must be an absolute path`},
		{"colon", doc([]string{bin + ":/x"}, nil), agent.AgentClaude, "must not contain ':'"},
		{"control character", doc(nil, []string{plugin + "\x1b[2J"}), agent.AgentClaude, `\x1b`},
		{"NUL byte", doc([]string{bin + "\x00x"}, nil), agent.AgentClaude, "path entry " + launchplan.QuoteEntry(bin+"\x00x") + " must not contain a NUL"},
		{"DEL character", doc(nil, []string{plugin + "\x7f"}), agent.AgentClaude, "plugin_dirs entry " + launchplan.QuoteEntry(plugin+"\x7f") + " must not contain"},
		{"long control entry", doc([]string{long}, nil), agent.AgentClaude, `\x01tail" must not contain a NUL`},
		// A long path is cut from the front, so the refusal still ends with
		// the directory's own name.
		{"long missing plugin path", doc(nil, []string{filepath.Join(root, strings.Repeat("d", 2*launchplan.MaxQuotedEntryRunes), "named-plugin")}), agent.AgentClaude, `plugin_dirs directory ..."`},
		{"long missing plugin name", doc(nil, []string{filepath.Join(root, strings.Repeat("d", 2*launchplan.MaxQuotedEntryRunes), "named-plugin")}), agent.AgentClaude, `/named-plugin" doesn't exist`},
		{"duplicate", doc([]string{bin, bin}, nil), agent.AgentClaude, "path entry " + launchplan.QuoteEntry(bin) + " is listed more than once"},
		{"duplicate plugin", doc(nil, []string{plugin, plugin}), agent.AgentClaude, "plugin_dirs entry " + launchplan.QuoteEntry(plugin) + " is listed more than once"},
		{"missing directory", doc([]string{filepath.Join(root, "gone")}, nil), agent.AgentClaude, "doesn't exist"},
		{"regular file", doc([]string{file}, nil), agent.AgentClaude, "path directory " + launchplan.QuoteEntry(file) + " is not a directory"},
		{"dangling symlink", doc([]string{dangling}, nil), agent.AgentClaude, "path directory " + launchplan.QuoteEntry(dangling) + " doesn't exist"},
		{"writable by everyone", doc([]string{open}, nil), agent.AgentClaude, "path directory " + launchplan.QuoteEntry(open) + " is writable by everyone"},
		{"plugin writable by everyone", doc(nil, []string{open}), agent.AgentClaude, "plugin_dirs directory " + launchplan.QuoteEntry(open) + " is writable by everyone"},
		{"no manifest", doc(nil, []string{noManifest}), agent.AgentClaude, launchplan.QuoteEntry(noManifest) + ": has no"},
		{"manifest without a name", doc(nil, []string{unnamed}), agent.AgentClaude, launchplan.QuoteEntry(unnamed) + ": .claude-plugin/plugin.json gives no name"},
		{"manifest is a directory", doc(nil, []string{manifestDir}), agent.AgentClaude, launchplan.QuoteEntry(manifestDir) + ": .claude-plugin/plugin.json is not a regular file"},
		{"two plugins, one name", doc(nil, []string{plugin, twin}), agent.AgentClaude, `both name the plugin "demo"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec := claudeLaunchSpec()
			if tt.agent == agent.AgentCodex {
				spec = codexLaunchSpec(t)
			}
			got, err := resolveLaunchEnvironment(tt.source, nil, tt.agent, spec)
			if err == nil {
				t.Fatalf("accepted, got %+v", got)
			}
			var unusable *launchplan.UnusableError
			if !errors.As(err, &unusable) || unusable.RefusalReason() != clidoc.ReasonEnvironmentUnusable {
				t.Errorf("error %v doesn't carry %s", err, clidoc.ReasonEnvironmentUnusable)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error %q doesn't say %q", err, tt.want)
			}
			if strings.IndexFunc(err.Error(), launchplan.IsEnvironmentControl) >= 0 {
				t.Errorf("error %q holds a raw control character", err)
			}
			// A quoted entry is cut, so no message repeats a long value.
			if strings.Contains(err.Error(), strings.Repeat("a", launchplan.MaxQuotedEntryRunes+1)) {
				t.Errorf("error %q repeats a long entry uncut", err)
			}
			if unusable != nil && (!strings.HasPrefix(err.Error(), launchplan.EnvironmentErrorPrefix) || strings.HasPrefix(unusable.Problem(), "niwa:")) {
				t.Errorf("error %q / problem %q: want the flag in front of the error only", err, unusable.Problem())
			}
		})
	}
}

// TestResolveLaunchEnvironment_EmptyStandardInput: "-" with nothing on
// standard input, or with no standard input at all, is refused.
func TestResolveLaunchEnvironment_EmptyStandardInput(t *testing.T) {
	for name, stdin := range map[string]*strings.Reader{"empty": strings.NewReader(""), "blank": strings.NewReader(" \n")} {
		_, err := resolveLaunchEnvironment("-", stdin, agent.AgentClaude, claudeLaunchSpec())
		if err == nil || !strings.Contains(err.Error(), "the document is empty") {
			t.Errorf("%s standard input: got %v, want the empty-document refusal", name, err)
		}
	}
	if _, err := resolveLaunchEnvironment("-", nil, agent.AgentClaude, claudeLaunchSpec()); err == nil || !strings.Contains(err.Error(), "standard input") {
		t.Errorf("no standard input: got %v, want a refusal naming standard input", err)
	}
}

// TestResolveLaunchEnvironment_Unreadable: a document file and a directory
// that can't be read are refused. Root reads both, so the test skips there.
func TestResolveLaunchEnvironment_Unreadable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read a file and a directory whatever their mode")
	}
	root := t.TempDir()
	src := envTestDocument(t, `{"path": []}`)
	if err := os.Chmod(src, 0); err != nil {
		t.Fatal(err)
	}
	_, err := resolveLaunchEnvironment(src, nil, agent.AgentClaude, claudeLaunchSpec())
	if err == nil || !strings.Contains(err.Error(), "can't read "+launchplan.QuoteEntry(src)) {
		t.Errorf("unreadable document: got %v, want a refusal naming %s", err, src)
	}

	closed := envTestDir(t, root, "closed")
	if err := os.Chmod(closed, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(closed, 0o755) })
	_, err = resolveLaunchEnvironment(envTestDocument(t, envTestJSON(t, []string{closed}, nil)), nil, agent.AgentClaude, claudeLaunchSpec())
	if err == nil || !strings.Contains(err.Error(), "path directory "+launchplan.QuoteEntry(closed)+" can't be") {
		t.Errorf("unreadable directory: got %v, want a refusal naming %s", err, closed)
	}
	var unusable *launchplan.UnusableError
	if !errors.As(err, &unusable) {
		t.Errorf("unreadable directory: %v doesn't carry %s", err, clidoc.ReasonEnvironmentUnusable)
	}
}

// TestResolveLaunchEnvironment_SymlinkToADirectory: a symlink to a usable
// directory is accepted, and kept as the caller wrote it.
func TestResolveLaunchEnvironment_SymlinkToADirectory(t *testing.T) {
	root := t.TempDir()
	bin := envTestDir(t, root, "bin")
	plugin := envTestPluginDir(t, root, "plugin", "demo")
	binLink := filepath.Join(root, "bin-link")
	pluginLink := filepath.Join(root, "plugin-link")
	if err := os.Symlink(bin, binLink); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(plugin, pluginLink); err != nil {
		t.Fatal(err)
	}
	got, err := resolveLaunchEnvironment(envTestDocument(t, envTestJSON(t, []string{binLink}, []string{pluginLink})), nil, agent.AgentClaude, claudeLaunchSpec())
	if err != nil {
		t.Fatalf("symlinks to usable directories were refused: %v", err)
	}
	if got == nil || !slices.Equal(got.PathDirs, []string{binLink}) || !slices.Equal(got.PluginDirs, []string{pluginLink}) {
		t.Errorf("got %+v, want the symlinks as written", got)
	}
}

// TestShapeLaunchEnv_PathPrefix: a prefix puts the composed PATH last in both
// halves and keeps the base PATH behind it; no prefix leaves PATH alone and
// out of the settings env.
func TestShapeLaunchEnv_PathPrefix(t *testing.T) {
	base := []string{"HOME=/home/x", "PATH=/usr/bin:/bin"}

	proc, env := launchplan.ShapeEnv(base, launchplan.EnvShape{PathPrefix: []string{"/opt/a", "/opt/b"}})
	const want = "/opt/a:/opt/b:/usr/bin:/bin"
	var paths []string
	for _, kv := range proc {
		if name, value, _ := strings.Cut(kv, "="); name == "PATH" {
			paths = append(paths, value)
		}
	}
	if !slices.Equal(paths, []string{want}) {
		t.Errorf("process PATH entries %q, want exactly [%s]", paths, want)
	}
	if doc := settingsEnvDoc(t, env); !strings.HasSuffix(doc, `"PATH":"`+want+`"}`) {
		t.Errorf("settings env %s, want PATH %q last", doc, want)
	}

	proc, env = launchplan.ShapeEnv(base, launchplan.EnvShape{})
	if !slices.Contains(proc, "PATH=/usr/bin:/bin") {
		t.Errorf("without a prefix the process PATH changed: %q", proc)
	}
	if doc := settingsEnvDoc(t, env); strings.Contains(doc, `"PATH"`) {
		t.Errorf("without a prefix the settings env holds PATH")
	}
}

// TestComposeLaunchPath: an empty base adds no trailing separator.
func TestComposeLaunchPath(t *testing.T) {
	if got := launchplan.ComposePath([]string{"/a"}, "/usr/bin"); got != "/a:/usr/bin" {
		t.Errorf("got %q", got)
	}
	if got := launchplan.ComposePath([]string{"/a", "/b"}, ""); got != "/a:/b" {
		t.Errorf("got %q", got)
	}
	if got := launchplan.BasePath([]string{"PATH=/x"}, []string{"PATH"}); got != "" {
		t.Errorf("an unset PATH gave base %q", got)
	}
}

// TestReentryResumeArgs_PluginDirs: recorded plugin directories follow the
// settings document as flag and directory pairs, in order.
func TestReentryResumeArgs_PluginDirs(t *testing.T) {
	spec := claudeLaunchSpec()
	args := reentryResumeArgs(spec, resumeLaunch{
		SessionID:  resumeTestSessionID,
		Workdir:    "/w",
		Settings:   `{"env":{}}`,
		PluginDirs: []string{"/p/one", "/p/two"},
		Prompt:     "go",
	})
	settings := slices.Index(args, spec.Flags.Settings)
	first := slices.Index(args, "/p/one")
	if settings < 0 || first < 0 || first < settings+2 {
		t.Fatalf("plugin directories not after the settings pair: %q", args)
	}
	want := []string{spec.Flags.PluginDir, "/p/one", spec.Flags.PluginDir, "/p/two"}
	if got := args[first-1 : first+3]; !slices.Equal(got, want) {
		t.Errorf("plugin args %q, want %q", got, want)
	}
	if noFlag := reentryResumeArgs(codexLaunchSpec(t), resumeLaunch{SessionID: resumeTestSessionID, PluginDirs: []string{"/p"}}); noFlag != nil {
		t.Errorf("an agent with no plugin directory flag got %q, want nil", noFlag)
	}
}

// envTestRecord is a record of a dispatch with one PATH directory.
func envTestRecord(path string) workspace.LaunchRecord {
	return workspace.LaunchRecord{
		DispatchID:   resumeTestDispatchID,
		SessionID:    resumeTestSessionID,
		Agent:        string(agent.AgentClaude),
		InstanceName: resumeTestInstance,
		Settings:     `{"env":{"NIWA_REAP_KEY":"` + resumeTestDispatchID + `","PATH":"` + path + `"}}`,
		Env:          map[string]string{config.ReapKeyEnv: resumeTestDispatchID, "PATH": path},
		Environment: &workspace.LaunchEnvironment{
			PathDirs:   []string{"/opt/tools/bin"},
			BasePath:   "/usr/bin:/bin",
			PluginDirs: []string{"/opt/tools/plugin"},
		},
	}
}

// TestValidateLaunchRecord_AdmitsTheComposedPath: the recorded PATH passes
// only as the recorded directories, ":", and the recorded base PATH.
func TestValidateLaunchRecord_AdmitsTheComposedPath(t *testing.T) {
	if err := launchplan.CheckRecord(envTestRecord("/opt/tools/bin:/usr/bin:/bin"), claudeLaunchSpec(), nil, launchplan.Profile{}, ownBinaryName(), ""); err != nil {
		t.Fatalf("the composed PATH was refused: %v", err)
	}
	for _, bad := range []string{
		"/opt/tools/bin:/usr/bin:/bin:/tmp",
		"/opt/tools/bin-other:/usr/bin:/bin",
		"/usr/bin:/bin",
	} {
		if err := launchplan.CheckRecord(envTestRecord(bad), claudeLaunchSpec(), nil, launchplan.Profile{}, ownBinaryName(), ""); err == nil {
			t.Errorf("PATH %q was admitted", bad)
		}
	}
	rec := envTestRecord("/opt/tools/bin:/usr/bin:/bin")
	rec.Environment.PluginDirs = []string{"relative"}
	if err := launchplan.CheckRecord(rec, claudeLaunchSpec(), nil, launchplan.Profile{}, ownBinaryName(), ""); err == nil {
		t.Error("a relative recorded plugin directory was admitted")
	}
	plain := envTestRecord("/usr/bin")
	plain.Environment = nil
	if err := launchplan.CheckRecord(plain, claudeLaunchSpec(), nil, launchplan.Profile{}, ownBinaryName(), ""); err == nil {
		t.Error("a record with no launch environment admitted a PATH")
	}
}

// TestSavedOptionsDrift_PluginDirs: saved plugin directories must equal the
// recorded ones, in order.
func TestSavedOptionsDrift_PluginDirs(t *testing.T) {
	rec := workspace.LaunchRecord{Environment: &workspace.LaunchEnvironment{PluginDirs: []string{"/p/a", "/p/b"}}}
	if flag, why := savedOptionsDrift([]string{"--plugin-dir", "/p/a", "--plugin-dir=/p/b"}, rec); flag != "" {
		t.Errorf("matching plugin directories drift at %s (%s)", flag, why)
	}
	for name, opts := range map[string][]string{
		"one more":   {"--plugin-dir", "/p/a", "--plugin-dir", "/p/b", "--plugin-dir", "/p/c"},
		"one fewer":  {"--plugin-dir", "/p/a"},
		"other path": {"--plugin-dir", "/p/a", "--plugin-dir", "/p/x"},
		"reordered":  {"--plugin-dir", "/p/b", "--plugin-dir", "/p/a"},
		"none saved": nil,
	} {
		if flag, _ := savedOptionsDrift(opts, rec); flag != retaskPluginDirOption {
			t.Errorf("%s: drift at %q, want %s", name, flag, retaskPluginDirOption)
		}
	}
	if flag, _ := savedOptionsDrift([]string{"--plugin-dir", "/p/a"}, workspace.LaunchRecord{}); flag != retaskPluginDirOption {
		t.Errorf("a saved plugin directory with none recorded drifts at %q, want %s", flag, retaskPluginDirOption)
	}
}

// settingsEnvDoc renders env as the launch settings document holds it.
func settingsEnvDoc(t *testing.T, env launchplan.EnvObject) string {
	t.Helper()
	b, err := json.Marshal(env)
	if err != nil {
		t.Fatalf("rendering the settings env: %v", err)
	}
	return string(b)
}
