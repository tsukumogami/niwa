package cli

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/secret"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/vault"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The secrets in these tests are fake values from a stand-in provider. The
// commands write variable names, never values, except where a test makes a
// command print a value on purpose to check niwa never passes it on.

const (
	hookAccessValue = "fake-access-value-4f1c9a"
	hookSecretValue = "fake-secret-value-77b2e0"
	hookOtherValue  = "fake-other-value-c3d8a1"
	hookMultiValue  = "fake-multi-first-line-1a2b\nfake-multi-second-line-3c4d"
)

// hookStubFactory opens providers that answer from a fixed map of fake
// values.
type hookStubFactory struct{}

func (hookStubFactory) Kind() string { return "hookstub" }

func (hookStubFactory) Open(_ context.Context, cfg vault.ProviderConfig) (vault.Provider, error) {
	name, _ := cfg["name"].(string)
	return hookStubProvider{name: name}, nil
}

type hookStubProvider struct{ name string }

func (p hookStubProvider) Name() string { return p.name }
func (hookStubProvider) Kind() string   { return "hookstub" }
func (hookStubProvider) Close() error   { return nil }

func (p hookStubProvider) Resolve(_ context.Context, ref vault.Ref) (secret.Value, vault.VersionToken, error) {
	v, ok := map[string]string{
		"store-access": hookAccessValue,
		"store-secret": hookSecretValue,
		"other":        hookOtherValue,
		"multi":        hookMultiValue,
		"short":        "lease",
	}[ref.Key]
	if !ok {
		return secret.Value{}, vault.VersionToken{}, vault.ErrKeyNotFound
	}
	return secret.New([]byte(v), secret.Origin{ProviderName: p.name, Key: ref.Key}), vault.VersionToken{Token: "t"}, nil
}

// useHookStubVault makes every removal command's secrets resolve against the
// stand-in provider, with no personal config and no credential sync.
func useHookStubVault(t *testing.T) {
	t.Helper()
	reg := vault.NewRegistry()
	if err := reg.Register(hookStubFactory{}); err != nil {
		t.Fatal(err)
	}
	prev := removalpass.ResolveHookSecrets
	removalpass.ResolveHookSecrets = func(ctx context.Context, req workspace.HookSecretsRequest) *workspace.HookSecrets {
		req.Registry = reg
		req.GlobalConfigDir = ""
		req.ConfigSourceURL = ""
		req.SkipCredentialSync = true
		return workspace.ResolveHookSecrets(ctx, req)
	}
	t.Cleanup(func() { removalpass.ResolveHookSecrets = prev })
	t.Setenv("XDG_STATE_HOME", t.TempDir())
}

// appendHookSecretDecls declares three secrets in the workspace config under
// root, two of which the tests list.
func appendHookSecretDecls(t *testing.T, root string) {
	t.Helper()
	f, err := os.OpenFile(sessionlist.WorkspaceConfigPath(root), os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := fmt.Fprint(f, `
[vault.providers.team]
kind = "hookstub"

[env.secrets]
STORE_ACCESS_KEY = "vault://team/store-access"
OTHER_TOKEN = "vault://team/other"

[claude.env.secrets]
STORE_SECRET_KEY = "vault://team/store-secret"
`); err != nil {
		t.Fatal(err)
	}
}

// commandEnvNames reads a file of NAME=value lines a command wrote with
// `env | cut -d= -f1` and returns the names, without the ones the shell adds
// itself.
func commandEnvNames(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the command did not run: %v", err)
	}
	var names []string
	for _, n := range strings.Fields(string(data)) {
		switch n {
		case "PWD", "SHLVL", "_", "OLDPWD":
			continue
		}
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}

func assertNoSecretValue(t *testing.T, where, text string) {
	t.Helper()
	for _, v := range []string{hookAccessValue, hookSecretValue, hookOtherValue} {
		if strings.Contains(text, v) {
			t.Errorf("a secret value reached %s:\n%s", where, text)
		}
	}
}

// TestOnReap_SecretsReachTheCommandEnvironment: the command's environment
// holds exactly its fixed names, its env list and its secrets list. The
// declared secret it doesn't list doesn't reach it.
func TestOnReap_SecretsReachTheCommandEnvironment(t *testing.T) {
	useHookStubVault(t)
	root := setupHookWorkspace(t, true)
	appendHookSecretDecls(t, root)
	namesOut := filepath.Join(t.TempDir(), "names.txt")
	appendOnReapConfig(t, root, fmt.Sprintf(`command = "env | cut -d= -f1 > '%s'"
env = ["LISTED_MARK"]
secrets = ["STORE_ACCESS_KEY", "STORE_SECRET_KEY"]`, namesOut))
	t.Setenv("LISTED_MARK", "listed-fake")
	t.Setenv("OTHER_TOKEN", "host-value-not-listed")

	var buf bytes.Buffer
	step := removalpass.NewOnReapStep(root, &buf)
	if got := step.Run(removalpass.RemovedSession{SessionID: reapDeadSessionID, ReapKey: reapDeadSessionID, InstancePath: root}); got != removalpass.OnReapSucceeded {
		t.Fatalf("the run did not succeed (%v): %s", got, buf.String())
	}
	want := []string{"HOME", "LISTED_MARK", "NIWA_INSTANCE_PATH", "NIWA_REAP_KEY", "NIWA_SESSION_ID", "PATH", "STORE_ACCESS_KEY", "STORE_SECRET_KEY"}
	if got := commandEnvNames(t, namesOut); !slices.Equal(got, want) {
		t.Errorf("the command's environment held %v, want exactly %v", got, want)
	}
	assertNoSecretValue(t, "niwa's output", buf.String())
}

// TestOnReap_SecretValueNeverInOutput: a command that prints its secrets on
// standard output and standard error and then fails gets its lines and its
// warning printed with every value replaced.
func TestOnReap_SecretValueNeverInOutput(t *testing.T) {
	useHookStubVault(t)
	root := setupHookWorkspace(t, true)
	appendHookSecretDecls(t, root)
	appendOnReapConfig(t, root, `command = "echo \"out $STORE_ACCESS_KEY\"; echo \"err $STORE_SECRET_KEY $STORE_ACCESS_KEY\" >&2; exit 3"
secrets = ["STORE_ACCESS_KEY", "STORE_SECRET_KEY"]`)

	var buf bytes.Buffer
	step := removalpass.NewOnReapStep(root, &buf)
	if got := step.Run(removalpass.RemovedSession{SessionID: reapDeadSessionID, ReapKey: reapDeadSessionID}); got != removalpass.OnReapFailed {
		t.Fatalf("outcome = %v, want failed: %s", got, buf.String())
	}
	out := buf.String()
	assertNoSecretValue(t, "niwa's output", out)
	if !strings.Contains(out, "exited with status 3: err *** ***") {
		t.Errorf("the warning doesn't quote the redacted stderr line:\n%s", out)
	}
	if !strings.Contains(out, "out ***") {
		t.Errorf("the redacted stdout line is missing:\n%s", out)
	}
}

// TestOnReap_UnresolvedSecretWarnsAndRuns: a listed secret no layer supplies
// gets one warning naming it, and the command still runs without it.
func TestOnReap_UnresolvedSecretWarnsAndRuns(t *testing.T) {
	useHookStubVault(t)
	root := setupHookWorkspace(t, true)
	f, err := os.OpenFile(sessionlist.WorkspaceConfigPath(root), os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprint(f, "\n[env.secrets.optional]\nSTORE_ACCESS_KEY = \"declared, supplied by no layer here\"\n")
	f.Close()
	namesOut := filepath.Join(t.TempDir(), "names.txt")
	appendOnReapConfig(t, root, fmt.Sprintf(`command = "env | cut -d= -f1 > '%s'"
secrets = ["STORE_ACCESS_KEY"]`, namesOut))

	var buf bytes.Buffer
	step := removalpass.NewOnReapStep(root, &buf)
	for _, id := range []string{reapDeadSessionID, reapLiveSessionID} {
		if got := step.Run(removalpass.RemovedSession{SessionID: id, ReapKey: id}); got != removalpass.OnReapSucceeded {
			t.Fatalf("the run did not succeed: %s", buf.String())
		}
	}
	if slices.Contains(commandEnvNames(t, namesOut), "STORE_ACCESS_KEY") {
		t.Error("an unresolved secret reached the command")
	}
	if n := strings.Count(buf.String(), "niwa: warning: on-reap: no value for STORE_ACCESS_KEY"); n != 1 {
		t.Errorf("want one warning naming the key for the step, got %d:\n%s", n, buf.String())
	}
}

// TestRemovalGate_SecretsReachTheCommandEnvironment is the on-reap test for
// [session.before_remove], with a failing command so the kept line quotes
// what it printed.
func TestRemovalGate_SecretsReachTheCommandEnvironment(t *testing.T) {
	useHookStubVault(t)
	root := setupHookWorkspace(t, true)
	appendHookSecretDecls(t, root)
	namesOut := filepath.Join(t.TempDir(), "names.txt")
	appendBeforeRemoveConfig(t, root, fmt.Sprintf(`command = "env | cut -d= -f1 > '%s'; echo \"keep $STORE_ACCESS_KEY $STORE_SECRET_KEY\"; exit 1"
secrets = ["STORE_ACCESS_KEY", "STORE_SECRET_KEY"]`, namesOut))

	var buf bytes.Buffer
	gate := removalpass.NewRemovalGate(root, "reap", &buf)
	if gate.Ask(filepath.Join(root, "test-ws-1"), nil) {
		t.Fatalf("the failing command allowed the removal: %s", buf.String())
	}
	want := []string{"HOME", "NIWA_REMOVE_PATH", "NIWA_REMOVE_SESSIONS_ENDED", "NIWA_REMOVE_STEP", "NIWA_SESSION_IDS", "NIWA_VERSION", "PATH", "STORE_ACCESS_KEY", "STORE_SECRET_KEY"}
	if got := commandEnvNames(t, namesOut); !slices.Equal(got, want) {
		t.Errorf("the command's environment held %v, want exactly %v", got, want)
	}
	out := buf.String()
	assertNoSecretValue(t, "niwa's output", out)
	if !strings.Contains(out, `keep *** ***`) {
		t.Errorf("the kept line doesn't quote the redacted reason:\n%s", out)
	}
}

// TestRemovalGate_SecretsBoundIsHalfTheBudget: a gate whose budget is short
// spends at most half of it resolving, so a provider that never answers
// can't hold the removal pass.
func TestRemovalGate_SecretsBoundIsHalfTheBudget(t *testing.T) {
	root := setupHookWorkspace(t, true)
	appendHookSecretDecls(t, root)
	appendBeforeRemoveConfig(t, root, `command = "exit 0"
secrets = ["STORE_ACCESS_KEY"]`)
	var asked time.Duration
	prev := removalpass.ResolveHookSecrets
	removalpass.ResolveHookSecrets = func(ctx context.Context, req workspace.HookSecretsRequest) *workspace.HookSecrets {
		asked = req.Timeout
		return prev(ctx, workspace.HookSecretsRequest{Names: req.Names, Config: req.Config, Timeout: req.Timeout})
	}
	t.Cleanup(func() { removalpass.ResolveHookSecrets = prev })

	var buf bytes.Buffer
	gate := removalpass.NewRemovalGate(root, "reap", &buf)
	gate.Budget = 400 * time.Millisecond
	gate.Ask(filepath.Join(root, "test-ws-1"), nil)
	if asked <= 0 || asked > 200*time.Millisecond {
		t.Errorf("resolution was given %s of a 400ms budget, want at most half", asked)
	}
}

// TestOnReap_MultiLineSecretNeverInOutput: a value spanning lines, printed
// whole on standard output and standard error by a failing command, has each
// of its lines replaced, though niwa prints and quotes the output a line at
// a time.
func TestOnReap_MultiLineSecretNeverInOutput(t *testing.T) {
	useHookStubVault(t)
	root := setupHookWorkspace(t, true)
	f, err := os.OpenFile(sessionlist.WorkspaceConfigPath(root), os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprint(f, "\n[vault.providers.team]\nkind = \"hookstub\"\n\n[env.secrets]\nSTORE_PEM = \"vault://team/multi\"\n")
	f.Close()
	appendOnReapConfig(t, root, `command = "printf 'out %s\\n' \"$STORE_PEM\"; printf 'err %s\\n' \"$STORE_PEM\" >&2; exit 4"
secrets = ["STORE_PEM"]`)

	var buf bytes.Buffer
	step := removalpass.NewOnReapStep(root, &buf)
	if got := step.Run(removalpass.RemovedSession{SessionID: reapDeadSessionID, ReapKey: reapDeadSessionID}); got != removalpass.OnReapFailed {
		t.Fatalf("outcome = %v, want failed: %s", got, buf.String())
	}
	out := buf.String()
	for _, part := range []string{"fake-multi-first-line-1a2b", "fake-multi-second-line-3c4d"} {
		if strings.Contains(out, part) {
			t.Errorf("a line of a multi-line secret reached niwa's output:\n%s", out)
		}
	}
	if !strings.Contains(out, "out ***") {
		t.Errorf("the redacted stdout line is missing:\n%s", out)
	}
}
