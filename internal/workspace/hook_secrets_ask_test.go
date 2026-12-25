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
//
// Of 100ms, only 20 are left for reading the stored value, and a machine that
// stalls can miss them through no fault of niwa's. So a first try that ends
// without the value is made once more, but only when the machine was measured
// to stall for 10ms or more during it. Nothing else gets a second try: not a
// missing value without such a stall, a wrong value, a wrong notice, or a call
// that outlasts its limit by far.
//
// Don't rely on this test for the time held back for stored values: with none
// held back, a try can still get the value, and the test then passes.
// TestHookSecretsAskTimeFollowsTheLimit checks that time itself.
func TestResolveHookSecretsServesStoredValuesWithinAShortLimit(t *testing.T) {
	isolateHookEnv(t)
	const stored, limit = "fake-stored-short-7b", 100 * time.Millisecond
	const tries, excusingStall = 2, 10 * time.Millisecond
	storeProjectValue(t, "slow", "shared-key", stored)
	var missed []string
	for range tries {
		stalled := longestStall()
		start := time.Now()
		h := resolveProjects(t, projectVault{"slow": {delay: time.Minute}}, limit, twoProjects, "FROM_SLOW")
		took := time.Since(start)
		stall := stalled()
		if took > 2*time.Second {
			t.Fatalf("resolution took %s with a limit of %s", took, limit)
		}
		got := secretEnvMap(h, []string{"FROM_SLOW"})["FROM_SLOW"]
		if got == "" {
			missed = append(missed, fmt.Sprintf("took %s, longest stall %s, missing %v (%s)", took, stall, h.Missing, h.CausesOf(h.Missing)))
			if stall < excusingStall {
				break
			}
			continue
		}
		if got != stored {
			t.Fatalf("a value of %d bytes was used, not the stored one", len(got))
		}
		if len(h.Stale) != 1 || !strings.Contains(h.Stale[0], "using stored values that may be stale for hookproject project slow") ||
			!strings.Contains(h.Stale[0], "timed out") {
			t.Errorf("stale notices = %q", h.Stale)
		}
		return
	}
	t.Errorf("the stored value wasn't used within %s; tries made: %d\n%s", limit, len(missed), strings.Join(missed, "\n"))
}

// longestStall wakes every millisecond until the returned function is called,
// which gives the longest time a wake-up came late. Its clock starts when its
// goroutine first runs, so a wait before that isn't counted, and it sees only
// late timers: a slow disk or a slow provider doesn't show. Ten milliseconds
// late is half of the 20 that a limit of 100 ms leaves for the stored value,
// enough to have cost the try its value on a busy machine.
func longestStall() func() time.Duration {
	stop, longest := make(chan struct{}), make(chan time.Duration)
	go func() {
		var most time.Duration
		for last := time.Now(); ; {
			select {
			case <-stop:
				longest <- max(most, time.Since(last)-time.Millisecond)
				return
			case <-time.After(time.Millisecond):
				now := time.Now()
				most, last = max(most, now.Sub(last)-time.Millisecond), now
			}
		}
	}()
	return func() time.Duration { close(stop); return <-longest }
}

// A slow provider costs only its own keys, whichever is asked for first: the
// other provider's value is fresh, and says nothing about being stale.
func TestResolveHookSecretsSlowProviderLeavesTheOthersFresh(t *testing.T) {
	const slowFirst = `
[vault.providers.slow]
kind = "hookproject"
project = "slow"

[vault.providers.fast]
kind = "hookproject"
project = "fast"

[env.secrets]
A_FROM_SLOW = "vault://slow/shared-key"
B_FROM_FAST = "vault://fast/shared-key"
C_FROM_SLOW = "vault://slow/shared-key"
`
	isolateHookEnv(t)
	storeProjectValue(t, "slow", "shared-key", "fake-stored-slow-1a")
	storeProjectValue(t, "fast", "shared-key", "fake-stored-fast-2b")
	names := []string{"A_FROM_SLOW", "B_FROM_FAST", "C_FROM_SLOW"}
	h := resolveProjects(t, projectVault{
		"slow": {delay: time.Minute},
		"fast": {delay: 50 * time.Millisecond, values: map[string]string{"shared-key": "fake-fresh-fast-3c"}},
	}, 500*time.Millisecond, slowFirst, names...)
	want := map[string]string{"A_FROM_SLOW": "fake-stored-slow-1a", "B_FROM_FAST": "fake-fresh-fast-3c", "C_FROM_SLOW": "fake-stored-slow-1a"}
	if got := secretEnvMap(h, names); !maps.Equal(got, want) {
		t.Errorf("resolved %v, want %v", got, want)
	}
	if len(h.Stale) != 1 || !strings.Contains(h.Stale[0], "project slow") {
		t.Errorf("stale notices = %q, want one, for the slow project", h.Stale)
	}
}

// Nor does a slow provider change what another one answered: a key that
// provider says it doesn't have is still missing for that reason, and its
// stored value isn't used.
func TestResolveHookSecretsBelievesTheProviderBesideASlowOne(t *testing.T) {
	isolateHookEnv(t)
	storeProjectValue(t, "fast", "shared-key", "fake-stored-fast-2b")
	body := strings.NewReplacer("FROM_SLOW", "A_SLOW", "FROM_FAST", "B_FAST").Replace(twoProjects)
	h := resolveProjects(t, projectVault{"slow": {delay: time.Minute}, "fast": {}}, 300*time.Millisecond, body, "A_SLOW", "B_FAST")
	want := "A_SLOW (" + string(CauseSecretTimedOut) + "), B_FAST (" + string(CauseSecretNotFound) + ")"
	if got := h.Describe(h.Missing); got != want || len(h.values) != 0 {
		t.Errorf("resolved %d and described as\n  %s\nwant\n  %s", len(h.values), got, want)
	}
}

// openStall is a backend that hangs before there is a provider to ask, and
// ignores its context.
type openStall chan struct{}

func (openStall) Kind() string { return "hookproject" }
func (o openStall) Open(context.Context, vault.ProviderConfig) (vault.Provider, error) {
	<-o
	return nil, errors.New("released")
}

// Whatever hangs outside the providers' own calls still ends with the limit.
func TestResolveHookSecretsEndsWhenOpeningAProviderHangs(t *testing.T) {
	isolateHookEnv(t)
	hang := make(openStall)
	t.Cleanup(func() { close(hang) })
	reg := vault.NewRegistry()
	if err := reg.Register(hang); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	h := ResolveHookSecrets(context.Background(), HookSecretsRequest{
		Names: []string{"FROM_SLOW"}, Config: parseHookConfig(t, twoProjects), Timeout: 100 * time.Millisecond,
		Registry: reg, SkipCredentialSync: true,
	})
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("resolution took %s with a 100ms limit", took)
	}
	if want := "FROM_SLOW (" + string(CauseSecretAbandoned) + ")"; h.Describe(h.Missing) != want || !strings.Contains(h.Problem, "longer than 100ms") {
		t.Errorf("described as %q with problem %q", h.Describe(h.Missing), h.Problem)
	}
}

// A personal config that can't be parsed may hold the value, so the name isn't
// said to have none; and a key only the personal layer supplies gets that
// layer's cause.
func TestDescribeFromThePersonalLayer(t *testing.T) {
	const declared = `
[env.secrets.optional]
A_KEY = "supplied by each person"
`
	for _, c := range []struct {
		name, personal string
		cause          MissingSecretCause
	}{
		{"unreadable", "[global.env.secrets]\nA_KEY = unquoted", CauseSecretUnreadable},
		{"no such key", "[global.vault.provider]\nkind = \"hookproject\"\nproject = \"mine\"\n\n[global.env.secrets]\nA_KEY = \"vault://absent\"", CauseSecretNotFound},
	} {
		t.Run(c.name, func(t *testing.T) {
			isolateHookEnv(t)
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, GlobalConfigOverrideFile), []byte(c.personal), 0o600); err != nil {
				t.Fatal(err)
			}
			reg := vault.NewRegistry()
			if err := reg.Register(projectVault{}); err != nil {
				t.Fatal(err)
			}
			h := ResolveHookSecrets(context.Background(), HookSecretsRequest{
				Names: []string{"A_KEY"}, Config: parseHookConfig(t, declared), GlobalConfigDir: dir,
				Timeout: time.Second, Registry: reg, SkipCredentialSync: true,
			})
			if want := "A_KEY (" + string(c.cause) + ")"; h.Describe(h.Missing) != want {
				t.Errorf("described as %q, want %q", h.Describe(h.Missing), want)
			}
		})
	}
}

// A value is used only for the project and the key it was stored for.
func TestResolveHookSecretsNeverServesAnotherProjectsOrKeysValue(t *testing.T) {
	isolateHookEnv(t)
	storeProjectValue(t, "fast", "shared-key", "fake-stored-fast-2b")
	storeProjectValue(t, "slow", "other-key", "fake-stored-other-4d")
	h := resolveProjects(t, projectVault{"slow": {delay: time.Minute}}, 200*time.Millisecond, twoProjects, "FROM_SLOW")
	if len(h.values) != 0 || len(h.Stale) != 0 {
		t.Errorf("resolved %d names with stale notices %q; nothing was stored for this one", len(h.values), h.Stale)
	}
	if want := "FROM_SLOW (" + string(CauseSecretTimedOut) + ")"; h.Describe(h.Missing) != want {
		t.Errorf("described as %q, want %q", h.Describe(h.Missing), want)
	}
}

// Each missing key gets its own cause, the same way every time, and a value
// no environment can carry counts as missing.
func TestDescribeGroupsNamesByCause(t *testing.T) {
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
		if got := h.Describe(h.Missing); got != want {
			t.Fatalf("described as\n  %s\nwant\n  %s", got, want)
		}
	}
}

// Another workspace's block in the personal config is no business of this one:
// its key isn't asked for, and doesn't cost this workspace its own value.
func TestResolveHookSecretsSkipsAnotherWorkspacesPersonalBlock(t *testing.T) {
	isolateHookEnv(t)
	cfg := parseHookConfig(t, `
[env.secrets.optional]
A_KEY = "supplied by each person"
`)
	dir := t.TempDir()
	body := `[global.vault.provider]
kind = "hookrec"

[workspaces.` + cfg.Workspace.Name + `.env.secrets]
A_KEY = "vault://ours"

[workspaces.another-one.env.secrets]
A_KEY = "vault://theirs"
`
	if err := os.WriteFile(filepath.Join(dir, GlobalConfigOverrideFile), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	f := &recordingFactory{values: map[string]string{"ours": "fake-ours-1a", "theirs": "fake-theirs-2b"}}
	h := ResolveHookSecrets(context.Background(), HookSecretsRequest{
		Names: []string{"A_KEY"}, Config: cfg, GlobalConfigDir: dir,
		Registry: newRecordingRegistry(t, f), SkipCredentialSync: true,
	})
	if got := secretEnvMap(h, []string{"A_KEY"})["A_KEY"]; got != "fake-ours-1a" {
		t.Errorf("resolved %q, want this workspace's value; problem %q", got, h.Problem)
	}
	if got := f.askedKeys(); !slices.Equal(got, []string{"ours"}) {
		t.Errorf("the vault was asked for %v, want only this workspace's key", got)
	}
}

// A refusal stops its whole layer. A key the vault answered for says another
// key stopped it, and one with a failure of its own says that, the same way
// every time.
func TestDescribeAfterARefusalIsTheSameEveryTime(t *testing.T) {
	isolateHookEnv(t)
	refused := vault.Classify(errors.New("fake-provider-text"), vault.FailureClass{Class: vault.ClassAnswered, HTTPStatus: 403})
	body := `
[vault.providers.team]
kind = "hookproject"
project = "team"

[env.secrets]
A_KEY = "vault://team/a"
B_KEY = "vault://team/b"
C_KEY = "vault://team/c"
D_KEY = "vault://team/d"
`
	want := "A_KEY, D_KEY (" + string(CauseSecretStopped) + "), B_KEY (" + string(CauseSecretRefused) + "), C_KEY (" + string(CauseSecretNotFound) + ")"
	for range 20 {
		h := resolveProjects(t, projectVault{"team": {values: map[string]string{"a": "fake-value-a", "d": "fake-value-d"}, errs: map[string]error{"b": refused}}},
			time.Second, body, "A_KEY", "B_KEY", "C_KEY", "D_KEY")
		if got := h.Describe(h.Missing); got != want {
			t.Fatalf("described as\n  %s\nwant\n  %s", got, want)
		}
		if h.Problem != "" {
			t.Fatalf("the refusal's cause says it all, and the problem adds %q", h.Problem)
		}
	}
}
