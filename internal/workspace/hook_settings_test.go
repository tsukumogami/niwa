package workspace

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/secret"
	"github.com/tsukumogami/niwa/internal/secret/reveal"
)

// The settings a removal command's env list names, each with a made-up value that
// is easy to search for.
const (
	settingText  = "fake-setting-text-61d0"
	settingOther = "fake-setting-other-7ab3"
	settingVault = "fake-setting-vault-90cc"
	settingMine  = "fake-setting-mine-2e4f"
)

const settingVaultDecl = `
[vault.providers.team]
kind = "hookproject"
project = "team"
`

const settingMyVaultDecl = `
[global.vault.provider]
kind = "hookproject"
project = "mine"
`

// settingsVault answers for the workspace's vault and the personal one.
func settingsVault() projectVault {
	return projectVault{
		"team": {values: map[string]string{"bucket": settingVault, "blank": " "}, errs: map[string]error{"refused": refusedAccess()}},
		"mine": {values: map[string]string{"bucket": settingMine}, errs: map[string]error{"refused": refusedAccess()}},
	}
}

// settingsRequest asks what a session gets for BUCKET and KIND in a workspace
// with team as its config.
func settingsRequest(t *testing.T, v projectVault, team string) HookSecretsRequest {
	t.Helper()
	req := optionalRequest(t, v, team)
	req.Names, req.Optional, req.Settings = nil, nil, []string{"KIND", "BUCKET"}
	return req
}

// givenSettings is what h's settings hold, as a command would get them.
func givenSettings(h *HookSecrets) map[string]string {
	return secretEnvMap(h.Settings, []string{"KIND", "BUCKET"})
}

// A setting counts when, and as, a session gets it: each layer, table and promote
// list has the say it has when apply writes a session's settings.
func TestHookSettingsAreWhatASessionGets(t *testing.T) {
	const promoted = "[claude.env]\npromote = [\"BUCKET\"]\n"
	for _, c := range []struct {
		name, team, personal, overlay string
		machine                       *config.HostEnvLayer
		files                         map[string]string
		want                          map[string]string
	}{
		{name: "nobody gives any"},
		{name: "plain in the session's table",
			team: "[claude.env.vars]\nKIND = \"" + settingText + "\"\n",
			want: map[string]string{"KIND": settingText}},
		{name: "in the repositories' table without a promote",
			team: "[env.vars]\nBUCKET = \"" + settingText + "\"\n"},
		{name: "in the repositories' table with a promote",
			team: "[env.vars]\nBUCKET = \"" + settingText + "\"\n" + promoted,
			want: map[string]string{"BUCKET": settingText}},
		{name: "in an env file with a promote",
			team:  "[env]\nfiles = [\"store.env\"]\n" + promoted,
			files: map[string]string{"store.env": "BUCKET=" + settingText + "\n"},
			want:  map[string]string{"BUCKET": settingText}},
		{name: "in an env file without a promote",
			team:  "[env]\nfiles = [\"store.env\"]\n",
			files: map[string]string{"store.env": "BUCKET=" + settingText + "\n"}},
		{name: "in the session's secrets table alone",
			team: settingVaultDecl + "[claude.env.secrets]\nBUCKET = \"vault://team/bucket\"\n"},
		{name: "in the instance's table",
			team: "[claude.env.vars]\nKIND = \"" + settingOther + "\"\n[instance.claude.env.vars]\nKIND = \"" + settingText + "\"\n",
			want: map[string]string{"KIND": settingText}},
		{name: "a blank value",
			team: "[claude.env.vars]\nKIND = \" \"\nBUCKET = \"\"\n"},
		{name: "a reference in the session's table",
			team: settingVaultDecl + "[claude.env.vars]\nBUCKET = \"vault://team/bucket\"\n",
			want: map[string]string{"BUCKET": settingVault}},
		{name: "a reference that is promoted",
			team: settingVaultDecl + "[env.secrets]\nBUCKET = \"vault://team/bucket\"\n" + promoted,
			want: map[string]string{"BUCKET": settingVault}},
		{name: "a reference without a promote",
			team: settingVaultDecl + "[env.secrets]\nBUCKET = \"vault://team/refused\"\n"},
		{name: "only the personal config gives them",
			personal: settingMyVaultDecl + "[global.claude.env.vars]\nKIND = \"" + settingText + "\"\nBUCKET = \"vault://bucket\"\n",
			want:     map[string]string{"KIND": settingText, "BUCKET": settingMine}},
		{name: "the personal config wins",
			team:     settingVaultDecl + "[claude.env.vars]\nKIND = \"" + settingOther + "\"\nBUCKET = \"vault://team/refused\"\n",
			personal: settingMyVaultDecl + "[global.claude.env.vars]\nKIND = \"" + settingText + "\"\nBUCKET = \"vault://bucket\"\n",
			want:     map[string]string{"KIND": settingText, "BUCKET": settingMine}},
		{name: "the personal config promotes the workspace's",
			team:     "[env.vars]\nBUCKET = \"" + settingText + "\"\n",
			personal: "[global.claude.env]\npromote = [\"BUCKET\"]\n",
			want:     map[string]string{"BUCKET": settingText}},
		{name: "the personal config's block for this workspace",
			personal: "[global.claude.env.vars]\nKIND = \"" + settingOther + "\"\n[workspaces.hooks.claude.env.vars]\nKIND = \"" + settingText + "\"\n",
			want:     map[string]string{"KIND": settingText}},
		{name: "the personal config's block for another workspace",
			personal: "[workspaces.others.claude.env.vars]\nKIND = \"" + settingOther + "\"\n"},
		{name: "the overlay gives a promoted name",
			team: promoted, overlay: "[env.vars]\nBUCKET = \"" + settingText + "\"\n",
			want: map[string]string{"BUCKET": settingText}},
		{name: "the overlay below the workspace",
			team: "[env.vars]\nBUCKET = \"" + settingText + "\"\n" + promoted, overlay: "[env.vars]\nBUCKET = \"" + settingOther + "\"\n",
			want: map[string]string{"BUCKET": settingText}},
		{name: "this machine clears one",
			team:    "[claude.env.vars]\nKIND = \"" + settingText + "\"\nBUCKET = \"" + settingText + "\"\n",
			machine: &config.HostEnvLayer{Claude: config.HostEnvTable{Unset: []string{"KIND"}}},
			want:    map[string]string{"BUCKET": settingText}},
		{name: "this machine clears a promoted one",
			team:    "[env.vars]\nBUCKET = \"" + settingText + "\"\n" + promoted,
			machine: &config.HostEnvLayer{Env: config.HostEnvTable{Unset: []string{"BUCKET"}}}},
		{name: "this machine clears a promoted one for its sessions",
			team:    settingVaultDecl + "[env.secrets]\nBUCKET = \"vault://team/refused\"\n" + promoted,
			machine: &config.HostEnvLayer{Claude: config.HostEnvTable{Unset: []string{"BUCKET"}}}},
		{name: "this machine clears a reference nobody could resolve",
			team:    settingVaultDecl + "[claude.env.vars]\nBUCKET = \"vault://team/refused\"\n",
			machine: &config.HostEnvLayer{Claude: config.HostEnvTable{Unset: []string{"BUCKET"}}}},
		{name: "this machine sets one",
			team:    "[claude.env.vars]\nKIND = \"" + settingOther + "\"\n",
			machine: &config.HostEnvLayer{Claude: config.HostEnvTable{Vars: map[string]string{"KIND": settingText}}},
			want:    map[string]string{"KIND": settingText}},
	} {
		t.Run(c.name, func(t *testing.T) {
			req := settingsRequest(t, settingsVault(), c.team)
			req.MachineEnv = c.machine
			if c.personal != "" {
				req.GlobalConfigDir = writePersonalConfig(t, c.personal)
			}
			if c.overlay != "" {
				useOverlay(t, &req, c.overlay)
			}
			for name, text := range c.files {
				putText(t, configFile(&req, name), text)
			}
			h := ResolveHookSecrets(context.Background(), req)
			if got := givenSettings(h); !maps.Equal(got, c.want) {
				t.Errorf("a session's settings read as %v, want %v (problem %q)", got, c.want, h.Settings.Problem)
			}
			if len(h.Settings.Missing) != 0 {
				t.Errorf("can't tell for %s", h.Settings.Describe(h.Settings.Missing))
			}
			if got, want := h.Settings.Given(), slices.Sorted(maps.Keys(c.want)); !slices.Equal(got, want) {
				t.Errorf("given are %q, want %q", got, want)
			}
		})
	}
}

// What a session's settings file gets and what a removal command's settings are
// compared with come out of the same code, for the same configuration.
func TestHookSettingsMatchTheSettingsFile(t *testing.T) {
	team := "[env.vars]\nBUCKET = \"" + settingOther + "\"\n[claude.env]\npromote = [\"BUCKET\"]\n[claude.env.vars]\nKIND = \"" + settingText + "\"\n"
	personal := "[global.env.vars]\nBUCKET = \"" + settingMine + "\"\n"
	req := settingsRequest(t, nil, team)
	req.GlobalConfigDir = writePersonalConfig(t, personal)
	h := ResolveHookSecrets(context.Background(), req)

	parsed, err := config.ParseGlobalConfigOverride([]byte(personal))
	if err != nil {
		t.Fatal(err)
	}
	merged, err := MergeGlobalOverride(parseHookConfig(t, team), ResolveGlobalOverride(parsed, "hooks"), req.GlobalConfigDir)
	if err != nil {
		t.Fatal(err)
	}
	want, _, err := resolveClaudeEnvVars(&MaterializeContext{Config: merged, Effective: MergeInstanceOverrides(merged), DiscoveredEnv: &DiscoveredEnv{}})
	if err != nil {
		t.Fatal(err)
	}
	if got := givenSettings(h); !maps.Equal(got, want) || len(want) != 2 {
		t.Errorf("the removal command's settings are %v, the settings file's %v", got, want)
	}
}

// Where niwa can't tell what a session gets it says so for the names concerned,
// with the layer and the cause, and quotes nothing it read.
func TestHookSettingsNiwaCannotTell(t *testing.T) {
	const plain = "[claude.env.vars]\nKIND = \"" + settingText + "\"\n"
	reference := func(key string) string {
		return settingVaultDecl + plain + "BUCKET = \"vault://team/" + key + "\"\n"
	}
	in := func(layer string, c MissingSecretCause) string { return " (" + layer + ": " + string(c) + ")" }
	for _, c := range []struct {
		name, team string
		breaks     func(t *testing.T, req *HookSecretsRequest)
		// given are the names that still have a value.
		given   []string
		missing string
		problem string
	}{
		{name: "the personal config doesn't parse", team: plain,
			breaks: func(t *testing.T, req *HookSecretsRequest) {
				req.GlobalConfigDir = writePersonalConfig(t, "[global.claude.env.vars]\nBUCKET = "+settingMine+"\n")
			},
			missing: "BUCKET, KIND" + in(LayerPersonal, CauseSecretUnreadable), problem: "the personal config could not be parsed (line 2)"},
		{name: "the personal config can't be read", team: plain,
			breaks: func(t *testing.T, req *HookSecretsRequest) {
				req.GlobalConfigDir = t.TempDir()
				if err := os.Mkdir(filepath.Join(req.GlobalConfigDir, GlobalConfigOverrideFile), 0o755); err != nil {
					t.Fatal(err)
				}
			},
			missing: "BUCKET, KIND" + in(LayerPersonal, CauseSecretUnreadable), problem: "the personal config could not be read"},
		{name: "the personal config can't be looked for", team: plain,
			breaks: func(_ *testing.T, req *HookSecretsRequest) {
				req.GlobalConfigErr = errors.New("no home directory")
			},
			missing: "BUCKET, KIND" + in(LayerPersonal, CauseSecretUnreadable), problem: "the personal config could not be looked for"},
		{name: "this machine's own config can't be read", team: plain,
			breaks: func(_ *testing.T, req *HookSecretsRequest) {
				req.MachineErr = errors.New("permission denied")
			},
			missing: "BUCKET, KIND" + in(LayerMachine, CauseSecretUnreadable), problem: "niwa's own configuration could not be read"},
		{name: "the overlay doesn't parse and may give a promoted name", team: plain + "[claude.env]\npromote = [\"BUCKET\"]\n",
			breaks: func(t *testing.T, req *HookSecretsRequest) {
				useOverlay(t, req, "[env.vars]\nBUCKET = "+settingOther+"\n")
			},
			given: []string{"KIND"}, missing: "BUCKET" + in(LayerOverlay, CauseSecretUnreadable)},
		{name: "a promoted name's env file can't be read", team: "[env]\nfiles = [\"store.env\"]\n[claude.env]\npromote = [\"BUCKET\"]\n" + plain,
			breaks: func(t *testing.T, req *HookSecretsRequest) {
				if err := os.Mkdir(configFile(req, "store.env"), 0o755); err != nil {
					t.Fatal(err)
				}
			},
			missing: "BUCKET, KIND" + in(LayerEnvFile, CauseSecretUnreadable), problem: "an env file of the workspace could not be read"},
		{name: "the vault refuses", team: reference("refused"),
			given: []string{"KIND"}, missing: "BUCKET" + in(LayerWorkspace, CauseSecretRefused)},
		{name: "the vault has no such key", team: reference("nosuch"),
			given: []string{"KIND"}, missing: "BUCKET" + in(LayerWorkspace, CauseSecretNotFound)},
		{name: "the vault gives a blank", team: reference("blank"),
			given: []string{"KIND"}, missing: "BUCKET" + in(LayerWorkspace, CauseSecretNoValue)},
		{name: "the personal vault refuses what the workspace's gives", team: reference("bucket"),
			breaks: func(t *testing.T, req *HookSecretsRequest) {
				req.GlobalConfigDir = writePersonalConfig(t, settingMyVaultDecl+"[global.claude.env.vars]\nBUCKET = \"vault://refused\"\n")
			},
			given: []string{"KIND"}, missing: "BUCKET" + in(LayerPersonal, CauseSecretRefused)},
	} {
		t.Run(c.name, func(t *testing.T) {
			req := settingsRequest(t, settingsVault(), c.team)
			if c.breaks != nil {
				c.breaks(t, &req)
			}
			h := ResolveHookSecrets(context.Background(), req)
			if got := h.Settings.Describe(h.Settings.Missing); got != c.missing {
				t.Errorf("can't tell for\n  %s\nwant\n  %s", got, c.missing)
			}
			if got := h.Settings.Given(); !slices.Equal(got, c.given) {
				t.Errorf("given are %q, want %q", got, c.given)
			}
			// What niwa says about unset has to be true.
			cleared := req
			cleared.MachineEnv = &config.HostEnvLayer{Claude: config.HostEnvTable{Unset: []string{"KIND", "BUCKET"}}}
			if helps := len(ResolveHookSecrets(context.Background(), cleared).Settings.Missing) == 0; h.Settings.UnsetHelps != helps {
				t.Errorf("UnsetHelps = %v, and with the names cleared it is %v", h.Settings.UnsetHelps, helps)
			}
			if !strings.Contains(h.Settings.Problem, c.problem) {
				t.Errorf("the problem lacks %q: %q", c.problem, h.Settings.Problem)
			}
			for _, v := range []string{settingText, settingOther, settingVault, settingMine} {
				if strings.Contains(h.Settings.Problem+h.Settings.Describe(h.Settings.Missing)+h.Problem, v) {
					t.Errorf("a value is in what niwa says: %q", h.Settings.Problem)
				}
			}
		})
	}
}

// An overlay that can't be read matters only for a name it could decide: one that
// is promoted and that nothing above it gives.
func TestHookSettingsBesideAnUnreadableOverlay(t *testing.T) {
	const promoted = "[claude.env]\npromote = [\"BUCKET\"]\n"
	for _, c := range []struct {
		name, team string
		machine    *config.HostEnvLayer
	}{
		{"nothing is promoted", "", nil},
		{"the session's table has it", promoted + "[claude.env.vars]\nBUCKET = \"" + settingText + "\"\n", nil},
		{"this machine clears it", promoted, &config.HostEnvLayer{Env: config.HostEnvTable{Unset: []string{"BUCKET"}}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			req := settingsRequest(t, nil, c.team)
			req.MachineEnv = c.machine
			useOverlay(t, &req, "[env.vars]\nBUCKET = unquoted\n")
			h := ResolveHookSecrets(context.Background(), req)
			if len(h.Settings.Missing) != 0 {
				t.Errorf("can't tell for %s", h.Settings.Describe(h.Settings.Missing))
			}
		})
	}
}

// With its sign-in expired a vault's stored value is used, and a line says so.
// With nothing stored the name says why it has none.
func TestHookSettingsFallBackToStoredValues(t *testing.T) {
	v := projectVault{"team": {errs: map[string]error{"bucket": signedOut()}}}
	team := settingVaultDecl + "[claude.env.vars]\nBUCKET = \"vault://team/bucket\"\n"
	req := settingsRequest(t, v, team)
	h := ResolveHookSecrets(context.Background(), req)
	if got, want := h.Settings.Describe(h.Settings.Missing), "BUCKET ("+LayerWorkspace+": "+string(CauseSecretLoggedOut)+")"; got != want {
		t.Errorf("with nothing stored, can't tell for\n  %s\nwant\n  %s", got, want)
	}

	storeProjectValue(t, "team", "bucket", settingVault)
	h = ResolveHookSecrets(context.Background(), req)
	if got := givenSettings(h); got["BUCKET"] != settingVault || len(h.Settings.Missing) != 0 {
		t.Errorf("the stored value wasn't used: %v, can't tell for %q", got, h.Settings.Missing)
	}
	if len(h.Stale) != 1 {
		t.Errorf("%d lines say a stored value was used, want 1: %q", len(h.Stale), h.Stale)
	}
}

// Only the settings' own references are asked for, beside the listed secrets, and
// each once.
func TestHookSettingsAskOnlyTheirReferences(t *testing.T) {
	isolateHookEnv(t)
	f := &recordingFactory{values: map[string]string{"bucket": settingVault, "access": "fake-access-1", "other": "fake-other-1", "unpromoted": "fake-unpromoted-1"}}
	h := ResolveHookSecrets(context.Background(), HookSecretsRequest{
		Names: []string{"ACCESS_KEY"}, Settings: []string{"BUCKET", "KIND", "PLACE"},
		Config: parseHookConfig(t, `
[vault.providers.team]
kind = "hookrec"

[env.secrets]
ACCESS_KEY = "vault://team/access"
PLACE = "vault://team/unpromoted"

[claude.env.vars]
BUCKET = "vault://team/bucket"
OTHER = "vault://team/other"
`), Timeout: time.Second, Registry: newRecordingRegistry(t, f), SkipCredentialSync: true,
	})
	if got, want := f.askedKeys(), []string{"access", "bucket"}; !slices.Equal(got, want) {
		t.Errorf("asked for %q, want %q", got, want)
	}
	if got := h.Settings.Given(); !slices.Equal(got, []string{"BUCKET"}) {
		t.Errorf("given are %q", got)
	}
	if got := secretEnvMap(h, []string{"ACCESS_KEY", "BUCKET"}); len(got) != 1 {
		t.Errorf("the settings are among the secrets: %d names", len(got))
	}
}

// The settings take no more time than they are given, and leave a listed secret
// its value.
func TestHookSettingsKeepTheTimeLimit(t *testing.T) {
	v := projectVault{"team": {values: map[string]string{"a": teamValue}}, "slow": {delay: time.Minute}}
	team := settingVaultDecl + "[vault.providers.slow]\nkind = \"hookproject\"\nproject = \"slow\"\n" +
		"[env.secrets]\nA_KEY = \"vault://team/a\"\n[claude.env.vars]\nBUCKET = \"vault://slow/bucket\"\n"
	req := settingsRequest(t, v, team)
	req.Names, req.Timeout = []string{"A_KEY"}, 300*time.Millisecond
	start := time.Now()
	h := ResolveHookSecrets(context.Background(), req)
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("took %s", took)
	}
	if got, want := h.Settings.Describe(h.Settings.Missing), "BUCKET ("+LayerWorkspace+": "+string(CauseSecretTimedOut)+")"; got != want {
		t.Errorf("can't tell for\n  %s\nwant\n  %s", got, want)
	}
	if got := secretEnvMap(h, []string{"A_KEY"}); got["A_KEY"] != teamValue {
		t.Error("the listed secret lost its value to the slow setting")
	}
}

// Every value the settings have is treated as a secret, one that stands in the
// configuration as it is included.
func TestHookSettingsAreRedacted(t *testing.T) {
	req := settingsRequest(t, settingsVault(), settingVaultDecl+"[claude.env.vars]\nKIND = \""+settingText+"\"\nBUCKET = \"vault://team/bucket\"\n")
	h := ResolveHookSecrets(context.Background(), req)
	if got := h.Redact("at " + settingText + " and " + settingVault); got != "at *** and ***" {
		t.Errorf("redacted to %q", got)
	}
}

// A short value is replaced too, though a text may hold it for another reason.
func TestHookSettingsRedactShortValues(t *testing.T) {
	req := settingsRequest(t, settingsVault(), "[claude.env.vars]\nKIND = \"60\"\n")
	if got := ResolveHookSecrets(context.Background(), req).Redact("waited 60s"); got != "waited ***s" {
		t.Errorf("redacted to %q", got)
	}
}

// Deciding the settings changes nothing in the configuration it is given.
func TestHookSettingsLeaveTheConfigurationAlone(t *testing.T) {
	req := settingsRequest(t, settingsVault(), settingVaultDecl+"[claude.env.vars]\nKIND = \""+settingText+"\"\nBUCKET = \"vault://team/bucket\"\nOTHER = \"x\"\n")
	req.GlobalConfigDir = writePersonalConfig(t, "[global.claude.env.vars]\nKIND = \""+settingMine+"\"\n")
	ResolveHookSecrets(context.Background(), req)
	got := map[string]string{}
	for n, v := range req.Config.Claude.Env.Vars.Values {
		got[n] = v.Plain
		if v.Secret.IsEmpty() {
			continue
		}
		got[n] = string(reveal.UnsafeReveal(v.Secret))
	}
	want := map[string]string{"KIND": settingText, "BUCKET": "vault://team/bucket", "OTHER": "x"}
	if !maps.Equal(got, want) {
		t.Errorf("the configuration now holds %v, want %v", got, want)
	}
}

// A request without settings has none in its result.
func TestHookSettingsOnlyWhenAsked(t *testing.T) {
	req := settingsRequest(t, nil, "")
	req.Settings, req.Names = nil, []string{"A_KEY"}
	if h := ResolveHookSecrets(context.Background(), req); h.Settings != nil {
		t.Errorf("settings %+v without a list", h.Settings)
	}
}

// A workspace whose .niwa went away after its config was loaded isn't one that
// never recorded its choices. Read as that, it would get the overlay its source
// leads to in place of the one it uses, or one it was told not to use.
func TestHookSettingsOfAWorkspaceThatWentAway(t *testing.T) {
	const promoted = "[claude.env]\npromote = [\"BUCKET\"]\n"
	const source = "https://github.com/acme/niwa-config.git"
	const derived = "[env.vars]\nBUCKET = \"" + settingOther + "\"\n"
	for _, c := range []struct {
		name  string
		state InstanceState
		want  map[string]string
	}{
		{"another overlay is recorded", InstanceState{OverlayURL: recordedOverlayURL}, map[string]string{"BUCKET": settingText}},
		{"no overlay is used", InstanceState{NoOverlay: true}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			req := settingsRequest(t, nil, promoted)
			req.ConfigSourceURL = source
			conventional, ok := config.DeriveOverlayURL(source)
			if !ok {
				t.Fatal("the source leads to no overlay")
			}
			placeOverlayClone(t, conventional, derived)
			placeOverlayClone(t, recordedOverlayURL, "[env.vars]\nBUCKET = \""+settingText+"\"\n")
			if err := SaveState(req.WorkspaceRoot, &c.state); err != nil {
				t.Fatal(err)
			}
			h := ResolveHookSecrets(context.Background(), req)
			if got := givenSettings(h); !maps.Equal(got, c.want) || len(h.Settings.Missing) != 0 {
				t.Fatalf("while it is there: %v, can't tell for %q", got, h.Settings.Missing)
			}

			// Gone when the settings are looked up, without its choices and with
			// them read before.
			choices, err := RecordedChoices(req.WorkspaceRoot)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.RemoveAll(filepath.Join(req.WorkspaceRoot, config.ConfigDir)); err != nil {
				t.Fatal(err)
			}
			for _, read := range []*InstanceState{nil, choices} {
				req.Choices = read
				h = ResolveHookSecrets(context.Background(), req)
				if got := h.Settings.Given(); len(got) != 0 {
					t.Errorf("with .niwa gone, %q are given", got)
				}
				if want := []string{"BUCKET", "KIND"}; !slices.Equal(h.Settings.Missing, want) {
					t.Errorf("with .niwa gone, can't tell for %q, want %q", h.Settings.Missing, want)
				}
			}
			if _, err := RecordedChoices(req.WorkspaceRoot); err == nil {
				t.Error("its choices read as never recorded")
			}
		})
	}
}

// A workspace that recorded nothing has no choices, and that isn't an error.
func TestRecordedChoicesOfAWorkspaceWithoutState(t *testing.T) {
	req := settingsRequest(t, nil, "")
	got, err := RecordedChoices(req.WorkspaceRoot)
	if err != nil {
		t.Fatal(err)
	}
	if got.SkipGlobal || got.NoOverlay || got.OverlayURL != "" {
		t.Errorf("choices = %+v", got)
	}
}

// The workspace's config is loaded before its env files are read. When it gives
// the settings differently by then, niwa can't tell for any, or half of a store
// would be the old one's. A change to anything else doesn't matter.
func TestHookSettingsOfAConfigThatChanged(t *testing.T) {
	const body = "[env]\nfiles = [\"store.env\"]\n[env.vars]\nOTHER = \"%s\"\n[claude.env]\npromote = [\"BUCKET\"]\n[claude.env.vars]\nKIND = \"%s\"\n"
	const plain = "[claude.env.vars]\nKIND = \"" + settingText + "\"\n"
	const spare = "[vault.providers.spare]\nkind = \"hookproject\"\nproject = \"spare\"\n"
	reference := settingVaultDecl + plain + "BUCKET = \"vault://team/bucket\"\n"
	promotes := "[global.claude.env]\npromote = [\"BUCKET\"]\n"
	kind := map[string]string{"KIND": settingText}
	for _, c := range []struct {
		name, was, now, personal string
		want                     map[string]string
	}{
		{"a setting", fmt.Sprintf(body, "x", settingText), fmt.Sprintf(body, "x", settingOther), "", nil},
		{"another name", fmt.Sprintf(body, "x", settingText), fmt.Sprintf(body, "y", settingText), "",
			map[string]string{"KIND": settingText, "BUCKET": settingOther}},
		{"a setting that is new", plain, plain + "BUCKET = \"" + settingOther + "\"\n", "", nil},
		{"a first promote of a setting", plain, plain + "[claude.env]\npromote = [\"BUCKET\"]\n", "", nil},
		{"a setting for instances", plain, plain + "[instance.claude.env.vars]\nKIND = \"" + settingOther + "\"\n", "", nil},
		{"the env files of a promoted name", plain + "[claude.env]\npromote = [\"BUCKET\"]\n",
			plain + "[claude.env]\npromote = [\"BUCKET\"]\n[env]\nfiles = [\"store.env\"]\n", "", nil},
		{"the env files of a name the personal config promotes", plain, plain + "[env]\nfiles = [\"store.env\"]\n", promotes, nil},
		{"the vault of a reference", reference, strings.Replace(reference, "project = \"team\"", "project = \"mine\"", 1), "", nil},
		{"the vaults beside a reference", reference, spare + reference, "", nil},
		{"a lock on a plain setting", plain, "[vault]\nteam_only = [\"KIND\"]\n" + plain, "", nil},
		{"a lock on another name", plain, "[vault]\nteam_only = [\"OTHER\"]\n" + plain, "", kind},
		{"the value of a promoted name", plain + "[claude.env]\npromote = [\"BUCKET\"]\n[env.vars]\nBUCKET = \"" + settingOther + "\"\n",
			plain + "[claude.env]\npromote = [\"BUCKET\"]\n[env.vars]\nBUCKET = \"" + settingText + "\"\n", "", nil},
		{"a promoted name's value for instances", plain + "[claude.env]\npromote = [\"BUCKET\"]\n",
			plain + "[claude.env]\npromote = [\"BUCKET\"]\n[instance.env.vars]\nBUCKET = \"" + settingText + "\"\n", "", nil},
		{"a first promote of another name", plain, plain + "[claude.env]\npromote = [\"OTHER\"]\n", "", kind},
		{"a first table for instances", plain, plain + "[instance.claude]\nenabled = true\n", "", kind},
		{"another name for instances", plain, plain + "[instance.claude.env.vars]\nOTHER = \"x\"\n", "", kind},
		{"env files with nothing promoted", plain, plain + "[env]\nfiles = [\"store.env\"]\n", "", kind},
		{"a vault nothing refers to", plain, spare + plain, "", kind},
	} {
		t.Run(c.name, func(t *testing.T) {
			req := settingsRequest(t, settingsVault(), c.was)
			if c.personal != "" {
				req.GlobalConfigDir = writePersonalConfig(t, c.personal)
			}
			loaded := req.Config
			setHookConfig(t, &req, c.now)
			req.Config = loaded
			putText(t, configFile(&req, "store.env"), "BUCKET="+settingOther+"\n")
			h := ResolveHookSecrets(context.Background(), req)
			if got := givenSettings(h); !maps.Equal(got, c.want) {
				t.Errorf("given %v, want %v", got, c.want)
			}
			why := "BUCKET, KIND (" + LayerWorkspace + ": " + string(CauseSecretChanged) + ")"
			if c.want != nil {
				why = ""
			}
			if got := h.Settings.Describe(h.Settings.Missing); got != why || h.Settings.UnsetHelps != (why == "") {
				t.Errorf("can't tell for %q, want %q; UnsetHelps = %v", got, why, h.Settings.UnsetHelps)
			}
		})
	}
}

// The workspace's name picks a part of the personal config, so a new name may
// give the settings other values.
func TestHookSettingsOfAWorkspaceThatWasRenamed(t *testing.T) {
	const plain = "[claude.env.vars]\nKIND = \"" + settingText + "\"\n"
	req := settingsRequest(t, settingsVault(), plain)
	renamed := strings.Replace(hookConfigText(plain), "name = \""+req.Config.Workspace.Name+"\"", "name = \"renamed\"", 1)
	if renamed == hookConfigText(plain) {
		t.Fatal("the config wasn't renamed")
	}
	putText(t, configFile(&req, config.ConfigFile), renamed)
	h := ResolveHookSecrets(context.Background(), req)
	if want := "BUCKET, KIND (" + LayerWorkspace + ": " + string(CauseSecretChanged) + ")"; h.Settings.Describe(h.Settings.Missing) != want {
		t.Errorf("can't tell for %q, want %q", h.Settings.Describe(h.Settings.Missing), want)
	}
}

// A value is replaced the way a shell passes it on too, a key's as a setting's.
func TestHookSecretsRedactAsAShellPassesThem(t *testing.T) {
	h := &HookSecrets{
		values:  map[string]secret.Value{"BUCKET": secret.New([]byte(" made-up \t bucket "), secret.Origin{})},
		arrived: []secret.Value{secret.New([]byte("made-up-key \nsecond  line\n"), secret.Origin{})},
	}
	for _, printed := range []string{"made-up bucket", "made-up \t bucket", "made-up-key", "made-up-key second line", "second line"} {
		if got := h.Redact("at '" + printed + "'"); got != "at '***'" {
			t.Errorf("%q reads %q", printed, got)
		}
	}
}
