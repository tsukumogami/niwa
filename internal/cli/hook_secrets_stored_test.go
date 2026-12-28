package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/secret"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/vault"
	"github.com/tsukumogami/niwa/internal/vault/store"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The provider here fails the way a real one does with an expired sign-in: it
// takes its time to say so, and when its caller stops waiting first it can't
// say what went wrong. The values are fakes that are easy to search for, and
// the commands write lengths, never values.

const (
	storedAccessValue = "fake-stored-access-9d41e7"
	storedSecretValue = "fake-stored-secret-longer-52c0ab"
	// failingProviderText is quoted by the provider's own errors, so a test
	// can tell whether one reached niwa's output.
	failingProviderText = "fake-provider-stderr-e81f"
)

var storedValues = []string{storedAccessValue, storedSecretValue, failingProviderText}

// failingVault opens providers that wait for answers before every answer and
// then fail with err, or with an unclassified error when the caller gave up.
type failingVault struct {
	answers time.Duration
	err     error
}

func (failingVault) Kind() string { return "hookfailing" }

func (f failingVault) Open(_ context.Context, cfg vault.ProviderConfig) (vault.Provider, error) {
	name, _ := cfg["name"].(string)
	return failingProvider{failingVault: f, name: name}, nil
}

type failingProvider struct {
	failingVault
	name string
}

func (p failingProvider) Name() string { return p.name }
func (failingProvider) Close() error   { return nil }

func (failingProvider) StoreIdentity(vault.Ref) (vault.Identity, bool) { return failingIdentity, true }

func (p failingProvider) Resolve(ctx context.Context, _ vault.Ref) (secret.Value, vault.VersionToken, error) {
	select {
	case <-time.After(p.answers):
		return secret.Value{}, vault.VersionToken{}, p.err
	case <-ctx.Done():
		return secret.Value{}, vault.VersionToken{}, fmt.Errorf("%s: %w: %w", failingProviderText, vault.ErrProviderUnreachable, ctx.Err())
	}
}

var failingIdentity = vault.Identity{Kind: "hookfailing", APIDomain: "https://vault.example", ProjectID: "proj", Environment: "dev", FolderPath: "/"}

// loggedOut is a provider's answer once it has found the sign-in expired.
func loggedOut() error {
	return vault.Classify(errors.New(failingProviderText), vault.FailureClass{Class: vault.ClassUnauthenticated, Reason: vault.ReasonLoggedOut})
}

// useFailingVault makes every removal command's secrets resolve against v
// within limit, with an empty store of last-resolved values.
func useFailingVault(t *testing.T, v failingVault, limit time.Duration) {
	t.Helper()
	reg := vault.NewRegistry()
	if err := reg.Register(v); err != nil {
		t.Fatal(err)
	}
	prev := removalpass.ResolveHookSecrets
	removalpass.ResolveHookSecrets = func(ctx context.Context, req workspace.HookSecretsRequest) *workspace.HookSecrets {
		req.Registry = reg
		req.GlobalConfigDir = ""
		req.ConfigSourceURL = ""
		req.SkipCredentialSync = true
		req.Timeout = limit
		return workspace.ResolveHookSecrets(ctx, req)
	}
	t.Cleanup(func() { removalpass.ResolveHookSecrets = prev })
	t.Setenv("XDG_STATE_HOME", t.TempDir())
}

// stoodStill is how long, on the machine's clock, one resolution on the fake one
// may take. It is no measure of speed, only an end for one that hangs.
const stoodStill = time.Minute

// useFailingVaultOnFakeClock is useFailingVault with the resolution, and only
// that, on synctest's clock: the workspace's command runs after it, on the real
// one. The fake clock moves only while everything in the bubble waits, so a
// silent vault's time runs out as it does in niwa, and a busy machine takes
// nothing from the short rest of the limit niwa keeps for the stored values. Use
// it for a vault that takes its whole share of a short limit. The resolution
// doesn't see its caller's cancel, so a test of that needs useFailingVault.
func useFailingVaultOnFakeClock(t *testing.T, v failingVault, limit time.Duration) {
	t.Helper()
	useFailingVault(t, v, limit)
	resolve := removalpass.ResolveHookSecrets
	removalpass.ResolveHookSecrets = func(ctx context.Context, req workspace.HookSecretsRequest) *workspace.HookSecrets {
		// Round(0) leaves only the wall clock: the bubble's clock can't be compared
		// with a monotonic reading taken outside it.
		now := time.Now().Round(0)
		resolved := make(chan *workspace.HookSecrets, 1)
		go func() {
			defer func() {
				// synctest panics when a goroutine is left behind, and its message
				// names neither the test nor what still waits. This adds the test's
				// name, and SetTraceback the stacks of the other goroutines.
				if p := recover(); p != nil {
					debug.SetTraceback("all")
					panic(fmt.Sprintf("%s: resolving the secrets on the fake clock: %v; the stacks below show what still waits", t.Name(), p))
				}
				// When synctest fails the test instead, nothing was sent: closing
				// ends the wait below at once, not after stoodStill.
				close(resolved)
			}()
			var h *workspace.HookSecrets
			synctest.Test(t, func(*testing.T) {
				// The bubble's clock starts in 2000, before the values were stored.
				time.Sleep(time.Until(now))
				// The caller's context runs on the clock outside, and synctest
				// panics when something outside ends a wait in the bubble.
				h = resolve(context.WithoutCancel(ctx), req)
			})
			resolved <- h
		}()
		select {
		case h := <-resolved:
			return h
		case <-time.After(stoodStill):
			// A wait for something outside the bubble stops its clock. The bubble
			// can't be ended from here and still uses t, so this ends the run, as
			// synctest does when it finds a deadlock.
			debug.SetTraceback("all")
			panic(fmt.Sprintf("%s: resolving the secrets hung for %s: something in it waits for more than the fake clock; the stacks below show what", t.Name(), stoodStill))
		}
	}
}

// storeValues remembers a value for each key, resolved age ago.
func storeValues(t *testing.T, age time.Duration, values map[string]string) {
	t.Helper()
	dir, err := store.Dir()
	if err != nil {
		t.Fatal(err)
	}
	puts := map[string]store.Entry{}
	for k, v := range values {
		puts[k] = store.Entry{Value: []byte(v), ResolvedAt: time.Now().Add(-age), VersionToken: "v1"}
	}
	if err := store.Update(dir, vault.NormalizeIdentity(failingIdentity), puts, nil, false); err != nil {
		t.Fatal(err)
	}
}

// failingVaultDecls declares two secrets the failing provider supplies.
const failingVaultDecls = `
[vault.providers.team]
kind = "hookfailing"

[env.secrets]
STORE_ACCESS_KEY = "vault://team/store-access"
STORE_SECRET_KEY = "vault://team/store-secret"
`

// lengthsGate is a [session.before_remove] body whose command appends the
// length of each secret to the returned log and allows the removal.
func lengthsGate(t *testing.T) (body, log string) {
	t.Helper()
	log = filepath.Join(t.TempDir(), "lengths.log")
	return fmt.Sprintf(`command = "echo \"${#STORE_ACCESS_KEY} ${#STORE_SECRET_KEY}\" >> '%s'"
secrets = ["STORE_ACCESS_KEY", "STORE_SECRET_KEY"]`, log), log
}

func appendConfigText(t *testing.T, root, text string) {
	t.Helper()
	f, err := os.OpenFile(sessionlist.WorkspaceConfigPath(root), os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(text); err != nil {
		t.Fatal(err)
	}
}

func assertNoStoredValue(t *testing.T, texts ...string) {
	t.Helper()
	for _, text := range texts {
		for _, v := range storedValues {
			if strings.Contains(text, v) {
				t.Errorf("%q reached niwa's output:\n%s", v, text)
			}
		}
	}
}

// A provider that would take longer than the limit to say its sign-in
// expired doesn't keep the stored values from the command: niwa cleanup runs
// it with them and says they may be stale.
func TestCleanupRunsTheGateWithStoredSecretsWhenTheProviderIsSlow(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	useFailingVaultOnFakeClock(t, failingVault{answers: 5 * time.Second, err: loggedOut()}, time.Second)
	storeValues(t, 3*time.Hour, map[string]string{"store-access": storedAccessValue, "store-secret": storedSecretValue})
	body, log := lengthsGate(t)
	appendConfigText(t, f.root, failingVaultDecls)
	appendBeforeRemoveConfig(t, f.root, body)

	out, errOut, err := f.run(t, "--json", tgtAlpha.sessionID)
	if err != nil {
		t.Fatalf("cleanup failed: %v\n%s%s", err, out, errOut)
	}
	want := fmt.Sprintf("%d %d\n", len(storedAccessValue), len(storedSecretValue))
	if got := readCleanupLog(t, log); got != want {
		t.Errorf("the command saw secrets of lengths %q, want the stored values' %q", got, want)
	}
	if !strings.Contains(errOut, "stored values that may be stale") {
		t.Errorf("niwa doesn't say the values may be stale:\n%s", errOut)
	}
	assertNoStoredValue(t, out, errOut)
}

// The control: when the same provider fails inside the limit, its stored values
// are used too. It resolves on the real clock, unlike the test above, whose
// provider takes its whole share of the limit.
func TestCleanupRunsTheGateWithStoredSecretsWhenTheProviderFailsInTime(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	useFailingVault(t, failingVault{answers: time.Millisecond, err: loggedOut()}, time.Second)
	storeValues(t, 3*time.Hour, map[string]string{"store-access": storedAccessValue, "store-secret": storedSecretValue})
	body, log := lengthsGate(t)
	appendConfigText(t, f.root, failingVaultDecls)
	appendBeforeRemoveConfig(t, f.root, body)

	out, errOut, err := f.run(t, "--json", tgtAlpha.sessionID)
	if err != nil {
		t.Fatalf("cleanup failed: %v\n%s%s", err, out, errOut)
	}
	want := fmt.Sprintf("%d %d\n", len(storedAccessValue), len(storedSecretValue))
	if got := readCleanupLog(t, log); got != want {
		t.Errorf("the command saw secrets of lengths %q, want the stored values' %q", got, want)
	}
	assertNoStoredValue(t, out, errOut)
}
