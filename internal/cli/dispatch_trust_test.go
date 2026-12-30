package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/tsukumogami/niwa/internal/authcheck"
	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/claudetrust"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// setRootTrust has Claude Code's user configuration say trust about every
// workspace root.
func setRootTrust(t *testing.T, trust rootTrust) {
	t.Helper()
	prev := workspaceRootTrust
	workspaceRootTrust = func(string) rootTrust { return trust }
	t.Cleanup(func() { workspaceRootTrust = prev })
}

// writeClaudeTable gives the workspace at root a [claude] table with body.
func writeClaudeTable(t *testing.T, root, body string) {
	t.Helper()
	text := "[workspace]\nname = \"test-ws\"\n\n[claude]\n" + body + "\n"
	if err := os.WriteFile(filepath.Join(root, config.ConfigDir, config.ConfigFile), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestDispatch_WorkspaceTrust checks which dispatches the trust check refuses
// before anything is provisioned, and that every other goes on.
func TestDispatch_WorkspaceTrust(t *testing.T) {
	const byConfig = "trust_instances = true"
	for _, tc := range []struct {
		name    string
		trust   rootTrust
		claude  string
		overlay string
		refused bool
		// offersKey: the refusal offers trust_instances too.
		offersKey bool
		note      bool
	}{
		{name: "untrusted", trust: rootUntrusted, refused: true, offersKey: true},
		{name: "untrusted, the setting off", trust: rootUntrusted, claude: "trust_instances = false", refused: true, offersKey: true},
		{name: "untrusted, niwa kept out of the user config", trust: rootUntrusted, claude: "leave_user_config = true", refused: true},
		{name: "untrusted, the setting on", trust: rootUntrusted, claude: byConfig},
		{name: "untrusted, the setting on in the overlay", trust: rootUntrusted, overlay: "[claude]\n" + byConfig + "\n"},
		{name: "untrusted, the workspace refuses the overlay's", trust: rootUntrusted, claude: "trust_instances = false", overlay: "[claude]\n" + byConfig + "\n", refused: true, offersKey: true},
		{name: "untrusted, the setting off in the overlay", trust: rootUntrusted, overlay: "[claude]\ntrust_instances = false\n", refused: true, offersKey: true},
		{name: "untrusted, the overlay keeps niwa out of the user config", trust: rootUntrusted, overlay: "[claude]\nleave_user_config = true\n", refused: true},
		{name: "trusted", trust: rootTrusted},
		{name: "in a linked worktree", trust: rootTrustElsewhere},
		{name: "no configuration yet", trust: rootTrustNoConfig},
		{name: "unreadable", trust: rootTrustUnknown, note: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			t.Setenv("NIWA_DISPATCH_HARNESS", "")
			root := setupDispatchWorkspace(t)
			chdir(t, root)
			f := installDispatchFakes(t, root)
			dispatchDetach = true
			setHostConfig(t, "")
			if tc.overlay != "" {
				registerSource(t, "test-ws", "")
				plantConventionOverlay(t, "test-ws", tc.overlay)
			}
			writeClaudeTable(t, root, tc.claude)
			setRootTrust(t, tc.trust)

			_, stderr, err := runDispatchCmd(t, "do a thing")
			if got := strings.Contains(stderr, "couldn't read Claude Code's user configuration"); got != tc.note {
				t.Errorf("unreadable note printed = %v, want %v; stderr:\n%s", got, tc.note, stderr)
			}
			if !tc.refused {
				if err != nil || f.launchCalled != 1 {
					t.Fatalf("err %v, launched %d times; want the dispatch to go on", err, f.launchCalled)
				}
				return
			}
			var dr *dispatchRefusal
			if !errors.As(err, &dr) || dr.reason != clidoc.ReasonWorkspaceUntrusted {
				t.Fatalf("err = %v, want a %s refusal", err, clidoc.ReasonWorkspaceUntrusted)
			}
			if !strings.Contains(err.Error(), "Claude Code doesn't trust "+root+",") {
				t.Errorf("the refusal doesn't name the root: %v", err)
			}
			if !strings.Contains(err.Error(), "cd "+root+" && claude") {
				t.Errorf("the refusal doesn't give the command for the root: %v", err)
			}
			if got := strings.Contains(err.Error(), "trust_instances = true"); got != tc.offersKey {
				t.Errorf("offers trust_instances = %v, want %v: %v", got, tc.offersKey, err)
			}
			if f.provisionCalled != 0 || f.launchCalled != 0 {
				t.Errorf("provisioned %d and launched %d, want nothing created", f.provisionCalled, f.launchCalled)
			}
		})
	}
}

// TestDispatch_WorkspaceTrustIsClaudeCodes checks a Codex dispatch doesn't ask
// Claude Code's configuration.
func TestDispatch_WorkspaceTrustIsClaudeCodes(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := setupDispatchWorkspace(t)
	chdir(t, root)
	f := installDispatchFakes(t, root)
	dispatchDetach = true
	dispatchHarness = "codex"
	setRootTrust(t, rootUntrusted)
	if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil || f.launchCalled != 1 {
		t.Fatalf("err %v, launched %d times; stderr:\n%s", err, f.launchCalled, stderr)
	}
}

// TestDispatch_LaunchRefusedForTrustNamesTheRoot checks a launch Claude Code
// refuses for trust says to trust the workspace root, unless the root already
// is, and that another failure is left as it was.
func TestDispatch_LaunchRefusedForTrustNamesTheRoot(t *testing.T) {
	untrusted := childoutput.Said(errors.New("exit status 1"), "Workspace not trusted. Run claude in /ws/test-ws+x first")
	for _, tc := range []struct {
		name   string
		err    error
		trust  rootTrust
		claude string
		want   bool
	}{
		{name: "refused for trust", err: untrusted, trust: rootTrustNoConfig, want: true},
		{name: "the setting on didn't help", err: untrusted, trust: rootUntrusted, claude: "trust_instances = true", want: true},
		{name: "the configuration is unreadable", err: untrusted, trust: rootTrustUnknown, want: true},
		{name: "the root is trusted", err: untrusted, trust: rootTrusted},
		{name: "another failure", err: errors.New("boom"), trust: rootTrustNoConfig},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			t.Setenv("NIWA_DISPATCH_HARNESS", "")
			root := setupDispatchWorkspace(t)
			chdir(t, root)
			f := installDispatchFakes(t, root)
			dispatchDetach = true
			writeClaudeTable(t, root, tc.claude)
			setRootTrust(t, tc.trust)
			dispatchLaunch = func(context.Context, launchRequest) error { return tc.err }

			_, _, err := runDispatchCmd(t, "do a thing")
			if !errors.Is(err, tc.err) {
				t.Fatalf("err = %v, want it to wrap the launch's", err)
			}
			if got := strings.Contains(err.Error(), "what needs trust is the workspace root, "+root); got != tc.want {
				t.Errorf("names the root = %v, want %v: %v", got, tc.want, err)
			}
			if f.destroyCalled != 1 {
				t.Errorf("destroyed %d instances, want the rollback's one", f.destroyCalled)
			}
		})
	}
}

// TestDispatch_TrustRefusalComesBeforeThePrompt checks a refused dispatch never
// asks a person for a prompt.
func TestDispatch_TrustRefusalComesBeforeThePrompt(t *testing.T) {
	_, f := newDispatchGoldenFixture(t, false)
	dispatchInteractive = func() bool { return true }
	dispatchPromptCapture = func() (string, error) {
		t.Error("the prompt was captured before the refusal")
		return "do a thing", nil
	}
	setRootTrust(t, rootUntrusted)
	stdout, _, _, err := runDispatchCommandLine(t, []string{"--detach", "--json"})
	if err == nil || !strings.Contains(stdout, `"workspace-untrusted"`) {
		t.Errorf("err %v, stdout:\n%s\nwant the workspace-untrusted refusal", err, stdout)
	}
	if f.provisionCalled != 0 {
		t.Errorf("provisioned %d instances", f.provisionCalled)
	}
}

// TestDispatch_TrustCheckRefreshesTheOverlay checks a setting pushed to the
// overlay counts though the local copy is older, and that a refresh that fails
// is no reason to refuse.
func TestDispatch_TrustCheckRefreshesTheOverlay(t *testing.T) {
	for _, tc := range []struct {
		name string
		// change is what happens to the overlay's remote after the local copy
		// was made.
		change func(t *testing.T, remote, work string)
	}{
		{"the setting was pushed", func(t *testing.T, _, work string) {
			if err := os.WriteFile(filepath.Join(work, "workspace-overlay.toml"), []byte("[claude]\ntrust_instances = true\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			gitRunInCLI(t, work, "commit", "-am", "trust")
			gitRunInCLI(t, work, "push", "origin", "main")
		}},
		{"the remote is gone", func(t *testing.T, remote, _ string) {
			if err := os.Rename(remote, remote+"-gone"); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, f := newDispatchGoldenFixture(t, false)
			dir := t.TempDir()
			remote, work := filepath.Join(dir, "overlay.git"), filepath.Join(dir, "work")
			gitRunInCLI(t, dir, "init", "--bare", "--initial-branch=main", remote)
			gitRunInCLI(t, dir, "clone", remote, work)
			gitRunInCLI(t, work, "config", "user.email", "test@test.com")
			gitRunInCLI(t, work, "config", "user.name", "Test")
			if err := os.WriteFile(filepath.Join(work, "workspace-overlay.toml"), []byte("[claude]\ntrust_instances = false\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			gitRunInCLI(t, work, "add", "workspace-overlay.toml")
			gitRunInCLI(t, work, "commit", "-m", "init")
			gitRunInCLI(t, work, "push", "origin", "main")
			if err := workspace.SaveState(root, &workspace.InstanceState{OverlayURL: "file://" + remote}); err != nil {
				t.Fatal(err)
			}
			if err := workspace.SyncOverlay(context.Background(), root, "", nil, nil); err != nil {
				t.Fatal(err)
			}
			setRootTrust(t, rootUntrusted)

			_, stderr, _, err := runDispatchCommandLine(t, []string{"--detach", "do a thing"})
			if !errors.As(err, new(*dispatchRefusal)) || f.provisionCalled != 0 {
				t.Fatalf("before the change: err %v, provisioned %d; want a refusal\n%s", err, f.provisionCalled, stderr)
			}
			tc.change(t, remote, work)
			if _, stderr, _, err = runDispatchCommandLine(t, []string{"--detach", "do a thing"}); err != nil || f.launchCalled != 1 {
				t.Fatalf("after the change: err %v, launched %d times; want the dispatch to go on\n%s", err, f.launchCalled, stderr)
			}
		})
	}
}

// TestDispatch_SignalDuringTheTrustRefresh checks a signal ends the dispatch
// there, as interrupted and with nothing created.
func TestDispatch_SignalDuringTheTrustRefresh(t *testing.T) {
	_, f := newDispatchGoldenFixture(t, false)
	setRootTrust(t, rootUntrusted)
	prev := refreshTrustLayers
	t.Cleanup(func() { refreshTrustLayers = prev })
	refreshTrustLayers = func(ctx context.Context, _ io.Writer, _ string, _ *config.ParseResult, _ *config.GlobalConfig) (authcheck.PolicyLayers, error) {
		signalSelf(t, syscall.SIGTERM)
		waitDone(t, ctx)
		return authcheck.PolicyLayers{}, ctx.Err()
	}
	_, _, _, err := runDispatchCommandLine(t, []string{"--detach", "do a thing"})
	if !errors.As(err, new(*dispatchInterruptedError)) || !strings.Contains(err.Error(), "while refreshing the workspace's configuration; no instance was created") {
		t.Errorf("err = %v, want the interrupted dispatch's", err)
	}
	if f.provisionCalled != 0 {
		t.Errorf("provisioned %d instances", f.provisionCalled)
	}
}

// TestWorkspaceRootTrust_InsideAGitRepository checks a root in a linked
// worktree isn't called untrusted, since trust on the clone it belongs to may
// count, and that one in an ordinary clone is.
func TestWorkspaceRootTrust_InsideAGitRepository(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(`{"projects":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	clone, linked := filepath.Join(dir, "clone"), filepath.Join(dir, "linked")
	gitRunInCLI(t, dir, "init", clone)
	gitRunInCLI(t, clone, "-c", "user.email=test@test.com", "-c", "user.name=Test", "commit", "--allow-empty", "-m", "init")
	gitRunInCLI(t, clone, "worktree", "add", linked)
	for top, want := range map[string]rootTrust{clone: rootUntrusted, linked: rootTrustElsewhere} {
		root := filepath.Join(top, "ws")
		if err := os.Mkdir(root, 0o755); err != nil {
			t.Fatal(err)
		}
		if got := workspaceRootTrust(root); got != want {
			t.Errorf("trust of %s = %d, want %d", root, got, want)
		}
	}
}

// TestWorkspaceRootTrust reads each answer from a user configuration.
func TestWorkspaceRootTrust(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	key, err := claudetrust.Key(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, body string
		want       rootTrust
	}{
		{"none", "", rootTrustNoConfig},
		{"another directory trusted", `{"projects":{"/elsewhere":{"hasTrustDialogAccepted":true}}}`, rootUntrusted},
		{"the parent trusted", `{"projects":{"` + filepath.Dir(key) + `":{"hasTrustDialogAccepted":true}}}`, rootTrusted},
		{"not JSON", "{", rootTrustUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.body != "" {
				if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(tc.body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if got := workspaceRootTrust(root); got != tc.want {
				t.Errorf("got %d, want %d", got, tc.want)
			}
		})
	}
}

// TestWorkspaceRootTrust_AnotherLetterCase checks a trusted root is found when
// its path was typed in another letter case, which the shell keeps: Claude Code
// records the case the file system stores.
func TestWorkspaceRootTrust_AnotherLetterCase(t *testing.T) {
	home, parent := t.TempDir(), workspace.CanonicalPath(t.TempDir())
	t.Setenv("HOME", home)
	root, typed := filepath.Join(parent, "Dev", "ws"), filepath.Join(parent, "dEV", "WS")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(typed); err != nil {
		t.Skip("paths that differ in letter case are different paths here")
	}
	body := `{"projects":{"` + root + `":{"hasTrustDialogAccepted":true}}}`
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := workspaceRootTrust(typed); got != rootTrusted {
		t.Errorf("trust of %s = %d, want %d", typed, got, rootTrusted)
	}
}

// TestInitTrustNote checks init says a dispatch won't start only where one
// wouldn't.
func TestInitTrustNote(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		trust      rootTrust
		want       bool
	}{
		{"untrusted", "", rootUntrusted, true},
		{"no configuration yet", "", rootTrustNoConfig, true},
		{"unreadable", "", rootTrustUnknown, false},
		{"in a linked worktree", "", rootTrustElsewhere, false},
		{"trusted", "", rootTrusted, false},
		{"the setting on", "[claude]\ntrust_instances = true\n", rootUntrusted, false},
		{"Codex by default", "default_agent = \"codex\"\n", rootUntrusted, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := setupDispatchWorkspace(t)
			t.Setenv("NIWA_DISPATCH_HARNESS", "")
			setHostConfig(t, "")
			setRootTrust(t, tc.trust)
			text := "[workspace]\nname = \"test-ws\"\n" + tc.body
			if err := os.WriteFile(filepath.Join(root, config.ConfigDir, config.ConfigFile), []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
			note := initTrustNote(root)
			if got := strings.Contains(note, "cd "+root+" && claude"); got != tc.want || (note != "") != tc.want {
				t.Errorf("note = %q, want one: %v", note, tc.want)
			}
		})
	}
}

// clonesWarning starts the line a dispatch prints about untrusted clones.
const clonesWarning = "niwa dispatch: warning: Claude Code doesn't trust "

// provisionClones has the dispatch's instance hold the clones public/app and
// public/lib, and one repository that wasn't cloned. Once it is there, userConfig
// gives the text of Claude Code's user configuration, "" for no file; clone
// is a clone's key in it.
func provisionClones(t *testing.T, home string, userConfig func(clone func(rel string) string) string) {
	t.Helper()
	// installDispatchFakes points it at a directory of its own.
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	provision := provisionInstanceFunc
	provisionInstanceFunc = func(ctx context.Context, root, cwd, namePrefix, sep string, parallel int) (provisionResult, error) {
		res, err := provision(ctx, root, cwd, namePrefix, sep, parallel)
		if err != nil {
			return res, err
		}
		state, err := workspace.LoadState(res.Path)
		if err != nil {
			return res, err
		}
		state.Repos = map[string]workspace.RepoState{"lib": {Cloned: true}, "app": {Cloned: true}, "later": {}}
		if err := workspace.SaveState(res.Path, state); err != nil {
			return res, err
		}
		for name := range state.Repos {
			if err := os.MkdirAll(filepath.Join(res.Path, "public", name), 0o755); err != nil {
				return res, err
			}
		}
		// What an apply writes under leave_user_config, which such a launch
		// needs; no other launch reads it.
		writeDeclaredTestList(t, res.Path, nil, nil)
		body := userConfig(func(rel string) string {
			key, err := claudetrust.Key(filepath.Join(res.Path, rel))
			if err != nil {
				t.Fatal(err)
			}
			return key
		})
		if body == "" {
			return res, nil
		}
		return res, os.WriteFile(filepath.Join(home, ".claude.json"), []byte(body), 0o600)
	}
}

// trustedDirs is a user configuration that trusts dirs.
func trustedDirs(dirs ...string) string {
	entries := make([]string, len(dirs))
	for i, d := range dirs {
		entries[i] = `"` + d + `":{"hasTrustDialogAccepted":true}`
	}
	return `{"projects":{` + strings.Join(entries, ",") + `}}`
}

// TestDispatch_UntrustedClones checks which dispatches warn about clones Claude
// Code doesn't trust, which clones the one warning names, and what it offers.
func TestDispatch_UntrustedClones(t *testing.T) {
	type cloneKey = func(string) string
	none := func(cloneKey) string { return trustedDirs() }
	const byConfig = "trust_instances = true"
	for _, tc := range []struct {
		name       string
		userConfig func(clone cloneKey) string
		claude     string
		overlay    string
		harness    string
		profile    string
		// warns names the clones as the warning does, "" for no warning.
		warns string
		// byHand: the warning says to trust each clone by hand and leaves the
		// setting out.
		byHand bool
	}{
		{name: "none trusted", userConfig: none, warns: "public/app, public/lib"},
		{name: "one untrusted", userConfig: func(clone cloneKey) string { return trustedDirs(clone("public/app")) }, warns: "public/lib"},
		{name: "only the instance trusted", userConfig: func(clone cloneKey) string { return trustedDirs(clone(".")) }, warns: "public/app, public/lib"},
		{name: "all trusted", userConfig: func(clone cloneKey) string { return trustedDirs(clone("public/app"), clone("public/lib")) }},
		{name: "Claude off for one", userConfig: none, claude: "[repos.lib.claude]\nenabled = false", warns: "public/app"},
		{name: "Claude off for one in the overlay", userConfig: none, overlay: "[repos.lib.claude]\nenabled = false\n", warns: "public/app"},
		{name: "Claude off for all", userConfig: none, claude: "enabled = false"},
		{name: "the setting on", userConfig: none, claude: byConfig},
		{name: "the setting on in the overlay", userConfig: none, overlay: "[claude]\n" + byConfig + "\n"},
		{name: "the setting off", userConfig: none, claude: "trust_instances = false"},
		{name: "the setting off in the overlay", userConfig: none, overlay: "[claude]\ntrust_instances = false\n"},
		{name: "the setting off, niwa kept out of the user config", userConfig: none, claude: "leave_user_config = true\ntrust_instances = false"},
		{name: "niwa kept out of the user config", userConfig: none, claude: "leave_user_config = true", warns: "public/app, public/lib", byHand: true},
		{name: "the overlay keeps niwa out of the user config", userConfig: none, overlay: "[claude]\nleave_user_config = true\n", warns: "public/app, public/lib", byHand: true},
		{name: "no user configuration", userConfig: func(cloneKey) string { return "" }},
		{name: "unreadable user configuration", userConfig: func(cloneKey) string { return "{" }},
		{name: "a Codex worker", userConfig: none, harness: "codex"},
		{name: "a worker without EnterWorktree", userConfig: none, claude: coordinatorProfileDecl, profile: "coordinator"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("NIWA_DISPATCH_HARNESS", "")
			root := setupDispatchWorkspace(t)
			chdir(t, root)
			f := installDispatchFakes(t, root)
			dispatchDetach, dispatchHarness, dispatchProfile = true, tc.harness, tc.profile
			setHostConfig(t, "")
			if tc.overlay != "" {
				registerSource(t, "test-ws", "")
				plantConventionOverlay(t, "test-ws", tc.overlay)
			}
			writeClaudeTable(t, root, tc.claude)
			setRootTrust(t, rootTrusted)
			provisionClones(t, home, tc.userConfig)

			_, stderr, err := runDispatchCmd(t, "do a thing")
			if err != nil || f.launchCalled != 1 {
				t.Fatalf("err %v, launched %d times; want the dispatch to go on; stderr:\n%s", err, f.launchCalled, stderr)
			}
			var got []string
			for _, line := range strings.Split(stderr, "\n") {
				if strings.HasPrefix(line, clonesWarning) {
					got = append(got, line)
				}
			}
			if tc.warns == "" {
				if len(got) != 0 {
					t.Errorf("warned, want nothing said: %q", got)
				}
				return
			}
			if len(got) != 1 {
				t.Fatalf("%d warnings about the clones trust_instances would trust, want 1; stderr:\n%s", len(got), stderr)
			}
			if !strings.Contains(got[0], ": "+tc.warns+". ") {
				t.Errorf("the warning doesn't name exactly %s: %s", tc.warns, got[0])
			}
			if !strings.Contains(got[0], "EnterWorktree") || !strings.Contains(got[0], "may wait until a person opens the session") {
				t.Errorf("the warning doesn't say what can happen: %s", got[0])
			}
			if named := strings.Contains(got[0], "trust_instances"); named == tc.byHand {
				t.Errorf("names trust_instances = %v, want %v: %s", named, !tc.byHand, got[0])
			}
			if byHand := strings.Contains(got[0], "a person has to trust each clone"); byHand != tc.byHand {
				t.Errorf("says to trust by hand = %v, want %v: %s", byHand, tc.byHand, got[0])
			}
		})
	}
}

// TestDispatch_UntrustedClonesUnderJSON checks the warning stays off standard
// output, where a program reads one document.
func TestDispatch_UntrustedClonesUnderJSON(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := setupDispatchWorkspace(t)
	chdir(t, root)
	installDispatchFakes(t, root)
	dispatchDetach, dispatchJSON = true, true
	setRootTrust(t, rootTrusted)
	provisionClones(t, home, func(func(string) string) string { return trustedDirs() })

	stdout, stderr, err := runDispatchCmd(t, "do a thing")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(stderr, clonesWarning); n != 1 {
		t.Errorf("%d warnings on standard error, want 1:\n%s", n, stderr)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Errorf("standard output isn't one JSON document: %v\n%s", err, stdout)
	}
}

// TestDispatch_FailedLaunchNamesNoClones checks a launch that fails, whose
// instance is removed, says nothing about the clones that were in it.
func TestDispatch_FailedLaunchNamesNoClones(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := setupDispatchWorkspace(t)
	chdir(t, root)
	installDispatchFakes(t, root)
	dispatchDetach = true
	setRootTrust(t, rootTrusted)
	provisionClones(t, home, func(func(string) string) string { return trustedDirs() })
	dispatchLaunch = func(context.Context, launchRequest) error { return errors.New("no") }

	_, stderr, err := runDispatchCmd(t, "do a thing")
	if err == nil || strings.Contains(stderr, clonesWarning) {
		t.Errorf("err = %v, want a failure and no warning about clones; stderr:\n%s", err, stderr)
	}
}
