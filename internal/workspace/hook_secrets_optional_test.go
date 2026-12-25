package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/vault"
)

// optionalDecls names A_KEY, which has a value, and OPT_KEY, which is only
// described.
const optionalDecls = `
[vault.providers.team]
kind = "hookproject"
project = "team"

[env.secrets]
A_KEY = "vault://team/a"

[env.secrets.optional]
OPT_KEY = "a key some machines don't have"
`

// optionalRequest asks for A_KEY and, as optional, OPT_KEY, in a workspace
// directory of its own.
func optionalRequest(t *testing.T, v projectVault, team string) HookSecretsRequest {
	t.Helper()
	isolateHookEnv(t)
	reg := vault.NewRegistry()
	if err := reg.Register(v); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, config.ConfigDir), 0o755); err != nil {
		t.Fatal(err)
	}
	return HookSecretsRequest{
		Names: []string{"A_KEY"}, Optional: []string{"OPT_KEY"}, Config: parseHookConfig(t, team),
		WorkspaceRoot: root, Timeout: time.Second, Registry: reg, SkipCredentialSync: true,
	}
}

// assertOptional checks that A_KEY kept its value, and that OPT_KEY has none
// for the given cause, allowed to be missing or not.
func assertOptional(t *testing.T, h *HookSecrets, absent bool, cause MissingSecretCause) {
	t.Helper()
	if got := secretEnvMap(h, []string{"A_KEY"})["A_KEY"]; got != teamValue {
		t.Errorf("A_KEY = %q, want the workspace's value", got)
	}
	want := []string{"OPT_KEY"}
	may, mustNot := h.Missing, h.Absent
	if absent {
		may, mustNot = h.Absent, h.Missing
	}
	if !slices.Equal(may, want) || len(mustNot) != 0 {
		t.Fatalf("missing = %v and absent = %v, want absent %v", h.Missing, h.Absent, absent)
	}
	if got, want := h.Describe(want), "OPT_KEY ("+string(cause)+")"; got != want {
		t.Errorf("described as\n  %s\nwant\n  %s", got, want)
	}
}

// optionalRef gives OPT_KEY a reference in the workspace config.
var optionalRef = strings.Replace(optionalDecls, "A_KEY = \"vault://team/a\"\n", "A_KEY = \"vault://team/a\"\nOPT_KEY = \"vault://opt/o\"\n", 1) + `
[vault.providers.opt]
kind = "hookproject"
project = "opt"
`

// A key that has a source and gave no value isn't allowed to be missing,
// whatever the source answered. An unknown failure is one of them.
func TestOptionalSecretWithASourceIsNeverAbsent(t *testing.T) {
	for _, c := range []struct {
		name  string
		opt   projectAnswer
		cause MissingSecretCause
	}{
		{"signed out", projectAnswer{errs: map[string]error{"o": signedOut()}}, CauseSecretLoggedOut},
		{"timed out", projectAnswer{delay: time.Minute}, CauseSecretTimedOut},
		{"unreachable", projectAnswer{errs: map[string]error{"o": vault.Classify(errors.New("x"), vault.FailureClass{Class: vault.ClassUnreachable, Reason: vault.ReasonUnreachable})}}, CauseSecretUnreachable},
		{"no such key", projectAnswer{}, CauseSecretNotFound},
		{"refused", projectAnswer{errs: map[string]error{"o": refusedAccess()}}, CauseSecretRefused},
		{"no client", projectAnswer{errs: map[string]error{"o": vault.ErrClientNotInstalled}}, CauseSecretNoClient},
		{"unknown", projectAnswer{errs: map[string]error{"o": errors.New("x")}}, CauseSecretOther},
		{"unusable", projectAnswer{values: map[string]string{"o": "nul\x00byte"}}, CauseSecretUnusable},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := ResolveHookSecrets(context.Background(), optionalRequest(t, projectVault{"team": teamAnswers, "opt": c.opt}, optionalRef))
			assertOptional(t, h, false, c.cause)
		})
	}
}

// A refusal ends the read of its whole layer, and takes the other optional
// names there with it. That isn't a finding about them.
func TestOptionalSecretIsNotAbsentWhenAnotherKeyStoppedTheLayer(t *testing.T) {
	decls := strings.Replace(optionalRef, "OPT_KEY = \"vault://opt/o\"\n", "OPT_KEY = \"vault://opt/o\"\nREFUSED_KEY = \"vault://opt/r\"\n", 1)
	opt := projectAnswer{values: map[string]string{"o": "fake-value-o"}, errs: map[string]error{"r": refusedAccess()}}
	req := optionalRequest(t, projectVault{"team": teamAnswers, "opt": opt}, decls)
	req.Optional = []string{"OPT_KEY", "REFUSED_KEY"}
	h := ResolveHookSecrets(context.Background(), req)
	if len(h.Absent) != 0 || !slices.Equal(h.Missing, req.Optional) {
		t.Fatalf("missing = %v and absent = %v, want both optional names missing", h.Missing, h.Absent)
	}
	if got, want := h.Describe([]string{"OPT_KEY"}), "OPT_KEY ("+string(CauseSecretStopped)+")"; got != want {
		t.Errorf("described as %q, want %q", got, want)
	}
}

// With no time left at all there is no finding, so nothing is absent.
func TestOptionalSecretIsNotAbsentWhenTimeRunsOut(t *testing.T) {
	req := optionalRequest(t, projectVault{"team": teamAnswers}, optionalDecls)
	// A provider whose opening hangs keeps the walk from ending.
	stalled := make(chan struct{})
	t.Cleanup(func() { close(stalled) })
	reg := vault.NewRegistry()
	if err := reg.Register(hangingOpen{stalled}); err != nil {
		t.Fatal(err)
	}
	req.Registry, req.Timeout = reg, 100*time.Millisecond
	req.Config = parseHookConfig(t, strings.ReplaceAll(optionalRef, "hookproject", "hookhang"))
	h := ResolveHookSecrets(context.Background(), req)
	if len(h.Absent) != 0 || !slices.Equal(h.Missing, []string{"A_KEY", "OPT_KEY"}) {
		t.Errorf("missing = %v and absent = %v, want both names missing", h.Missing, h.Absent)
	}
	if got, want := h.Describe([]string{"OPT_KEY"}), "OPT_KEY ("+string(CauseSecretAbandoned)+")"; got != want {
		t.Errorf("described as %q, want %q", got, want)
	}
}

type hangingOpen struct{ until chan struct{} }

func (hangingOpen) Kind() string { return "hookhang" }

func (h hangingOpen) Open(context.Context, vault.ProviderConfig) (vault.Provider, error) {
	<-h.until
	return nil, errors.New("gone")
}

// A name no layer names, or that only empty entries name, may be missing.
func TestOptionalSecretNoLayerGivesIsAbsent(t *testing.T) {
	for name, extra := range map[string]string{
		"only described":           "",
		"empty entry":              "\n[claude.env.secrets]\nOPT_KEY = \"\"\n",
		"another's personal block": "",
	} {
		t.Run(name, func(t *testing.T) {
			req := optionalRequest(t, projectVault{"team": teamAnswers}, optionalDecls+extra)
			if name == "another's personal block" {
				req.GlobalConfigDir = writePersonalConfig(t, "[workspaces.another-one.env.secrets]\nOPT_KEY = \"x\"\n")
			}
			assertOptional(t, ResolveHookSecrets(context.Background(), req), true, CauseSecretNoValue)
		})
	}
}

// An empty entry that hides another layer's value is unclear, so it keeps.
func TestOptionalSecretEmptyOverAValueIsNotAbsent(t *testing.T) {
	req := optionalRequest(t, projectVault{"team": teamAnswers, "opt": {values: map[string]string{"o": "x"}}},
		optionalRef+"\n[claude.env.secrets]\nOPT_KEY = \"\"\n")
	assertOptional(t, ResolveHookSecrets(context.Background(), req), false, CauseSecretEmptied)
}

// A value apply would find, in a place a removal command's secrets don't come
// from, shows this machine has one.
func TestOptionalSecretSetElsewhereIsNotAbsent(t *testing.T) {
	const line = "OPT_KEY = \"fake-elsewhere-value\"\n"
	inConfig := func(table string) func(*testing.T, *HookSecretsRequest) {
		return func(t *testing.T, req *HookSecretsRequest) {
			req.Config = parseHookConfig(t, optionalDecls+"\n["+table+"]\n"+line)
		}
	}
	personal := func(table string) func(*testing.T, *HookSecretsRequest) {
		return func(t *testing.T, req *HookSecretsRequest) {
			req.GlobalConfigDir = writePersonalConfig(t, "["+table+"]\n"+line)
		}
	}
	overlay := func(table string) func(*testing.T, *HookSecretsRequest) {
		return func(t *testing.T, req *HookSecretsRequest) {
			if err := SaveState(req.WorkspaceRoot, &InstanceState{OverlayURL: recordedOverlayURL}); err != nil {
				t.Fatal(err)
			}
			placeOverlayClone(t, recordedOverlayURL, "["+table+"]\n"+line)
		}
	}
	envFile := func(path, decl string) func(*testing.T, *HookSecretsRequest) {
		return func(t *testing.T, req *HookSecretsRequest) {
			file := filepath.Join(req.WorkspaceRoot, config.ConfigDir, path)
			if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, []byte("OPT_KEY=fake-elsewhere-value\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			req.Config = parseHookConfig(t, decl+optionalDecls)
		}
	}
	for name, set := range map[string]func(*testing.T, *HookSecretsRequest){
		"env vars":              inConfig("env.vars"),
		"claude env vars":       inConfig("claude.env.vars"),
		"session env vars":      inConfig("session.env.vars"),
		"repo secrets":          inConfig("repos.app.env.secrets"),
		"repo claude vars":      inConfig("repos.app.claude.env.vars"),
		"instance vars":         inConfig("instance.env.vars"),
		"instance claude":       inConfig("instance.claude.env.secrets"),
		"personal vars":         personal("global.env.vars"),
		"personal block's vars": personal("workspaces.hooks.claude.env.vars"),
		"overlay vars":          overlay("env.vars"),
		"overlay repo secrets":  overlay("repos.app.env.secrets"),
		"listed env file":       envFile("shared/team.env", "[env]\nfiles = [\"shared/team.env\"]\n"),
		"workspace env file":    envFile("env/workspace.env", ""),
		"repo env file":         envFile("env/repos/app.env", ""),
		"machine vars": func(_ *testing.T, req *HookSecretsRequest) {
			req.MachineEnv = &config.HostEnvLayer{Env: config.HostEnvTable{Vars: map[string]string{"OPT_KEY": "x"}}}
		},
		"machine claude vars": func(_ *testing.T, req *HookSecretsRequest) {
			req.MachineEnv = &config.HostEnvLayer{Claude: config.HostEnvTable{Vars: map[string]string{"OPT_KEY": "x"}}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			req := optionalRequest(t, projectVault{"team": teamAnswers}, optionalDecls)
			set(t, &req)
			h := ResolveHookSecrets(context.Background(), req)
			assertOptional(t, h, false, CauseSecretElsewhere)
			if strings.Contains(h.Problem+h.DescribeMissing(), "fake-elsewhere-value") {
				t.Error("the value reached niwa's words")
			}
		})
	}
}

// A place that couldn't be read, or looked for, may hold a value.
func TestOptionalSecretIsNotAbsentWhenAPlaceIsUnread(t *testing.T) {
	const conventionSource = "https://github.com/myorg/dot-niwa.git"
	for name, c := range map[string]struct {
		set     func(*testing.T, *HookSecretsRequest)
		problem string
	}{
		"personal config": {func(t *testing.T, req *HookSecretsRequest) {
			req.Names = nil
			req.GlobalConfigDir = writePersonalConfig(t, "[global.env.secrets]\nX = unquoted")
		}, "the personal config could not be parsed"},
		"overlay": {func(t *testing.T, req *HookSecretsRequest) {
			if err := SaveState(req.WorkspaceRoot, &InstanceState{OverlayURL: recordedOverlayURL}); err != nil {
				t.Fatal(err)
			}
			placeOverlayClone(t, recordedOverlayURL, "[env.secrets]\nX = unquoted")
		}, "the workspace overlay could not be read"},
		"overlay clone gone": {func(t *testing.T, req *HookSecretsRequest) {
			if err := SaveState(req.WorkspaceRoot, &InstanceState{OverlayURL: recordedOverlayURL}); err != nil {
				t.Fatal(err)
			}
		}, "the workspace overlay could not be read"},
		"convention overlay": {func(t *testing.T, req *HookSecretsRequest) {
			req.ConfigSourceURL = conventionSource
			url, ok := config.DeriveOverlayURL(conventionSource)
			if !ok {
				t.Fatal("no convention overlay for the source")
			}
			dir, err := config.OverlayDir(url)
			if err != nil {
				t.Fatal(err)
			}
			// A file where the clone's parent directory should be can't be
			// looked past, by any user.
			if err := os.MkdirAll(filepath.Dir(filepath.Dir(dir)), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Dir(dir), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}, "the workspace overlay could not be looked for"},
		"listed env file gone": {func(t *testing.T, req *HookSecretsRequest) {
			req.Config = parseHookConfig(t, "[env]\nfiles = [\"gone.env\"]\n"+optionalDecls)
		}, "an env file could not be read"},
		"unseen layer": {func(_ *testing.T, req *HookSecretsRequest) {
			req.Unseen = errors.New("this machine doesn't know the workspace")
		}, "this machine doesn't know the workspace"},
		"machine config": {func(_ *testing.T, req *HookSecretsRequest) {
			req.MachineErr = errors.New("config.toml is broken")
			req.MachineEnv = &config.HostEnvLayer{Env: config.HostEnvTable{Unset: []string{"OPT_KEY"}}}
		}, "niwa's own configuration could not be read"},
	} {
		t.Run(name, func(t *testing.T) {
			req := optionalRequest(t, projectVault{"team": teamAnswers}, optionalDecls)
			c.set(t, &req)
			h := ResolveHookSecrets(context.Background(), req)
			if req.Names != nil {
				assertOptional(t, h, false, CauseSecretUnreadable)
			} else if !slices.Equal(h.Missing, []string{"OPT_KEY"}) || len(h.Absent) != 0 {
				t.Errorf("missing = %v and absent = %v", h.Missing, h.Absent)
			}
			if !strings.Contains(h.Problem, c.problem) {
				t.Errorf("problem = %q, want it to say %q", h.Problem, c.problem)
			}
		})
	}
}

// apply passes over an overlay it couldn't fetch without a word, so a missing
// clone may be an overlay that names the key. A workspace that chose to have no
// overlay, or whose overlay is here and doesn't name the key, is certain.
func TestOptionalSecretWithNoOverlayClone(t *testing.T) {
	const source = "https://github.com/myorg/dot-niwa.git"
	request := func(t *testing.T) HookSecretsRequest {
		req := optionalRequest(t, projectVault{"team": teamAnswers}, optionalDecls)
		req.ConfigSourceURL = source
		return req
	}
	t.Run("never fetched", func(t *testing.T) {
		h := ResolveHookSecrets(context.Background(), request(t))
		assertOptional(t, h, false, CauseSecretUnreadable)
		if want := "has no copy of a workspace overlay"; !strings.Contains(h.Problem, want) {
			t.Errorf("problem = %q, want it to say %q", h.Problem, want)
		}
	})
	t.Run("chosen to have none", func(t *testing.T) {
		req := request(t)
		if err := SaveState(req.WorkspaceRoot, &InstanceState{NoOverlay: true}); err != nil {
			t.Fatal(err)
		}
		assertOptional(t, ResolveHookSecrets(context.Background(), req), true, CauseSecretNoValue)
	})
	t.Run("fetched", func(t *testing.T) {
		req := request(t)
		url, _ := config.DeriveOverlayURL(source)
		placeOverlayClone(t, url, "[env.vars]\nOTHER_KEY = \"x\"\n")
		assertOptional(t, ResolveHookSecrets(context.Background(), req), true, CauseSecretNoValue)
	})
}

// A vault that never answers says nothing about a name no layer refers to it,
// even with other names of the same list referred to it. Once a layer does
// refer one to it, or to a vault nothing declares, that name isn't absent.
func TestOptionalSecretBesideAnUnreachableVault(t *testing.T) {
	const decls = `
[vault.providers.down]
kind = "hookproject"
project = "down"

[env.secrets]
OTHER_ONE = "vault://down/one"
OTHER_TWO = "vault://down/two"

[env.secrets.optional]
SPARE_A = "a key some machines don't have"
SPARE_B = "a key some machines don't have"
SPARE_C = "a key some machines don't have"
`
	down := vault.Classify(errors.New("x"), vault.FailureClass{Class: vault.ClassUnreachable, Reason: vault.ReasonUnreachable})
	spare := []string{"SPARE_A", "SPARE_B", "SPARE_C"}
	for name, c := range map[string]struct {
		overlay         string
		optional        []string
		missing, absent []string
	}{
		"no source":               {"", spare, nil, spare},
		"others listed too":       {"", append([]string{"OTHER_ONE", "OTHER_TWO"}, spare...), []string{"OTHER_ONE", "OTHER_TWO"}, spare},
		"one referred to it":      {"[vault.provider]\nkind = \"hookproject\"\nproject = \"down\"\n\n[env.secrets]\nSPARE_B = \"vault://b\"\n", spare, []string{"SPARE_B"}, []string{"SPARE_A", "SPARE_C"}},
		"one to undeclared vault": {"[env.secrets]\nSPARE_B = \"vault://nowhere/b\"\n", spare, []string{"SPARE_B"}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			req := optionalRequest(t, projectVault{"down": {errs: map[string]error{"one": down, "two": down, "b": down}}}, decls)
			req.Names, req.Optional = nil, c.optional
			if err := SaveState(req.WorkspaceRoot, &InstanceState{OverlayURL: recordedOverlayURL}); err != nil {
				t.Fatal(err)
			}
			placeOverlayClone(t, recordedOverlayURL, "[env.vars]\nOVERLAY_KEY = \"x\"\n"+c.overlay)
			h := ResolveHookSecrets(context.Background(), req)
			if c.absent != nil && !slices.Equal(h.Absent, c.absent) {
				t.Errorf("absent = %v, want %v (%s; %s)", h.Absent, c.absent, h.DescribeMissing(), h.Problem)
			}
			for _, n := range c.missing {
				if !slices.Contains(h.Missing, n) || slices.Contains(h.Absent, n) {
					t.Errorf("%s: missing = %v and absent = %v, want it missing", n, h.Missing, h.Absent)
				}
			}
			if len(c.missing) == 0 && len(h.Missing) != 0 {
				t.Errorf("missing = %v, want none", h.Missing)
			}
		})
	}
}

// [env] unset on the machine goes before every other layer: the vault that has
// a value isn't asked, and the name may be missing. It counts for an optional
// name only, and [claude.env] unset doesn't count.
func TestOptionalSecretTheMachineLeavesOut(t *testing.T) {
	f := &recordingFactory{values: map[string]string{"a": teamValue, "o": "fake-optional-value"}}
	unset := config.HostEnvTable{Unset: []string{"A_KEY", "OPT_KEY"}}
	req := optionalRequest(t, projectVault{}, strings.ReplaceAll(optionalRef, "hookproject", "hookrec"))
	req.Registry = newRecordingRegistry(t, f)
	req.MachineEnv = &config.HostEnvLayer{Env: unset}
	h := ResolveHookSecrets(context.Background(), req)
	assertOptional(t, h, true, CauseSecretLeftOut)
	if got := f.askedKeys(); !slices.Equal(got, []string{"a"}) {
		t.Errorf("the vault was asked for %v, want only a", got)
	}
	if got := h.Env([]string{"OPT_KEY"}); len(got) != 0 {
		t.Errorf("the command gets %d values for a name the machine leaves out", len(got))
	}

	req.MachineEnv = &config.HostEnvLayer{Claude: unset}
	h = ResolveHookSecrets(context.Background(), req)
	if got := secretEnvMap(h, []string{"OPT_KEY"}); got["OPT_KEY"] != "fake-optional-value" {
		t.Error("[claude.env] unset took the value from an optional secret")
	}
}

// An optional name that is slow, or whose refusal ends the reading of its
// layer, costs a required name in the same vault nothing.
func TestOptionalSecretCostsARequiredOneNothing(t *testing.T) {
	sameVault := strings.ReplaceAll(optionalRef, "vault://opt/o", "vault://team/o")
	t.Run("refused", func(t *testing.T) {
		req := optionalRequest(t, projectVault{"team": {
			values: map[string]string{"a": teamValue}, errs: map[string]error{"o": refusedAccess()},
		}}, sameVault)
		assertOptional(t, ResolveHookSecrets(context.Background(), req), false, CauseSecretRefused)
	})
	t.Run("slow", func(t *testing.T) {
		f := &recordingFactory{values: map[string]string{"a": teamValue}, stall: map[string]bool{"o": true}, release: make(chan struct{})}
		t.Cleanup(func() { close(f.release) })
		req := optionalRequest(t, projectVault{}, strings.ReplaceAll(sameVault, "hookproject", "hookrec"))
		req.Registry = newRecordingRegistry(t, f)
		req.Timeout = 500 * time.Millisecond
		h := ResolveHookSecrets(context.Background(), req)
		if got := secretEnvMap(h, []string{"A_KEY"})["A_KEY"]; got != teamValue {
			t.Errorf("the required name lost its value: %s", h.DescribeMissing())
		}
		if !slices.Equal(h.Missing, []string{"OPT_KEY"}) || len(h.Absent) != 0 {
			t.Errorf("missing = %v and absent = %v, want only OPT_KEY missing", h.Missing, h.Absent)
		}
	})
}

// A value that resolved reaches the command and is redacted, as a required
// one is.
func TestOptionalSecretValueIsRedacted(t *testing.T) {
	req := optionalRequest(t, projectVault{"team": teamAnswers, "opt": {values: map[string]string{"o": "fake-optional-value"}}}, optionalRef)
	h := ResolveHookSecrets(context.Background(), req)
	if got := secretEnvMap(h, []string{"OPT_KEY"})["OPT_KEY"]; got != "fake-optional-value" {
		t.Fatalf("OPT_KEY has no value: %s", h.DescribeMissing())
	}
	if got := h.Redact("got fake-optional-value and " + teamValue); got != "got *** and ***" {
		t.Errorf("redacted to %q", got)
	}
}

// A name in both lists is required.
func TestOptionalSecretAlsoRequiredIsRequired(t *testing.T) {
	req := optionalRequest(t, projectVault{"team": teamAnswers}, optionalDecls)
	req.Names = []string{"A_KEY", "OPT_KEY"}
	req.MachineEnv = &config.HostEnvLayer{Env: config.HostEnvTable{Unset: []string{"OPT_KEY"}}}
	assertOptional(t, ResolveHookSecrets(context.Background(), req), false, CauseSecretNoValue)
}

// Resolving puts tokens into the vault's configuration, so the two lists each
// have their own.
func TestWithOwnVaultSharesNoConfiguration(t *testing.T) {
	anonymous := parseHookConfig(t, "\n[vault.provider]\nkind = \"hookproject\"\nproject = \"team\"\n")
	named := parseHookConfig(t, optionalDecls)
	a, n := withOwnVault(anonymous), withOwnVault(named)
	a.Vault.Provider.Config["token"] = "x"
	n.Vault.Providers["team"].Config["token"] = "x"
	if _, ok := anonymous.Vault.Provider.Config["token"]; ok {
		t.Error("the anonymous provider's configuration is shared")
	}
	if _, ok := named.Vault.Providers["team"].Config["token"]; ok {
		t.Error("a named provider's configuration is shared")
	}
}
