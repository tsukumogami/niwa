package workspace

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/secret"
	"github.com/tsukumogami/niwa/internal/vault"
)

// recordingFactory opens providers that answer from a fixed map and record
// every key they're asked for, so a test can tell what a resolution asked.
// A key listed in stall makes Resolve block, ignoring its context, until
// release is closed.
type recordingFactory struct {
	values  map[string]string
	stall   map[string]bool
	release chan struct{}

	mu    sync.Mutex
	asked []string
	opens int
}

func (f *recordingFactory) Kind() string { return "hookrec" }

func (f *recordingFactory) Open(_ context.Context, cfg vault.ProviderConfig) (vault.Provider, error) {
	f.mu.Lock()
	f.opens++
	f.mu.Unlock()
	name, _ := cfg["name"].(string)
	return &recordingProvider{f: f, name: name}, nil
}

func (f *recordingFactory) askedKeys() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := slices.Clone(f.asked)
	slices.Sort(out)
	return out
}

type recordingProvider struct {
	f    *recordingFactory
	name string
}

func (p *recordingProvider) Name() string { return p.name }
func (p *recordingProvider) Kind() string { return "hookrec" }
func (p *recordingProvider) Close() error { return nil }

func (p *recordingProvider) Resolve(_ context.Context, ref vault.Ref) (secret.Value, vault.VersionToken, error) {
	p.f.mu.Lock()
	p.f.asked = append(p.f.asked, ref.Key)
	stall := p.f.stall[ref.Key]
	p.f.mu.Unlock()
	if stall {
		<-p.f.release
	}
	v, ok := p.f.values[ref.Key]
	if !ok {
		return secret.Value{}, vault.VersionToken{}, vault.ErrKeyNotFound
	}
	return secret.New([]byte(v), secret.Origin{ProviderName: p.name, Key: ref.Key}), vault.VersionToken{Token: "t"}, nil
}

func newRecordingRegistry(t *testing.T, f *recordingFactory) *vault.Registry {
	t.Helper()
	r := vault.NewRegistry()
	if err := r.Register(f); err != nil {
		t.Fatal(err)
	}
	return r
}

// hookConfigText is a whole workspace config named "hooks" with body in it.
func hookConfigText(body string) string {
	return "[workspace]\nname = \"hooks\"\n\n[[sources]]\norg = \"myorg\"\n\n" + body
}

func parseHookConfig(t *testing.T, body string) *config.WorkspaceConfig {
	t.Helper()
	res, err := config.Parse([]byte(hookConfigText(body)))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return res.Config
}

// isolateHookEnv points every per-user directory the resolver may read at an
// empty temp directory, so the host's own config and stores stay out.
func isolateHookEnv(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(dir, "data"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(dir, "cache"))
}

func secretEnvMap(h *HookSecrets, names []string) map[string]string {
	m := map[string]string{}
	for _, kv := range h.Env(names) {
		k, v, _ := strings.Cut(kv, "=")
		m[k] = v
	}
	return m
}

// TestResolveHookSecretsAsksOnlyListedKeys: the workspace config declares
// four secrets across [env.secrets] and [claude.env.secrets]; resolving two
// of them asks the provider for exactly those two.
func TestResolveHookSecretsAsksOnlyListedKeys(t *testing.T) {
	isolateHookEnv(t)
	f := &recordingFactory{values: map[string]string{
		"store-access": "access-value-111", "store-secret": "secret-value-222",
		"other": "other-value-333", "settings-only": "settings-value-444",
	}}
	cfg := parseHookConfig(t, `
[vault.providers.team]
kind = "hookrec"

[env.secrets]
STORE_ACCESS_KEY = "vault://team/store-access"
OTHER_TOKEN = "vault://team/other"

[claude.env.secrets]
STORE_SECRET_KEY = "vault://team/store-secret"
SETTINGS_TOKEN = "vault://team/settings-only"
`)
	names := []string{"STORE_ACCESS_KEY", "STORE_SECRET_KEY"}
	h := ResolveHookSecrets(context.Background(), HookSecretsRequest{
		Names: names, Config: cfg, Registry: newRecordingRegistry(t, f), SkipCredentialSync: true,
	})
	if got, want := f.askedKeys(), []string{"store-access", "store-secret"}; !slices.Equal(got, want) {
		t.Errorf("provider was asked for %v, want exactly %v", got, want)
	}
	env := secretEnvMap(h, names)
	if env["STORE_ACCESS_KEY"] != "access-value-111" || env["STORE_SECRET_KEY"] != "secret-value-222" || len(env) != 2 {
		t.Errorf("resolved names = %v", slices.Sorted(func(yield func(string) bool) {
			for k := range env {
				if !yield(k) {
					return
				}
			}
		}))
	}
	if len(h.Missing) != 0 || h.Problem != "" {
		t.Errorf("missing %v, problem %q", h.Missing, h.Problem)
	}
}

// TestResolveHookSecretsPersonalLayerWins: a name the workspace config only
// declares, with no value, is supplied by the personal config's
// [global.env.secrets], and the personal provider is asked for nothing else.
func TestResolveHookSecretsPersonalLayerWins(t *testing.T) {
	isolateHookEnv(t)
	f := &recordingFactory{values: map[string]string{
		"store-access": "personal-access-555", "unrelated": "unrelated-666",
	}}
	cfg := parseHookConfig(t, `
[env.secrets.optional]
STORE_ACCESS_KEY = "the store's access key"
`)
	gDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(gDir, GlobalConfigOverrideFile), []byte(`
[global.vault.provider]
kind = "hookrec"

[global.env.secrets]
STORE_ACCESS_KEY = "vault://store-access"
UNRELATED_TOKEN = "vault://unrelated"
`), 0o600); err != nil {
		t.Fatal(err)
	}
	h := ResolveHookSecrets(context.Background(), HookSecretsRequest{
		Names: []string{"STORE_ACCESS_KEY"}, Config: cfg, GlobalConfigDir: gDir,
		Registry: newRecordingRegistry(t, f), SkipCredentialSync: true,
	})
	if got := f.askedKeys(); !slices.Equal(got, []string{"store-access"}) {
		t.Errorf("provider was asked for %v, want only store-access", got)
	}
	if got := secretEnvMap(h, []string{"STORE_ACCESS_KEY"})["STORE_ACCESS_KEY"]; got != "personal-access-555" {
		t.Errorf("STORE_ACCESS_KEY did not come from the personal layer")
	}
}

// TestResolveHookSecretsNoListedValueOpensNoProvider: when no layer holds a
// value for a listed name, no provider is opened at all, and the name is
// reported missing.
func TestResolveHookSecretsNoListedValueOpensNoProvider(t *testing.T) {
	isolateHookEnv(t)
	f := &recordingFactory{values: map[string]string{"other": "x-777777"}}
	cfg := parseHookConfig(t, `
[vault.providers.team]
kind = "hookrec"

[env.secrets]
OTHER_TOKEN = "vault://team/other"

[env.secrets.optional]
STORE_ACCESS_KEY = "declared only"
`)
	h := ResolveHookSecrets(context.Background(), HookSecretsRequest{
		Names: []string{"STORE_ACCESS_KEY"}, Config: cfg, Registry: newRecordingRegistry(t, f), SkipCredentialSync: true,
	})
	if f.opens != 0 || len(f.askedKeys()) != 0 {
		t.Errorf("opened %d providers and asked %v; want none", f.opens, f.askedKeys())
	}
	if !slices.Equal(h.Missing, []string{"STORE_ACCESS_KEY"}) {
		t.Errorf("missing = %v", h.Missing)
	}
}

// TestResolveHookSecretsStalledProvider: a provider that blocks and ignores
// its context is abandoned before the bound ends. Resolution returns promptly, the
// name is missing, and its cause says why without any value.
func TestResolveHookSecretsStalledProvider(t *testing.T) {
	isolateHookEnv(t)
	f := &recordingFactory{
		values:  map[string]string{"store-access": "never-seen-888"},
		stall:   map[string]bool{"store-access": true},
		release: make(chan struct{}),
	}
	t.Cleanup(func() { close(f.release) })
	cfg := parseHookConfig(t, `
[vault.providers.team]
kind = "hookrec"

[env.secrets]
STORE_ACCESS_KEY = "vault://team/store-access"
`)
	start := time.Now()
	h := ResolveHookSecrets(context.Background(), HookSecretsRequest{
		Names: []string{"STORE_ACCESS_KEY"}, Config: cfg, Timeout: 150 * time.Millisecond,
		Registry: newRecordingRegistry(t, f), SkipCredentialSync: true,
	})
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("resolution took %s with a 150ms bound", took)
	}
	if !slices.Equal(h.Missing, []string{"STORE_ACCESS_KEY"}) || len(h.values) != 0 {
		t.Errorf("missing = %v, resolved = %d", h.Missing, len(h.values))
	}
	if want := "STORE_ACCESS_KEY (" + string(CauseSecretTimedOut) + ")"; h.Describe(h.Missing) != want {
		t.Errorf("described as %q, want %q", h.Describe(h.Missing), want)
	}
	if len(h.Env([]string{"STORE_ACCESS_KEY"})) != 0 {
		t.Error("a stalled name still reached the environment")
	}
}

// TestHookSecretsRedact replaces every value, short ones included.
func TestHookSecretsRedact(t *testing.T) {
	h := &HookSecrets{values: map[string]secret.Value{
		"A": secret.New([]byte("abc"), secret.Origin{}),
		"B": secret.New([]byte("long-value-abc"), secret.Origin{}),
	}}
	got := h.Redact("x abc y long-value-abc z")
	if strings.Contains(got, "abc") {
		t.Errorf("Redact left a value: %q", got)
	}

	// A multi-line value is replaced line by line too, since output is
	// redacted a line at a time.
	h = &HookSecrets{values: map[string]secret.Value{
		"PEM": secret.New([]byte("first-line-of-key\nsecond-line-of-key"), secret.Origin{}),
	}}
	if got := h.Redact("only second-line-of-key here"); strings.Contains(got, "second-line-of-key") {
		t.Errorf("Redact left one line of a multi-line value: %q", got)
	}
}

// TestResolveHookSecretsPersonalParseErrorQuotesNothing: a personal config
// that doesn't parse is reported by line only, never by the text the parser
// stopped at, which may be a value.
func TestResolveHookSecretsPersonalParseErrorQuotesNothing(t *testing.T) {
	isolateHookEnv(t)
	cfg := parseHookConfig(t, `
[env.secrets.optional]
STORE_ACCESS_KEY = "the store's access key"
`)
	gDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(gDir, GlobalConfigOverrideFile), []byte(`
[global.env.secrets]
STORE_ACCESS_KEY = fake-unquoted-value-9d2e
`), 0o600); err != nil {
		t.Fatal(err)
	}
	h := ResolveHookSecrets(context.Background(), HookSecretsRequest{
		Names: []string{"STORE_ACCESS_KEY"}, Config: cfg, GlobalConfigDir: gDir,
		Registry: vault.NewRegistry(), SkipCredentialSync: true,
	})
	if strings.Contains(h.Problem, "9d2e") || strings.Contains(h.Problem, "fake-unquoted") {
		t.Errorf("the problem quotes the personal config's text: %q", h.Problem)
	}
	if !strings.Contains(h.Problem, "the personal config could not be parsed (line 3)") {
		t.Errorf("the problem doesn't give the line: %q", h.Problem)
	}
}

// TestWithOverlaySecretsBaseKeyWins: the overlay fills only a key the
// workspace config doesn't have, even when the workspace's own value is
// empty, as apply's MergeWorkspaceOverlay does.
func TestWithOverlaySecretsBaseKeyWins(t *testing.T) {
	cfg := &config.WorkspaceConfig{}
	cfg.Env.Secrets.Values = map[string]config.MaybeSecret{"EMPTY_IN_BASE": {}}
	got := withOverlaySecrets(cfg, map[string]config.MaybeSecret{
		"EMPTY_IN_BASE":   {Plain: "overlay"},
		"ONLY_IN_OVERLAY": {Plain: "overlay"},
	})
	if v := got.Env.Secrets.Values["EMPTY_IN_BASE"]; v.Plain != "" {
		t.Errorf("the overlay replaced a key the workspace config has: %q", v.Plain)
	}
	if v := got.Env.Secrets.Values["ONLY_IN_OVERLAY"]; v.Plain != "overlay" {
		t.Errorf("the overlay didn't fill a key the workspace config lacks")
	}
}
