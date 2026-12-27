package workspace

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/claudetrust"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/pluginrecord"
)

// These tests cover [claude] leave_user_config: with it on, create, apply and
// destroy write nothing to the developer's Claude Code configuration. The
// developer home is a t.TempDir throughout (see newTrustFixture).

const leaveOn = "\n[claude]\nleave_user_config = true\n"

// TestMergeWorkspaceOverlay_LeaveUserConfig is the merge-level rule: a base
// value wins whenever the base set the key, the overlay's applies when it
// didn't, and a merged config with both leave_user_config and
// trust_instances on is refused, whichever file supplied each half.
func TestMergeWorkspaceOverlay_LeaveUserConfig(t *testing.T) {
	yes, no := true, false
	tests := []struct {
		name                     string
		baseLeave, overlayLeave  *bool
		baseTrust, overlayTrust  *bool
		wantLeaves, wantConflict bool
	}{
		{name: "neither"},
		{name: "overlay on", overlayLeave: &yes, wantLeaves: true},
		{name: "base on", baseLeave: &yes, wantLeaves: true},
		{name: "base off wins over overlay on", baseLeave: &no, overlayLeave: &yes},
		{name: "base on wins over overlay off", baseLeave: &yes, overlayLeave: &no, wantLeaves: true},
		{name: "overlay on, base trust on", overlayLeave: &yes, baseTrust: &yes, wantConflict: true},
		{name: "base on, overlay trust on", baseLeave: &yes, overlayTrust: &yes, wantConflict: true},
		{name: "overlay on, base trust off", overlayLeave: &yes, baseTrust: &no, overlayTrust: &yes, wantLeaves: true},
		{name: "overlay trust on alone", overlayTrust: &yes},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ws := baseWS()
			ws.Claude.LeaveUserConfig = tt.baseLeave
			ws.Claude.TrustInstances = tt.baseTrust
			overlay := &config.WorkspaceOverlay{Claude: config.OverlayClaudeConfig{
				LeaveUserConfig: tt.overlayLeave,
				TrustInstances:  tt.overlayTrust,
			}}
			merged, err := MergeWorkspaceOverlay(ws, overlay, t.TempDir())
			if tt.wantConflict {
				var conflict *config.UserConfigConflictError
				if !errors.As(err, &conflict) {
					t.Fatalf("MergeWorkspaceOverlay = %v, want a *config.UserConfigConflictError", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("MergeWorkspaceOverlay: %v", err)
			}
			if got := merged.LeavesUserConfig(); got != tt.wantLeaves {
				t.Errorf("LeavesUserConfig() = %v, want %v", got, tt.wantLeaves)
			}
			if ws.Claude.LeaveUserConfig != tt.baseLeave {
				t.Error("the merge changed the base config")
			}
		})
	}
}

// TestBuildSettingsDoc_LeaveUserConfig checks the setting leaves
// enabledPlugins and extraKnownMarketplaces out of the document, and that
// without it the same inputs write both.
func TestBuildSettingsDoc_LeaveUserConfig(t *testing.T) {
	repoDir := filepath.Join(t.TempDir(), "tools")
	if err := os.MkdirAll(filepath.Join(repoDir, ".claude-plugin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, ".claude-plugin", "marketplace.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	in := func(leave bool) BuildSettingsConfig {
		return BuildSettingsConfig{
			Settings:        config.SettingsConfig{"permissions": config.MaybeSecret{Plain: "bypass"}},
			Plugins:         []string{"p@tools"},
			Marketplaces:    []config.MarketplaceConfig{{Source: "repo:tools/.claude-plugin/marketplace.json"}},
			RepoIndex:       map[string]string{"tools": repoDir},
			LeaveUserConfig: leave,
		}
	}

	doc, err := buildSettingsDoc(in(true))
	if err != nil {
		t.Fatalf("buildSettingsDoc: %v", err)
	}
	for _, key := range []string{"enabledPlugins", "extraKnownMarketplaces"} {
		if _, ok := doc[key]; ok {
			t.Errorf("leave_user_config on: %s = %v, want the key left out", key, doc[key])
		}
	}

	doc, err = buildSettingsDoc(in(false))
	if err != nil {
		t.Fatalf("buildSettingsDoc: %v", err)
	}
	for _, key := range []string{"enabledPlugins", "extraKnownMarketplaces"} {
		if _, ok := doc[key]; !ok {
			t.Errorf("leave_user_config off: %s missing", key)
		}
	}
}

// leaveCounters wires counting fakes into the fixture's plugin seams and
// returns the counts: prewarm calls and heal calls.
func leaveCounters(f *trustFixture) (prewarms, heals *int) {
	prewarms, heals = new(int), new(int)
	f.applier.PrewarmDeclaredPlugins = func(context.Context, string, *Reporter, bool) { *prewarms++ }
	f.applier.prunePluginRecords = func() (pluginrecord.PruneReport, error) {
		*heals++
		return pluginrecord.PruneReport{}, nil
	}
	return prewarms, heals
}

// assertNoClaudeConfig fails if the developer home holds Claude Code's user
// config file or its config directory.
func assertNoClaudeConfig(t *testing.T, home string) {
	t.Helper()
	assertNoFile(t, filepath.Join(home, ".claude.json"))
	assertNoFile(t, filepath.Join(home, ".claude"))
}

// TestLeaveUserConfig_CreateAndApplyWriteNothing runs create and apply with
// the setting on and checks neither ran the plugin prewarm or the record
// heal, nothing reached the developer's Claude Code config (niwa's own plugin
// included), and the state records the setting. A control run without the
// setting proves the fakes are wired.
func TestLeaveUserConfig_CreateAndApplyWriteNothing(t *testing.T) {
	f := newTrustFixture(t)
	prewarms, heals := leaveCounters(f)
	cfg := f.writeConfig(t, leaveOn)

	f.mustCreate(t, cfg)
	f.mustApply(t, cfg)

	if *prewarms != 0 || *heals != 0 {
		t.Errorf("prewarm ran %d times and heal %d times, want neither", *prewarms, *heals)
	}
	assertNoClaudeConfig(t, f.home)
	state, err := LoadState(f.instanceRoot)
	if err != nil {
		t.Fatal(err)
	}
	if !state.LeaveUserConfig {
		t.Error("state does not record leave_user_config")
	}
	if state.ClaudeTrust != nil || state.ClaudeTrustRepos != nil {
		t.Errorf("state records trust %+v / %+v, want none", state.ClaudeTrust, state.ClaudeTrustRepos)
	}

	// The setting off again: the next apply runs both and stops recording it.
	f.mustApply(t, f.writeConfig(t, ""))
	if *prewarms != 1 || *heals != 1 {
		t.Errorf("with the setting off, prewarm ran %d times and heal %d times, want once each", *prewarms, *heals)
	}
	state, err = LoadState(f.instanceRoot)
	if err != nil {
		t.Fatal(err)
	}
	if state.LeaveUserConfig {
		t.Error("state still records leave_user_config after an apply with it off")
	}
}

// TestLeaveUserConfig_OverlayOnly checks the setting taken from the overlay
// alone takes effect.
func TestLeaveUserConfig_OverlayOnly(t *testing.T) {
	f := newTrustFixture(t)
	f.withOverlay(t, "[claude]\nleave_user_config = true\n")
	prewarms, heals := leaveCounters(f)

	f.mustCreate(t, f.writeConfig(t, ""))

	if *prewarms != 0 || *heals != 0 {
		t.Errorf("prewarm ran %d times and heal %d times, want neither", *prewarms, *heals)
	}
	assertNoClaudeConfig(t, f.home)
	state, err := LoadState(f.instanceRoot)
	if err != nil {
		t.Fatal(err)
	}
	if !state.LeaveUserConfig {
		t.Error("state does not record leave_user_config set by the overlay")
	}
}

// TestLeaveUserConfig_OverlayConflictRefused checks a create whose overlay
// turns the setting on over a workspace config with trust_instances on is
// refused with the typed conflict, and writes no trust.
func TestLeaveUserConfig_OverlayConflictRefused(t *testing.T) {
	f := newTrustFixture(t)
	f.withOverlay(t, "[claude]\nleave_user_config = true\n")

	_, err := f.createNamed(t, f.writeConfig(t, trustOn), "posture-ws")
	var conflict *config.UserConfigConflictError
	if !errors.As(err, &conflict) {
		t.Fatalf("Create = %v, want a *config.UserConfigConflictError", err)
	}
	assertNoFile(t, f.claudeJSON)
}

// TestLeaveUserConfig_KeepsEarlierTrust applies with trust_instances on, then
// with the setting on and trust off, and checks the user config file is left
// exactly as the first run wrote it and the grants stay recorded, so a later
// run with the setting off can still settle them.
func TestLeaveUserConfig_KeepsEarlierTrust(t *testing.T) {
	f := newTrustFixture(t)
	f.mustCreate(t, f.writeConfig(t, trustOn))
	rootGrant := grantOf(t, f.instanceRoot)
	repoGrants := repoGrantsOf(t, f.instanceRoot)
	if rootGrant == nil || repoGrants[appRepo] == nil {
		t.Fatalf("create with trust on recorded %+v / %+v, want both grants", rootGrant, repoGrants)
	}
	before := snapFile(t, f.claudeJSON)

	f.mustApply(t, f.writeConfig(t, leaveOn+"trust_instances = false\n"))

	assertFileUntouched(t, f.claudeJSON, before)
	if g := grantOf(t, f.instanceRoot); g == nil || *g != *rootGrant {
		t.Errorf("root grant after the apply = %+v, want %+v carried", g, rootGrant)
	}
	if g := repoGrantsOf(t, f.instanceRoot)[appRepo]; g == nil || *g != *repoGrants[appRepo] {
		t.Errorf("repository grant after the apply = %+v, want %+v carried", g, repoGrants[appRepo])
	}
}

// TestLeaveUserConfig_DestroySkipsPruneAndWithdrawal destroys an instance
// whose state records the setting and a carried trust grant, and checks the
// plugin registry and the user config are left as they were.
func TestLeaveUserConfig_DestroySkipsPruneAndWithdrawal(t *testing.T) {
	f := newTrustFixture(t)
	f.mustCreate(t, f.writeConfig(t, trustOn))
	f.mustApply(t, f.writeConfig(t, leaveOn+"trust_instances = false\n"))
	before := snapFile(t, f.claudeJSON)

	base := registryBaseDir(t)
	seedRegistry(t, base, f.instanceRoot, filepath.Join(f.instanceRoot, "default", "app"))
	registryBefore := snapFile(t, registryPath(base))

	if err := DestroyInstance(f.workspaceRoot, f.instanceRoot, WithPluginRecordBaseDir(base)); err != nil {
		t.Fatalf("DestroyInstance: %v", err)
	}
	if _, err := os.Stat(f.instanceRoot); !os.IsNotExist(err) {
		t.Errorf("instance directory still there (err %v)", err)
	}
	assertFileUntouched(t, registryPath(base), registryBefore)
	assertFileUntouched(t, f.claudeJSON, before)
}

// TestLeaveUserConfig_DestroyWorkspaceSkipsPrune checks the whole-workspace
// destroy leaves the plugin registry alone for an instance whose state
// records the setting.
func TestLeaveUserConfig_DestroyWorkspaceSkipsPrune(t *testing.T) {
	root := destroySetupWorkspace(t)
	inst := destroySetupInstance(t, root, "kept-records")
	state, err := LoadState(inst)
	if err != nil {
		t.Fatal(err)
	}
	state.LeaveUserConfig = true
	if err := SaveState(inst, state); err != nil {
		t.Fatal(err)
	}
	base := registryBaseDir(t)
	seedRegistry(t, base, inst)
	before := snapFile(t, registryPath(base))

	if err := DestroyWorkspace(root, DestroyWorkspaceOpts{PluginRecordBaseDir: base}); err != nil {
		t.Fatalf("DestroyWorkspace: %v", err)
	}
	assertFileUntouched(t, registryPath(base), before)
}

// TestLeaveUserConfig_DestroyUnreadableStateReadsWorkspaceConfig destroys an
// instance whose state can't be read. The workspace config then says whether
// the setting is on: with it on, the plugin registry is left as it was and
// one warning says the records can be removed by hand; with it off, the
// instance's records are pruned as before.
func TestLeaveUserConfig_DestroyUnreadableStateReadsWorkspaceConfig(t *testing.T) {
	for _, tc := range []struct {
		name       string
		extra      string
		wantPruned bool
	}{
		{name: "workspace config sets it", extra: leaveOn, wantPruned: false},
		{name: "workspace config doesn't", extra: "", wantPruned: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := destroySetupWorkspace(t)
			cfg := "[workspace]\nname = \"test-ws\"\n" + tc.extra
			if err := os.WriteFile(filepath.Join(root, config.ConfigDir, config.ConfigFile), []byte(cfg), 0o644); err != nil {
				t.Fatal(err)
			}
			if got := WorkspaceConfigLeavesUserConfig(root); got == tc.wantPruned {
				t.Fatalf("WorkspaceConfigLeavesUserConfig = %v for the fixture config", got)
			}
			inst := destroySetupInstance(t, root, "unreadable")
			if err := os.WriteFile(statePath(inst), []byte("{"), 0o644); err != nil {
				t.Fatal(err)
			}
			base := registryBaseDir(t)
			seedRegistry(t, base, inst)
			before := snapFile(t, registryPath(base))

			var out bytes.Buffer
			err := DestroyInstance(root, inst, WithPluginRecordBaseDir(base), WithDestroyReporter(NewReporterWithTTY(&out, false)))
			if err != nil {
				t.Fatalf("DestroyInstance: %v", err)
			}
			if _, err := os.Stat(inst); !os.IsNotExist(err) {
				t.Errorf("instance directory still there (err %v)", err)
			}
			const handNote = "remove any that point into it from installed_plugins.json by hand"
			if tc.wantPruned {
				if after := snapFile(t, registryPath(base)); bytes.Equal(before.data, after.data) {
					t.Errorf("the instance's plugin records weren't pruned")
				}
				if strings.Contains(out.String(), handNote) {
					t.Errorf("output says the records were left:\n%s", out.String())
				}
				return
			}
			assertFileUntouched(t, registryPath(base), before)
			if n := strings.Count(out.String(), handNote); n != 1 {
				t.Errorf("output names the hand removal %d times, want once:\n%s", n, out.String())
			}
		})
	}
}

// TestResolveClaudeTrust_LeaveUserConfig checks a state recording the setting
// resolves to nothing to withdraw, whatever grants it records.
func TestResolveClaudeTrust_LeaveUserConfig(t *testing.T) {
	root := destroySetupWorkspace(t)
	inst := destroySetupInstance(t, root, "leave")
	state, err := LoadState(inst)
	if err != nil {
		t.Fatal(err)
	}
	state.LeaveUserConfig = true
	state.ClaudeTrust = wantGrant(filepath.Join(t.TempDir(), ".claude.json"), inst, claudetrust.ModeCreated)
	if err := SaveState(inst, state); err != nil {
		t.Fatal(err)
	}
	tw := resolveClaudeTrust(inst)
	if !tw.leave || tw.root != nil || len(tw.repos) != 0 {
		t.Errorf("resolveClaudeTrust = %+v, want leave set and nothing to withdraw", tw)
	}
}
