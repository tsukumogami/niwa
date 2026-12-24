package workspace

import (
	"context"
	"errors"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/secret"
	"github.com/tsukumogami/niwa/internal/vault"
	"github.com/tsukumogami/niwa/internal/vault/store"
)

// projectVault opens one provider for each project, which answers as that
// project's entry says: after its delay, with its values or its error. Its
// values can be stored, each project under an identity of its own.
type projectVault map[string]projectAnswer

type projectAnswer struct {
	delay  time.Duration
	values map[string]string
	errs   map[string]error
}

func (projectVault) Kind() string { return "hookproject" }

func (v projectVault) Open(_ context.Context, cfg vault.ProviderConfig) (vault.Provider, error) {
	name, _ := cfg["name"].(string)
	project, _ := cfg["project"].(string)
	return projectProvider{projectAnswer: v[project], name: name, project: project}, nil
}

type projectProvider struct {
	projectAnswer
	name, project string
}

func (p projectProvider) Name() string { return p.name }
func (projectProvider) Kind() string   { return "hookproject" }
func (projectProvider) Close() error   { return nil }

func projectIdentity(project string) vault.Identity {
	return vault.Identity{Kind: "hookproject", APIDomain: "https://vault.example", ProjectID: project, Environment: "dev", FolderPath: "/"}
}

func (p projectProvider) StoreIdentity(vault.Ref) (vault.Identity, bool) {
	return projectIdentity(p.project), true
}

func (p projectProvider) Resolve(ctx context.Context, ref vault.Ref) (secret.Value, vault.VersionToken, error) {
	select {
	case <-time.After(p.delay):
	case <-ctx.Done():
		return secret.Value{}, vault.VersionToken{}, ctx.Err()
	}
	if err := p.errs[ref.Key]; err != nil {
		return secret.Value{}, vault.VersionToken{}, err
	}
	v, ok := p.values[ref.Key]
	if !ok {
		return secret.Value{}, vault.VersionToken{}, vault.ErrKeyNotFound
	}
	return secret.New([]byte(v), secret.Origin{ProviderName: p.name, Key: ref.Key}), vault.VersionToken{Token: "t"}, nil
}

func storeProjectValue(t *testing.T, project, key, value string) {
	t.Helper()
	dir, err := store.Dir()
	if err != nil {
		t.Fatal(err)
	}
	put := map[string]store.Entry{key: {Value: []byte(value), ResolvedAt: time.Now().Add(-time.Hour), VersionToken: "v1"}}
	if err := store.Update(dir, vault.NormalizeIdentity(projectIdentity(project)), put, nil, false); err != nil {
		t.Fatal(err)
	}
}

func resolveProjects(t *testing.T, v projectVault, limit time.Duration, body string, names ...string) *HookSecrets {
	t.Helper()
	reg := vault.NewRegistry()
	if err := reg.Register(v); err != nil {
		t.Fatal(err)
	}
	return ResolveHookSecrets(context.Background(), HookSecretsRequest{
		Names: names, Config: parseHookConfig(t, body), Timeout: limit, Registry: reg, SkipCredentialSync: true,
	})
}

const twoProjects = `
[vault.providers.slow]
kind = "hookproject"
project = "slow"

[vault.providers.fast]
kind = "hookproject"
project = "fast"

[env.secrets]
FROM_SLOW = "vault://slow/shared-key"
FROM_FAST = "vault://fast/shared-key"
`

// The providers' share follows the limit, so a short limit still leaves some
// of itself for the stored values, and a long one gives up a second at most.
func TestHookSecretsAskTimeFollowsTheLimit(t *testing.T) {
	for limit, want := range map[time.Duration]time.Duration{
		DefaultHookSecretsTimeout: 4 * time.Second,
		time.Minute:               59 * time.Second,
		time.Second:               800 * time.Millisecond,
		50 * time.Millisecond:     40 * time.Millisecond,
		time.Millisecond:          800 * time.Microsecond,
	} {
		if got := hookSecretsAskTime(limit); got != want {
			t.Errorf("of %s the providers get %s, want %s", limit, got, want)
		}
	}
}

// A very short limit still reaches the stored value, and still ends.
func TestResolveHookSecretsServesStoredValuesWithinAShortLimit(t *testing.T) {
	isolateHookEnv(t)
	storeProjectValue(t, "slow", "shared-key", "fake-stored-short-7b")
	start := time.Now()
	h := resolveProjects(t, projectVault{"slow": {delay: time.Minute}}, 100*time.Millisecond, twoProjects, "FROM_SLOW")
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("resolution took %s with a 100ms limit", took)
	}
	if got := secretEnvMap(h, []string{"FROM_SLOW"})["FROM_SLOW"]; got != "fake-stored-short-7b" {
		t.Errorf("the stored value wasn't used: %d bytes, missing %v (%s)", len(got), h.Missing, h.MissingCauses())
	}
	if len(h.Stale) != 1 || !strings.Contains(h.Stale[0], "using stored values that may be stale for hookproject project slow") ||
		!strings.Contains(h.Stale[0], "timed out") {
		t.Errorf("stale notices = %q", h.Stale)
	}
}

// A slow provider costs only its own keys: a value another provider gave is
// fresh, and says nothing about being stale. The first provider asked is the
// one that answers, since keys are asked for in order.
func TestResolveHookSecretsSlowProviderLeavesTheOthersFresh(t *testing.T) {
	isolateHookEnv(t)
	storeProjectValue(t, "slow", "shared-key", "fake-stored-slow-1a")
	storeProjectValue(t, "fast", "shared-key", "fake-stored-fast-2b")
	h := resolveProjects(t, projectVault{
		"slow": {delay: time.Minute},
		"fast": {values: map[string]string{"shared-key": "fake-fresh-fast-3c"}},
	}, 300*time.Millisecond, twoProjects, "FROM_SLOW", "FROM_FAST")
	want := map[string]string{"FROM_SLOW": "fake-stored-slow-1a", "FROM_FAST": "fake-fresh-fast-3c"}
	if got := secretEnvMap(h, []string{"FROM_SLOW", "FROM_FAST"}); !maps.Equal(got, want) {
		t.Errorf("resolved %v, want %v", got, want)
	}
	if len(h.Stale) != 1 || !strings.Contains(h.Stale[0], "project slow") {
		t.Errorf("stale notices = %q, want one, for the slow project", h.Stale)
	}
}

// A value is used only for the project and the key it was stored for.
func TestResolveHookSecretsNeverServesAnotherProjectsOrKeysValue(t *testing.T) {
	isolateHookEnv(t)
	storeProjectValue(t, "fast", "shared-key", "fake-stored-fast-2b")
	storeProjectValue(t, "slow", "other-key", "fake-stored-other-4d")
	h := resolveProjects(t, projectVault{"slow": {delay: time.Minute}}, 200*time.Millisecond, twoProjects, "FROM_SLOW")
	if h.Resolved() != 0 || len(h.Stale) != 0 {
		t.Errorf("resolved %d names with stale notices %q; nothing was stored for this one", h.Resolved(), h.Stale)
	}
	if want := "FROM_SLOW (" + string(CauseSecretTimedOut) + ")"; h.DescribeMissing() != want {
		t.Errorf("described as %q, want %q", h.DescribeMissing(), want)
	}
}

// Each missing key gets its own cause, the same way every time, and a value
// no environment can carry counts as missing.
func TestDescribeMissingGroupsNamesByCause(t *testing.T) {
	isolateHookEnv(t)
	loggedOut := vault.Classify(errors.New("fake-provider-text"), vault.FailureClass{Class: vault.ClassUnauthenticated, Reason: vault.ReasonLoggedOut})
	body := `
[vault.providers.team]
kind = "hookproject"
project = "team"

[env.secrets]
A_KEY = "vault://team/a"
B_KEY = "vault://team/b"
C_KEY = "vault://team/c"
D_KEY = "vault://team/d"

[env.secrets.optional]
E_KEY = "declared, supplied by no layer here"
`
	want := "A_KEY, C_KEY (" + string(CauseSecretLoggedOut) + "), B_KEY (" + string(CauseSecretNotFound) + "), D_KEY (" +
		string(CauseSecretUnusable) + "), E_KEY (" + string(CauseSecretNoValue) + ")"
	for range 5 {
		h := resolveProjects(t, projectVault{"team": {
			values: map[string]string{"d": "fake\x00nul"},
			errs:   map[string]error{"a": loggedOut, "c": loggedOut},
		}}, time.Second, body, "D_KEY", "C_KEY", "B_KEY", "A_KEY", "E_KEY")
		if got := h.DescribeMissing(); got != want {
			t.Fatalf("described as\n  %s\nwant\n  %s", got, want)
		}
	}
}

// A refusal stops its whole layer. The keys it stopped read as refused too,
// and the key that stops it is the same one every time.
func TestDescribeMissingAfterARefusalIsTheSameEveryTime(t *testing.T) {
	isolateHookEnv(t)
	refused := vault.Classify(errors.New("fake-provider-text"), vault.FailureClass{Class: vault.ClassAnswered, HTTPStatus: 403})
	broken := errors.New("fake-provider-defect")
	body := `
[vault.providers.team]
kind = "hookproject"
project = "team"

[env.secrets]
A_KEY = "vault://team/a"
B_KEY = "vault://team/b"
C_KEY = "vault://team/c"
`
	want := "A_KEY, B_KEY, C_KEY (" + string(CauseSecretRefused) + ")"
	for range 20 {
		h := resolveProjects(t, projectVault{"team": {errs: map[string]error{"a": refused, "b": broken, "c": broken}}},
			time.Second, body, "A_KEY", "B_KEY", "C_KEY")
		if got := h.DescribeMissing(); got != want {
			t.Fatalf("described as\n  %s\nwant\n  %s", got, want)
		}
		if strings.Contains(h.DescribeMissing(), "fake-provider") {
			t.Fatal("a cause quotes the provider")
		}
	}
}
