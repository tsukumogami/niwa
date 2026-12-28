package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/vault"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// openFirst is the stand-in vault, with do called when a provider is opened.
// That is after the first look for the optional names and before the last.
type openFirst struct {
	hookStubFactory
	do func()
}

func (o openFirst) Open(ctx context.Context, cfg vault.ProviderConfig) (vault.Provider, error) {
	o.do()
	return o.hookStubFactory.Open(ctx, cfg)
}

// secretsStepMoments are the moments right before each read of the workspace's
// folder by the step that finds a removal command's secrets.
var secretsStepMoments = []string{"the first read", "the first look", "the last look", "the last question about the source"}

// atSecretsStep has do called once, at moment.
func atSecretsStep(t *testing.T, moment string, do func()) {
	t.Helper()
	var once sync.Once
	at := func(m string) {
		if m == moment {
			once.Do(do)
		}
	}
	prevNow := removalpass.RemovalGateNow
	removalpass.RemovalGateNow = func() time.Time {
		// The gate has loaded its configuration when it reads the clock.
		at("the first read")
		return prevNow()
	}
	reg := vault.NewRegistry()
	if err := reg.Register(openFirst{do: func() { at("the last look") }}); err != nil {
		t.Fatal(err)
	}
	prevResolve := removalpass.ResolveHookSecrets
	removalpass.ResolveHookSecrets = func(ctx context.Context, req workspace.HookSecretsRequest) *workspace.HookSecrets {
		at("the first look")
		req.Registry, req.SkipCredentialSync = reg, true
		if unseen := req.Unseen; unseen != nil {
			req.Unseen = func() error {
				at("the last question about the source")
				return unseen()
			}
		}
		return workspace.ResolveHookSecrets(ctx, req)
	}
	t.Cleanup(func() { removalpass.RemovalGateNow, removalpass.ResolveHookSecrets = prevNow, prevResolve })
	t.Setenv("XDG_STATE_HOME", t.TempDir())
}

// secretsStepWorkspace is a workspace whose removal command lists a key the
// stand-in vault has and one this machine doesn't. A sourced one was fetched from
// a source that the registry holds too, and has a copy of that source's overlay.
// names is the file the command writes when it runs.
func secretsStepWorkspace(t *testing.T, sourced bool) (root, names string) {
	t.Helper()
	const source = "https://github.com/myorg/dot-niwa.git"
	root = optionalWorkspace(t, "")
	if sourced {
		probeRegistry(t, strings.TrimSuffix(probeEntry("test-ws", root), "\n")+"source_url = \""+source+"\"\n")
		recordFetchedFrom(t, root, source)
		overlay, err := config.OverlayDir("myorg/dot-niwa-overlay")
		if err != nil {
			t.Fatal(err)
		}
		probeWriteFile(t, filepath.Join(overlay, "workspace-overlay.toml"), "[env.vars]\nOTHER_KEY = \"x\"\n")
		recordSource(t, overlay, "myorg/dot-niwa-overlay")
	}
	appendHookSecretDecls(t, root)
	appendConfigText(t, root, absentDecls)
	body, names := namesGate(t, `optional_secrets = ["STORE_ACCESS_KEY", "SPARE_KEY"]`)
	appendBeforeRemoveConfig(t, root, body)
	return root, names
}

// countConfigWaits sets how long a read of a workspace's folder waits for a
// refresh, and returns how many of root's started to wait.
func countConfigWaits(t *testing.T, root string, wait time.Duration) *atomic.Int32 {
	t.Helper()
	var n atomic.Int32
	t.Cleanup(config.SetConfigReadWaitForTest(wait, func(dir string) {
		if dir == filepath.Join(root, config.ConfigDir) {
			n.Add(1)
		}
	}))
	return &n
}

// assertKeptUnread checks that the path was kept because the workspace's folder
// couldn't be read, for the reason words.
func assertKeptUnread(t *testing.T, root, names, words string) {
	t.Helper()
	allowed, reason, out := askGate(t, root)
	if want := "the workspace config could not be read: " + words; allowed || !strings.Contains(out, want) {
		t.Errorf("allowed %v (%s), printed %q, want it to say %q", allowed, reason, out, want)
	}
	assertNotStarted(t, names)
}

// A refresh that is between its two renames when the step reads the workspace's
// folder is waited for, once, and then the command runs. When the folder doesn't
// come back in time the path is kept, and that too costs one wait and no more.
func TestRemovalGateSecretsDuringARefresh(t *testing.T) {
	for _, moment := range secretsStepMoments {
		t.Run(moment, func(t *testing.T) {
			t.Run("that ends", func(t *testing.T) {
				root, names := secretsStepWorkspace(t, true)
				waits := countConfigWaits(t, root, time.Minute)
				refresh := newHeldRefresh(t, root, true)
				atSecretsStep(t, moment, refresh.begin)

				allowed, reason, out := askGate(t, root)
				if !refresh.began() {
					t.Fatal("the refresh never began")
				}
				if !allowed {
					t.Errorf("the path was kept: %s\n%s", reason, out)
				}
				if _, err := os.Stat(names); err != nil {
					t.Errorf("the command didn't run: %v", err)
				}
				if n := waits.Load(); n != 1 {
					t.Errorf("%d reads waited, want 1", n)
				}
			})
			t.Run("that outlasts the wait", func(t *testing.T) {
				root, names := secretsStepWorkspace(t, true)
				waits := countConfigWaits(t, root, time.Millisecond)
				refresh := newHeldRefresh(t, root, true)
				// Without the mark a waiting read leaves, the refresh is held until
				// the test ends.
				held, _, _ := strings.Cut(os.Getenv("NIWA_TEST_FAULT"), ",")
				t.Setenv("NIWA_TEST_FAULT", held)
				atSecretsStep(t, moment, refresh.begin)

				assertKeptUnread(t, root, names, config.ErrConfigDirBusy.Error())
				if n := waits.Load(); n != 1 || !refresh.began() {
					t.Errorf("%d reads waited, want 1 (began %v)", n, refresh.began())
				}
			})
			t.Run("that stopped part way", func(t *testing.T) {
				root, names := secretsStepWorkspace(t, true)
				waits := countConfigWaits(t, root, time.Minute)
				refresh := newHeldRefresh(t, root, false)
				atSecretsStep(t, moment, refresh.begin)

				assertKeptUnread(t, root, names, config.ErrConfigDirBusy.Error())
				if n := waits.Load(); n != 1 || !refresh.began() {
					t.Errorf("%d reads tried again, want 1 (began %v)", n, refresh.began())
				}
			})
		})
	}
}

// A workspace that no source is registered for refuses while the config is
// missing.
func TestRemovalGateRefusesWhileTheConfigIsMissing(t *testing.T) {
	for _, moment := range secretsStepMoments {
		t.Run(moment, func(t *testing.T) {
			root, names := secretsStepWorkspace(t, false)
			dir := filepath.Join(root, config.ConfigDir)
			atSecretsStep(t, moment, func() {
				if err := os.Rename(dir, filepath.Join(t.TempDir(), "moved")); err != nil {
					t.Error(err)
				}
			})
			assertKeptUnread(t, root, names, config.ErrConfigDirMissing.Error())
		})
	}
}

// A folder that is there and empty once the config is loaded has lost the
// workspace's choices, so a command that lists only secrets the vault has
// isn't started either.
func TestRemovalGateRefusesAnEmptiedConfigFolder(t *testing.T) {
	root := optionalWorkspace(t, "")
	appendHookSecretDecls(t, root)
	body, names := namesGate(t, `secrets = ["STORE_ACCESS_KEY"]`)
	appendBeforeRemoveConfig(t, root, body)
	dir := filepath.Join(root, config.ConfigDir)
	atSecretsStep(t, "the first read", func() {
		if err := os.Rename(dir, filepath.Join(t.TempDir(), "moved")); err != nil {
			t.Error(err)
		}
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Error(err)
		}
	})
	allowed, reason, out := askGate(t, root)
	if want := "the workspace's configuration was there and is not any more"; allowed || !strings.Contains(out, want) {
		t.Errorf("allowed %v (%s), printed %q, want it to say %q", allowed, reason, out, want)
	}
	assertNotStarted(t, names)
}

// A record that isn't there, in a folder that is, is refused without a wait.
func TestRemovalGateRefusesAMissingSourceRecordAtOnce(t *testing.T) {
	root, names := secretsStepWorkspace(t, true)
	if err := os.Remove(filepath.Join(root, config.ConfigDir, workspace.ProvenanceFile)); err != nil {
		t.Fatal(err)
	}
	waits := countConfigWaits(t, root, time.Minute)
	atSecretsStep(t, "", nil)
	allowed, _, out := askGate(t, root)
	if allowed || !strings.Contains(out, "its config has no record of being fetched from one") {
		t.Errorf("allowed %v, printed %q", allowed, out)
	}
	assertNotStarted(t, names)
	if n := waits.Load(); n != 0 {
		t.Errorf("%d reads waited, want none", n)
	}
}
