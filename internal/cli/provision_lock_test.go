package cli

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/provision"
	sourcepkg "github.com/tsukumogami/niwa/internal/source"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// assertMadeReady fails unless dir holds a ready instance marker.
func assertMadeReady(t *testing.T, dir string) {
	t.Helper()
	st, err := workspace.LoadState(dir)
	if err != nil {
		t.Fatalf("no marker at %s: %v", dir, err)
	}
	if st.EffectiveLifecycle() != workspace.LifecycleReady {
		t.Errorf("%s lifecycle = %q, want ready", dir, st.EffectiveLifecycle())
	}
}

// assertWaitedThenBusy fails unless err is the busy refusal and at least most
// of the lock wait went by since start: a command that tried once and gave up
// would pass the first check alone.
func assertWaitedThenBusy(t *testing.T, err error, start time.Time) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), "busy") {
		t.Errorf("err = %v, want a busy refusal", err)
	}
	if took := time.Since(start); took < provision.LockWait-provision.LockWait/10 {
		t.Errorf("refused after %v, before the %v lock wait ran out", took, provision.LockWait)
	}
}

// assertLockFree fails if another taker can't get dir's instance lock.
func assertLockFree(t *testing.T, dir string) {
	t.Helper()
	release, err := instancelock.Take(dir, "check")
	if err != nil {
		t.Fatalf("the lock for %s is still held: %v", dir, err)
	}
	release()
}

// The provisioner the SessionStart hook, dispatch and watch share takes the
// lock for the instance's path: a held lock makes it wait, then refuse, and
// nothing is built. A caller that already holds the lock (resume) passes
// takeLock false and goes ahead, and with a free lock the create succeeds
// with no marker to find and leaves the lock free.
func TestProvisionInstance_TakesTheInstanceLock(t *testing.T) {
	isolateProvisioning(t)
	root := fallbackWorkspace(t, false)
	named := func(name string) func(string) (string, bool, error) {
		return func(string) (string, bool, error) { return name, false, nil }
	}

	held := filepath.Join(root, "fb-cli+held")
	hold, err := instancelock.Take(held, "removal")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err = provisionInstance(context.Background(), root, root, 0, true, named("fb-cli+held"))
	assertWaitedThenBusy(t, err, start)
	if err == nil || !strings.Contains(err.Error(), "busy") {
		t.Fatalf("provision under a held lock: err = %v, want a busy refusal", err)
	}
	if _, statErr := os.Stat(held); statErr == nil {
		t.Errorf("the refused provision built %s", held)
	}

	// The caller that holds the lock itself doesn't take it again.
	if _, err := provisionInstance(context.Background(), root, root, 0, false, named("fb-cli+held")); err != nil {
		t.Fatalf("provision by a caller holding the lock: %v", err)
	}
	assertMadeReady(t, held)
	hold()

	free := filepath.Join(root, "fb-cli+free")
	if _, err := provisionInstance(context.Background(), root, root, 0, true, named("fb-cli+free")); err != nil {
		t.Fatalf("provision with a free lock: %v", err)
	}
	assertMadeReady(t, free)
	assertLockFree(t, free)
}

// niwa init's create takes the lock of the path it builds: held, it refuses
// with the busy message and builds nothing; free, it succeeds with no marker
// to find and leaves the lock free.
func TestRunInit_BootstrapCreateTakesTheInstanceLock(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpHome, ".config"))
	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/owner/foo" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"name":"foo","visibility":"public","private":false,"clone_url":"https://github.com/owner/foo.git","ssh_url":"git@github.com:owner/foo.git"}`))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(ghSrv.Close)
	t.Setenv("NIWA_GITHUB_API_URL", ghSrv.URL)
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("PATH", "")

	var created string
	var createErr error
	var holdFirst bool
	var workspaceRoot string
	orig := runBootstrapOrchestrator
	t.Cleanup(func() { runBootstrapOrchestrator = orig })
	runBootstrapOrchestrator = func(ctx context.Context, p workspace.BootstrapParams) (workspace.BootstrapResult, error) {
		if holdFirst {
			hold, err := instancelock.Take(filepath.Join(p.WorkspaceRoot, p.InstanceName), "removal")
			if err != nil {
				t.Fatal(err)
			}
			defer hold()
		}
		// The scaffold names a source repository to clone; the lock is what is
		// under test, so the workspace declares no repositories.
		toml := filepath.Join(p.WorkspaceRoot, workspace.StateDir, workspace.WorkspaceConfigFile)
		if err := os.WriteFile(toml, []byte("[workspace]\nname = \"demo\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		created, createErr = p.ApplierCreate(ctx, p.WorkspaceRoot, p.InstanceName)
		return workspace.BootstrapResult{InstancePath: filepath.Join(p.WorkspaceRoot, p.InstanceName)}, createErr
	}
	run := func(name string) error {
		workspaceRoot = filepath.Join(tmpHome, "ws", name)
		cmd := &cobra.Command{}
		cmd.SetErr(io.Discard)
		cmd.SetOut(io.Discard)
		return defaultRunBootstrap(context.Background(), cmd, workspaceRoot, name, sourcepkg.Source{Owner: "owner", Repo: "foo"}, "owner/foo", func() {})
	}

	holdFirst = true
	start := time.Now()
	err := run("heldws")
	assertWaitedThenBusy(t, err, start)
	if err == nil || !strings.Contains(err.Error(), "busy") {
		t.Fatalf("init under a held lock: err = %v, want a busy refusal", err)
	}
	if _, statErr := os.Stat(filepath.Join(workspaceRoot, "heldws")); statErr == nil {
		t.Errorf("the refused init built the instance")
	}

	holdFirst = false
	if err := run("freews"); err != nil {
		t.Fatalf("init with a free lock: %v", err)
	}
	assertMadeReady(t, created)
	assertLockFree(t, created)
}

// workspace make's create takes the lock of the path it builds: held, it
// refuses as busy and builds nothing; free, it succeeds with no marker to find
// and leaves the lock free.
func TestWorkspaceMake_CreateTakesTheInstanceLock(t *testing.T) {
	needGit(t)
	makeEnv(t)
	good := "file://" + authFixtureRepo(t)

	heldFolder := filepath.Join(canonicalTempDir(t), "ws")
	hold, err := instancelock.Take(filepath.Join(heldFolder, "acme"), "removal")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	out, stderr, err := runMakeCapturing(t, "--repo", good, "acme", heldFolder)
	hold()
	assertWaitedThenBusy(t, err, start)
	if err == nil || !strings.Contains(err.Error()+out+stderr, "busy") {
		t.Fatalf("make under a held lock: err = %v\n%s\n%s", err, out, stderr)
	}
	if _, statErr := os.Stat(filepath.Join(heldFolder, "acme")); statErr == nil {
		t.Errorf("the refused make built the instance")
	}

	freeFolder := filepath.Join(canonicalTempDir(t), "ws")
	if out, stderr, err := runMakeCapturing(t, "--repo", good, "acme", freeFolder); err != nil {
		t.Fatalf("make with a free lock: %v\n%s\n%s", err, out, stderr)
	}
	assertMadeReady(t, filepath.Join(freeFolder, "acme"))
	assertLockFree(t, filepath.Join(freeFolder, "acme"))
}
