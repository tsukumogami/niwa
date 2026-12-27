package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/secret"
	"github.com/tsukumogami/niwa/internal/vault"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// Here the workspace's vault answers for both keys, and the personal config
// names one of them too. Its value wins, so when it can't be had the
// workspace's may be the wrong credential to check a removal with.

const teamSecretValue = "fake-team-credential-3b7a90"

// twoVaults opens the workspace's vault, which gives teamSecretValue for every
// key, and the personal one, which refuses every key.
type twoVaults struct{}

func (twoVaults) Kind() string { return "hooktwo" }

func (twoVaults) Open(_ context.Context, cfg vault.ProviderConfig) (vault.Provider, error) {
	name, _ := cfg["name"].(string)
	project, _ := cfg["project"].(string)
	return twoVaultsProvider{name: name, project: project}, nil
}

type twoVaultsProvider struct {
	twoVaults
	name, project string
}

func (p twoVaultsProvider) Name() string { return p.name }
func (twoVaultsProvider) Close() error   { return nil }

func (p twoVaultsProvider) Resolve(_ context.Context, ref vault.Ref) (secret.Value, vault.VersionToken, error) {
	if p.project == "mine" {
		return secret.Value{}, vault.VersionToken{}, classified(vault.ClassAnswered, 0, 403)
	}
	return secret.New([]byte(teamSecretValue), secret.Origin{ProviderName: p.name, Key: ref.Key}), vault.VersionToken{Token: "t"}, nil
}

const teamVaultDecls = `
[vault.providers.team]
kind = "hooktwo"
project = "team"

[env.secrets]
STORE_ACCESS_KEY = "vault://team/store-access"
STORE_SECRET_KEY = "vault://team/store-secret"
`

const refusedPersonalConfig = `
[global.vault.provider]
kind = "hooktwo"
project = "mine"

[global.env.secrets]
STORE_ACCESS_KEY = "vault://store-access"
`

const unparseablePersonalConfig = `
[global.env.secrets]
STORE_ACCESS_KEY = unquoted
`

// personalCases are the personal configs that keep a value from the command,
// and what niwa says: missing goes into the reason, warned onto its own line.
var personalCases = []struct {
	name, personal, missing, warned string
}{
	{"vault refuses", refusedPersonalConfig,
		"STORE_ACCESS_KEY (" + string(workspace.CauseSecretRefused) + ")", ""},
	{"config can't be parsed", unparseablePersonalConfig,
		"STORE_ACCESS_KEY, STORE_SECRET_KEY (" + string(workspace.CauseSecretUnreadable) + ")",
		"the personal config could not be parsed (line 3)"},
}

// useTwoVaults resolves against twoVaults, with personal as the personal config
// in the test's own configuration directory, found the way niwa finds it. The
// caller has given the test that directory.
func useTwoVaults(t *testing.T, personal string) {
	t.Helper()
	reg := vault.NewRegistry()
	if err := reg.Register(twoVaults{}); err != nil {
		t.Fatal(err)
	}
	prev := removalpass.ResolveHookSecrets
	removalpass.ResolveHookSecrets = func(ctx context.Context, req workspace.HookSecretsRequest) *workspace.HookSecrets {
		req.Registry = reg
		req.SkipCredentialSync = true
		return workspace.ResolveHookSecrets(ctx, req)
	}
	t.Cleanup(func() { removalpass.ResolveHookSecrets = prev })
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	if personal == "" {
		return
	}
	dir, err := config.GlobalConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(dir, workspace.GlobalConfigOverrideFile), personal)
}

func assertNoTeamValue(t *testing.T, texts ...string) {
	t.Helper()
	for _, text := range texts {
		if strings.Contains(text, teamSecretValue) {
			t.Errorf("the workspace's value reached niwa's output:\n%s", text)
		}
	}
}

// assertCommandNotStarted fails when the command lengthsGate made wrote its log.
func assertCommandNotStarted(t *testing.T, log string) {
	t.Helper()
	if _, err := os.Stat(log); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the removal command was started with the value of a lower layer (its log: %v)", err)
	}
}

// The removal command isn't started with the workspace's value for a key the
// personal config may set: niwa cleanup names the key it couldn't read, and
// removes nothing.
func TestCleanupKeepsWhenThePersonalConfigCannotGiveItsSecret(t *testing.T) {
	for _, c := range personalCases {
		t.Run(c.name, func(t *testing.T) {
			f := newCleanupFixture(t)
			f.seed(t, tgtAlpha)
			useTwoVaults(t, c.personal)
			body, log := lengthsGate(t)
			appendConfigText(t, f.root, teamVaultDecls)
			appendBeforeRemoveConfig(t, f.root, body)

			out, errOut, err := f.run(t, "--json", tgtAlpha.sessionID)
			assertCommandNotStarted(t, log)
			_, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupRemovalGate)
			if doc.RemovalAnswer != clidoc.AnswerCouldNotCheck {
				t.Errorf("removal answer = %q, want %q", doc.RemovalAnswer, clidoc.AnswerCouldNotCheck)
			}
			if want := "keys with no value: " + c.missing; !strings.Contains(doc.Detail, want) {
				t.Errorf("the reason lacks %q:\n%s", want, doc.Detail)
			}
			if !strings.Contains(errOut, c.warned) {
				t.Errorf("no line says %q:\n%s", c.warned, errOut)
			}
			assertCleanupKeptAll(t, f, tgtAlpha)
			assertNoTeamValue(t, out, errOut, err.Error())
		})
	}
}

// The control: with no personal config the same command runs with the
// workspace's values, so what keeps it above is the personal config alone.
func TestCleanupUsesTheWorkspacesSecretsWithoutAPersonalConfig(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	useTwoVaults(t, "")
	body, log := lengthsGate(t)
	appendConfigText(t, f.root, teamVaultDecls)
	appendBeforeRemoveConfig(t, f.root, body)

	out, errOut, err := f.run(t, "--json", tgtAlpha.sessionID)
	if err != nil {
		t.Fatalf("cleanup failed: %v\n%s%s", err, out, errOut)
	}
	if got, want := readCleanupLog(t, log), fmt.Sprintf("%d %d\n", len(teamSecretValue), len(teamSecretValue)); got != want {
		t.Errorf("the command saw secrets of lengths %q, want %q", got, want)
	}
	assertNoTeamValue(t, out, errOut)
}

// A removal pass and its preview keep the instance too, for one reason.
func TestReapKeepsWhenThePersonalConfigCannotGiveItsSecret(t *testing.T) {
	for _, c := range personalCases {
		t.Run(c.name, func(t *testing.T) {
			probeRegistry(t, "")
			f := newPassFixture(t)
			t.Setenv("HOME", filepath.Dir(f.jobsDir))
			useTwoVaults(t, c.personal)
			body, log := lengthsGate(t)
			appendConfigText(t, f.root, teamVaultDecls)
			appendBeforeRemoveConfig(t, f.root, body)

			previewOut, previewErr, err := runReapCommand(t, f.root, "--verdict-only")
			if err != nil {
				t.Fatalf("niwa reap --verdict-only: %v\n%s", err, previewErr)
			}
			f.stderr.Reset()
			passOut, passErr, err := runReapCommand(t, f.root)
			if err != nil {
				t.Fatalf("niwa reap: %v\n%s", err, passErr)
			}
			assertCommandNotStarted(t, log)
			preview, pass := previewOut+previewErr, passOut+passErr+f.stderr.String()
			got, want := missingReasonIn(t, "the pass", pass), missingReasonIn(t, "the preview", preview)
			if got != want {
				t.Errorf("the pass says\n  %s\nand the preview\n  %s", got, want)
			}
			if !strings.Contains(got, "keys with no value: "+c.missing) {
				t.Errorf("the reason lacks %q:\n%s", c.missing, got)
			}
			if len(*f.destroyed) != 0 {
				t.Errorf("destroyed %v; a gate that couldn't check removes nothing", *f.destroyed)
			}
			assertNoTeamValue(t, preview, pass)
		})
	}
}

// The on-reap command still runs, without the value rather than with the
// workspace's, and the warning says so.
func TestOnReapRunsWithoutASecretThePersonalConfigCannotGive(t *testing.T) {
	n := len(teamSecretValue)
	lengths := map[string]string{"vault refuses": fmt.Sprintf("0 %d\n", n), "config can't be parsed": "0 0\n"}
	for _, c := range personalCases {
		t.Run(c.name, func(t *testing.T) {
			probeRegistry(t, "")
			root := setupHookWorkspace(t, true)
			useTwoVaults(t, c.personal)
			log := filepath.Join(t.TempDir(), "lengths.log")
			appendConfigText(t, root, teamVaultDecls)
			appendOnReapConfig(t, root, fmt.Sprintf(`command = "echo ${#STORE_ACCESS_KEY} ${#STORE_SECRET_KEY} >> '%s'"
secrets = ["STORE_ACCESS_KEY", "STORE_SECRET_KEY"]`, log))

			var buf bytes.Buffer
			if got := removalpass.NewOnReapStep(root, &buf).Run(removalpass.RemovedSession{SessionID: reapDeadSessionID, ReapKey: reapDeadSessionID}); got != removalpass.OnReapSucceeded {
				t.Fatalf("the run did not succeed: %s", buf.String())
			}
			if got := readCleanupLog(t, log); got != lengths[c.name] {
				t.Errorf("the command saw secrets of lengths %q, want %q", got, lengths[c.name])
			}
			names, cause, _ := strings.Cut(strings.TrimSuffix(c.missing, ")"), " (")
			out := buf.String()
			for _, want := range []string{"niwa: warning: on-reap: no value for " + names + " from the workspace's secrets (" + cause,
				c.warned, "the command runs without them"} {
				if !strings.Contains(out, want) {
					t.Errorf("the warning lacks %q:\n%s", want, out)
				}
			}
			assertNoTeamValue(t, out)
		})
	}
}

// onReapSecretsRequest is what an on-reap command listing STORE_ACCESS_KEY, in
// a new workspace that breaks has changed, asks the resolver for.
func onReapSecretsRequest(t *testing.T, breaks func(root string)) workspace.HookSecretsRequest {
	t.Helper()
	root := setupHookWorkspace(t, true)
	appendConfigText(t, root, teamVaultDecls)
	appendOnReapConfig(t, root, "command = \"true\"\nsecrets = [\"STORE_ACCESS_KEY\"]")
	breaks(root)
	var got []workspace.HookSecretsRequest
	prev := removalpass.ResolveHookSecrets
	defer func() { removalpass.ResolveHookSecrets = prev }()
	removalpass.ResolveHookSecrets = func(_ context.Context, req workspace.HookSecretsRequest) *workspace.HookSecrets {
		got = append(got, req)
		return nil
	}
	var buf bytes.Buffer
	removalpass.NewOnReapStep(root, &buf).Run(removalpass.RemovedSession{SessionID: reapDeadSessionID, ReapKey: reapDeadSessionID})
	if len(got) != 1 {
		t.Fatalf("the resolver was asked %d times, want once:\n%s", len(got), buf.String())
	}
	return got[0]
}

// The personal config has its own file. One niwa can't load beside it doesn't
// make the resolver pass it over.
func TestHookSecretsRequestKeepsThePersonalConfigBesideABrokenOne(t *testing.T) {
	probeRegistry(t, "not = = toml")
	if _, err := config.LoadGlobalConfig(); err == nil {
		t.Fatal("niwa's configuration loaded; the test needs one that can't be")
	}
	want, err := config.GlobalConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	if got := onReapSecretsRequest(t, func(string) {}).GlobalConfigDir; got != want {
		t.Errorf("personal config directory = %q, want %q", got, want)
	}
}

// Without a place to look for it, the personal config counts as unreadable:
// niwa can't know that there is none.
func TestHookSecretsHaveNoValueWhenThePersonalConfigCannotBeLookedFor(t *testing.T) {
	useTwoVaults(t, "")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "")
	if _, err := config.GlobalConfigDir(); err == nil {
		t.Skip("this system finds a home directory without HOME")
	}
	h := removalpass.ResolveHookSecrets(context.Background(), onReapSecretsRequest(t, func(string) {}))
	if want := "STORE_ACCESS_KEY (" + string(workspace.CauseSecretUnreadable) + ")"; h.Describe(h.Missing) != want {
		t.Errorf("missing is %q, want %q", h.Describe(h.Missing), want)
	}
	if !strings.Contains(h.Problem, "the personal config could not be looked for") {
		t.Errorf("problem = %q, want it to say the personal config couldn't be looked for", h.Problem)
	}
}

// An answering command runs too, without the value and with the warning.
func TestAnswerCommandRunsWithoutASecretThePersonalConfigCannotGive(t *testing.T) {
	n := len(teamSecretValue)
	lengths := map[string]string{"vault refuses": fmt.Sprintf("0 %d\n", n), "config can't be parsed": "0 0\n"}
	for _, c := range personalCases {
		t.Run(c.name, func(t *testing.T) {
			f := newAnswerFixture(t, "")
			useTwoVaults(t, c.personal)
			cmd := f.script(t, "lengths.sh", `cat >/dev/null
echo "${#STORE_ACCESS_KEY} ${#STORE_SECRET_KEY}" > .niwa/answers/lengths
exit 1
`)
			f.writeConfig(t, answersTable("leave_standing", cmd, `secrets = ["STORE_ACCESS_KEY", "STORE_SECRET_KEY"]`)+teamVaultDecls)
			f.pass(t)
			if got := readCleanupLog(t, filepath.Join(f.root, ".niwa", "answers", "lengths")); got != lengths[c.name] {
				t.Errorf("the command saw secrets of lengths %q, want %q", got, lengths[c.name])
			}

			var warned []string
			g := newAnswerGate(f.home, answerPassBudget)
			g.Warn = func(line string) { warned = append(warned, line) }
			m := observe.Marker{SessionID: answerTestSession, WorkspaceRoot: f.root, Instance: f.inst}
			if v, err := actAnswers(g, m, observe.UnstickRequest{Class: f.class}, f.now()); err == nil {
				t.Errorf("a command that failed settled something: %+v", v)
			}
			names, _, _ := strings.Cut(c.missing, " (")
			out := strings.Join(warned, "\n")
			for _, want := range []string{"no value for " + names, c.warned, "the command runs without them"} {
				if !strings.Contains(out, want) {
					t.Errorf("the warning lacks %q:\n%s", want, out)
				}
			}
			assertNoTeamValue(t, out)
		})
	}
}
