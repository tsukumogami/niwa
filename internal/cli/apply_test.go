package cli

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/workspace"
	"github.com/tsukumogami/niwa/internal/worktree"
)

func TestCombineInstanceErrors_SingleError(t *testing.T) {
	errs := []instanceError{
		{instance: "/workspace/ws-1", err: errForTest("failed to load state")},
	}

	combined := combineInstanceErrors(errs)
	if combined == nil {
		t.Fatal("expected non-nil error")
	}

	msg := combined.Error()
	if got, want := contains(msg, "ws-1"), true; got != want {
		t.Errorf("error should mention instance: %s", msg)
	}
	if got, want := contains(msg, "failed to load state"), true; got != want {
		t.Errorf("error should mention cause: %s", msg)
	}
}

func TestCombineInstanceErrors_MultipleErrors(t *testing.T) {
	errs := []instanceError{
		{instance: "/workspace/ws-1", err: errForTest("state error")},
		{instance: "/workspace/ws-2", err: errForTest("clone error")},
	}

	combined := combineInstanceErrors(errs)
	if combined == nil {
		t.Fatal("expected non-nil error")
	}

	msg := combined.Error()
	if !contains(msg, "2 instances") {
		t.Errorf("error should mention count: %s", msg)
	}
	if !contains(msg, "ws-1") || !contains(msg, "ws-2") {
		t.Errorf("error should mention both instances: %s", msg)
	}
}

func TestResolveRegistryScope_NotFound(t *testing.T) {
	// Use a temp dir for XDG_CONFIG_HOME so there's no real registry.
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	_, err := resolveRegistryScope("nonexistent-workspace")
	if err == nil {
		t.Fatal("expected error for non-existent workspace")
	}
	if !contains(err.Error(), "not found in registry") {
		t.Errorf("error should mention registry: %v", err)
	}
}

func TestApplyCmd_HasInstanceFlag(t *testing.T) {
	// Verify the --instance flag is registered on the command.
	flag := applyCmd.Flags().Lookup("instance")
	if flag == nil {
		t.Fatal("expected --instance flag to be registered")
	}
	if flag.DefValue != "" {
		t.Errorf("expected empty default, got %q", flag.DefValue)
	}
}

// TestApplyCmd_HasNoCascadeFlag verifies the --no-cascade flag is still
// registered and defaults to false. It restates the root-only default.
func TestApplyCmd_HasNoCascadeFlag(t *testing.T) {
	flag := applyCmd.Flags().Lookup("no-cascade")
	if flag == nil {
		t.Fatal("expected --no-cascade flag to be registered")
	}
	if flag.DefValue != "false" {
		t.Errorf("expected default false, got %q", flag.DefValue)
	}
}

// TestApplyCmd_NoCascadeFlagParses verifies parsing --no-cascade sets the
// package-level var runApply reads to cap the operation at the current scope.
func TestApplyCmd_NoCascadeFlagParses(t *testing.T) {
	saved := applyNoCascade
	t.Cleanup(func() { applyNoCascade = saved })
	// ParseFlags marks the flag Changed on the shared applyCmd; reset it so
	// the cascade/no-cascade exclusion check doesn't see it in a later test.
	resetFlagsAfter(t, applyCmd, "no-cascade")

	applyNoCascade = false
	if err := applyCmd.ParseFlags([]string{"--no-cascade"}); err != nil {
		t.Fatalf("ParseFlags: %v", err)
	}
	if !applyNoCascade {
		t.Error("expected applyNoCascade to be true after --no-cascade")
	}
}

// TestApplyCmd_HasAllowMissingSecretsFlag verifies the flag is still
// registered and still defaults to false. It reaches nothing: the
// tolerance it used to request is what apply does by default. The
// deprecation contract it now carries is covered in
// allow_missing_secrets_test.go.
func TestApplyCmd_HasAllowMissingSecretsFlag(t *testing.T) {
	flag := applyCmd.Flags().Lookup("allow-missing-secrets")
	if flag == nil {
		t.Fatal("expected --allow-missing-secrets flag to be registered")
	}
	if flag.DefValue != "false" {
		t.Errorf("expected default false, got %q", flag.DefValue)
	}
}

// TestApplyCmd_HasAllowPlaintextSecretsFlag verifies the Issue 10 flag
// is registered and defaults to false. The flag is plumbed into
// workspace.Applier.AllowPlaintextSecrets, which the guardrail test
// covers; here we only check the CLI wiring.
func TestApplyCmd_HasAllowPlaintextSecretsFlag(t *testing.T) {
	flag := applyCmd.Flags().Lookup("allow-plaintext-secrets")
	if flag == nil {
		t.Fatal("expected --allow-plaintext-secrets flag to be registered")
	}
	if flag.DefValue != "false" {
		t.Errorf("expected default false, got %q", flag.DefValue)
	}
}

// TestApplyCmd_AllowPlaintextSecretsThreadsToApplier verifies that
// parsing the flag populates the package-level var that runApply copies
// onto the Applier struct. The full pipeline integration (that the
// Applier then honors the field) lives in
// internal/guardrail/githubpublic_test.go; this test pins the CLI
// wiring so a future refactor can't silently drop the plumbing.
//
// --allow-missing-secrets has no counterpart here on purpose: it binds
// to no variable and reaches no field.
func TestApplyCmd_AllowPlaintextSecretsThreadsToApplier(t *testing.T) {
	// Save and restore package-level state so the test is idempotent
	// relative to other tests that inspect applyAllowPlaintextSecrets.
	savedPlain := applyAllowPlaintextSecrets
	t.Cleanup(func() {
		applyAllowPlaintextSecrets = savedPlain
	})

	// Reset to false to make sure the ParseFlags call actually sets it;
	// a no-op parse would otherwise pass the assertion below.
	applyAllowPlaintextSecrets = false

	if err := applyCmd.ParseFlags([]string{"--allow-plaintext-secrets"}); err != nil {
		t.Fatalf("ParseFlags: %v", err)
	}
	if !applyAllowPlaintextSecrets {
		t.Error("expected applyAllowPlaintextSecrets to be true after --allow-plaintext-secrets")
	}
}

func TestApplyCmd_AcceptsPositionalArg(t *testing.T) {
	// cobra.MaximumNArgs(1) should accept 0 or 1 args.
	if err := applyCmd.Args(applyCmd, []string{}); err != nil {
		t.Errorf("should accept zero args: %v", err)
	}
	if err := applyCmd.Args(applyCmd, []string{"my-workspace"}); err != nil {
		t.Errorf("should accept one arg: %v", err)
	}
	if err := applyCmd.Args(applyCmd, []string{"a", "b"}); err == nil {
		t.Error("should reject two args")
	}
}

func TestApplyModes_Values(t *testing.T) {
	// Verify the mode constants exist and are distinct, to confirm we're
	// using the right types from the workspace package.
	modes := []workspace.ApplyMode{
		workspace.ApplySingle,
		workspace.ApplyAll,
		workspace.ApplyNamed,
		workspace.ApplyWorktree,
	}
	seen := map[workspace.ApplyMode]bool{}
	for _, m := range modes {
		if seen[m] {
			t.Errorf("duplicate ApplyMode value: %d", m)
		}
		seen[m] = true
	}
}

// TestUpdateRegistry_PreservesSourceURL verifies that updateRegistry does not
// overwrite an existing SourceURL in the registry entry. This ensures that the
// original GitHub URL recorded at init time remains available for convention
// overlay discovery across subsequent apply invocations.
func TestUpdateRegistry_PreservesSourceURL(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmpDir)

	// Seed the registry with an entry that has SourceURL set (as init --from would).
	cfgDir := filepath.Join(tmpDir, "niwa")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}

	seedCfg := &config.GlobalConfig{}
	seedCfg.SetRegistryEntry("my-ws", config.RegistryEntry{
		Source:    "/old/path/.niwa/workspace.toml",
		Root:      "/old/path",
		SourceURL: "https://github.com/acme/my-ws",
	})
	if err := config.SaveGlobalConfigTo(filepath.Join(cfgDir, "config.toml"), seedCfg); err != nil {
		t.Fatal(err)
	}

	// Create a fake workspace.toml so updateRegistry can resolve an abs path.
	wsDir := filepath.Join(tmpDir, "workspace")
	niwaConfigDir := filepath.Join(wsDir, ".niwa")
	if err := os.MkdirAll(niwaConfigDir, 0o755); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(niwaConfigDir, "workspace.toml")
	if err := os.WriteFile(configPath, []byte("[workspace]\nname=\"my-ws\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Call updateRegistry as apply does after each run.
	if err := updateRegistry(configPath, niwaConfigDir, "my-ws"); err != nil {
		t.Fatalf("updateRegistry failed: %v", err)
	}

	// Reload and verify SourceURL is preserved.
	loaded, err := config.LoadGlobalConfig()
	if err != nil {
		t.Fatalf("loading global config: %v", err)
	}
	entry := loaded.LookupWorkspace("my-ws")
	if entry == nil {
		t.Fatal("expected registry entry after updateRegistry")
	}
	if entry.SourceURL != "https://github.com/acme/my-ws" {
		t.Errorf("SourceURL = %q, want %q", entry.SourceURL, "https://github.com/acme/my-ws")
	}
	// Source should now be the local config path.
	absConfigPath, _ := filepath.Abs(configPath)
	if entry.Source != absConfigPath {
		t.Errorf("Source = %q, want %q", entry.Source, absConfigPath)
	}
}

// setupRootScopeFixture builds a hermetic workspace-root fixture with one
// child instance and returns the workspace root and the instance directory.
// The root carries .niwa/workspace.toml (so cwd resolves to ApplyAll) and the
// instance carries .niwa/instance.json (so it is enumerated as a cascade
// target). No git remotes are configured, so the apply pipeline does no
// network I/O — the cascade converges the repo-less instance entirely from
// local state.
func setupRootScopeFixture(t *testing.T) (workspaceRoot, instanceDir string) {
	t.Helper()
	// runApplyIn uses os.Chdir, which leaves PWD alone, so the os.Getwd that
	// apply starts from gives the resolved path.
	workspaceRoot = canonicalTempDir(t)

	niwaDir := filepath.Join(workspaceRoot, ".niwa")
	if err := os.MkdirAll(niwaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(niwaDir, "workspace.toml"),
		[]byte("[workspace]\nname = \"cascade-ws\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	instanceDir = filepath.Join(workspaceRoot, "inst-1")
	st := &workspace.InstanceState{
		SchemaVersion: 1,
		InstanceName:  "inst-1",
		Root:          instanceDir,
	}
	if err := workspace.SaveState(instanceDir, st); err != nil {
		t.Fatal(err)
	}
	return workspaceRoot, instanceDir
}

// scopeFlag selects which of apply's two scope flags a test run passes.
type scopeFlag int

const (
	withNoScopeFlag scopeFlag = iota // plain `niwa apply`
	withCascade                      // `niwa apply --cascade`
	withNoCascade                    // `niwa apply --no-cascade`
)

// runApplyAtRoot drives runApply with cwd at the given workspace root, a
// hermetic registry and the given scope flag. It returns the runApply error so
// callers can assert on it.
func runApplyAtRoot(t *testing.T, workspaceRoot string, flag scopeFlag) error {
	t.Helper()

	// Hermetic registry: updateRegistry writes into XDG_CONFIG_HOME.
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	_, err := runApplyIn(t, workspaceRoot, nil, flag)
	return err
}

// runApplyIn drives runApply with cwd at dir, the given positional arguments
// and the given scope flag, restoring the cwd and both package-level flags
// afterward. It returns what the command wrote to its stderr and the runApply
// error. It leaves XDG_CONFIG_HOME alone, so a caller that resolves a
// workspace name through the registry sets it up first.
func runApplyIn(t *testing.T, dir string, args []string, flag scopeFlag) (string, error) {
	t.Helper()

	var stderr bytes.Buffer
	runErr := runApplyWriting(t, dir, args, flag, &stderr)
	return stderr.String(), runErr
}

// runApplyWriting is runApplyIn with the command's stderr going to stderr as
// it is written.
func runApplyWriting(t *testing.T, dir string, args []string, flag scopeFlag, stderr io.Writer) error {
	t.Helper()

	savedWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(savedWD) })
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}

	savedCascade, savedNoCascade := applyCascade, applyNoCascade
	t.Cleanup(func() { applyCascade, applyNoCascade = savedCascade, savedNoCascade })
	applyCascade = flag == withCascade
	applyNoCascade = flag == withNoCascade

	cmd := &cobra.Command{}
	cmd.SetContext(t.Context())
	cmd.SetOut(io.Discard)
	cmd.SetErr(stderr)
	return runApply(cmd, args)
}

// TestRunApply_RootScopeCascadesIntoInstances drives runApply at ROOT scope
// (cwd at the workspace root, an ApplyAll fixture with one instance) with
// --cascade and asserts the context-aware apply wiring: a cascading root apply
// materializes the root-managed config (root .claude/settings.json) AND
// proceeds into the instance cascade. The cascade is observed via a sentinel on
// the instance's state file: a converged instance has its LastApplied stamped
// and managed files recorded. This exercises behavior, not flag parsing — it
// confirms the instance loop actually runs Applier.Apply.
func TestRunApply_RootScopeCascadesIntoInstances(t *testing.T) {
	root, instanceDir := setupRootScopeFixture(t)

	if err := runApplyAtRoot(t, root, withCascade); err != nil {
		t.Fatalf("runApply (cascade) returned error: %v", err)
	}

	// Root-managed config materialized.
	rootSettings := filepath.Join(root, ".claude", "settings.json")
	if _, err := os.Stat(rootSettings); err != nil {
		t.Errorf("expected root-managed settings at %s: %v", rootSettings, err)
	}

	// Sentinel: the instance was converged by the cascade. A fresh instance
	// fixture has a zero LastApplied and no managed files; Applier.Apply
	// stamps LastApplied and records managed files when it runs.
	st, err := workspace.LoadState(instanceDir)
	if err != nil {
		t.Fatalf("loading instance state after cascade: %v", err)
	}
	if st.LastApplied.IsZero() {
		t.Error("expected instance LastApplied to be stamped after cascade, got zero")
	}
	if len(st.ManagedFiles) == 0 {
		t.Error("expected instance to have managed files after cascade, got none")
	}
}

// TestRunApply_RootScopeNoCascadeSkipsInstances drives runApply at ROOT scope
// with --no-cascade and asserts the short-circuit behavior: the root-managed
// config is still materialized (root .claude/settings.json), but the operation
// does NOT re-converge the instances beneath it. The same instance-state
// sentinel proves the cascade was skipped: the instance's state file is
// untouched (zero LastApplied, no managed files), which can only hold if
// Applier.Apply was never entered for it.
//
// This is the real --no-cascade guarantee under the #168 inherit model:
// --no-cascade caps the operation at the root scope. It is not flag-parse
// wiring — it observes that the instance loop did not run.
func TestRunApply_RootScopeNoCascadeSkipsInstances(t *testing.T) {
	root, instanceDir := setupRootScopeFixture(t)

	if err := runApplyAtRoot(t, root, withNoCascade); err != nil {
		t.Fatalf("runApply (--no-cascade) returned error: %v", err)
	}

	// Root-managed config is still materialized: --no-cascade at the root
	// refreshes the root-managed config, it does not suppress it.
	rootSettings := filepath.Join(root, ".claude", "settings.json")
	if _, err := os.Stat(rootSettings); err != nil {
		t.Errorf("expected root-managed settings at %s even with --no-cascade: %v", rootSettings, err)
	}

	// Sentinel: the instance was NOT converged. Its state file is exactly as
	// the fixture wrote it — zero LastApplied, no managed files — proving the
	// instance cascade was short-circuited.
	st, err := workspace.LoadState(instanceDir)
	if err != nil {
		t.Fatalf("loading instance state after --no-cascade: %v", err)
	}
	if !st.LastApplied.IsZero() {
		t.Errorf("expected instance LastApplied to stay zero with --no-cascade, got %v", st.LastApplied)
	}
	if len(st.ManagedFiles) != 0 {
		t.Errorf("expected instance to have no managed files with --no-cascade, got %d", len(st.ManagedFiles))
	}
}

// skipLineMarker is the part of the root-only skip line every assertion below
// keys on; the count and the flag name are asserted separately.
const skipLineMarker = "not re-converged"

// addFixtureInstance adds a repo-less child instance named name under root and
// returns its directory.
func addFixtureInstance(t *testing.T, root, name string) string {
	t.Helper()
	dir := filepath.Join(root, name)
	st := &workspace.InstanceState{SchemaVersion: 1, InstanceName: name, Root: dir}
	if err := workspace.SaveState(dir, st); err != nil {
		t.Fatal(err)
	}
	return dir
}

// setupTwoInstanceRoot builds the root-scope fixture with two instances.
func setupTwoInstanceRoot(t *testing.T) (root, inst1, inst2 string) {
	t.Helper()
	root, inst1 = setupRootScopeFixture(t)
	inst2 = addFixtureInstance(t, root, "inst-2")
	return root, inst1, inst2
}

// registerFixture points a fresh hermetic registry at the fixture's workspace
// config under the given name, so `niwa apply <name>` resolves to root.
func registerFixture(t *testing.T, root, name string) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	configDir := filepath.Join(root, ".niwa")
	if err := updateRegistry(filepath.Join(configDir, "workspace.toml"), configDir, name); err != nil {
		t.Fatalf("registering fixture: %v", err)
	}
}

// instanceState loads an instance's state file.
func instanceState(t *testing.T, dir string) *workspace.InstanceState {
	t.Helper()
	st, err := workspace.LoadState(dir)
	if err != nil {
		t.Fatalf("loading state of %s: %v", dir, err)
	}
	return st
}

// assertConverged fails unless an apply converged the instance at dir.
func assertConverged(t *testing.T, dir string) {
	t.Helper()
	st := instanceState(t, dir)
	if st.LastApplied.IsZero() || len(st.ManagedFiles) == 0 {
		t.Errorf("expected %s to be converged (LastApplied stamped, managed files recorded), got LastApplied=%v and %d managed files",
			filepath.Base(dir), st.LastApplied, len(st.ManagedFiles))
	}
}

// assertUntouched fails unless the instance at dir is exactly as the fixture
// wrote it: no LastApplied, no managed files.
func assertUntouched(t *testing.T, dir string) {
	t.Helper()
	st := instanceState(t, dir)
	if !st.LastApplied.IsZero() || len(st.ManagedFiles) != 0 {
		t.Errorf("expected %s to be left as it was, got LastApplied=%v and %d managed files",
			filepath.Base(dir), st.LastApplied, len(st.ManagedFiles))
	}
}

// assertNoSkipLine fails when stderr carries the root-only skip line.
func assertNoSkipLine(t *testing.T, stderr string) {
	t.Helper()
	if strings.Contains(stderr, skipLineMarker) {
		t.Errorf("expected no skip line on stderr, got %q", stderr)
	}
}

// TestRunApply_RootScopeDefaultSkipsInstances pins the root-only default: a
// plain apply at a root with two instances refreshes the root-managed config,
// leaves both instances as they were and prints one stderr line naming the
// count and --cascade.
func TestRunApply_RootScopeDefaultSkipsInstances(t *testing.T) {
	root, inst1, inst2 := setupTwoInstanceRoot(t)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	stderr, err := runApplyIn(t, root, nil, withNoScopeFlag)
	if err != nil {
		t.Fatalf("runApply at the root returned error: %v", err)
	}

	rootSettings := filepath.Join(root, ".claude", "settings.json")
	if _, err := os.Stat(rootSettings); err != nil {
		t.Errorf("expected the root apply to write %s: %v", rootSettings, err)
	}
	assertUntouched(t, inst1)
	assertUntouched(t, inst2)

	want := "niwa: refreshed the workspace root only; 2 instances were not re-converged (pass --cascade to re-converge them)\n"
	if stderr != want {
		t.Errorf("stderr = %q, want exactly the skip line %q", stderr, want)
	}
}

// TestRunApply_RootScopeNoInstancesPrintsNoSkipLine: a root with no instances
// has nothing to skip, so a plain apply refreshes the root and says nothing.
func TestRunApply_RootScopeNoInstancesPrintsNoSkipLine(t *testing.T) {
	root := t.TempDir()
	niwaDir := filepath.Join(root, ".niwa")
	if err := os.MkdirAll(niwaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(niwaDir, "workspace.toml"),
		[]byte("[workspace]\nname = \"empty-ws\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	stderr, err := runApplyIn(t, root, nil, withNoScopeFlag)
	if err != nil {
		t.Fatalf("runApply at an empty root returned error: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".claude", "settings.json")); err != nil {
		t.Errorf("expected the root apply to write the root settings: %v", err)
	}
	if stderr != "" {
		t.Errorf("expected nothing on stderr, got %q", stderr)
	}
}

// TestRunApply_PositionalDefaultSkipsInstances: `niwa apply <workspace-name>`
// from outside the root builds the same ApplyAll scope and gets the same
// root-only default and skip line.
func TestRunApply_PositionalDefaultSkipsInstances(t *testing.T) {
	root, inst1, inst2 := setupTwoInstanceRoot(t)
	registerFixture(t, root, "cascade-ws")

	stderr, err := runApplyIn(t, t.TempDir(), []string{"cascade-ws"}, withNoScopeFlag)
	if err != nil {
		t.Fatalf("runApply cascade-ws returned error: %v", err)
	}
	assertUntouched(t, inst1)
	assertUntouched(t, inst2)
	if !strings.Contains(stderr, "2 instances were "+skipLineMarker) || !strings.Contains(stderr, "--cascade") {
		t.Errorf("expected the skip line with the count 2 and --cascade, got %q", stderr)
	}
}

// TestRunApply_PositionalCascadeConvergesInstances: the positional form with
// --cascade converges every instance, as a plain positional apply used to.
func TestRunApply_PositionalCascadeConvergesInstances(t *testing.T) {
	root, inst1, inst2 := setupTwoInstanceRoot(t)
	registerFixture(t, root, "cascade-ws")

	stderr, err := runApplyIn(t, t.TempDir(), []string{"cascade-ws"}, withCascade)
	if err != nil {
		t.Fatalf("runApply cascade-ws --cascade returned error: %v", err)
	}
	assertConverged(t, inst1)
	assertConverged(t, inst2)
	assertNoSkipLine(t, stderr)
}

// setupSingleInstanceLayout builds a workspace whose root is itself the only
// instance (instance.json at the root's .niwa/, no child instances): the
// layout `niwa init` leaves before the first apply. resolveRegistryScope gives
// it an empty WorkspaceRoot.
func setupSingleInstanceLayout(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	niwaDir := filepath.Join(root, ".niwa")
	if err := os.MkdirAll(niwaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(niwaDir, "workspace.toml"),
		[]byte("[workspace]\nname = \"solo-ws\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st := &workspace.InstanceState{SchemaVersion: 1, InstanceName: "solo-ws", Root: root}
	if err := workspace.SaveState(root, st); err != nil {
		t.Fatal(err)
	}
	registerFixture(t, root, "solo-ws")
	return root
}

// TestRunApply_SingleInstanceLayoutConverges: where the root is the instance,
// a plain `niwa apply <name>` converges it and prints no skip line, so
// `niwa init` followed by `niwa apply <name>` still does its work.
func TestRunApply_SingleInstanceLayoutConverges(t *testing.T) {
	root := setupSingleInstanceLayout(t)

	stderr, err := runApplyIn(t, t.TempDir(), []string{"solo-ws"}, withNoScopeFlag)
	if err != nil {
		t.Fatalf("runApply solo-ws returned error: %v", err)
	}
	assertConverged(t, root)
	assertNoSkipLine(t, stderr)
}

// TestRunApply_SingleInstanceNoCascadeConvergesNothing: --no-cascade in the
// single-instance layout keeps what it always did, skipping the instance loop,
// and prints no skip line.
func TestRunApply_SingleInstanceNoCascadeConvergesNothing(t *testing.T) {
	root := setupSingleInstanceLayout(t)

	stderr, err := runApplyIn(t, t.TempDir(), []string{"solo-ws"}, withNoCascade)
	if err != nil {
		t.Fatalf("runApply solo-ws --no-cascade returned error: %v", err)
	}
	assertUntouched(t, root)
	assertNoSkipLine(t, stderr)
}

// TestRunApply_RootScopeNoCascadePrintsNoSkipLine: --no-cascade at a root
// restates the default, so the root is refreshed, the instances are left as
// they were, and the caller, who already chose root-only, gets no skip line.
func TestRunApply_RootScopeNoCascadePrintsNoSkipLine(t *testing.T) {
	root, inst1, inst2 := setupTwoInstanceRoot(t)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	stderr, err := runApplyIn(t, root, nil, withNoCascade)
	if err != nil {
		t.Fatalf("runApply --no-cascade at the root returned error: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".claude", "settings.json")); err != nil {
		t.Errorf("expected the root apply to write the root settings: %v", err)
	}
	assertUntouched(t, inst1)
	assertUntouched(t, inst2)
	assertNoSkipLine(t, stderr)
}

// TestApplyCmd_CascadeAndNoCascadeRefused: the two flags state opposite
// intents, so cobra refuses them together, naming both, before RunE runs and
// so before anything is written.
func TestApplyCmd_CascadeAndNoCascadeRefused(t *testing.T) {
	root, inst1, inst2 := setupTwoInstanceRoot(t)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	savedWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(savedWD) })
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}

	// A stub RunE turns a missed refusal into a marker instead of a real
	// apply; cobra validates flag groups before RunE.
	savedRun := applyCmd.RunE
	applyCmd.RunE = func(*cobra.Command, []string) error { return errApplyRanDespiteConflict }
	t.Cleanup(func() { applyCmd.RunE = savedRun })
	savedCascade, savedNoCascade := applyCascade, applyNoCascade
	t.Cleanup(func() { applyCascade, applyNoCascade = savedCascade, savedNoCascade })
	resetFlagsAfter(t, applyCmd, "cascade", "no-cascade")

	var buf bytes.Buffer
	rootCmd.SetOut(&buf)
	rootCmd.SetErr(&buf)
	t.Cleanup(func() {
		rootCmd.SetOut(nil)
		rootCmd.SetErr(nil)
		rootCmd.SetArgs(nil)
	})
	rootCmd.SetArgs([]string{"apply", "--cascade", "--no-cascade"})

	err = rootCmd.Execute()
	if err == nil {
		t.Fatal("expected --cascade with --no-cascade to be refused, got a successful run")
	}
	if err == errApplyRanDespiteConflict {
		t.Fatal("apply ran with both flags set; the contradiction was not refused")
	}
	if msg := err.Error(); !strings.Contains(msg, "cascade") || !strings.Contains(msg, "no-cascade") {
		t.Errorf("refusal must name both flags, got: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(root, ".claude", "settings.json")); !os.IsNotExist(statErr) {
		t.Errorf("expected no root settings to be written by a refused apply, stat err = %v", statErr)
	}
	assertUntouched(t, inst1)
	assertUntouched(t, inst2)
}

// managedPaths returns an instance's managed file paths relative to its root,
// so two fixtures' results can be compared.
func managedPaths(t *testing.T, dir string) []string {
	t.Helper()
	// State records resolved paths (/private/var on macOS), so resolve dir
	// the same way before relativizing.
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, mf := range instanceState(t, dir).ManagedFiles {
		rel, err := filepath.Rel(resolved, mf.Path)
		if err != nil {
			rel = mf.Path
		}
		out = append(out, rel)
	}
	return out
}

// TestRunApply_CascadeAtInstanceIsNoOp: at an instance, --cascade changes
// nothing. Two identical fixtures, one applied plainly and one with --cascade,
// end with the same files managed in the applied instance and the sibling
// instance untouched in both.
func TestRunApply_CascadeAtInstanceIsNoOp(t *testing.T) {
	run := func(flag scopeFlag) (managed []string, sibling string) {
		_, inst1, inst2 := setupTwoInstanceRoot(t)
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		if _, err := runApplyIn(t, inst1, nil, flag); err != nil {
			t.Fatalf("runApply in an instance (flag %d) returned error: %v", flag, err)
		}
		assertConverged(t, inst1)
		return managedPaths(t, inst1), inst2
	}

	plain, plainSibling := run(withNoScopeFlag)
	cascaded, cascadedSibling := run(withCascade)

	assertUntouched(t, plainSibling)
	assertUntouched(t, cascadedSibling)
	if strings.Join(plain, "\n") != strings.Join(cascaded, "\n") {
		t.Errorf("--cascade at an instance changed the managed files:\nplain:    %v\ncascaded: %v", plain, cascaded)
	}
}

// worktreeFiles lists every file under dir, relative to it.
func worktreeFiles(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			out = append(out, rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestRunApply_CascadeAtWorktreeIsNoOp: at a worktree, --cascade changes
// nothing. Two identical fixtures, one applied plainly and one with --cascade,
// end with the same files in the worktree, and neither apply touches the
// worktree's instance or the sibling instance.
func TestRunApply_CascadeAtWorktreeIsNoOp(t *testing.T) {
	run := func(flag scopeFlag) (files []string, inst1, inst2 string) {
		_, inst1, inst2 = setupTwoInstanceRoot(t)
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		// The content re-sync finds the worktree's repo by the instance layout
		// (<instance>/<group>/<repo>).
		if err := os.MkdirAll(filepath.Join(inst1, "public", "myrepo"), 0o755); err != nil {
			t.Fatal(err)
		}
		wt := filepath.Join(inst1, workspace.StateDir, "worktrees", "myrepo-aabbccdd")
		if err := os.MkdirAll(wt, 0o755); err != nil {
			t.Fatal(err)
		}
		// Apply looks the session up by the resolved path (/private/var on
		// macOS), so record that one.
		wt, err := filepath.EvalSymlinks(wt)
		if err != nil {
			t.Fatal(err)
		}
		sessionsDir := filepath.Join(inst1, workspace.StateDir, "sessions")
		if err := os.MkdirAll(sessionsDir, 0o700); err != nil {
			t.Fatal(err)
		}
		st := worktree.NewSessionLifecycleState("aabbccdd", "myrepo", "cascade no-op", "", wt, "")
		if err := worktree.WriteSessionLifecycleState(sessionsDir, st); err != nil {
			t.Fatal(err)
		}
		if _, err := runApplyIn(t, wt, nil, flag); err != nil {
			t.Fatalf("runApply in a worktree (flag %d) returned error: %v", flag, err)
		}
		return worktreeFiles(t, wt), inst1, inst2
	}

	plain, plainInst, plainSibling := run(withNoScopeFlag)
	cascaded, cascadedInst, cascadedSibling := run(withCascade)

	if len(plain) == 0 {
		t.Fatal("the plain worktree apply wrote nothing, so the comparison proves nothing")
	}
	for _, dir := range []string{plainInst, plainSibling, cascadedInst, cascadedSibling} {
		assertUntouched(t, dir)
	}
	if strings.Join(plain, "\n") != strings.Join(cascaded, "\n") {
		t.Errorf("--cascade at a worktree changed the files written:\nplain:    %v\ncascaded: %v", plain, cascaded)
	}
}

// TestApplyCmd_HelpStatesRootOnlyDefault pins what `niwa apply --help` says
// about the root: root-only by default, --cascade to re-converge instances,
// --no-cascade restating the default.
func TestApplyCmd_HelpStatesRootOnlyDefault(t *testing.T) {
	long := strings.Join(strings.Fields(applyCmd.Long), " ")
	for _, want := range []string{
		"If cwd is at the workspace root, materialize the root-managed config and stop: the instances beneath the root are left as they are. With --cascade, also converge every instance and each instance's worktrees.",
		"At the workspace root, apply refreshes only the root-managed config (hooks, permission posture, CLAUDE.md) by default.",
		"Use --cascade to re-converge every instance beneath the root as well.",
		"--no-cascade states the root-only default explicitly",
	} {
		if !strings.Contains(long, want) {
			t.Errorf("apply Long help is missing %q", want)
		}
	}

	cascade := applyCmd.Flags().Lookup("cascade")
	if cascade == nil {
		t.Fatal("expected --cascade flag to be registered")
	}
	if cascade.DefValue != "false" {
		t.Errorf("--cascade default = %q, want false", cascade.DefValue)
	}
	if !strings.Contains(cascade.Usage, "Without it a root apply refreshes the root only.") {
		t.Errorf("--cascade help must state the root-only default, got %q", cascade.Usage)
	}
	noCascade := applyCmd.Flags().Lookup("no-cascade")
	if noCascade == nil || !strings.Contains(noCascade.Usage, "This is already the default") {
		t.Errorf("--no-cascade help must say it restates the default, got %v", noCascade)
	}
}

// errForTest is a simple error type for test assertions.
type testErr string

func errForTest(msg string) error { return testErr(msg) }
func (e testErr) Error() string   { return string(e) }

func contains(s, substr string) bool {
	return len(s) >= len(substr) && searchString(s, substr)
}

func searchString(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}
