package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/authcheck"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/provision"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// dispatchTestSessionID is a canonical full UUID a fake capture returns; it
// keys the durable mapping.
const dispatchTestSessionID = "abcdef12-3456-7890-abcd-ef1234567890"

// dispatchTestShortID is the SHORT session id a fake capture returns alongside
// the full UUID. It is deliberately NOT the first 8 chars of the UUID so tests
// catch any regression that conflates the two (the short id is the
// `claude attach/logs/stop` handle; the full UUID is the mapping key).
const dispatchTestShortID = "shortid1"

// setupDispatchWorkspace creates a workspace root with .niwa/workspace.toml so
// ClassifyCwd resolves it to CwdAtWorkspaceRoot. It returns the root path.
func setupDispatchWorkspace(t *testing.T) string {
	t.Helper()
	// Resolved so the workspace root ClassifyCwd derives matches the cwd we
	// chdir into.
	root := canonicalTempDir(t)
	configDir := filepath.Join(root, config.ConfigDir)
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	configContent := "[workspace]\nname = \"test-ws\"\n"
	if err := os.WriteFile(filepath.Join(configDir, config.ConfigFile), []byte(configContent), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

// chdir changes into dir for the duration of the test and restores the previous
// cwd on cleanup.
func chdir(t *testing.T, dir string) {
	t.Helper()
	prev, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(prev) })
}

// dispatchFakes captures the state the dispatch seams record across a run.
type dispatchFakes struct {
	provisionCalled int
	launchCalled    int
	captureCalled   int
	attachCalled    int
	destroyCalled   int
	attachedID      string
	destroyedPath   string
	instancePath    string
}

// installDispatchFakes wires every dispatch seam to a fake and resets the
// command flags to their zero values, restoring all originals on cleanup. The
// returned struct records calls. By default: lookAgentBinary succeeds, provision
// creates a real temp instance dir under workspaceRoot, launch succeeds,
// capture returns dispatchTestSessionID, attach succeeds.
func installDispatchFakes(t *testing.T, workspaceRoot string) *dispatchFakes {
	t.Helper()
	f := &dispatchFakes{}

	resetDispatchFlags(t)

	prevLook := lookAgentBinary
	prevLookClaude := provision.LookClaude
	prevProvision := provisionInstanceFunc
	prevLaunch := dispatchLaunch
	prevCapture := dispatchCapture
	prevAttach := dispatchAttach
	prevDestroy := destroyInstanceFunc
	prevListMCP := dispatchListMCPServers
	prevRootTrust := workspaceRootTrust

	// The developer's own Claude Code configuration says nothing about a
	// test's workspace; a test about trust sets what it says.
	workspaceRootTrust = func(string) rootTrust { return rootTrustNoConfig }

	lookAgentBinary = func(string) (string, error) { return "/usr/bin/claude", nil }
	// The plugin prewarm looks the binary up for itself, so a test that makes a
	// real instance would otherwise run the developer's own.
	provision.LookClaude = func() (string, error) { return "/usr/bin/claude", nil }

	// A capped Codex dispatch asks codex which servers its configuration
	// enables. Here its configuration enables none; a test that wants the
	// listing run (fakeCodexListing) puts the real runner back.
	dispatchListMCPServers = func(context.Context, agentplan.LaunchSpec, string, []string) ([]string, error) {
		return nil, nil
	}

	provisionInstanceFunc = func(_ context.Context, root, _, namePrefix, sep string, _ int) (provisionResult, error) {
		f.provisionCalled++
		name := "test-ws" + sep + namePrefix
		dir := filepath.Join(root, name)
		if err := writeMinimalInstanceState(dir); err != nil {
			return provisionResult{}, err
		}
		f.instancePath = dir
		return provisionResult{Name: name, Path: dir}, nil
	}

	dispatchLaunch = func(context.Context, launchRequest) error {
		f.launchCalled++
		return nil
	}

	dispatchCapture = func(_ agentplan.SessionRecords, _, _ string, _ time.Duration, _ func() time.Time, _ time.Duration) (string, string, error) {
		f.captureCalled++
		return dispatchTestSessionID, dispatchTestShortID, nil
	}

	dispatchAttach = func(_ agentplan.LaunchSpec, id string, _ string) error {
		f.attachCalled++
		f.attachedID = id
		return nil
	}

	destroyInstanceFunc = func(path string) error {
		f.destroyCalled++
		f.destroyedPath = path
		return nil
	}

	t.Cleanup(func() {
		lookAgentBinary = prevLook
		provision.LookClaude = prevLookClaude
		provisionInstanceFunc = prevProvision
		dispatchLaunch = prevLaunch
		dispatchCapture = prevCapture
		dispatchAttach = prevAttach
		destroyInstanceFunc = prevDestroy
		dispatchListMCPServers = prevListMCP
		workspaceRootTrust = prevRootTrust
	})
	// The reap a dispatch runs first takes a process listing; none of these
	// tests starts a process in an instance, so an empty one stands in.
	stubProcessListing(t)

	return f
}

// resetDispatchFlags zeroes every `niwa dispatch` flag variable and restores
// what was there on cleanup. The flag variables are package-level, so a test
// that sets one would otherwise decide the next test's dispatch.
//
// It is separate from installDispatchFakes because not every test that needs
// the flags reset wants the seams faked: a test exercising the REAL launcher
// still has to pin the flags, and installing a fake dispatchLaunch would defeat
// the point of the exercise.
func resetDispatchFlags(t *testing.T) {
	t.Helper()

	prevLabel := dispatchLabel
	prevName := dispatchName
	prevModel := dispatchModel
	prevPerm := dispatchPermissionMode
	prevAgent := dispatchAgent
	prevHarness := dispatchHarness
	prevDetach := dispatchDetach
	prevKeepAlive := dispatchKeepAlive
	prevAcceptSessionMessages := dispatchAcceptSessionMessages
	prevBrief := dispatchBrief
	prevSkill := dispatchSkill
	prevProfile := dispatchProfile
	prevLevel := dispatchLevel
	prevLevelSet := dispatchLevelSet
	prevGrants := dispatchGrants
	prevGrantReasons := dispatchGrantReasons
	prevRoles := dispatchRoles
	prevPassOn := dispatchPassOn
	prevParentFrom := dispatchParentFrom
	prevParentFromSet := dispatchParentFromSet
	prevNoDispatch := dispatchNoDispatch

	dispatchNoDispatch = false
	dispatchLevel = ""
	dispatchLevelSet = false
	dispatchGrants = nil
	dispatchGrantReasons = nil
	dispatchRoles = nil
	dispatchPassOn = nil
	dispatchParentFrom = ""
	dispatchParentFromSet = false
	dispatchLabel = ""
	dispatchName = ""
	dispatchModel = ""
	dispatchPermissionMode = ""
	dispatchAgent = ""
	dispatchHarness = ""
	dispatchDetach = false
	dispatchKeepAlive = nil
	dispatchAcceptSessionMessages = nil
	dispatchBrief = ""
	dispatchSkill = ""
	dispatchProfile = ""
	prevNoProfile := dispatchNoProfile
	dispatchNoProfile = false
	t.Cleanup(func() { dispatchNoProfile = prevNoProfile })
	prevMCPServers := dispatchMCPServers
	dispatchMCPServers = nil
	t.Cleanup(func() { dispatchMCPServers = prevMCPServers })
	prevNoMCPServer := dispatchNoMCPServer
	dispatchNoMCPServer = false
	t.Cleanup(func() { dispatchNoMCPServer = prevNoMCPServer })
	prevFirstRead := dispatchFirstRead
	dispatchFirstRead = 0
	t.Cleanup(func() { dispatchFirstRead = prevFirstRead })
	prevJSON := dispatchJSON
	dispatchJSON = false
	t.Cleanup(func() { dispatchJSON = prevJSON })
	prevEnvironment := dispatchEnvironment
	dispatchEnvironment = ""
	t.Cleanup(func() { dispatchEnvironment = prevEnvironment })
	prevMarkInteractive := dispatchMarkInteractive
	dispatchMarkInteractive = false
	t.Cleanup(func() { dispatchMarkInteractive = prevMarkInteractive })
	prevPurpose := dispatchPurpose
	dispatchPurpose = ""
	t.Cleanup(func() { dispatchPurpose = prevPurpose })
	prevRole := dispatchRole
	dispatchRole = ""
	t.Cleanup(func() { dispatchRole = prevRole })
	prevThrowaway := dispatchThrowaway
	dispatchThrowaway = false
	t.Cleanup(func() { dispatchThrowaway = prevThrowaway })
	t.Setenv(config.DispatchPurposeEnv, "")
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	// A test run from inside an agent session inherits its markers; clear
	// them so the dispatcher reads as a plain terminal unless a test says not.
	for _, name := range []string{"CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "CLAUDE_JOB_DIR"} {
		t.Setenv(name, "")
	}

	t.Cleanup(func() {
		dispatchLabel = prevLabel
		dispatchName = prevName
		dispatchModel = prevModel
		dispatchPermissionMode = prevPerm
		dispatchAgent = prevAgent
		dispatchHarness = prevHarness
		dispatchDetach = prevDetach
		dispatchKeepAlive = prevKeepAlive
		dispatchAcceptSessionMessages = prevAcceptSessionMessages
		dispatchBrief = prevBrief
		dispatchSkill = prevSkill
		dispatchProfile = prevProfile
		dispatchLevel = prevLevel
		dispatchLevelSet = prevLevelSet
		dispatchGrants = prevGrants
		dispatchGrantReasons = prevGrantReasons
		dispatchRoles = prevRoles
		dispatchPassOn = prevPassOn
		dispatchParentFrom = prevParentFrom
		dispatchParentFromSet = prevParentFromSet
		dispatchNoDispatch = prevNoDispatch
	})
}

// writeMinimalInstanceState gives a fake-provisioned instance directory the
// .niwa/instance.json a real Create always saves, with no recorded permissions
// posture. Dispatch reads that file to derive --permission-mode and warns when
// it is missing, so a fake provisioner that skipped it would make every test
// that isn't about the posture exercise the broken-state path instead.
func writeMinimalInstanceState(dir string) error {
	return workspace.SaveState(dir, &workspace.InstanceState{
		SchemaVersion: workspace.SchemaVersion,
		InstanceName:  filepath.Base(dir),
		Root:          dir,
		// Every instance niwa creates records when it was created; the
		// review-head record a watch stage writes is bound to it.
		Created: time.Now().UTC(),
		// A create always lists the clones, none here.
		Repos: map[string]workspace.RepoState{},
	})
}

// lockedFakeProvision is a fake provisioner for tests that run dispatches
// concurrently. It writes a minimal instance named name under root the way
// the real provisioner builds one: under the instance's create lock, taken
// before anything is written under .niwa/ and held until instance.json is
// in place.
//
// The lock is what keeps a sibling dispatch from removing the instance.
// Every dispatch runs a reap pass before it provisions, and that pass
// removes a directory holding nothing but an empty .niwa/ as a half-removed
// leftover whenever its instance lock is free. SaveState makes exactly that
// directory before it writes its temp file, so a fake that wrote without the
// lock could have its .niwa/ or its temp file removed under it, and the
// dispatch failed with "writing instance state: ... no such file or
// directory".
func lockedFakeProvision(root, name string) (provisionResult, error) {
	dir := filepath.Join(root, name)
	release, err := provision.TakeLock(dir, "create")
	if err != nil {
		return provisionResult{}, err
	}
	defer release()
	// The directory SaveState creates first, made here so the hook below sees
	// the shape a sibling's pass would find.
	if err := os.MkdirAll(filepath.Join(dir, workspace.StateDir), 0o755); err != nil {
		return provisionResult{}, err
	}
	lockedFakeProvisionMidWrite(root, dir)
	if err := writeMinimalInstanceState(dir); err != nil {
		return provisionResult{}, err
	}
	return provisionResult{Name: name, Path: dir}, nil
}

// lockedFakeProvisionMidWrite runs while lockedFakeProvision holds the lock
// and the instance holds only an empty .niwa/. A test sets it to run a
// sibling's reap pass at that point.
var lockedFakeProvisionMidWrite = func(root, dir string) {}

// runDispatchCmd invokes runDispatch with the given prompt, capturing stdout
// and stderr. It uses a fresh cobra.Command so the command's output streams are
// isolated.
func runDispatchCmd(t *testing.T, prompt string) (stdout, stderr string, err error) {
	t.Helper()
	var outBuf, errBuf bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetContext(context.Background())
	runErr := runDispatch(cmd, []string{prompt})
	return outBuf.String(), errBuf.String(), runErr
}

func TestDispatch_OutsideWorkspace_Errors(t *testing.T) {
	outside := canonicalTempDir(t)
	chdir(t, outside)
	f := installDispatchFakes(t, outside)

	_, _, err := runDispatchCmd(t, "do a thing")
	if err == nil {
		t.Fatal("expected an error outside a workspace, got nil")
	}
	if f.provisionCalled != 0 {
		t.Fatalf("provision must not be called outside a workspace; called %d times", f.provisionCalled)
	}
}

func TestDispatch_ClaudeNotOnPath_Errors(t *testing.T) {
	root := setupDispatchWorkspace(t)
	chdir(t, root)
	f := installDispatchFakes(t, root)
	lookAgentBinary = func(string) (string, error) { return "", errors.New("not found") }

	_, _, err := runDispatchCmd(t, "do a thing")
	if err == nil {
		t.Fatal("expected an error when claude is absent, got nil")
	}
	if f.provisionCalled != 0 {
		t.Fatalf("provision must not be called when claude is absent; called %d", f.provisionCalled)
	}
}

// An empty prompt argument is a dispatch with no task text: the worker starts
// with niwa's authority block alone (TestDispatchBlock_NoPromptText).
func TestDispatch_EmptyPrompt_DispatchesWithNoTaskText(t *testing.T) {
	root := setupDispatchWorkspace(t)
	chdir(t, root)
	f := installDispatchFakes(t, root)

	if _, stderr, err := runDispatchCmd(t, ""); err != nil {
		t.Fatalf("an empty prompt argument was refused: %v\n%s", err, stderr)
	}
	if f.provisionCalled != 1 || f.launchCalled != 1 {
		t.Fatalf("provision called %d, launch called %d; want one each", f.provisionCalled, f.launchCalled)
	}
}

func TestDispatch_HappyPath_WritesMappingAndAttaches(t *testing.T) {
	root := setupDispatchWorkspace(t)
	chdir(t, root)
	f := installDispatchFakes(t, root)
	dispatchLabel = "my-task"

	stdout, _, err := runDispatchCmd(t, "do a thing")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Mapping written with the expected provenance.
	m, err := workspace.ReadSessionMapping(root, dispatchTestSessionID)
	if err != nil {
		t.Fatalf("reading mapping: %v", err)
	}
	if !m.Ephemeral {
		t.Error("mapping must be ephemeral")
	}
	if m.Origin != "dispatch" {
		t.Errorf("Origin = %q, want dispatch", m.Origin)
	}
	if m.Label != "my-task" {
		t.Errorf("Label = %q, want my-task", m.Label)
	}
	if m.InstancePath != f.instancePath {
		t.Errorf("InstancePath = %q, want %q", m.InstancePath, f.instancePath)
	}

	// Pending-marker removed after the durable mapping.
	if _, statErr := os.Stat(filepath.Join(f.instancePath, removal.DispatchPendingMarker)); !os.IsNotExist(statErr) {
		t.Errorf("pending-marker should be removed on success; stat err = %v", statErr)
	}

	// The mapping stays keyed on the FULL UUID even though attach uses the short
	// id: ReadSessionMapping by the full UUID above succeeded, so this confirms
	// the key did not switch to the short id.
	if m.SessionID != dispatchTestSessionID {
		t.Errorf("mapping SessionID = %q, want the full UUID %q", m.SessionID, dispatchTestSessionID)
	}

	// Attach called exactly once with the SHORT id (claude attach is keyed on
	// the short id, not the full UUID).
	if f.attachCalled != 1 {
		t.Errorf("attach called %d times, want 1", f.attachCalled)
	}
	if f.attachedID != dispatchTestShortID {
		t.Errorf("attached id = %q, want the short id %q (not the full UUID)", f.attachedID, dispatchTestShortID)
	}
	if f.destroyCalled != 0 {
		t.Errorf("instance must not be destroyed on success; destroy called %d", f.destroyCalled)
	}
	// The headline prints the full UUID; the claude hints print the short id.
	if !bytes.Contains([]byte(stdout), []byte(dispatchTestSessionID)) {
		t.Errorf("stdout should print the full session id; got %q", stdout)
	}
	if !bytes.Contains([]byte(stdout), []byte("claude attach "+dispatchTestShortID)) {
		t.Errorf("stdout should print the management hints keyed on the short id; got %q", stdout)
	}
}

func TestDispatch_Detach_SkipsAttach(t *testing.T) {
	root := setupDispatchWorkspace(t)
	chdir(t, root)
	f := installDispatchFakes(t, root)
	dispatchDetach = true

	_, _, err := runDispatchCmd(t, "do a thing")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if f.attachCalled != 0 {
		t.Errorf("--detach must skip attach; attach called %d", f.attachCalled)
	}
	if _, mErr := workspace.ReadSessionMapping(root, dispatchTestSessionID); mErr != nil {
		t.Errorf("mapping must still be written under --detach: %v", mErr)
	}
}

func TestDispatch_AttachFailure_NonFatal(t *testing.T) {
	root := setupDispatchWorkspace(t)
	chdir(t, root)
	f := installDispatchFakes(t, root)
	dispatchAttach = func(_ agentplan.LaunchSpec, id string, _ string) error {
		f.attachCalled++
		f.attachedID = id
		return errors.New("session already exited")
	}

	_, stderr, err := runDispatchCmd(t, "do a thing")
	if err != nil {
		t.Fatalf("attach failure must be non-fatal; got err %v", err)
	}
	if f.destroyCalled != 0 {
		t.Errorf("attach failure must not roll back; destroy called %d", f.destroyCalled)
	}
	if _, mErr := workspace.ReadSessionMapping(root, dispatchTestSessionID); mErr != nil {
		t.Errorf("mapping must survive an attach failure: %v", mErr)
	}
	if _, statErr := os.Stat(filepath.Join(f.instancePath, removal.DispatchPendingMarker)); !os.IsNotExist(statErr) {
		t.Errorf("marker must still be gone after attach failure; stat err = %v", statErr)
	}
	if !bytes.Contains([]byte(stderr), []byte("warning")) {
		t.Errorf("expected a non-fatal warning on stderr; got %q", stderr)
	}
}

func TestDispatch_Rollback_LaunchFailure(t *testing.T) {
	root := setupDispatchWorkspace(t)
	chdir(t, root)
	f := installDispatchFakes(t, root)
	dispatchLaunch = func(context.Context, launchRequest) error {
		f.launchCalled++
		return errors.New("launch boom")
	}

	_, _, err := runDispatchCmd(t, "do a thing")
	if err == nil {
		t.Fatal("expected an error on launch failure")
	}
	if f.destroyCalled != 1 {
		t.Errorf("launch failure must destroy the instance; destroy called %d", f.destroyCalled)
	}
	if f.destroyedPath != f.instancePath {
		t.Errorf("destroyed path = %q, want %q", f.destroyedPath, f.instancePath)
	}
	if _, mErr := workspace.ReadSessionMapping(root, dispatchTestSessionID); mErr == nil {
		t.Error("no mapping must remain after a launch-failure rollback")
	}
}

func TestDispatch_Rollback_CaptureFailure(t *testing.T) {
	root := setupDispatchWorkspace(t)
	chdir(t, root)
	f := installDispatchFakes(t, root)
	dispatchCapture = func(_ agentplan.SessionRecords, _, _ string, _ time.Duration, _ func() time.Time, _ time.Duration) (string, string, error) {
		f.captureCalled++
		return "", "", errors.New("capture timeout")
	}

	_, _, err := runDispatchCmd(t, "do a thing")
	if err == nil {
		t.Fatal("expected an error on capture failure")
	}
	if f.destroyCalled != 1 {
		t.Errorf("capture failure must destroy the instance; destroy called %d", f.destroyCalled)
	}
	if _, mErr := workspace.ReadSessionMapping(root, dispatchTestSessionID); mErr == nil {
		t.Error("no mapping must remain after a capture-failure rollback")
	}
}

func TestDispatch_Rollback_MappingWriteFailure(t *testing.T) {
	root := setupDispatchWorkspace(t)
	chdir(t, root)
	f := installDispatchFakes(t, root)
	// Force a mapping-write failure by having capture return an invalid id;
	// WriteSessionMapping rejects a non-UUID session id without writing.
	dispatchCapture = func(_ agentplan.SessionRecords, _, _ string, _ time.Duration, _ func() time.Time, _ time.Duration) (string, string, error) {
		f.captureCalled++
		return "not-a-uuid", "shortid1", nil
	}

	_, _, err := runDispatchCmd(t, "do a thing")
	if err == nil {
		t.Fatal("expected an error on mapping-write failure")
	}
	if f.destroyCalled != 1 {
		t.Errorf("mapping-write failure must destroy the instance; destroy called %d", f.destroyCalled)
	}
}

func TestDispatch_SelfDispatch_ResolvesEnclosingWorkspaceRoot(t *testing.T) {
	root := setupDispatchWorkspace(t)
	// Create a real instance under the root and chdir inside it, so ClassifyCwd
	// returns CwdInsideInstance whose WorkspaceRoot is the enclosing root.
	instanceDir := makeReapInstance(t, root, "test-ws-existing")
	chdir(t, instanceDir)
	f := installDispatchFakes(t, root)

	var gotRoot string
	prev := provisionInstanceFunc
	provisionInstanceFunc = func(ctx context.Context, r, cwd, namePrefix, sep string, cloneWorkers int) (provisionResult, error) {
		gotRoot = r
		return prev(ctx, r, cwd, namePrefix, sep, cloneWorkers)
	}

	_, _, err := runDispatchCmd(t, "do a thing")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotRoot != root {
		t.Errorf("provision invoked with root %q, want enclosing workspace root %q", gotRoot, root)
	}
	if f.provisionCalled != 1 {
		t.Errorf("provision called %d times, want 1", f.provisionCalled)
	}
}

// Prompt-size boundary coverage lives in dispatch_promptsize_test.go.

// TestDispatch_SessionStartGuard_NoOpsInsideDispatchInstance asserts that the
// existing SessionStart re-entrancy guard no-ops against a dispatch-created
// instance: a dispatch instance is a genuine, valid niwa instance (it carries
// .niwa/instance.json), so a SessionStart hook whose launch cwd is inside it
// fails guard step 3 and provisions no second instance. This proves the
// dispatch path composes with the existing hook path without the hook code
// changing (Issue 6 AC, R39/R40). It exercises the guard helper directly rather
// than running a full hook, which is the simpler equivalent check.
func TestDispatch_SessionStartGuard_NoOpsInsideDispatchInstance(t *testing.T) {
	root := setupHookWorkspace(t, true) // ephemeral-session mode on
	jobsDir := t.TempDir()

	// A dispatch-created instance is shaped exactly like makeReapInstance's
	// output: a real instance dir under the workspace root carrying
	// .niwa/instance.json. Its name follows the disp-<hex> convention.
	instanceDir := makeReapInstance(t, root, "test-ws-disp-abc12345")

	// The session is a genuine background worker (so guards 1 and 2 pass); only
	// the re-entrancy guard (3) should be what makes this a no-op.
	const sid = "aabbccdd-eeff-1122-3344-556677889900"
	writeJobState(t, jobsDir, sid, sid, bgJobTemplate)

	// At the workspace root the guard passes (a fresh dispatch would provision).
	if !sessionStartGuardPasses(root, root, sid, jobsDir) {
		t.Fatalf("guard unexpectedly failed at the workspace root; expected it to pass there")
	}

	// With the launch cwd INSIDE the dispatch instance, the re-entrancy guard
	// must make it a no-op -- no second instance is provisioned.
	if sessionStartGuardPasses(root, instanceDir, sid, jobsDir) {
		t.Fatalf("re-entrancy guard did not no-op inside a dispatch instance; it would nest a second instance")
	}
}

// TestDispatch_Concurrent_DistinctMappings runs N dispatches concurrently
// against a single workspace root with a fake provision that returns distinct
// temp instance dirs and a fake capture that returns distinct UUIDs. It asserts
// that all N produce distinct, intact ephemeral dispatch-origin mappings, none
// clobbered, and the mapping store parses cleanly afterward (R36/R37 -- the
// crypto/rand name suffix plus per-session-id mapping files mean concurrent
// dispatches do not collide).
func TestDispatch_Concurrent_DistinctMappings(t *testing.T) {
	const n = 12

	root := setupDispatchWorkspace(t)
	chdir(t, root) // cwd is constant for all goroutines; no per-goroutine chdir
	installDispatchFakes(t, root)
	dispatchDetach = true // no attach in the fan-out path

	// Every dispatch runs the opportunistic reaper before it provisions, so a
	// later goroutine sweeps the instances earlier ones already mapped -- they
	// are instances the sweep can enumerate because the fake provisioner
	// writes their .niwa/instance.json. A mapped session whose job entry is
	// absent is gone by the reaper's rule and is reclaimed, mapping and all. A
	// real dispatched worker has a job entry; the fake capture below writes one
	// for each session it hands out, under a HOME of the test's own so the
	// sweep reads this test's jobs directory. The entries go in the jobs root
	// the sweep resolves, not a path spelled here: setupDispatchWorkspace sets
	// CLAUDE_CONFIG_DIR, which that root honors ahead of HOME. Written under
	// HOME instead, every entry is missing to the sweep, and each later
	// goroutine reclaims whatever mappings earlier ones had written.
	home := t.TempDir()
	t.Setenv("HOME", home)
	jobsDir, err := passJobsRoot()
	if err != nil {
		t.Fatalf("resolving the jobs root the sweep reads: %v", err)
	}

	// Override the launch seam with a goroutine-safe no-op. The default fake from
	// installDispatchFakes mutates shared dispatchFakes counters without
	// synchronization, which would be a data race under concurrent dispatch; this
	// test asserts on the durable mappings instead of those counters.
	dispatchLaunch = func(context.Context, launchRequest) error {
		return nil
	}
	destroyInstanceFunc = func(_ string) error { return nil }

	// A goroutine-safe provision: each call mints a distinct instance dir under
	// the workspace root using the unique namePrefix dispatch generated. It
	// holds the instance lock while it writes, as the real provisioner does,
	// so the reap pass another dispatch runs meanwhile leaves it alone.
	var provisionCount int64
	provisionInstanceFunc = func(_ context.Context, r, _, namePrefix, sep string, _ int) (provisionResult, error) {
		atomic.AddInt64(&provisionCount, 1)
		return lockedFakeProvision(r, "test-ws"+sep+namePrefix)
	}

	// A goroutine-safe capture handing back a distinct valid UUID per call.
	var captureSeq int64
	dispatchCapture = func(_ agentplan.SessionRecords, _, _ string, _ time.Duration, _ func() time.Time, _ time.Duration) (string, string, error) {
		i := atomic.AddInt64(&captureSeq, 1)
		// 12 distinct, well-formed lowercase UUIDs differing only in the final
		// hex digit (i is 1..n, single hex digit covers n <= 15). A distinct
		// short id accompanies each so the mapping key (full UUID) and the
		// user-facing handle (short id) stay separable.
		sid := fmt.Sprintf("00000000-0000-0000-0000-00000000000%x", i)
		dir := filepath.Join(jobsDir, sid)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", "", err
		}
		body, err := json.Marshal(sessionlist.JobState{SessionID: sid, Template: bgJobTemplate})
		if err != nil {
			return "", "", err
		}
		if err := os.WriteFile(filepath.Join(dir, "state.json"), body, 0o644); err != nil {
			return "", "", err
		}
		return sid, fmt.Sprintf("short%x", i), nil
	}

	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			var outBuf, errBuf bytes.Buffer
			cmd := &cobra.Command{}
			cmd.SetOut(&outBuf)
			cmd.SetErr(&errBuf)
			cmd.SetContext(context.Background())
			errs[idx] = runDispatch(cmd, []string{fmt.Sprintf("task %d", idx)})
		}(i)
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("dispatch %d failed: %v", i, err)
		}
	}

	// The store parses, and every mapping is ephemeral + dispatch-origin.
	mappings, err := workspace.ListSessionMappings(root)
	if err != nil {
		t.Fatalf("listing session mappings after concurrent dispatch: %v", err)
	}
	if len(mappings) != n {
		t.Fatalf("got %d mappings, want %d (one per dispatch, none clobbered)", len(mappings), n)
	}

	seenSession := make(map[string]bool, n)
	seenInstance := make(map[string]bool, n)
	for _, m := range mappings {
		if !m.Ephemeral {
			t.Errorf("mapping %s not ephemeral", m.SessionID)
		}
		if m.Origin != "dispatch" {
			t.Errorf("mapping %s origin = %q, want dispatch", m.SessionID, m.Origin)
		}
		if seenSession[m.SessionID] {
			t.Errorf("duplicate session id %s", m.SessionID)
		}
		seenSession[m.SessionID] = true
		if seenInstance[m.InstancePath] {
			t.Errorf("two mappings share instance path %s (a clobber)", m.InstancePath)
		}
		seenInstance[m.InstancePath] = true
	}

	if got := atomic.LoadInt64(&provisionCount); got != n {
		t.Errorf("provision called %d times, want %d", got, n)
	}
}

// TestReapBeforeDispatch_RemovesUnlockedHalfWrittenInstance is the
// interleaving behind the concurrent test's failures, run in order. One
// dispatch's provisioner has made its instance's .niwa/ and not yet written
// instance.json into it; another dispatch's reap pass runs then. With the
// instance lock free, the pass reads the empty .niwa/ as a half-removed
// leftover and removes the directory, and the first dispatch's state write
// fails with no such file or directory. A provisioner that writes without
// the lock loses its instance this way.
func TestReapBeforeDispatch_RemovesUnlockedHalfWrittenInstance(t *testing.T) {
	root := setupDispatchWorkspace(t)
	t.Setenv("HOME", t.TempDir())
	dir := filepath.Join(root, "test-ws+-0a1b2c3d")
	if err := os.MkdirAll(filepath.Join(dir, workspace.StateDir), 0o755); err != nil {
		t.Fatal(err)
	}

	reapBeforeDispatch(root)

	if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the pass left %s (stat: %v); the leftover rule should remove a directory holding only an empty .niwa/ whose lock is free", dir, err)
	}
}

// TestLockedFakeProvision_SurvivesSiblingReapPass runs a sibling dispatch's
// reap pass at the moment lockedFakeProvision's instance holds only an empty
// .niwa/, the moment the pass removes an unlocked one. Held under the
// instance lock, the directory stays and the provision finishes.
func TestLockedFakeProvision_SurvivesSiblingReapPass(t *testing.T) {
	root := setupDispatchWorkspace(t)
	t.Setenv("HOME", t.TempDir())

	survived := false
	prev := lockedFakeProvisionMidWrite
	t.Cleanup(func() { lockedFakeProvisionMidWrite = prev })
	lockedFakeProvisionMidWrite = func(r, dir string) {
		reapBeforeDispatch(r)
		_, err := os.Lstat(filepath.Join(dir, workspace.StateDir))
		survived = err == nil
	}

	res, err := lockedFakeProvision(root, "test-ws+-0a1b2c3d")
	if err != nil {
		t.Fatalf("provisioning: %v", err)
	}
	if !survived {
		t.Fatal("a sibling's reap pass removed the instance while the fake provisioner held its lock")
	}
	if _, err := workspace.LoadState(res.Path); err != nil {
		t.Fatalf("the provisioned instance's state doesn't load: %v", err)
	}
}

func TestDispatch_PassthroughFlags_DiscreteArgv(t *testing.T) {
	root := setupDispatchWorkspace(t)
	chdir(t, root)
	// Isolate the host global config so this test does not pick up the
	// developer's real ~/.config/niwa/config.toml (e.g. a
	// remote_control_on_dispatch=true default would otherwise append a
	// --settings element and make the passthrough assertion non-hermetic).
	setHostConfig(t, "")
	installDispatchFakes(t, root)
	dispatchModel = "sonnet"
	dispatchPermissionMode = "acceptEdits"
	dispatchAgent = "reviewer"
	dispatchDetach = true

	var gotPass []string
	dispatchLaunch = func(_ context.Context, req launchRequest) error {
		gotPass = withoutLineageSettingsQuiet(req.Passthrough)
		return nil
	}

	_, _, err := runDispatchCmd(t, "do a thing")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []string{"--model", "sonnet", "--permission-mode", "acceptEdits", "--agent", "reviewer"}
	if len(gotPass) != len(want) {
		t.Fatalf("passthrough = %v, want %v", gotPass, want)
	}
	for i := range want {
		if gotPass[i] != want[i] {
			t.Fatalf("passthrough[%d] = %q, want %q (full %v)", i, gotPass[i], want[i], gotPass)
		}
	}
}

// TestSanitizeInstanceSlug exercises the slug normalization rules: lowercasing,
// collapsing non-[a-z0-9] runs to a single underscore, trimming leading/trailing
// underscores, capping length (re-trimming an exposed trailing underscore), and
// returning "" when nothing usable remains. The separator is an underscore so a
// user-typed dash collapses to "_" and the slug stays dash-free.
func TestSanitizeInstanceSlug(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"spaces and punctuation", "My Feature!", "my_feature"},
		{"underscores and double hyphens", "  __foo--bar__  ", "foo_bar"},
		{"sentence with mixed case", "Refactor the AuthZ layer", "refactor_the_authz_layer"},
		{"user-typed dash collapses to underscore", "auth-layer", "auth_layer"},
		{"only punctuation", "!!!", ""},
		{"empty", "", ""},
		{"non-ascii dropped", "café", "caf"},
		{"already an underscore slug", "fix_bug_123", "fix_bug_123"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := provision.Slug(tc.in)
			if got != tc.want {
				t.Fatalf("provision.Slug(%q) = %q, want %q", tc.in, got, tc.want)
			}
			assertSlugShape(t, got)
		})
	}
}

// TestSanitizeInstanceSlug_CapsLength verifies a very long input is capped to
// provision.MaxSlugRunes with no trailing underscore exposed by the cut.
func TestSanitizeInstanceSlug_CapsLength(t *testing.T) {
	// A run of words longer than the cap, with a hyphen-producing boundary
	// positioned so a naive cut would leave a trailing hyphen.
	long := ""
	for i := 0; i < 60; i++ {
		long += "ab "
	}
	got := provision.Slug(long)
	if len([]rune(got)) > provision.MaxSlugRunes {
		t.Fatalf("slug length = %d runes, want <= %d (%q)", len([]rune(got)), provision.MaxSlugRunes, got)
	}
	assertSlugShape(t, got)
}

// assertSlugShape asserts a slug only ever contains [a-z0-9_], never a dash, and
// never leads or trails with an underscore (an empty slug is allowed).
//
// The dash-free property is LOAD-BEARING for removalpass.IsDispatchInstanceName: the dispatch
// signature regex ("\+[a-z0-9_]*-[0-9a-f]{8}$") treats the "-" before the 8 hex
// as the sole dash after the "+". If a slug could contain a dash, that structural
// signature would be ambiguous. This helper pins the invariant.
func assertSlugShape(t *testing.T, slug string) {
	t.Helper()
	if slug == "" {
		return
	}
	// Explicit dash check first: this is the invariant removalpass.IsDispatchInstanceName
	// depends on, so assert it unambiguously rather than only via the charset loop.
	if strings.Contains(slug, "-") {
		t.Fatalf("slug %q must NEVER contain a dash (isDispatchInstanceName's structural signature relies on slugs being dash-free)", slug)
	}
	for _, r := range slug {
		if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_') {
			t.Fatalf("slug %q contains illegal rune %q (only [a-z0-9_] allowed; dashes are forbidden)", slug, r)
		}
	}
	if strings.HasPrefix(slug, "_") || strings.HasSuffix(slug, "_") {
		t.Fatalf("slug %q must not lead or trail with an underscore", slug)
	}
}

// TestDispatch_Name_SlugInInstanceAndSession verifies that --name "My Thing"
// (1) produces an instance name that contains the underscore slug AND still ends
// with the structural "-<8hex>" signature removalpass.IsDispatchInstanceName recognizes (the
// end-anchored regex is unaffected by underscores inside the slug), and (2)
// forwards "--name my_thing-<token>" to the launched worker, where <token> is
// the instance name's trailing 8 hex. It runs on the real random source, so a
// session name minted from a second token would not match the instance's.
func TestDispatch_Name_SlugInInstanceAndSession(t *testing.T) {
	root := setupDispatchWorkspace(t)
	chdir(t, root)
	f := installDispatchFakes(t, root)
	dispatchName = "My Thing"

	var gotName string
	prevProvision := provisionInstanceFunc
	provisionInstanceFunc = func(ctx context.Context, r, cwd, namePrefix, sep string, cloneWorkers int) (provisionResult, error) {
		res, err := prevProvision(ctx, r, cwd, namePrefix, sep, cloneWorkers)
		gotName = res.Name
		return res, err
	}

	var gotPass []string
	dispatchLaunch = func(_ context.Context, req launchRequest) error {
		f.launchCalled++
		gotPass = withoutLineageSettingsQuiet(req.Passthrough)
		return nil
	}
	dispatchDetach = true

	_, _, err := runDispatchCmd(t, "do a thing")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !strings.Contains(gotName, "my_thing") {
		t.Errorf("instance name %q should contain the slug %q", gotName, "my_thing")
	}
	// The config name and slug are joined with "+", and the suffix ends in the
	// mandatory "-<8hex>", so the full shape is "<config>+<slug>-<8hex>".
	if !regexp.MustCompile(`^test-ws\+my_thing-[0-9a-f]{8}$`).MatchString(gotName) {
		t.Errorf("instance name %q should be <config>+my_thing-<8hex>", gotName)
	}
	if !removalpass.IsDispatchInstanceName(gotName) {
		t.Errorf("instance name %q must still match isDispatchInstanceName (preserve the +<slug>-<8hex> signature)", gotName)
	}
	if !removalpass.DispatchInstanceNameRe.MatchString(gotName) {
		t.Errorf("instance name %q must still end with -<8hex> after a +slug", gotName)
	}
	// The dispatch signature is purely structural (regex "\+[a-z0-9_]*-[0-9a-f]{8}$"):
	// a "+", an optional dash-free slug, a "-", then exactly 8 hex. It matches both
	// the no-name "<config>+-<8hex>" and the named "<config>+<slug>-<8hex>", and
	// excludes hook-, create-, and developer-shaped names. The create-with-a-
	// hex-shaped-slug case ("tsuku+deadbeef") is the critical FALSE: it proves a
	// named-create cannot masquerade as dispatch, because its slug is dash-free so
	// there is no "-" before the hex.
	matches := map[string]bool{
		"tsuku+-deadbeef":         true,  // no-name dispatch (<config>+-<8hex>)
		"tsuku+my_thing-4e33acfa": true,  // named dispatch (<config>+<slug>-<8hex>)
		"tsuku":                   false, // create first instance
		"tsuku-2":                 false, // developer numbered instance
		"tsuku+my_feature":        false, // create --name (<config>+<slug>, no -<8hex>)
		"tsuku+deadbeef":          false, // create --name with a HEX-SHAPED slug (no "-" before hex)
		"tsuku-9333f04fbe4e":      false, // hook 12-hex (<config>-<sessionhex>, no "+")
	}
	for name, want := range matches {
		if got := removalpass.IsDispatchInstanceName(name); got != want {
			t.Errorf("isDispatchInstanceName(%q) = %v, want %v", name, got, want)
		}
	}

	token := gotName[len(gotName)-8:]
	wantForwarded := "my_thing-" + token
	forwarded, _ := forwardedDisplayName(gotPass, "--name")
	if forwarded != wantForwarded {
		t.Errorf("launcher passthrough %v should contain \"--name %s\" (the instance's token)", gotPass, wantForwarded)
	}
	if !authcheck.SessionNameRe.MatchString(forwarded) {
		t.Errorf("forwarded name %q does not match %s", forwarded, authcheck.SessionNamePattern)
	}
}

// TestDispatch_NoName_NoSlugNoNameFlag verifies that without --name the instance
// name carries no slug (it is exactly "<config>+-<8hex>") and no "--name" is
// forwarded to the worker -- the original behavior, unchanged.
func TestDispatch_NoName_NoSlugNoNameFlag(t *testing.T) {
	root := setupDispatchWorkspace(t)
	chdir(t, root)
	f := installDispatchFakes(t, root)

	var gotName string
	prevProvision := provisionInstanceFunc
	provisionInstanceFunc = func(ctx context.Context, r, cwd, namePrefix, sep string, cloneWorkers int) (provisionResult, error) {
		res, err := prevProvision(ctx, r, cwd, namePrefix, sep, cloneWorkers)
		gotName = res.Name
		return res, err
	}

	var gotPass []string
	dispatchLaunch = func(_ context.Context, req launchRequest) error {
		f.launchCalled++
		gotPass = withoutLineageSettingsQuiet(req.Passthrough)
		return nil
	}
	dispatchDetach = true

	_, _, err := runDispatchCmd(t, "do a thing")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// With config "test-ws" and no slug, the shape is "test-ws+-<8hex>" -- "+" is
	// the end-of-config marker, immediately followed by the suffix's "-<8hex>".
	if !regexp.MustCompile(`^test-ws\+-[0-9a-f]{8}$`).MatchString(gotName) {
		t.Errorf("instance name %q should be exactly <config>+-<8hex> with no slug", gotName)
	}
	for i, a := range gotPass {
		if a == "--name" {
			t.Errorf("no --name must be forwarded without the flag; passthrough[%d] = %q (full %v)", i, a, gotPass)
		}
	}
}

// TestDispatch_NameSanitizesEmpty_FallsBack verifies that --name "!!!" (which
// sanitizes to "") falls back to the slug-less behavior: no slug in the instance
// name and no "--name" forwarded.
func TestDispatch_NameSanitizesEmpty_FallsBack(t *testing.T) {
	root := setupDispatchWorkspace(t)
	chdir(t, root)
	f := installDispatchFakes(t, root)
	dispatchName = "!!!"

	var gotName string
	prevProvision := provisionInstanceFunc
	provisionInstanceFunc = func(ctx context.Context, r, cwd, namePrefix, sep string, cloneWorkers int) (provisionResult, error) {
		res, err := prevProvision(ctx, r, cwd, namePrefix, sep, cloneWorkers)
		gotName = res.Name
		return res, err
	}

	var gotPass []string
	dispatchLaunch = func(_ context.Context, req launchRequest) error {
		f.launchCalled++
		gotPass = withoutLineageSettingsQuiet(req.Passthrough)
		return nil
	}
	dispatchDetach = true

	_, _, err := runDispatchCmd(t, "do a thing")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !regexp.MustCompile(`^test-ws\+-[0-9a-f]{8}$`).MatchString(gotName) {
		t.Errorf("an empty-sanitizing --name must fall back; name %q should be <config>+-<8hex>", gotName)
	}
	for i, a := range gotPass {
		if a == "--name" {
			t.Errorf("an empty-sanitizing --name must forward no --name; passthrough[%d] = %q (full %v)", i, a, gotPass)
		}
	}
}

// writeDispatchEnvConfig declares [session.dispatch_env] in the workspace
// config setupDispatchWorkspace wrote.
func writeDispatchEnvConfig(t *testing.T, root, passthrough, unset string) {
	t.Helper()
	content := fmt.Sprintf("[workspace]\nname = \"test-ws\"\n\n[session.dispatch_env]\npassthrough = [%s]\nunset = [%s]\n", passthrough, unset)
	if err := os.WriteFile(filepath.Join(root, config.ConfigDir, config.ConfigFile), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// captureLaunchRequest records every launch request a dispatch makes.
func captureLaunchRequest(f *dispatchFakes, got *[]launchRequest) {
	dispatchLaunch = func(_ context.Context, req launchRequest) error {
		f.launchCalled++
		*got = append(*got, req)
		return nil
	}
}

// settingsEnvOf returns the single settings document's env object, from the
// command line or from the file a niwa watch launch names there.
func settingsEnvOf(t *testing.T, passthrough []string) (map[string]string, bool) {
	t.Helper()
	for i := 0; i+1 < len(passthrough); i++ {
		if passthrough[i] != "--settings" {
			continue
		}
		var doc struct {
			Env map[string]string `json:"env"`
		}
		if err := json.Unmarshal(settingsText(t, passthrough[i+1]), &doc); err != nil {
			t.Fatalf("settings document is not JSON: %v", err)
		}
		return doc.Env, true
	}
	return nil, false
}

// TestDispatch_EnvPassthroughUnsetAndReapKey is the first dispatch, detached
// and not, with neutral names: a declared pass-through name that is set
// reaches the worker's settings env beside the lineage value and its launch
// environment; a declared unset name set in niwa's environment reaches
// neither; an inherited NIWA_REAP_KEY is replaced by the dispatch id in both.
func TestDispatch_EnvPassthroughUnsetAndReapKey(t *testing.T) {
	for _, detach := range []bool{true, false} {
		t.Run(fmt.Sprintf("detach=%v", detach), func(t *testing.T) {
			root := setupDispatchWorkspace(t)
			chdir(t, root)
			writeDispatchEnvConfig(t, root, `"PASS_MARK"`, `"DROP_MARK"`)
			f := installDispatchFakes(t, root)
			var reqs []launchRequest
			captureLaunchRequest(f, &reqs)
			dispatchDetach = detach
			t.Setenv("PASS_MARK", "carried-value")
			t.Setenv("DROP_MARK", "dispatcher-value")
			t.Setenv(config.ReapKeyEnv, "inherited-fake-key")

			_, stderr, err := runDispatchCmd(t, "do a thing")
			if err != nil {
				t.Fatalf("dispatch: %v", err)
			}
			if len(reqs) != 1 {
				t.Fatalf("launches = %d, want 1", len(reqs))
			}
			req := reqs[0]
			mapping := readSingleMappingJSON(t, root)
			dispatchID, _ := mapping["dispatch_id"].(string)
			if !removalpass.ValidReapKey(dispatchID) {
				t.Fatalf("mapping dispatch_id = %q", dispatchID)
			}

			env, ok := settingsEnvOf(t, req.Passthrough)
			if !ok {
				t.Fatalf("no settings document in %v", req.Passthrough)
			}
			if env["PASS_MARK"] != "carried-value" {
				t.Errorf("settings PASS_MARK = %q", env["PASS_MARK"])
			}
			if env["OTEL_RESOURCE_ATTRIBUTES"] == "" {
				t.Errorf("the lineage value is missing beside the pass-through: %v", env)
			}
			if env[config.ReapKeyEnv] != dispatchID {
				t.Errorf("settings NIWA_REAP_KEY = %q, want the dispatch id %q", env[config.ReapKeyEnv], dispatchID)
			}
			if _, ok := env["DROP_MARK"]; ok {
				t.Error("an unset name reached the settings env")
			}

			if v, ok := envValue(t, req.Env, "PASS_MARK"); !ok || v != "carried-value" {
				t.Errorf("launch PASS_MARK = %q (%v)", v, ok)
			}
			if _, ok := envValue(t, req.Env, "DROP_MARK"); ok {
				t.Error("an unset name reached the launch environment")
			}
			if v, _ := envValue(t, req.Env, config.ReapKeyEnv); v != dispatchID {
				t.Errorf("launch NIWA_REAP_KEY = %q, want the dispatch id", v)
			}
			if strings.Contains(stderr, "PASS_MARK") || strings.Contains(stderr, "DROP_MARK") {
				t.Errorf("the declared names were reported: %q", stderr)
			}
		})
	}
}

// TestDispatch_EnvDeclaredButAbsent: a declared pass-through name that isn't
// set, and a declared unset name that isn't set, change nothing and say
// nothing; the reap key is still set with no lineage value composed.
func TestDispatch_EnvDeclaredButAbsent(t *testing.T) {
	root := setupDispatchWorkspace(t)
	chdir(t, root)
	writeDispatchEnvConfig(t, root, `"ABSENT_PASS"`, `"ABSENT_DROP"`)
	f := installDispatchFakes(t, root)
	var reqs []launchRequest
	captureLaunchRequest(f, &reqs)
	dispatchDetach = true
	// t.Setenv first so the cleanup restores whatever was there.
	for _, n := range []string{"ABSENT_PASS", "ABSENT_DROP"} {
		t.Setenv(n, "")
		os.Unsetenv(n)
	}

	_, stderr, err := runDispatchCmd(t, "do a thing")
	if err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	if strings.Contains(stderr, "ABSENT_") || strings.Contains(stderr, "warning") {
		t.Errorf("an absent declared name was reported: %q", stderr)
	}
	env, _ := settingsEnvOf(t, reqs[0].Passthrough)
	if _, ok := env["ABSENT_PASS"]; ok {
		t.Error("an absent pass-through name reached the settings env")
	}
	if _, ok := envValue(t, reqs[0].Env, "ABSENT_PASS"); ok {
		t.Error("an absent pass-through name reached the launch environment")
	}
	if !removalpass.ValidReapKey(env[config.ReapKeyEnv]) {
		t.Errorf("settings NIWA_REAP_KEY = %q", env[config.ReapKeyEnv])
	}
}

// TestDispatch_OnReapInItsReap: the reap a dispatch runs first runs the
// on-reap command for a session it removes; a command that exits 1 or sleeps
// past its timeout leaves the dispatch's outcome unchanged and prints one
// warning line, within the timeout plus three seconds. The extra seconds are
// the reap's own cost, its re-read and tombstone check, which the race
// detector slows; the timeout still caps the wait well short of a 10s sleep.
func TestDispatch_OnReapInItsReap(t *testing.T) {
	for _, command := range []string{"exit 1", "sleep 10"} {
		t.Run(command, func(t *testing.T) {
			root := setupDispatchWorkspace(t)
			chdir(t, root)
			t.Setenv("HOME", t.TempDir())
			appendOnReapConfig(t, root, fmt.Sprintf("command = %q\ntimeout = \"1s\"", command))
			inst := makeReapInstance(t, root, "test-ws-dead")
			mapEphemeral(t, root, reapDeadSessionID, inst, true)
			installDispatchFakes(t, root)
			// After the fakes, which reset CLAUDE_CONFIG_DIR: an empty jobs
			// root, so the mapped session reads as deleted.
			configDirWithEmptyJobs(t)
			stderr := captureReapStderr(t)
			dispatchDetach = true

			start := time.Now()
			if _, _, err := runDispatchCmd(t, "do a thing"); err != nil {
				t.Fatalf("a failing on-reap command failed the dispatch: %v", err)
			}
			if elapsed := time.Since(start); elapsed > 4*time.Second {
				t.Errorf("dispatch took %s", elapsed)
			}
			if w := onReapWarnings(stderr.String()); len(w) != 1 || !strings.Contains(w[0], reapDeadSessionID) {
				t.Errorf("warnings = %q, want one for the reaped session", w)
			}
			if !mappingExists(t, root, reapDeadSessionID) {
				t.Error("a failed run must keep the reaped session's mapping")
			}
		})
	}
}

// TestDispatch_RollbackRunsNoOnReap: a dispatch that fails after provisioning
// rolls its instance back, and that removes no session, so no command runs.
func TestDispatch_RollbackRunsNoOnReap(t *testing.T) {
	root := setupDispatchWorkspace(t)
	chdir(t, root)
	t.Setenv("HOME", t.TempDir())
	command, logPath := onReapLogCommand(t)
	appendOnReapConfig(t, root, fmt.Sprintf("command = %q", command))
	f := installDispatchFakes(t, root)
	captureReapStderr(t)
	dispatchCapture = func(_ agentplan.SessionRecords, _, _ string, _ time.Duration, _ func() time.Time, _ time.Duration) (string, string, error) {
		return "", "", errors.New("no session record appeared")
	}
	dispatchDetach = true

	if _, _, err := runDispatchCmd(t, "do a thing"); err == nil {
		t.Fatal("a capture failure should fail the dispatch")
	}
	if f.destroyCalled != 1 {
		t.Fatalf("rollback destroys = %d, want 1", f.destroyCalled)
	}
	if runs := onReapRuns(t, logPath); len(runs) != 0 {
		t.Errorf("a rollback ran the on-reap command: %v", runs)
	}
}

// TestReapOpportunistically_OnReapFailureWarnsOnce is the reap `niwa create`
// and `niwa watch` run first (the same function dispatch calls): a failing
// command prints one warning line and the step goes on.
func TestReapOpportunistically_OnReapFailureWarnsOnce(t *testing.T) {
	root := setupHookWorkspace(t, true)
	t.Setenv("HOME", homeWithEmptyJobs(t))
	appendOnReapConfig(t, root, `command = "exit 1"`)
	inst := makeReapInstance(t, root, "test-ws-dead")
	mapEphemeral(t, root, reapDeadSessionID, inst, true)
	stubDestroyAll(t)
	stderr := captureReapStderr(t)

	reapOpportunistically(root)
	if w := onReapWarnings(stderr.String()); len(w) != 1 {
		t.Errorf("warnings = %q, want one", w)
	}
	if !mappingExists(t, root, reapDeadSessionID) {
		t.Error("a failed run must keep the mapping")
	}
}

// TestDispatch_EnvCodexProcessOnly: a Codex worker gets the declared names
// and the reap key in its process environment only, and the unset names are
// removed from it too; no settings document is produced.
func TestDispatch_EnvCodexProcessOnly(t *testing.T) {
	root := setupDispatchWorkspace(t)
	chdir(t, root)
	writeDispatchEnvConfig(t, root, `"PASS_MARK"`, `"DROP_MARK"`)
	f := installDispatchFakes(t, root)
	var reqs []launchRequest
	captureLaunchRequest(f, &reqs)
	dispatchDetach = true
	t.Setenv("NIWA_DISPATCH_HARNESS", "codex")
	t.Setenv("PASS_MARK", "carried-value")
	t.Setenv("DROP_MARK", "dispatcher-value")
	t.Setenv(config.ReapKeyEnv, "inherited-fake-key")

	if _, _, err := runDispatchCmd(t, "do a thing"); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	req := reqs[0]
	if _, ok := settingsEnvOf(t, req.Passthrough); ok {
		t.Fatalf("a Codex launch carried a settings document: %v", req.Passthrough)
	}
	for _, a := range req.Passthrough {
		if a == "--settings" {
			t.Fatalf("a Codex launch carried a settings flag: %v", req.Passthrough)
		}
	}
	if v, _ := envValue(t, req.Env, "PASS_MARK"); v != "carried-value" {
		t.Errorf("launch PASS_MARK = %q", v)
	}
	if _, ok := envValue(t, req.Env, "DROP_MARK"); ok {
		t.Error("an unset name reached a Codex launch environment")
	}
	if v, _ := envValue(t, req.Env, config.ReapKeyEnv); !removalpass.ValidReapKey(v) || v == "inherited-fake-key" {
		t.Errorf("launch NIWA_REAP_KEY = %q, want the dispatch id", v)
	}
}
