// Package functional contains end-to-end tests driven by godog (cucumber-style).
// Tests require a prebuilt niwa binary; invoke via `make test-functional`.
package functional

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"

	"github.com/cucumber/godog"

	"github.com/tsukumogami/niwa/internal/testutil/ghstub"
	"github.com/tsukumogami/niwa/internal/testutil/kotoenv"
)

type stateKeyType struct{}

var stateKey = stateKeyType{}

// processSandboxRoot is the one directory this test process is allowed to
// write in. TestMain allocates it under the system temp dir and every scenario
// sandbox is a child of it, so nothing the suite does can touch the checkout
// it was built from. The git fixture helpers refuse to run outside it; see
// gitfixture_test.go.
var processSandboxRoot string

// TestMain allocates the process-wide sandbox before any scenario runs and
// tears it down afterwards. A fresh MkdirTemp per process is what makes two
// concurrent runs safe: neither can see, let alone delete, the other's files.
func TestMain(m *testing.M) {
	// A run as the koto stand-in is one koto call, not a test run; see
	// koto_need_standin_test.go.
	if os.Getenv(kotoStandInEnv) == "1" {
		os.Exit(runKotoStandIn(os.Args[1:], os.Stdout, os.Stderr))
	}
	// No koto a scenario reaches may use the session backend the calling
	// shell names, which a sandboxed home doesn't keep it off (niwa#1654).
	if err := kotoenv.Clear(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	// Every scenario runs under umask 022, whatever the shell's is. The
	// fake agents and fixtures take their modes from it, and niwa's check
	// before claude rm refuses a group-writable job directory, so under
	// umask 002 the destroy, resume, reap and retask scenarios would fail
	// with the host (niwa#714). A scenario about another umask sets it with
	// "the process umask is".
	syscall.Umask(0o022)
	root, err := os.MkdirTemp("", "niwa-func-")
	if err != nil {
		fmt.Fprintf(os.Stderr, "allocating functional test sandbox: %v\n", err)
		os.Exit(1)
	}
	// Resolve symlinks once, here. The sandbox bounds check compares paths
	// textually and GIT_CEILING_DIRECTORIES needs a real path, and on some
	// systems the temp dir is reached through a symlink.
	if resolved, rerr := filepath.EvalSymlinks(root); rerr == nil {
		root = resolved
	}
	if err := checkSandboxIsOutsideAnyRepo(root); err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		_ = os.RemoveAll(root)
		os.Exit(1)
	}
	processSandboxRoot = root
	// Nothing the suite starts may reach the developer's gh or their token;
	// see gh_stub_test.go.
	ghStubDir = filepath.Join(root, "gh-stub")
	if ghCalls, err = ghstub.Install(ghStubDir); err != nil {
		fmt.Fprintf(os.Stderr, "putting the gh stand-in on PATH: %v\n", err)
		_ = os.RemoveAll(root)
		os.Exit(1)
	}

	code := m.Run()

	if calls := ghCalls(); calls != "" {
		fmt.Fprintf(os.Stderr, "FAIL: the suite reached a gh it didn't expect:\n%s%s\n", calls, ghAdvice)
		code = 1
	}

	if os.Getenv("NIWA_TEST_KEEP_SANDBOX") != "" {
		fmt.Fprintf(os.Stderr, "NIWA_TEST_KEEP_SANDBOX set; sandbox kept at %s\n", root)
	} else if err := os.RemoveAll(root); err != nil {
		fmt.Fprintf(os.Stderr, "warning: removing sandbox %s: %v\n", root, err)
	}
	os.Exit(code)
}

// checkSandboxIsOutsideAnyRepo fails the run if any ancestor of root is a git
// repository. Nothing today can trip it -- MkdirTemp("") lands in the system
// temp dir. It's here for the change that someday re-parents the sandbox back
// under the checkout "just for debugging": the fixture runs real `git add` and
// `git push`, so a sandbox inside a repository is how a test suite ends up
// committing someone's working tree.
func checkSandboxIsOutsideAnyRepo(root string) error {
	for dir := root; ; {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return fmt.Errorf("functional test sandbox %s sits inside the git repository at %s; "+
				"the suite runs real git commands and must never be rooted in a repository", root, dir)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return nil
		}
		dir = parent
	}
}

// testState holds per-scenario state. The Before hook resets it so each
// scenario starts from a clean sandbox (fresh $HOME, fresh workspace root).
type testState struct {
	binPath             string               // absolute path to the niwa test binary
	sandbox             string               // this scenario's sandbox dir (parent of homeDir/tmpDir/workspaceRoot)
	homeDir             string               // sandboxed $HOME for this scenario (holds .niwa/, .bashrc, etc.)
	tmpDir              string               // scenario-scoped $TMPDIR (writes landed here stay isolated)
	workspaceRoot       string               // sandboxed directory where workspaces live
	stdout              string               // last command's stdout
	stderr              string               // last command's stderr
	recordedRootEntries []string             // workspace root entry names as last recorded (admission scenarios)
	exitCode            int                  // last command's exit code
	lastRunDuration     time.Duration        // last command's wall time (runNiwa, runNiwaWithStdin)
	inheritedPath       string               // when set, buildEnv puts this after the prepended dirs instead of the suite's own PATH
	lineageTree         *lineageTreeState    // the named dispatches a lineage tree scenario keeps
	remembered          *rememberedMapping   // a session mapping and the instances, kept to compare after a step
	sandboxFiles        sandboxSnapshot      // files under the sandbox as last recorded (vault fallback leak checks)
	shellPwd            string               // pwd reported by the last wrapped-shell run
	generatedPrompt     string               // the oversized prompt a spill scenario dispatched
	shellStartPwd       string               // cwd the wrapped shell started in (for "did not change" assertions)
	envOverrides        map[string]string    // per-scenario env var overrides (win over defaults)
	gitServer           *localGitServer      // local bare-repo server for offline clone tests
	repoURLs            map[string]string    // name → file:// URL for repos created by localGitServer
	githubFake          *tarballFakeServer   // GitHub API fake (per-scenario; spawned lazily)
	reviewFake          *reviewFakeGitHub    // the review-request GitHub fake, when a scenario started one
	infisicalFake       *infisicalFakeServer // Infisical management REST double (per-scenario; spawned lazily)
	pathPrefix          string               // dir prepended to $PATH for niwa subprocesses (e.g. a fake claude)
	sharedBinDir        string               // dir always prepended to $PATH holding hermetic stubs (e.g. a fake infisical)

	// printedWorktreePath records the stdout of the last `niwa worktree
	// from-hook` create dispatch (the bare absolute worktree path the hook
	// prints back to Claude), so a later step can assert it exists / is gone.
	printedWorktreePath string

	// Session scenario state. Carry session lifecycle state between steps
	// in a single scenario; zeroed per the Before hook's fresh allocation.
	lastSessionID           string // ID parsed from `niwa session create`
	lastSessionWorktreePath string // worktree path parsed from `niwa session create`

	// worktreeFileSnapshots records the bytes of named files inside the last
	// worktree at snapshot time, so a later step can assert an idempotent
	// re-apply produced no spurious change. Keyed by worktree-relative path.
	worktreeFileSnapshots map[string]string

	// lastDispatchInstancePath records the instance directory the last `niwa
	// dispatch` run created, so later steps can assert on it without
	// hardcoding the random name suffix. The name is "<config>+-<8 hex>" or
	// "<config>+<slug>-<8 hex>"; see dispatchInstanceNameRe, recordDispatchInstance
	// for which steps fill it in, and findDispatchInstance for why "last" is
	// decided by modification time.
	lastDispatchInstancePath string

	// Session-message acceptance state. See session_message_steps_test.go.

	// rememberedMachineConfig is the machine config.toml exactly as a scenario
	// recorded it, so a later step can prove a dispatch that printed the
	// one-time explanation left the file alone (the notice is remembered in a
	// marker file beside it, never by rewriting it).
	rememberedMachineConfig []byte

	// rememberedStdout is a dispatch's standard output, kept so a second
	// dispatch's can be compared against it.
	rememberedStdout string

	// personalClaudeSettingsBytes and personalClaudeSettingsModTime snapshot
	// the developer's own Claude Code user settings at seed time. A dispatch
	// must leave both alone: the accept-messages decision travels as a launch
	// flag exactly so one dispatch cannot change what every other session on
	// the machine does.
	personalClaudeSettingsBytes   []byte
	personalClaudeSettingsModTime time.Time

	// parallelRuns holds one entry per command started by the parallel pty
	// step, in launch order. Each run's transcript and exit code are kept
	// apart, because the assertions are about individual runs -- "every
	// transcript has exactly one audit line" is not a statement about their
	// concatenation.
	parallelRuns []ptyRun

	// heldLocks are advisory locks a scenario is holding to stand in for a live
	// worker, kept open because a flock lives on the open file description:
	// closing the file releases the lock, so the handle has to outlive the step
	// that took it. Released when the scenario ends.
	heldLocks []*os.File

	// background is the niwa command a scenario started without waiting for
	// it, and interrupt the fakes the interrupt scenarios stand up; see
	// dispatch_interrupt_steps_test.go.
	background *backgroundNiwa
	interrupt  interruptFakes

	// retask is what the retask scenarios remember between steps; see
	// retask_steps_test.go.
	retask *retaskScenario

	// authorityChangeNoted holds the worker's two authority record copies
	// as a niwa authority change scenario noted them; see
	// authority_change_steps_test.go.
	authorityChangeNoted map[string][]byte
	// authorityChangeKeys are the caller keys a scenario bound to kept
	// dispatches' sessions, by kept name.
	authorityChangeKeys map[string]string

	// authority is what the dispatch-authority scenarios remember between
	// steps; see dispatch_authority_steps_test.go.
	authority authorityScenario

	// authorityRead is what the authority read-back scenarios remember; see
	// authority_read_steps_test.go.
	authorityRead authorityReadScenario

	// gate is what the gate-contract scenarios remember; see
	// authority_contract_steps_test.go.
	gate authorityGateScenario

	// mirror is what the mirror-repair scenarios remember; see
	// mirror_steps_test.go.
	mirror *mirrorScenario

	// reference holds what the reference-clone steps remember; nil until
	// one of them runs (see referenceState).
	reference *referenceScenario

	// observe holds what the session watcher steps remember; nil until one
	// of them runs (see observeState).
	observe *observeScenario

	// dissociate holds what the niwa dissociate steps remember; nil until
	// one of them runs (see dissociateState).
	dissociate *dissociateScenario

	// overInstances are the dispatch instances the over-command scenarios
	// remembered, by the name they gave each (see over_command_steps_test.go).
	overInstances map[string]string

	// plugins is the plugin-release-hold scenario state: the marketplaces
	// published to the fakes and the releases each one has (see
	// pluginstore_steps_test.go).
	plugins *pluginStoreScenario

	// cleanups run in the After hook, last registered first, so a scenario
	// that started a process or a listener stops it however the scenario
	// ended.
	cleanups []func()

	// Codex acceptance state. See codex_agent_steps_test.go.

	// stagedFiles and stagedSymlinks accumulate fixture content (repo-relative
	// path → content / link target) that the next fixture-repo step commits and
	// then drains, so a scenario can build up a repository's committed shape one
	// readable step at a time.
	stagedFiles    map[string]string
	stagedSymlinks map[string]string

	// codexConfigSeed is the developer Codex config exactly as the scenario
	// seeded it, kept so the additivity check can compare what niwa left behind
	// against what was there before.
	codexConfigSeed []byte

	// codexCredentialBytes and codexCredentialModTime snapshot the developer's
	// Codex credential file at seed time; niwa must leave both untouched.
	codexCredentialBytes   []byte
	codexCredentialModTime time.Time

	// workspaceRootAlias is the symlinked path the scenario drove niwa through
	// when the workspace root is reached through a symlink. Empty otherwise.
	// The trust keys niwa writes must name the resolved path, never this one.
	workspaceRootAlias string

	// codexSessionOutput holds the combined output of the last live Codex
	// invocation, for the gated scenarios that inspect what a session printed.
	codexSessionOutput string

	// codexResolvedSkills is the skills list the last prompt-input render
	// reported, and codexResolvedSkillsDir the directory that render ran from.
	// The directory is kept because every assertion about the list is really
	// an assertion about where the session stood.
	codexResolvedSkills    []codexPromptInputSkill
	codexResolvedSkillsDir string

	// restoreOnCleanup are directories a scenario made read-only on purpose.
	// The After hook puts them back, because a sandbox holding an unwritable
	// directory cannot be removed with the rest of them.
	restoreOnCleanup []string
}

func getState(ctx context.Context) *testState {
	if s, ok := ctx.Value(stateKey).(*testState); ok {
		return s
	}
	return nil
}

func setState(ctx context.Context, s *testState) context.Context {
	return context.WithValue(ctx, stateKey, s)
}

// functionalBinary returns NIWA_TEST_BINARY for a test that runs the niwa
// binary. With it unset, the test can't run a scenario: under CI (CI or
// GITHUB_ACTIONS set) that fails the test, so a CI command that runs the
// package without the binary can't pass as if the suite had run; elsewhere
// the test skips with a line saying the suite didn't run, so a developer's
// `go test ./...` stays green without hiding it. The CI unit commands and
// make test-authority's unit step leave the binary tests out by name with
// -skip, since the functional jobs run them with the binary.
func functionalBinary(t *testing.T) string {
	t.Helper()
	binPath := os.Getenv("NIWA_TEST_BINARY")
	if binPath != "" {
		return binPath
	}
	if runningInCI() {
		t.Fatal("no functional scenario ran: NIWA_TEST_BINARY unset; run the suite with 'make test-functional'")
	}
	t.Skip("functional suite not run: NIWA_TEST_BINARY unset")
	return ""
}

// TestFeatures is the godog entry point. Without NIWA_TEST_BINARY it fails
// under CI and skips elsewhere (functionalBinary); the Makefile's
// test-functional target sets NIWA_TEST_BINARY after building.
func TestFeatures(t *testing.T) {
	binPath := functionalBinary(t)

	absBin, err := filepath.Abs(binPath)
	if err != nil {
		t.Fatalf("resolving binary path: %v", err)
	}
	binPath = absBin

	// NIWA_TEST_PATHS is a colon-joined list of feature files, each of which
	// may carry a godog line filter (features/a.feature:12). A malformed value
	// stops the test here, before godog runs a scenario.
	paths := []string{"features"}
	if p := os.Getenv("NIWA_TEST_PATHS"); p != "" {
		parsed, err := parseFeaturePaths(p)
		if err != nil {
			t.Fatalf("NIWA_TEST_PATHS: %v", err)
		}
		paths = parsed
	}

	// Strict fails a scenario on an undefined or pending step, which godog
	// otherwise lets pass. The live-agent gates skip with a reason instead of
	// going pending, so Strict trips only on a step that really didn't run.
	opts := &godog.Options{
		Format:   "pretty",
		Paths:    paths,
		TestingT: t,
		Strict:   true,
	}
	if tags := os.Getenv("NIWA_TEST_TAGS"); tags != "" {
		opts.Tags = tags
	}

	record := newRunRecord(exemptions, expectedSkips)
	suite := godog.TestSuite{
		ScenarioInitializer: func(ctx *godog.ScenarioContext) {
			// First, so a scenario whose own Before hook fails is counted.
			record.hooks(ctx)
			initializeScenario(ctx, binPath)
		},
		Options: opts,
	}
	code := suite.Run()
	// The records go to stdout unindented, so `grep '^exempt:'` and
	// `grep '^skipped:'` find them in a -v log; t.Log would prefix each line.
	// Only a run with no path or tag filter selects every scenario, so only
	// it can call an entry whose scenario wasn't selected stale.
	reportOpts := reportOptions{
		full:   os.Getenv("NIWA_TEST_PATHS") == "" && os.Getenv("NIWA_TEST_TAGS") == "",
		ci:     runningInCI(),
		goos:   runtime.GOOS,
		getenv: os.Getenv,
	}
	for _, problem := range record.report(os.Stdout, reportOpts) {
		t.Error(problem)
	}
	if code != 0 {
		t.Fatal("functional tests failed")
	}
}

func initializeScenario(ctx *godog.ScenarioContext, binPath string) {
	ctx.Before(func(ctx context.Context, sc *godog.Scenario) (context.Context, error) {
		// Each scenario gets a fresh, uniquely named sandbox under the
		// process-wide root. MkdirTemp rather than wiping a fixed path: a
		// fixed path is shared with every other process in the checkout, and
		// wiping it deletes whatever a concurrent run has live there. Set
		// NIWA_TEST_KEEP_SANDBOX to keep these around for inspection -- the
		// After hook prints the path of any scenario that failed.
		sandbox, err := os.MkdirTemp(processSandboxRoot, "scenario-*")
		if err != nil {
			return ctx, fmt.Errorf("allocating scenario sandbox: %w", err)
		}
		homeDir := filepath.Join(sandbox, "home")
		tmpDir := filepath.Join(sandbox, "tmp")
		for _, d := range []string{homeDir, tmpDir} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				return ctx, err
			}
		}

		// Seed the machine config with a launch floor no runner's disk can
		// miss. The admission check stays live in every scenario, but a runner
		// with less free space than the 15 GiB default can't refuse the
		// scenarios that dispatch or create. A scenario that sets its own floor
		// replaces this value through the merge in session_message_steps_test.go,
		// and one that replaces the whole file carries the floor itself.
		if err := writeSandboxMachineConfigSeed(homeDir); err != nil {
			return ctx, err
		}

		// sharedBinDir holds hermetic stubs that every scenario needs on PATH
		// regardless of any per-scenario pathPrefix fake. It carries a fake
		// `infisical` so a `niwa create` whose config declares an infisical
		// vault provider never shells out to the real Infisical CLI (which,
		// on a machine where it is installed, contacts the network / demands a
		// login and fails the run). See writeFakeInfisical.
		sharedBinDir := filepath.Join(sandbox, "shared-bin")
		if err := writeStandIns(sharedBinDir); err != nil {
			return ctx, err
		}

		// workspaceRoot must live outside any existing niwa instance tree so that
		// niwa init's CheckInitConflicts check does not fire when the developer's
		// machine has a niwa workspace ancestor covering the repo root. The
		// process-wide temp root already guarantees a clean parent, so this can
		// just be a child of the scenario sandbox.
		workspaceRoot := filepath.Join(sandbox, "workspace-root")
		if err := os.MkdirAll(workspaceRoot, 0o755); err != nil {
			return ctx, err
		}

		gitServerDir := filepath.Join(sandbox, "gitserver")
		gs, err := newLocalGitServer(gitServerDir)
		if err != nil {
			return ctx, err
		}

		state := &testState{
			binPath:       binPath,
			sandbox:       sandbox,
			homeDir:       homeDir,
			tmpDir:        tmpDir,
			workspaceRoot: workspaceRoot,
			sharedBinDir:  sharedBinDir,
			envOverrides:  make(map[string]string),
			gitServer:     gs,
			repoURLs:      make(map[string]string),

			stagedFiles:    make(map[string]string),
			stagedSymlinks: make(map[string]string),
		}
		return setState(ctx, state), nil
	})

	// After hook: tear down per-scenario fakes.
	ctx.After(func(ctx context.Context, sc *godog.Scenario, scenarioErr error) (context.Context, error) {
		s := getState(ctx)
		if s == nil {
			return ctx, nil
		}
		if scenarioErr != nil && os.Getenv("NIWA_TEST_KEEP_SANDBOX") != "" {
			fmt.Fprintf(os.Stderr, "scenario %q failed; its sandbox is at %s\n", sc.Name, s.sandbox)
		}
		// A failed assertion names what it expected, not why niwa did what
		// it did, and niwa's own output lives only in the scenario's state.
		// Print the last command's result so a CI log carries it.
		if scenarioErr != nil {
			fmt.Fprintf(os.Stderr, "scenario %q failed; its last command exited %d\n--- stdout ---\n%s\n--- stderr ---\n%s\n--- end ---\n",
				sc.Name, s.exitCode, s.stdout, s.stderr)
		}
		if s.githubFake != nil {
			s.githubFake.Close()
			s.githubFake = nil
		}
		if s.infisicalFake != nil {
			s.infisicalFake.Close()
			s.infisicalFake = nil
		}
		// Closing releases the flock with it, which is the point: a lock left
		// held would outlive the scenario that meant it to stand for a live
		// worker.
		for _, f := range s.heldLocks {
			_ = f.Close()
		}
		s.heldLocks = nil
		// A dispatch starts a session watcher that outlives the command, in
		// every scenario that dispatches a Claude session. Kill this
		// scenario's own, found by their working directory in its home, so
		// none outlives the sandbox it watches.
		killScenarioWatchers(s)
		for i := len(s.cleanups) - 1; i >= 0; i-- {
			s.cleanups[i]()
		}
		s.cleanups = nil
		// A scenario that made a directory read-only to force a delivery
		// failure has to hand it back, or the sandbox it lives in outlives the
		// run.
		for _, dir := range s.restoreOnCleanup {
			_ = os.Chmod(dir, 0o755)
		}
		s.restoreOnCleanup = nil
		return ctx, newGhCalls()
	})

	// Environment
	ctx.Step(`^a clean niwa environment$`, aCleanNiwaEnvironment)
	ctx.Step(`^a workspace "([^"]*)" exists$`, aWorkspaceExists)
	ctx.Step(`^a registered workspace "([^"]*)" exists$`, aRegisteredWorkspaceExists)
	ctx.Step(`^a workspace "([^"]*)" exists with body:$`, aWorkspaceExistsWithBody)
	ctx.Step(`^an instance "([^"]*)" of workspace "([^"]*)" exists with repos "([^"]*)"$`, func(ctx context.Context, instanceName, workspaceName, repos string) (context.Context, error) {
		return aWorkspaceInstanceExistsWithRepos(ctx, workspaceName, instanceName, repos)
	})
	ctx.Step(`^I set env "([^"]*)" to "([^"]*)"$`, iSetEnv)
	ctx.Step(`^I set env "([^"]*)" to a temp path$`, iSetEnvToTempPath)

	// Commands
	ctx.Step(`^I run "([^"]*)"$`, iRun)
	ctx.Step(`^I run "([^"]*)" from workspace "([^"]*)"$`, iRunFromWorkspace)
	ctx.Step(`^I run "([^"]*)" from workspace "([^"]*)" with no terminal$`, iRunFromWorkspaceWithNoTerminal)
	ctx.Step(`^I run "([^"]*)" from workspace root$`, iRunFromWorkspaceRoot)
	ctx.Step(`^I source the bash wrapper and run "([^"]*)" from workspace "([^"]*)"$`, iSourceWrapperAndRunFromWorkspace)
	ctx.Step(`^I source the bash wrapper and run "([^"]*)"$`, iSourceWrapperAndRun)
	ctx.Step(`^I source the noisy bash wrapper and run "([^"]*)" from workspace "([^"]*)"$`, iSourceNoisyWrapperAndRunFromWorkspace)
	ctx.Step(`^I run completion for "([^"]*)" with prefix "([^"]*)"$`, iRunCompletion)
	ctx.Step(`^I run completion for "([^"]*)" with prefix "([^"]*)" from instance "([^"]*)" of workspace "([^"]*)"$`, iRunCompletionFromInstance)
	ctx.Step(`^I source the installer env file and run completion for "([^"]*)" with prefix "([^"]*)"$`, iSourceShellInitAndRunCompletion)
	ctx.Step(`^the "([^"]*)" shell-init output contains "([^"]*)"$`, shellInitContains)

	// Personal overlay
	ctx.Step(`^a personal overlay exists with body:$`, aPersonalOverlayExistsWithBody)

	// Local git server
	ctx.Step(`^a local git server is set up$`, aLocalGitServerIsSetUp)
	ctx.Step(`^a config repo "([^"]*)" exists with body:$`, aConfigRepoExistsWithBody)
	ctx.Step(`^a config repo "([^"]*)" exists with a "([^"]*)" source file and body:$`, aConfigRepoWithSourceFileAndBody)
	ctx.Step(`^an overlay repo "([^"]*)" exists with body:$`, anOverlayRepoExistsWithBody)
	ctx.Step(`^a source repo "([^"]*)" exists$`, aSourceRepoExists)
	ctx.Step(`^a source repo "([^"]*)" exists with a commit$`, aSourceRepoExistsWithACommit)
	ctx.Step(`^I run niwa init from config repo "([^"]*)"$`, iRunNiwaInitFromConfigRepo)
	ctx.Step(`^I run niwa init from config repo "([^"]*)" with overlay "([^"]*)"$`, iRunNiwaInitFromConfigRepoWithOverlay)
	ctx.Step(`^I run niwa init "([^"]*)" from config repo "([^"]*)"$`, iRunNiwaInitNamedFromConfigRepo)
	ctx.Step(`^I run niwa init "([^"]*)" from config repo "([^"]*)" with --rebind$`, iRunNiwaInitNamedFromConfigRepoWithRebind)
	ctx.Step(`^I source the bash wrapper and run niwa init "([^"]*)" from config repo "([^"]*)"$`, iSourceWrapperAndRunNiwaInitNamed)
	ctx.Step(`^I pre-create directory "([^"]*)"$`, iPreCreateDirectory)
	ctx.Step(`^the registry already has workspace "([^"]*)" rooted at "([^"]*)"$`, iRegisterWorkspaceAt)
	ctx.Step(`^the workspace root "([^"]*)" has a workspace\.toml$`, theWorkspaceRootHasWorkspaceTOML)
	ctx.Step(`^the file "([^"]*)" exists under workspace root "([^"]*)"$`, theFileExistsUnderWorkspaceRoot)
	ctx.Step(`^the file "([^"]*)" does not exist under workspace root "([^"]*)"$`, theFileDoesNotExistUnderWorkspaceRoot)
	ctx.Step(`^the file "([^"]*)" under workspace root "([^"]*)" contains "([^"]*)"$`, theFileUnderWorkspaceRootContains)
	ctx.Step(`^the registry has workspace "([^"]*)" rooted at "([^"]*)"$`, theRegistryHasWorkspaceRootedAt)
	ctx.Step(`^the registry entry "([^"]*)" still points at "([^"]*)"$`, theRegistryHasWorkspaceRootedAt)
	ctx.Step(`^niwa go "([^"]*)" from outside lands in "([^"]*)"$`, niwaGoFromOutsideLandsIn)
	ctx.Step(`^I run "([^"]*)" from instance "([^"]*)" of workspace "([^"]*)"$`, iRunFromInstance)
	ctx.Step(`^the instance "([^"]*)" exists$`, theInstanceExists)
	ctx.Step(`^the instance "([^"]*)" does not exist$`, theInstanceDoesNotExist)
	ctx.Step(`^a source repo "([^"]*)" exists with the setup script:$`, aSourceRepoWithTheSetupScript)
	ctx.Step(`^the last commit in repo "([^"]*)" of instance "([^"]*)" is "([^"]*)"$`, theLastCommitInRepoIs)
	ctx.Step(`^the repo "([^"]*)" exists in instance "([^"]*)"$`, theRepoExistsInInstance)

	// workspace-config-sources scenarios (PRD #72 regression + R28 lazy convert)
	ctx.Step(`^the config repo "([^"]*)" is force-pushed to:$`, func(ctx context.Context, name string, body *godog.DocString) (context.Context, error) {
		return theConfigRepoIsForcePushedTo(ctx, name, body.Content)
	})
	ctx.Step(`^the config repo "([^"]*)" is unreachable$`, theConfigRepoIsUnreachable)
	ctx.Step(`^the provenance marker exists$`, theProvenanceMarkerExistsInWorkspaceRoot)
	ctx.Step(`^the config dir is a git working tree from config repo "([^"]*)"$`, theConfigDirIsAGitWorkingTree)
	ctx.Step(`^a dispatch brief "([^"]*)" exists in the workspace root$`, aDispatchBriefExistsInWorkspaceRoot)
	ctx.Step(`^the dispatch brief "([^"]*)" still exists in the workspace root$`, theDispatchBriefStillExistsInWorkspaceRoot)
	ctx.Step(`^a local file "([^"]*)" with content "([^"]*)" exists under the workspace root$`, aLocalFileExistsUnderWorkspaceRoot)
	ctx.Step(`^the file "([^"]*)" under the workspace root contains "([^"]*)"$`, theMaterializedFileAtWorkspaceRootContains)
	ctx.Step(`^the JSON file "([^"]*)" under the workspace root has no key "([^"]*)"$`, theJSONFileAtWorkspaceRootHasNoKey)
	ctx.Step(`^the JSON file "([^"]*)" under the workspace root has key "([^"]*)" equal to "([^"]*)"$`, theJSONFileAtWorkspaceRootHasKeyEqualTo)

	// Assertions
	ctx.Step(`^the exit code is (\d+)$`, theExitCodeIs)
	ctx.Step(`^the exit code is not (\d+)$`, theExitCodeIsNot)
	ctx.Step(`^I append "([^"]*)" to file "([^"]*)" in instance "([^"]*)"$`, iAppendToFileInInstance)
	ctx.Step(`^the file "([^"]*)" in HOME contains "([^"]*)"$`, theFileInHomeContains)
	ctx.Step(`^the output contains "([^"]*)"$`, theOutputContains)
	ctx.Step(`^the output does not contain "([^"]*)"$`, theOutputDoesNotContain)
	ctx.Step(`^the output equals "([^"]*)"$`, theOutputEquals)
	ctx.Step(`^the output is empty$`, theOutputIsEmpty)
	ctx.Step(`^the error output contains "([^"]*)"$`, theErrorOutputContains)
	ctx.Step(`^the error output does not contain "([^"]*)"$`, theErrorOutputDoesNotContain)
	ctx.Step(`^the error output does not contain an ANSI escape sequence$`, theErrorOutputDoesNotContainAnsiEscapeSequence)
	ctx.Step(`^the response file contains the path to workspace "([^"]*)"$`, theResponseFileContainsWorkspace)
	ctx.Step(`^the response file contains the path to the parent of workspace "([^"]*)"$`, theResponseFileContainsWorkspaceParent)
	ctx.Step(`^the response file does not exist$`, theResponseFileDoesNotExist)
	ctx.Step(`^the response file is empty$`, theResponseFileIsEmpty)
	ctx.Step(`^the workspace "([^"]*)" does not exist$`, theWorkspaceDirDoesNotExist)
	ctx.Step(`^the instance "([^"]*)" of workspace "([^"]*)" exists$`, theInstanceOfWorkspaceExists)
	ctx.Step(`^the instance "([^"]*)" of workspace "([^"]*)" does not exist$`, theInstanceOfWorkspaceDoesNotExist)
	ctx.Step(`^the wrapped shell ended in workspace "([^"]*)"$`, theWrappedShellEndedInWorkspace)
	ctx.Step(`^the wrapped shell did not change directory$`, theWrappedShellDidNotChangeDirectory)
	ctx.Step(`^no niwa temp files remain in the system temp directory$`, noNiwaTempFilesRemain)
	ctx.Step(`^a foreign directory "([^"]*)" exists in the workspace root$`, aForeignDirectoryExistsAtInstancePath)
	ctx.Step(`^an interrupted create left "([^"]*)" in the workspace root$`, anInterruptedCreateLeftDirectory)
	ctx.Step(`^I run "([^"]*)" from directory "([^"]*)" under workspace "([^"]*)"$`, iRunFromDirectoryUnderWorkspace)
	ctx.Step(`^I run "([^"]*)" from instance "([^"]*)" through a link to the workspace root$`, iRunFromInstanceThroughALink)
	ctx.Step(`^I remove "([^"]*)" under workspace root "([^"]*)"$`, iRemovePathUnderWorkspaceRoot)
	ctx.Step(`^I write "([^"]*)" to file "([^"]*)" in repo "([^"]*)" of instance "([^"]*)"$`, func(ctx context.Context, content, relPath, groupRepo, instanceName string) (context.Context, error) {
		return iWriteFileToRepoInInstance(ctx, content, relPath, groupRepo, instanceName)
	})
	ctx.Step(`^I write to file "([^"]*)" in repo "([^"]*)" of instance "([^"]*)" with body:$`, iWriteFileBodyToRepoInInstance)
	ctx.Step(`^I write an executable file "([^"]*)" in repo "([^"]*)" of instance "([^"]*)" with body:$`, iWriteExecutableFileToRepoInInstance)
	ctx.Step(`^the completion output contains "([^"]*)"$`, theCompletionOutputContains)
	ctx.Step(`^the completion output does not contain "([^"]*)"$`, theCompletionOutputDoesNotContain)
	ctx.Step(`^the completion description for "([^"]*)" is "([^"]*)"$`, theCompletionDescriptionMatches)

	// File assertions
	ctx.Step(`^the file "([^"]*)" exists in instance "([^"]*)"$`, theFileExistsInInstance)
	ctx.Step(`^the file "([^"]*)" does not exist in instance "([^"]*)"$`, theFileDoesNotExistInInstance)
	ctx.Step(`^the file "([^"]*)" in instance "([^"]*)" contains "([^"]*)"$`, theFileInInstanceContains)
	ctx.Step(`^the file "([^"]*)" in instance "([^"]*)" does not contain "([^"]*)"$`, theFileInInstanceDoesNotContain)

	// Claude integration
	ctx.Step(`^claude is available$`, claudeIsAvailable)
	ctx.Step(`^I run claude -p from instance root "([^"]*)" with prompt:$`, iRunClaudePFromInstanceRoot)
	ctx.Step(`^I run claude -p from repo "([^"]*)" in instance "([^"]*)" with prompt:$`, iRunClaudePFromRepoInInstance)

	// --- Session lifecycle steps ---
	ctx.Step(`^I call niwa_create_session for repo "([^"]*)" with purpose "([^"]*)" in instance "([^"]*)"$`, iCallCreateSession)
	ctx.Step(`^I call niwa worktree create for repo "([^"]*)" with purpose "([^"]*)" in instance "([^"]*)"$`, iCallCreateWorktree)
	ctx.Step(`^I call niwa worktree apply for the last session in instance "([^"]*)"$`, iCallApplyWorktree)
	ctx.Step(`^I call niwa session apply for the last session in instance "([^"]*)"$`, iCallApplySessionAlias)
	ctx.Step(`^I snapshot the file "([^"]*)" in the last worktree$`, iSnapshotLastWorktreeFile)
	ctx.Step(`^the file "([^"]*)" in the last worktree is unchanged$`, theLastWorktreeFileIsUnchanged)
	ctx.Step(`^the last command stderr contains the session deprecation notice$`, theLastCommandStderrContainsDeprecationNotice)
	ctx.Step(`^I call niwa_destroy_session in instance "([^"]*)"$`, iCallDestroySession)
	ctx.Step(`^I run niwa session detach for the last session in instance "([^"]*)"$`, iRunSessionDetachForLastSessionInInstance)
	ctx.Step(`^I run "([^"]*)" from channeled instance "([^"]*)"$`, iRunFromChanneledInstance)
	ctx.Step(`^I seed a live attach sentinel for the last session in instance "([^"]*)"$`, iSeedLiveAttachSentinelForLastSession)
	ctx.Step(`^I call niwa_destroy_session without force in instance "([^"]*)"$`, iCallDestroySessionWithoutForce)
	ctx.Step(`^I write an uncommitted change "([^"]*)" in the last worktree$`, iWriteUncommittedChangeInLastWorktree)
	ctx.Step(`^I call niwa worktree destroy for the last session in instance "([^"]*)"$`, iCallDestroyWorktree)
	ctx.Step(`^I call niwa worktree destroy --force for the last session in instance "([^"]*)"$`, iCallDestroyWorktreeForce)
	ctx.Step(`^the session is active in instance "([^"]*)"$`, theSessionIsActiveInInstance)
	ctx.Step(`^the last session is active in instance "([^"]*)"$`, theSessionIsActiveInInstance)
	ctx.Step(`^the session is ended in instance "([^"]*)"$`, theSessionIsEndedInInstance)
	ctx.Step(`^the session worktree exists in instance "([^"]*)"$`, theSessionWorktreeExistsInInstance)
	ctx.Step(`^the session scaffold directory "([^"]*)" exists in the worktree$`, theSessionScaffoldDirExistsInWorktree)
	// --- Session CLI steps (Issue #5) ---
	ctx.Step(`^the response file contains the last session worktree path in instance "([^"]*)"$`, theResponseFileContainsLastSessionWorktreePath)
	ctx.Step(`^the response file contains a path under instance "([^"]*)" worktrees directory$`, theResponseFileContainsPathUnderWorktreesDir)
	ctx.Step(`^a session lifecycle state file exists for repo "([^"]*)" with status "([^"]*)" in instance "([^"]*)"$`, aSessionLifecycleStateExistsForRepo)
	ctx.Step(`^I run "niwa go ([^"]*)" with last session id$`, iRunNiwaGoWithLastSessionID)

	// --- Session destroy gate + branch/worktree assertions ---
	ctx.Step(`^the last MCP response contains code "([^"]*)"$`, theLastMCPResponseContainsCode)
	ctx.Step(`^the main clone of "([^"]*)" in instance "([^"]*)" is on branch "([^"]*)"$`, theMainCloneIsOnBranch)
	ctx.Step(`^the session branch exists in repo "([^"]*)" of instance "([^"]*)"$`, theSessionBranchExistsInRepo)
	ctx.Step(`^the session branch does not exist in repo "([^"]*)" of instance "([^"]*)"$`, theSessionBranchDoesNotExistInRepo)
	ctx.Step(`^the session worktree directory does not exist$`, theSessionWorktreeDirectoryDoesNotExist)

	ctx.Step(`^a single-repo channeled workspace "([^"]*)" exists$`, iSetUpSingleRepoChanneledWorkspace)
	ctx.Step(`^a single-repo channeled workspace "([^"]*)" exists with repo content$`, iSetUpSingleRepoChanneledWorkspaceWithContent)
	ctx.Step(`^the file "([^"]*)" exists in the last worktree$`, theFileExistsInLastWorktree)
	ctx.Step(`^the file "([^"]*)" in the last worktree contains "([^"]*)"$`, theFileInLastWorktreeContains)
	ctx.Step(`^the file "([^"]*)" in the last worktree does not contain "([^"]*)"$`, theFileInLastWorktreeDoesNotContain)

	// --- @critical: rank-2 deprecation + plugin auto-install ---
	registerRank2Steps(ctx)

	// --- git invisibility: niwa stays out of managed repos' git status ---
	registerGitInvisibilitySteps(ctx)

	// --- plugin-record lifecycle: destroy prune, create/update heal,
	// release-tracking (Issue 8) ---
	registerPluginRecordSteps(ctx)

	// --- instance trust: [claude] trust_instances writes, records and
	// withdraws the instance root's entry in $HOME/.claude.json ---
	registerClaudeTrustSteps(ctx)

	// --- [claude] leave_user_config: the sandboxed HOME's Claude Code files
	// are snapshotted and compared across commands ---
	registerLeaveUserConfigSteps(ctx)

	// --- worktree-delegation integration: from-hook create/remove + the
	// supported/deny/opt-out install branches (deterministic via a fake claude) ---
	registerWorktreeDelegationSteps(ctx)
	registerRootSessionWorktreeSteps(ctx)

	// --- worktree teardown by session id or handle: destroy resolved from the
	// workspace root against the worktrees of a dispatched session's instance ---
	registerWorktreeTeardownSteps(ctx)

	// --- host-local env layer: the machine config's per-key [env] and
	// [claude.env] tables applied after the personal overlay ---
	registerHostEnvSteps(ctx)

	// --- ephemeral-session integration: instance from-hook provision/teardown
	// and the orphan reaper, driven against the offline localGitServer ---
	registerEphemeralSessionSteps(ctx)

	// --- dispatch lifecycle: niwa dispatch provision/rollback and reaper
	// reclamation, driven offline against the localGitServer with a fake claude ---
	registerDispatchSteps(ctx)
	registerObserveSteps(ctx)
	registerObserveFinishedSteps(ctx)
	registerObserveAlertSteps(ctx)
	registerObserveRestartSteps(ctx)
	registerObserveFoldersSteps(ctx)
	registerObserveClassesSteps(ctx)
	registerObserveDecisionSteps(ctx)
	registerObserveStopsSteps(ctx)
	registerObserveContinuedSteps(ctx)
	registerObserveOrphanSteps(ctx)
	registerObserveAnswersSteps(ctx)
	registerObserveArmSteps(ctx)
	registerObserveActSteps(ctx)
	registerObservePromptOwnerSteps(ctx)
	registerObserveSummarySteps(ctx)
	registerDispatchInterruptSteps(ctx)
	registerDispatchSpillSteps(ctx)
	registerReapLossScanSteps(ctx)
	registerReleaseSteps(ctx)
	registerReapSessionKeepSteps(ctx)
	registerDispatchLineageSteps(ctx)
	registerNiwaResumeSteps(ctx)
	registerLaunchEnvironmentSteps(ctx)
	registerLaunchPluginsSteps(ctx)
	registerRetaskSteps(ctx)
	registerWakePassSteps(ctx)
	registerWakeChecksSteps(ctx)
	registerWakeLimitsSteps(ctx)
	registerWakeDialogSteps(ctx)
	registerWakeLaunchSteps(ctx)
	registerWakeAlertSteps(ctx)
	registerRetaskUmaskSteps(ctx)
	registerWaitHoldSteps(ctx)
	registerModeCallerSteps(ctx)
	registerWatchScheduleSteps(ctx)
	registerWatchDocumentSteps(ctx)
	registerWatchDocumentReviewSteps(ctx)
	registerWatchDecideSteps(ctx)
	registerWatchStagingSteps(ctx)
	registerWatchSessionRolesSteps(ctx)
	registerReviewHeadSteps(ctx)
	registerHandRemovalSteps(ctx)
	registerUnlistedDirSteps(ctx)
	registerSessionVetSteps(ctx)
	registerDispatchAuthoritySteps(ctx)
	registerLineageStoreSteps(ctx)
	registerAuthorityReadSteps(ctx)
	registerAuthorityResumeSteps(ctx)
	registerAuthorityGateSteps(ctx)
	registerAuthorityCheckSteps(ctx)
	registerAuthorityPassOnSteps(ctx)
	registerAuthorityCaptureSteps(ctx)
	registerAuthorityBlockSteps(ctx)
	registerAuthorityNeverWiderSteps(ctx)
	registerAuthorityChangeSteps(ctx)
	registerAuthorityChangeDispatcherSteps(ctx)
	registerAuthorityChangeNoticeSteps(ctx)
	registerAuthorityChangeRestoreSteps(ctx)
	registerKeepAliveSteps(ctx)

	// --- vault failure handling: seeding and counting the shared infisical
	// stub's exports ---
	registerVaultFailureSteps(ctx)

	// --- session-message acceptance: the --accept-session-messages flag, the
	// accept_session_messages_on_dispatch machine key, and what each one puts
	// in front of the launched worker ---
	registerSessionMessageSteps(ctx)

	// --- dispatch profiles: what --profile put into the launch settings ---
	registerDispatchProfileSteps(ctx)

	// --- niwa retire: a run with no controlling terminal ---
	registerRetireSteps(ctx)

	// --- permission posture: the host config a posture scenario needs and the
	// settings documents a declared posture reaches ---
	registerPostureSteps(ctx)

	// --- declared MCP servers: the approval list the instance root's settings
	// document carries for the servers niwa generated into its .mcp.json ---
	registerMCPApprovalSteps(ctx)

	// --- the Codex acceptance bar: what a session in a prepared instance gets
	// from the capability contract, and what the table says it does not ---
	registerCodexAgentSteps(ctx)

	// --- plugin pre-warm settings drift (#179): the pre-warm must not dirty
	// niwa's managed settings.json while still resolving plugins to disk ---
	registerPrewarmDriftSteps(ctx)

	// --- Init-bootstrap harness extensions (Issue 5) ---
	// GitHub tarball fake — spun up lazily per scenario; backed by the
	// existing tarballFakeServer used by unit tests. Wire it into the
	// niwa binary via NIWA_GITHUB_API_URL.
	ctx.Step(`^a GitHub fake is configured$`, aGitHubFakeIsConfigured)
	ctx.Step(`^the GitHub fake serves "([^"]*)" at ref "([^"]*)" with a workspace marker$`, theGitHubFakeServesAtRefWithWorkspaceMarker)
	ctx.Step(`^the GitHub fake serves "([^"]*)" at ref "([^"]*)" empty$`, theGitHubFakeServesAtRefEmpty)
	ctx.Step(`^the GitHub fake returns HTTP (\d+) for "([^"]*)" at ref "([^"]*)"$`, theGitHubFakeReturnsStatusForAtRef)
	ctx.Step(`^the GitHub fake returns HTTP (\d+) for "([^"]*)" repo metadata$`, theGitHubFakeReturnsStatusForRepoMetadata)
	ctx.Step(`^the GitHub fake serves "([^"]*)" repo metadata with body:$`, theGitHubFakeServesRepoMetadataWithBody)

	// TTY simulation: run the command under `script` so stdin
	// and stdout are a real pty, and feed it the supplied input. Defined in
	// steps_pty_test.go, which holds the harness's terminal primitives; the
	// session-message steps register two more of them against the same runner.
	ctx.Step(`^I run "([^"]*)" under a pty with input "([^"]*)"$`, iRunUnderPTYWithInput)
	ctx.Step(`^I run "([^"]*)" with stdin held open$`, iRunWithStdinHeldOpen)

	// --- niwa onboard: individual/team setup wizard (Issue 9) ---
	registerOnboardSteps(ctx)

	// --- mirror repair: a deleted host mirror restored by an ordinary
	// command, with borrowers the scenarios build from niwa's own clones ---
	registerMirrorSteps(ctx)
	registerReferenceCloneSteps(ctx)
	registerDissociateSteps(ctx)

	// --- plugin release hold: each github marketplace release held once per
	// workspace on the host, the instances linking to it ---
	registerPluginStoreSteps(ctx)

	// --- program results: the documents stop, cleanup, workspace list,
	// workspace check, sessions and --json on dispatch, retask and resume
	// print ---
	registerProgramResultsSteps(ctx)
	registerContinuedSessionSteps(ctx)
	registerRetryableRemovalSteps(ctx)

	// --- niwa workspace make: the progress stream, the generated
	// configuration and the clones it leaves ---
	registerWorkspaceMakeSteps(ctx)

	// --- niwa workspace retry: the stream of a retry and the clone it
	// leaves ---
	registerWorkspaceRetrySteps(ctx)

	// --- the over command's contract, answered by stub commands ---
	registerOverCommandSteps(ctx)

	// --- the keep record: holds, named files and the brief's time ---
	registerKeepRecordSteps(ctx)
	registerKeptSetSteps(ctx)
	registerAskedRemovalSteps(ctx)
	registerDiscardSteps(ctx)
	registerJobDirLeftSteps(ctx)

	// --- registry entries a destroy or config unset registry leaves ---
	registerDestroyRegistrySteps(ctx)
}
