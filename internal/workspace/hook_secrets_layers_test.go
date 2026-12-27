package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/secret"
	"github.com/tsukumogami/niwa/internal/vault"
)

// The workspace's and the personal value of one key differ, so a test can tell
// which credential a name got.
const (
	teamValue     = "fake-team-value-4c1d"
	personalValue = "fake-personal-value-8e2f"
)

// teamAndMine gives A_KEY and B_KEY a value from the workspace's vault.
const teamAndMine = `
[vault.providers.team]
kind = "hookproject"
project = "team"

[env.secrets]
A_KEY = "vault://team/a"
B_KEY = "vault://team/b"
`

// myAKey is a personal config that names only A_KEY.
const myAKey = `
[global.vault.provider]
kind = "hookproject"
project = "mine"

[global.env.secrets]
A_KEY = "vault://a"
`

func refusedAccess() error {
	return vault.Classify(errors.New("fake-provider-text"), vault.FailureClass{Class: vault.ClassAnswered, HTTPStatus: 403})
}

func signedOut() error {
	return vault.Classify(errors.New("fake-provider-text"), vault.FailureClass{Class: vault.ClassUnauthenticated, Reason: vault.ReasonLoggedOut})
}

// writePersonalConfig writes body as the personal config of a new directory.
func writePersonalConfig(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, GlobalConfigOverrideFile), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// resolveLayers resolves A_KEY and B_KEY from the workspace config team and
// the personal config in personalDir.
func resolveLayers(t *testing.T, v projectVault, team, personalDir string) *HookSecrets {
	t.Helper()
	reg := vault.NewRegistry()
	if err := reg.Register(v); err != nil {
		t.Fatal(err)
	}
	return ResolveHookSecrets(context.Background(), HookSecretsRequest{
		Names: []string{"A_KEY", "B_KEY"}, Config: parseHookConfig(t, team), GlobalConfigDir: personalDir,
		Timeout: time.Second, Registry: reg, SkipCredentialSync: true,
	})
}

// assertLayers checks the value of A_KEY and B_KEY, and what is said of those
// without one.
func assertLayers(t *testing.T, h *HookSecrets, a, b, missing string) {
	t.Helper()
	got := secretEnvMap(h, []string{"A_KEY", "B_KEY"})
	if got["A_KEY"] != a || got["B_KEY"] != b {
		t.Errorf("A_KEY = %q and B_KEY = %q, want %q and %q", got["A_KEY"], got["B_KEY"], a, b)
	}
	if h.Describe(h.Missing) != missing {
		t.Errorf("missing is\n  %s\nwant\n  %s", h.Describe(h.Missing), missing)
	}
}

var teamAnswers = projectAnswer{values: map[string]string{"a": teamValue, "b": teamValue}}

// The personal config wins for a name it sets. When its vault gives no value,
// the workspace's isn't used in its place, and the name says why. A name it
// doesn't set keeps the workspace's value.
func TestResolveHookSecretsNeverFallsBelowALayerThatWins(t *testing.T) {
	for _, c := range []struct {
		name  string
		mine  projectAnswer
		cause MissingSecretCause
	}{
		{"refused", projectAnswer{errs: map[string]error{"a": refusedAccess()}}, CauseSecretRefused},
		{"timed out", projectAnswer{delay: time.Minute}, CauseSecretTimedOut},
		{"signed out", projectAnswer{errs: map[string]error{"a": signedOut()}}, CauseSecretLoggedOut},
		{"unknown failure", projectAnswer{errs: map[string]error{"a": errors.New("fake-provider-text")}}, CauseSecretOther},
		// As in apply, which leaves the name without a value too.
		{"no such key", projectAnswer{}, CauseSecretNotFound},
	} {
		t.Run(c.name, func(t *testing.T) {
			isolateHookEnv(t)
			h := resolveLayers(t, projectVault{"team": teamAnswers, "mine": c.mine}, teamAndMine, writePersonalConfig(t, myAKey))
			assertLayers(t, h, "", teamValue, "A_KEY ("+string(c.cause)+")")
		})
	}
}

// With an answer, or a stored value for its own project, the personal config
// gives the value.
func TestResolveHookSecretsUsesThePersonalValue(t *testing.T) {
	t.Run("answered", func(t *testing.T) {
		isolateHookEnv(t)
		h := resolveLayers(t, projectVault{"team": teamAnswers, "mine": {values: map[string]string{"a": personalValue}}},
			teamAndMine, writePersonalConfig(t, myAKey))
		assertLayers(t, h, personalValue, teamValue, "")
	})
	t.Run("stored", func(t *testing.T) {
		isolateHookEnv(t)
		storeProjectValue(t, "mine", "a", personalValue)
		h := resolveLayers(t, projectVault{"team": teamAnswers, "mine": {delay: time.Minute}},
			teamAndMine, writePersonalConfig(t, myAKey))
		assertLayers(t, h, personalValue, teamValue, "")
	})
}

// A personal config that can't be read may name any key, so every listed name
// is missing and no vault is asked.
func TestResolveHookSecretsWithoutAReadablePersonalConfig(t *testing.T) {
	unparseable := writePersonalConfig(t, "[global.env.secrets]\nA_KEY = unquoted")
	unreadable := t.TempDir()
	if err := os.Mkdir(filepath.Join(unreadable, GlobalConfigOverrideFile), 0o755); err != nil {
		t.Fatal(err)
	}
	tooDeep := writePersonalConfig(t, pastTOMLLimits["too deep"].content)
	tooLarge := writePersonalConfig(t, pastTOMLLimits["too large"].content)
	for _, c := range []struct{ name, dir, problem string }{
		{"unparseable", unparseable, "the personal config could not be parsed (line 2)"},
		{"unreadable", unreadable, "the personal config could not be read"},
		{"too deep", tooDeep, pastTOMLLimits["too deep"].words},
		{"too large", tooLarge, pastTOMLLimits["too large"].words},
	} {
		t.Run(c.name, func(t *testing.T) {
			isolateHookEnv(t)
			f := &recordingFactory{values: map[string]string{"a": teamValue, "b": teamValue}}
			h := ResolveHookSecrets(context.Background(), HookSecretsRequest{
				Names:           []string{"A_KEY", "B_KEY"},
				Config:          parseHookConfig(t, strings.ReplaceAll(teamAndMine, "hookproject", "hookrec")),
				GlobalConfigDir: c.dir, Registry: newRecordingRegistry(t, f), SkipCredentialSync: true,
			})
			assertLayers(t, h, "", "", "A_KEY, B_KEY ("+string(CauseSecretUnreadable)+")")
			if !strings.Contains(h.Problem, c.problem) {
				t.Errorf("problem = %q, want it to say %q", h.Problem, c.problem)
			}
			if got := f.askedKeys(); len(got) != 0 {
				t.Errorf("a vault was asked for %v", got)
			}
		})
	}
}

// What apply passes over stays passed over: no personal config at all, or one
// that doesn't name the key.
func TestResolveHookSecretsPassesOverAPersonalConfigThatSaysNothing(t *testing.T) {
	for name, dir := range map[string]string{
		"no file":        t.TempDir(),
		"no such name":   writePersonalConfig(t, strings.ReplaceAll(myAKey, "A_KEY", "OTHER_KEY")),
		"another's name": writePersonalConfig(t, strings.ReplaceAll(myAKey, "[global.env.secrets]", "[workspaces.another-one.env.secrets]")),
	} {
		t.Run(name, func(t *testing.T) {
			isolateHookEnv(t)
			h := resolveLayers(t, projectVault{"team": teamAnswers, "mine": {errs: map[string]error{"a": refusedAccess()}}}, teamAndMine, dir)
			assertLayers(t, h, teamValue, teamValue, "")
		})
	}
}

// A key [vault].team_only locks stops the whole personal config, as it stops
// apply, so none of the names it sets gets the workspace's value.
func TestResolveHookSecretsHoldsEveryPersonalNameBehindALockedKey(t *testing.T) {
	isolateHookEnv(t)
	team := "\n[vault]\nteam_only = [\"A_KEY\"]\n" + teamAndMine
	personal := writePersonalConfig(t, myAKey+"B_KEY = \"vault://b\"\n")
	h := resolveLayers(t, projectVault{"team": teamAnswers, "mine": {values: map[string]string{"a": personalValue, "b": personalValue}}}, team, personal)
	assertLayers(t, h, "", "", "A_KEY, B_KEY ("+string(CauseSecretOther)+")")
	if !strings.Contains(h.Problem, "locked by [vault].team_only") {
		t.Errorf("problem = %q, want it to name the lock", h.Problem)
	}
}

// Within the workspace config a [claude.env.secrets] entry wins over an
// [env.secrets] one, also when it has no value to give.
func TestResolveHookSecretsClaudeEntryDecidesWithoutAValue(t *testing.T) {
	isolateHookEnv(t)
	team := teamAndMine + "\n[claude.env.secrets]\nA_KEY = \"vault://team/absent\"\n"
	h := resolveLayers(t, projectVault{"team": teamAnswers}, team, "")
	assertLayers(t, h, "", teamValue, "A_KEY ("+string(CauseSecretNotFound)+")")
}

// The workspace overlay only fills gaps. One that can't be read takes no value
// from the workspace config, and only a name nothing else gives says so.
func TestResolveHookSecretsUnreadableOverlayLeavesTheWorkspacesValues(t *testing.T) {
	isolateHookEnv(t)
	root := t.TempDir()
	if err := SaveState(root, &InstanceState{OverlayURL: recordedOverlayURL}); err != nil {
		t.Fatal(err)
	}
	placeOverlayClone(t, recordedOverlayURL, "[env.secrets]\nB_KEY = unquoted")
	reg := vault.NewRegistry()
	if err := reg.Register(projectVault{"team": teamAnswers}); err != nil {
		t.Fatal(err)
	}
	team := strings.Replace(teamAndMine, "B_KEY = \"vault://team/b\"\n", "", 1)
	h := ResolveHookSecrets(context.Background(), HookSecretsRequest{
		Names: []string{"A_KEY", "B_KEY"}, Config: parseHookConfig(t, team), WorkspaceRoot: root,
		Timeout: time.Second, Registry: reg, SkipCredentialSync: true,
	})
	assertLayers(t, h, teamValue, "", "B_KEY ("+string(CauseSecretUnreadable)+")")
}

// A refusal ends its layer's walk, so a sibling's stored value goes unused:
// nothing says it was used, and the sibling names what stopped it.
func TestResolveHookSecretsUnusedStoredValuesGiveNoNotice(t *testing.T) {
	t.Run("behind a refusal", func(t *testing.T) {
		for range 5 {
			isolateHookEnv(t)
			storeProjectValue(t, "slow", "shared-key", teamValue)
			h := resolveProjects(t, projectVault{
				"slow": {delay: time.Minute},
				"fast": {errs: map[string]error{"shared-key": refusedAccess()}},
			}, 500*time.Millisecond, twoProjects, "FROM_SLOW", "FROM_FAST")
			want := "FROM_FAST (" + string(CauseSecretRefused) + "), FROM_SLOW (" + string(CauseSecretStopped) + ")"
			if h.Describe(h.Missing) != want {
				t.Fatalf("missing is\n  %s\nwant\n  %s", h.Describe(h.Missing), want)
			}
			if len(h.Stale) != 0 {
				t.Fatalf("stale notices for a value no name got: %q", h.Stale)
			}
		}
	})
	t.Run("under a personal value", func(t *testing.T) {
		isolateHookEnv(t)
		storeProjectValue(t, "team", "a", teamValue)
		team := strings.Replace(teamAndMine, "B_KEY = \"vault://team/b\"\n", "", 1)
		h := resolveLayers(t, projectVault{
			"team": {errs: map[string]error{"a": signedOut()}},
			"mine": {values: map[string]string{"a": personalValue}},
		}, team, writePersonalConfig(t, myAKey))
		assertLayers(t, h, personalValue, "", "B_KEY ("+string(CauseSecretNoValue)+")")
		if len(h.Stale) != 0 {
			t.Errorf("stale notices for a value no name got: %q", h.Stale)
		}
	})
}

// lateClient is a backend whose client can't start once its time has ended,
// which it reports as a client that isn't installed.
type lateClient struct{ projectVault }

func (l lateClient) Open(ctx context.Context, cfg vault.ProviderConfig) (vault.Provider, error) {
	p, err := l.projectVault.Open(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return lateProvider{p.(projectProvider)}, nil
}

type lateProvider struct{ projectProvider }

func (lateProvider) Resolve(ctx context.Context, _ vault.Ref) (secret.Value, vault.VersionToken, error) {
	<-ctx.Done()
	return secret.Value{}, vault.VersionToken{}, fmt.Errorf("%w: %w", vault.ErrClientNotInstalled, ctx.Err())
}

// Running out of time isn't a missing client: the stored value is used.
func TestResolveHookSecretsCutOffClientStartCountsAsTimedOut(t *testing.T) {
	isolateHookEnv(t)
	storeProjectValue(t, "slow", "shared-key", "fake-stored-late-6d")
	reg := vault.NewRegistry()
	if err := reg.Register(lateClient{projectVault{}}); err != nil {
		t.Fatal(err)
	}
	h := ResolveHookSecrets(context.Background(), HookSecretsRequest{
		Names: []string{"FROM_SLOW"}, Config: parseHookConfig(t, twoProjects), Timeout: 500 * time.Millisecond,
		Registry: reg, SkipCredentialSync: true,
	})
	if got := secretEnvMap(h, []string{"FROM_SLOW"})["FROM_SLOW"]; got != "fake-stored-late-6d" {
		t.Errorf("the stored value wasn't used: missing %s", h.Describe(h.Missing))
	}

	for name, c := range map[string]struct {
		err  error
		want bool
	}{
		"client stopped at the deadline": {fmt.Errorf("%w: %w", vault.ErrClientNotInstalled, context.DeadlineExceeded), true},
		"client stopped by the caller":   {fmt.Errorf("%w: %w", vault.ErrClientNotInstalled, context.Canceled), true},
		"client really missing":          {vault.ErrClientNotInstalled, false},
		"no such key":                    {vault.ErrKeyNotFound, false},
		"classified":                     {refusedAccess(), false},
		"no error":                       {nil, false},
	} {
		if got := cutOff(c.err); got != c.want {
			t.Errorf("%s: cut off = %v, want %v", name, got, c.want)
		}
	}
}

// A value a vault gave and no name got stays out of niwa's words too, whether
// another key's error quotes it or the caller has a text redacted.
func TestResolveHookSecretsRedactsValuesNoNameGot(t *testing.T) {
	isolateHookEnv(t)
	h := resolveLayers(t, projectVault{"team": {
		values: map[string]string{"a": teamValue},
		errs:   map[string]error{"b": errors.New("fake-provider-text quoting " + teamValue)},
	}}, teamAndMine, "")
	if len(h.values) != 0 {
		t.Fatalf("resolved %d names; the test needs a value no name got", len(h.values))
	}
	if !strings.Contains(h.Problem, "fake-provider-text") || strings.Contains(h.Problem, teamValue) {
		t.Errorf("problem = %q, want the vault's text without the value", h.Problem)
	}
	if got := h.Redact("<" + teamValue + ">"); got != "<***>" {
		t.Errorf("Redact gave %q", got)
	}
	if !h.Holds(teamValue, 4) {
		t.Error("Holds doesn't know the value")
	}
}

// A personal [claude.env.secrets] entry decides over the workspace's in either
// table when its vault refuses.
func TestResolveHookSecretsPersonalClaudeEntryDecidesWithoutAValue(t *testing.T) {
	isolateHookEnv(t)
	team := teamAndMine + "\n[claude.env.secrets]\nA_KEY = \"vault://team/b\"\n"
	personal := writePersonalConfig(t, strings.ReplaceAll(myAKey, "[global.env.secrets]", "[global.claude.env.secrets]"))
	h := resolveLayers(t, projectVault{"team": teamAnswers, "mine": {errs: map[string]error{"a": refusedAccess()}}}, team, personal)
	assertLayers(t, h, "", teamValue, "A_KEY ("+string(CauseSecretRefused)+")")
}

// A personal vault niwa can't open gives nothing, and the workspace's value
// isn't used for the name it would have given.
func TestResolveHookSecretsPersonalVaultThatCannotBeOpened(t *testing.T) {
	isolateHookEnv(t)
	personal := writePersonalConfig(t, strings.ReplaceAll(myAKey, "hookproject", "no-such-kind"))
	h := resolveLayers(t, projectVault{"team": teamAnswers}, teamAndMine, personal)
	assertLayers(t, h, "", teamValue, "A_KEY ("+string(CauseSecretOther)+")")
}

// An unreadable overlay could not have given a name the workspace config
// already has, so an empty entry there is what the reason names.
func TestResolveHookSecretsEmptyEntryBesideAnUnreadableOverlay(t *testing.T) {
	isolateHookEnv(t)
	root := t.TempDir()
	if err := SaveState(root, &InstanceState{OverlayURL: recordedOverlayURL}); err != nil {
		t.Fatal(err)
	}
	placeOverlayClone(t, recordedOverlayURL, "[env.secrets]\nB_KEY = unquoted")
	h := ResolveHookSecrets(context.Background(), HookSecretsRequest{
		Names: []string{"A_KEY", "B_KEY"}, Config: parseHookConfig(t, "[env.secrets]\nA_KEY = \"\"\n"),
		WorkspaceRoot: root, Timeout: time.Second, SkipCredentialSync: true,
	})
	assertLayers(t, h, "", "", "A_KEY ("+string(CauseSecretNoValue)+"), B_KEY ("+string(CauseSecretUnreadable)+")")
}
