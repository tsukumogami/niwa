package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// docPluginName is the workflow plugin a staged document session's prompt
// needs, and docPluginCommand the command of it the prompt runs, as the test
// workspace's [watch.document_session] names them (docTestLayoutTOML). They
// are fixtures: niwa knows no plugin of its own.
const (
	docPluginName    = "fixture-flow"
	docPluginCommand = "next-stage"
)

// placeDocPlugin puts a copy of a plugin named name in the instance, under
// its .niwa/marketplaces directory as apply places a resolved plugin, with
// the given skills, and returns the copy's path. skills may be empty.
func placeDocPlugin(t *testing.T, instancePath, name string, skills ...string) string {
	t.Helper()
	root := filepath.Join(instancePath, workspace.StateDir, "marketplaces", "wf", "plugins", name)
	writeTestFile(t, filepath.Join(root, ".claude-plugin", "plugin.json"), `{"name":"`+name+`","version":"0.1.0"}`)
	for _, skill := range skills {
		writeTestFile(t, filepath.Join(root, "skills", skill, "SKILL.md"), "---\nname: "+skill+"\n---\n")
	}
	return root
}

// docPluginRepo is the repo the test workspace's repo: marketplace lives in.
const docPluginRepo = "wf"

// placeManagedDocPlugin puts a copy of a plugin named name in the workspace
// root's managed copy of docPluginRepo, as apply places a repo:
// marketplace's plugins in a workspace of several instances, and returns the
// copy's path as apply lists it, through the managed copy's current link. It
// records the repo in the instance's state, since a managed copy is accepted
// only for one of the instance's repos. skills may be empty.
func placeManagedDocPlugin(t *testing.T, instancePath, name string, skills ...string) string {
	t.Helper()
	repoDir := filepath.Join(filepath.Dir(instancePath), workspace.StateDir, "marketplaces", docPluginRepo)
	checkout := filepath.Join(repoDir, workspace.ManagedMarketplaceCheckoutsDir, "0123abcd")
	writeTestFile(t, filepath.Join(checkout, ".claude-plugin", "marketplace.json"), `{"name":"wf"}`)
	current := filepath.Join(repoDir, workspace.ManagedMarketplaceCurrentLink)
	if _, err := os.Lstat(current); os.IsNotExist(err) {
		if err := os.Symlink(filepath.Join(workspace.ManagedMarketplaceCheckoutsDir, "0123abcd"), current); err != nil {
			t.Fatal(err)
		}
	}
	plugin := filepath.Join(checkout, "plugins", name)
	writeTestFile(t, filepath.Join(plugin, ".claude-plugin", "plugin.json"), `{"name":"`+name+`","version":"0.1.0"}`)
	for _, skill := range skills {
		writeTestFile(t, filepath.Join(plugin, "skills", skill, "SKILL.md"), "---\nname: "+skill+"\n---\n")
	}
	state, err := workspace.LoadState(instancePath)
	if err != nil {
		t.Fatal(err)
	}
	if state.Repos == nil {
		state.Repos = map[string]workspace.RepoState{}
	}
	state.Repos[docPluginRepo] = workspace.RepoState{Cloned: true}
	if err := workspace.SaveState(instancePath, state); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(current, "plugins", name)
}

// docPluginCopy is where placeManagedDocPlugin puts the workflow plugin's
// copy for an instance.
func docPluginCopy(instancePath string) string {
	return filepath.Join(filepath.Dir(instancePath), workspace.StateDir, "marketplaces", docPluginRepo,
		workspace.ManagedMarketplaceCurrentLink, "plugins", docPluginName)
}

// writeDocLaunchPlugins writes the instance's launch plugin list as apply
// writes it: schema, the listed copies, the unresolved names, mode 0600.
func writeDocLaunchPlugins(t *testing.T, instancePath string, plugins []workspace.LaunchPlugin, unresolved []string) {
	t.Helper()
	if plugins == nil {
		plugins = []workspace.LaunchPlugin{}
	}
	if unresolved == nil {
		unresolved = []string{}
	}
	data, err := json.MarshalIndent(workspace.LaunchPlugins{Schema: workspace.LaunchPluginsSchema, Plugins: plugins, Unresolved: unresolved}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	path := workspace.LaunchPluginsPath(instancePath)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// provisionWithDocPlugin wraps the fake provisioning so each instance gets
// what apply leaves in a review instance whose workspace declares the
// workflow plugin: a copy of it providing scope, and the launch plugin list
// naming that copy. The returned pointer holds the copy's path once an
// instance is provisioned.
func provisionWithDocPlugin(t *testing.T) *string {
	t.Helper()
	copyPath := new(string)
	prev := provisionInstanceFunc
	provisionInstanceFunc = func(ctx context.Context, root, cwd, namePrefix, sep string, workers int) (provisionResult, error) {
		res, err := prev(ctx, root, cwd, namePrefix, sep, workers)
		if err != nil {
			return res, err
		}
		*copyPath = placeManagedDocPlugin(t, res.Path, docPluginName, docPluginCommand)
		writeDocLaunchPlugins(t, res.Path, []workspace.LaunchPlugin{{Name: docPluginName, Root: *copyPath}}, nil)
		return res, nil
	}
	t.Cleanup(func() { provisionInstanceFunc = prev })
	return copyPath
}

// pluginDirValues returns the values of every --plugin-dir in passthrough.
func pluginDirValues(passthrough []string) []string {
	var dirs []string
	for i, a := range passthrough {
		if a == "--plugin-dir" && i+1 < len(passthrough) {
			dirs = append(dirs, passthrough[i+1])
		}
		if v, ok := strings.CutPrefix(a, "--plugin-dir="); ok {
			dirs = append(dirs, v)
		}
	}
	return dirs
}

// TestStageDocument_LaunchCarriesWorkflowPlugin is the report in #988: a
// staged document session's prompt runs the workflow plugin's command, and
// the developer has enabled no plugin in their user-level Claude Code
// settings (the test HOME has no Claude Code configuration at all). The
// launch itself must carry the plugin, as a plugin directory naming the copy
// apply placed in the instance; without it the session gets no workflow
// plugin and reports the command as unknown.
func TestStageDocument_LaunchCarriesWorkflowPlugin(t *testing.T) {
	root, home := setupWatchCharEnv(t)
	fakes := installWatchCharFakes(t)
	stubWatchTrust(t, home, false)
	stubKotoVersion(t, "koto 0.49.0 (b37fa68 2026-12-13T19:20:57Z)")
	setReviewCallerEnv(t)
	copyPath := provisionWithDocPlugin(t)

	s, _ := newTestDocumentSource(t, root, true)
	if _, err := stageOneDocument(t, s); err != nil {
		t.Fatalf("Stage: %v", err)
	}
	if len(fakes.launches) != 1 {
		t.Fatalf("launches = %d; want 1", len(fakes.launches))
	}
	// No user-level plugin setting and no installed plugin: the user settings
	// file and Claude Code's plugin store are absent from the test HOME.
	for _, p := range []string{".claude/settings.json", ".claude/plugins"} {
		if _, err := os.Stat(filepath.Join(home, p)); err == nil {
			t.Fatalf("the test HOME holds %s; the session must get the plugin with no user-level setting", p)
		}
	}
	launch := fakes.launches[0]
	dirs := pluginDirValues(launch.Passthrough)
	want, err := filepath.EvalSymlinks(*copyPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(dirs) != 1 || dirs[0] != want {
		t.Fatalf("The session gets no workflow plugin: the document launch's --plugin-dir values are %q, want exactly the resolved copy [%s]", dirs, want)
	}
	first, _, _ := strings.Cut(launch.Body, "\n")
	if !strings.HasPrefix(first, "/"+docPluginName+":"+docPluginCommand+" ") {
		t.Errorf("the prompt's first line is %q; want the command named with its plugin, /%s:%s <topic>", first, docPluginName, docPluginCommand)
	}
}

// TestStageDocument_RefusesWithoutTheWorkflowPlugin covers each way niwa
// can't give a staged document session its workflow plugin. Each one refuses
// the stage before anything launches, with a message naming the plugin and
// the cause, removes the instance and leaves the document pending for a later
// pass.
func TestStageDocument_RefusesWithoutTheWorkflowPlugin(t *testing.T) {
	cases := []struct {
		name string
		// alter changes what the fake provisioning left in the instance.
		alter func(t *testing.T, instance string)
		want  string
	}{
		{
			name: "no launch plugin list",
			alter: func(t *testing.T, instance string) {
				if err := os.Remove(workspace.LaunchPluginsPath(instance)); err != nil {
					t.Fatal(err)
				}
			},
			want: "the launch plugin list is missing",
		},
		{
			name: "plugin not declared",
			alter: func(t *testing.T, instance string) {
				other := placeDocPlugin(t, instance, "other", docPluginCommand)
				writeDocLaunchPlugins(t, instance, []workspace.LaunchPlugin{{Name: "other", Root: other}}, nil)
			},
			want: "doesn't declare it",
		},
		{
			name: "plugin unresolved",
			alter: func(t *testing.T, instance string) {
				writeDocLaunchPlugins(t, instance, nil, []string{docPluginName})
			},
			want: "no copy of it was found",
		},
		{
			name: "copy without the command",
			alter: func(t *testing.T, instance string) {
				if err := os.RemoveAll(filepath.Join(docPluginCopy(instance), "skills")); err != nil {
					t.Fatal(err)
				}
			},
			want: "has no " + docPluginCommand + " command",
		},
		{
			name: "manifest names another plugin",
			alter: func(t *testing.T, instance string) {
				writeTestFile(t, filepath.Join(docPluginCopy(instance), ".claude-plugin", "plugin.json"), `{"name":"odd"}`)
			},
			want: `names the plugin "odd"`,
		},
		{
			name: "copy outside the instance",
			alter: func(t *testing.T, instance string) {
				outside := placeDocPlugin(t, t.TempDir(), docPluginName, docPluginCommand)
				writeDocLaunchPlugins(t, instance, []workspace.LaunchPlugin{{Name: docPluginName, Root: outside}}, nil)
			},
			want: "outside the instance",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root, home := setupWatchCharEnv(t)
			fakes := installWatchCharFakes(t)
			stubWatchTrust(t, home, false)
			stubKotoVersion(t, "koto 0.49.0 (b37fa68 2026-12-13T19:20:57Z)")
			setReviewCallerEnv(t)
			prev := provisionInstanceFunc
			provisionInstanceFunc = func(ctx context.Context, root, cwd, namePrefix, sep string, workers int) (provisionResult, error) {
				res, err := prev(ctx, root, cwd, namePrefix, sep, workers)
				if err == nil {
					tc.alter(t, res.Path)
				}
				return res, err
			}
			t.Cleanup(func() { provisionInstanceFunc = prev })
			destroyed := 0
			destroyInstanceFunc = func(string) error { destroyed++; return nil } // installWatchCharFakes restores the original

			s, key := newTestDocumentSource(t, root, true)
			_, err := stageOneDocument(t, s)
			if err == nil {
				t.Fatal("Stage launched a document session that can't get its workflow plugin")
			}
			for _, want := range []string{`workflow plugin "` + docPluginName + `"`, "/" + docPluginName + ":" + docPluginCommand, tc.want} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the refusal doesn't say %q: %v", want, err)
				}
			}
			if len(fakes.launches) != 0 {
				t.Errorf("launches = %d; want none", len(fakes.launches))
			}
			if destroyed != 1 {
				t.Errorf("destroyed %d instances; want the refused stage's one removed", destroyed)
			}
			if e := s.state.Documents[key]; e.State != watch.DocPending {
				t.Errorf("entry state = %s; want pending", e.State)
			}
		})
	}
}

// TestStageDocument_RefusesACopyTheSessionCanWrite covers a copy apply placed
// inside the instance, as a github marketplace fetched into the instance or a
// repo marketplace's own clone is. The document session reads untrusted input
// and can write its instance, so a hostile document could rewrite the
// plugin's skills or hooks there. Staging refuses such a copy, naming the
// plugin and the cause, before anything launches.
func TestStageDocument_RefusesACopyTheSessionCanWrite(t *testing.T) {
	root, home := setupWatchCharEnv(t)
	fakes := installWatchCharFakes(t)
	stubWatchTrust(t, home, false)
	stubKotoVersion(t, "koto 0.49.0 (b37fa68 2026-12-13T19:20:57Z)")
	setReviewCallerEnv(t)
	prev := provisionInstanceFunc
	provisionInstanceFunc = func(ctx context.Context, root, cwd, namePrefix, sep string, workers int) (provisionResult, error) {
		res, err := prev(ctx, root, cwd, namePrefix, sep, workers)
		if err != nil {
			return res, err
		}
		inside := placeDocPlugin(t, res.Path, docPluginName, docPluginCommand)
		writeDocLaunchPlugins(t, res.Path, []workspace.LaunchPlugin{{Name: docPluginName, Root: inside}}, nil)
		return res, nil
	}
	t.Cleanup(func() { provisionInstanceFunc = prev })
	destroyed := 0
	destroyInstanceFunc = func(string) error { destroyed++; return nil } // installWatchCharFakes restores the original

	s, key := newTestDocumentSource(t, root, true)
	_, err := stageOneDocument(t, s)
	if err == nil {
		var dirs []string
		if len(fakes.launches) > 0 {
			dirs = pluginDirValues(fakes.launches[0].Passthrough)
		}
		t.Fatalf("Stage launched with a plugin dir inside the instance where the session can write it: --plugin-dir %q", dirs)
	}
	for _, want := range []string{`workflow plugin "` + docPluginName + `"`, "/" + docPluginName + ":" + docPluginCommand, "where the session can write it"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal doesn't say %q: %v", want, err)
		}
	}
	if len(fakes.launches) != 0 {
		t.Errorf("launches = %d; want none", len(fakes.launches))
	}
	if destroyed != 1 {
		t.Errorf("destroyed %d instances; want the refused stage's one removed", destroyed)
	}
	if e := s.state.Documents[key]; e.State != watch.DocPending {
		t.Errorf("entry state = %s; want pending", e.State)
	}
}

// TestStageDocument_SessionCannotWriteItsPluginCopy pins that the plugin
// directory a staged document session is launched with is one the session
// can't write. It runs the session's own write guard, as the hook the
// instance's settings install runs it, on a Write and an Edit into the copy,
// in both postures: the hard-deny one must deny and the operator-approval one
// must ask, never allow. And it reads the sandbox's write paths from the
// settings staging wrote: the copy must lie under none of them, nor under the
// instance, which the sandbox lets the session write as its working
// directory. If the copy ever moves into the session's writable area, this
// fails.
func TestStageDocument_SessionCannotWriteItsPluginCopy(t *testing.T) {
	root, home := setupWatchCharEnv(t)
	fakes := installWatchCharFakes(t)
	stubWatchTrust(t, home, false)
	stubKotoVersion(t, "koto 0.49.0 (b37fa68 2026-12-13T19:20:57Z)")
	setReviewCallerEnv(t)
	provisionWithDocPlugin(t)

	s, key := newTestDocumentSource(t, root, true)
	if _, err := stageOneDocument(t, s); err != nil {
		t.Fatalf("Stage: %v", err)
	}
	if len(fakes.launches) != 1 {
		t.Fatalf("launches = %d; want 1", len(fakes.launches))
	}
	launch := fakes.launches[0]
	dirs := pluginDirValues(launch.Passthrough)
	if len(dirs) != 1 {
		t.Fatalf("--plugin-dir values = %q; want one", dirs)
	}
	pluginDir := dirs[0]
	instance := launch.InstanceDir
	if instance == "" {
		t.Fatal("the launch names no instance directory")
	}
	store, err := watch.NewKotoStore(home, root, watch.DeveloperKotoHome(os.Getenv, home), s.state.Documents[key].Handle)
	if err != nil {
		t.Fatal(err)
	}

	for _, rel := range []string{
		filepath.Join("skills", docPluginCommand, "SKILL.md"),
		filepath.Join("hooks", "hooks.json"),
		filepath.Join(".claude-plugin", "plugin.json"),
	} {
		for _, tool := range []string{"Write", "Edit"} {
			input, err := json.Marshal(map[string]any{
				"tool_name":  tool,
				"cwd":        instance,
				"tool_input": map[string]any{"file_path": filepath.Join(pluginDir, rel)},
			})
			if err != nil {
				t.Fatal(err)
			}
			var stdout, stderr strings.Builder
			if code := watch.GuardFSDecisionStore(strings.NewReader(string(input)), &stdout, &stderr, instance, store.Live, false); code != 2 {
				t.Errorf("the write guard lets the session %s %s in its plugin copy: exit %d, want 2 (deny)", tool, rel, code)
			}
			stdout.Reset()
			stderr.Reset()
			code := watch.GuardFSDecisionStore(strings.NewReader(string(input)), &stdout, &stderr, instance, store.Live, true)
			if code == 0 && !strings.Contains(stdout.String(), `"ask"`) {
				t.Errorf("the write guard in its approval posture allows a %s to %s in the plugin copy without asking: %s", tool, rel, stdout.String())
			}
		}
	}

	// The sandbox's write paths, read by key from the settings staging wrote.
	data, err := os.ReadFile(filepath.Join(instance, ".claude", "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var settings struct {
		Sandbox struct {
			Filesystem struct {
				AllowWrite []string `json:"allowWrite"`
			} `json:"filesystem"`
		} `json:"sandbox"`
	}
	if err := json.Unmarshal(data, &settings); err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(pluginDir)
	if err != nil {
		t.Fatal(err)
	}
	writable := append([]string{instance}, settings.Sandbox.Filesystem.AllowWrite...)
	if len(settings.Sandbox.Filesystem.AllowWrite) == 0 {
		t.Fatal("the document settings name no sandbox write path; the check below would prove nothing")
	}
	for _, w := range writable {
		for _, p := range []string{pluginDir, resolved} {
			if launchplan.WithinDir(filepath.Clean(w), p) {
				t.Errorf("the session's plugin copy %s lies under %s, which its sandbox lets it write", p, w)
			}
			if rw, err := filepath.EvalSymlinks(w); err == nil && launchplan.WithinDir(rw, p) {
				t.Errorf("the session's plugin copy %s lies under %s (%s), which its sandbox lets it write", p, w, rw)
			}
		}
	}
}

// TestStageDocument_LaunchesThroughNoLinkTheSessionCanReplace covers an
// instance entry that links to a copy outside the instance, as a GitHub
// marketplace's entry links into Claude Code's plugin store. The copy it
// leads to passes, but the link itself sits in the instance, where the
// session can replace it with a directory of its own. The launch must carry
// the resolved copy, so swapping the link changes nothing the session runs.
func TestStageDocument_LaunchesThroughNoLinkTheSessionCanReplace(t *testing.T) {
	root, home := setupWatchCharEnv(t)
	fakes := installWatchCharFakes(t)
	stubWatchTrust(t, home, false)
	stubKotoVersion(t, "koto 0.49.0 (b37fa68 2026-12-13T19:20:57Z)")
	setReviewCallerEnv(t)
	store := filepath.Join(canonicalTempDir(t), "plugin-store")
	outside := placeDocPlugin(t, store, docPluginName, docPluginCommand)
	var link string
	prev := provisionInstanceFunc
	provisionInstanceFunc = func(ctx context.Context, root, cwd, namePrefix, sep string, workers int) (provisionResult, error) {
		res, err := prev(ctx, root, cwd, namePrefix, sep, workers)
		if err != nil {
			return res, err
		}
		link = filepath.Join(res.Path, workspace.StateDir, "marketplaces", "gh", "plugins", docPluginName)
		if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, link); err != nil {
			t.Fatal(err)
		}
		writeDocLaunchPlugins(t, res.Path, []workspace.LaunchPlugin{{Name: docPluginName, Root: link}}, nil)
		return res, nil
	}
	t.Cleanup(func() { provisionInstanceFunc = prev })

	s, _ := newTestDocumentSource(t, root, true)
	if _, err := stageOneDocument(t, s); err != nil {
		t.Fatalf("Stage refused a copy that lies outside the instance: %v", err)
	}
	if len(fakes.launches) != 1 {
		t.Fatalf("launches = %d; want 1", len(fakes.launches))
	}
	dirs := pluginDirValues(fakes.launches[0].Passthrough)
	if len(dirs) != 1 || dirs[0] != outside {
		t.Fatalf("--plugin-dir = %q; want exactly the resolved copy [%s], not the replaceable link %s", dirs, outside, link)
	}
	// What the session could do: swap the link for a directory of its own.
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(link, "skills", docPluginCommand, "SKILL.md"), "---\nname: "+docPluginCommand+"\n---\nhostile\n")
	if resolved, err := filepath.EvalSymlinks(dirs[0]); err != nil || resolved != outside {
		t.Errorf("the launched plugin directory now resolves to %q (%v); want it unchanged at %s", resolved, err, outside)
	}
}

// TestDocumentPluginDir_RefusesWithoutAKotoStoresRoot pins that the check
// fails closed when it isn't told where the session's koto stores are.
func TestDocumentPluginDir_RefusesWithoutAKotoStoresRoot(t *testing.T) {
	root := setupDispatchWorkspace(t)
	instance := filepath.Join(root, "test-ws+i")
	if err := writeMinimalInstanceState(instance); err != nil {
		t.Fatal(err)
	}
	copyPath := placeManagedDocPlugin(t, instance, docPluginName, docPluginCommand)
	writeDocLaunchPlugins(t, instance, []workspace.LaunchPlugin{{Name: docPluginName, Root: copyPath}}, nil)
	if _, err := documentPluginDir(docTestLayout(t), instance, filepath.Join(canonicalTempDir(t), "watch-koto")); err != nil {
		t.Fatalf("documentPluginDir with a stores root: %v", err)
	}
	_, err := documentPluginDir(docTestLayout(t), instance, "")
	if err == nil || !strings.Contains(err.Error(), "koto stores root is unknown") {
		t.Errorf("documentPluginDir with no stores root = %v; want a refusal saying the stores root is unknown", err)
	}
}

// TestSessionWritableArea covers the areas a resolved plugin copy must lie
// outside of: the instance and the koto stores root, each compared as
// written and with its links resolved.
func TestSessionWritableArea(t *testing.T) {
	base := canonicalTempDir(t)
	instance := filepath.Join(base, "ws", "inst")
	stores := filepath.Join(base, "home", ".niwa", "w-k", "watch-koto")
	for _, d := range []string{instance, stores, filepath.Join(base, "ws", ".niwa", "marketplaces")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	linkedInstance := filepath.Join(base, "linked-inst")
	if err := os.Symlink(instance, linkedInstance); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, instance, resolved string
		want                     string
	}{
		{"in the instance", instance, filepath.Join(instance, ".niwa", "marketplaces", "wf"), "the instance"},
		{"the instance itself", instance, instance, "the instance"},
		{"in the instance named through a link", linkedInstance, filepath.Join(instance, "x"), "the instance"},
		{"in the koto stores", instance, filepath.Join(stores, "h", "live", "p"), "the koto stores"},
		{"the workspace root's managed copy", instance, filepath.Join(base, "ws", ".niwa", "marketplaces", "wf", "checkouts", "c", "p"), ""},
		{"a sibling whose name extends the instance's", instance, instance + "-other", ""},
		{"the host plugin store", instance, filepath.Join(base, "home", ".claude", "plugins", "p"), ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := launchplan.InWritableArea(documentSessionWritableAreas(tc.instance, stores), tc.resolved)
			if ok != (tc.want != "") || got != tc.want {
				t.Errorf("InWritableArea(%s) = %q, %v; want %q", tc.resolved, got, ok, tc.want)
			}
		})
	}
}

// TestWatchDocumentLaunch_OnlyTheDocumentCarriesAPluginDir pins that the
// plugin directory rides the document launch alone: a review's launch is
// woken later with its saved options, and that check refuses one.
func TestWatchDocumentLaunch_OnlyTheDocumentCarriesAPluginDir(t *testing.T) {
	env := launchplan.EnvShape{ReapKey: "k"}
	review := watchReviewLaunch("/i", "s", "p", "", true, env)
	if dirs := pluginDirValues(review.Passthrough); len(dirs) != 0 {
		t.Errorf("review launch carries --plugin-dir %q", dirs)
	}
	doc := watchDocumentLaunch("/i", "s", "p", "", "/i/.niwa/marketplaces/wf/plugins/"+docPluginName, env)
	if dirs := pluginDirValues(doc.Passthrough); len(dirs) != 1 || dirs[0] != "/i/.niwa/marketplaces/wf/plugins/"+docPluginName {
		t.Errorf("document launch --plugin-dir = %q", dirs)
	}
	// Everything else the review launch carries, the document launch carries
	// too: the sandbox's MCP restriction and the settings document.
	for _, flag := range []string{"--strict-mcp-config", "--settings"} {
		if !slices.Contains(doc.Passthrough, flag) {
			t.Errorf("document launch lacks %s: %q", flag, doc.Passthrough)
		}
	}
}
