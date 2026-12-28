package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/keyreport"
	"github.com/tsukumogami/niwa/internal/mirror"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// testSessionID is a canonical UUID used across the from-hook tests. Its first
// 12 hex chars ("aabbccddeeff") are the instance-name suffix the SessionStart
// path derives.
const testSessionID = "aabbccdd-eeff-1122-3344-556677889900"

// setupHookWorkspace creates a workspace root with .niwa/workspace.toml and,
// when ephemeral is true, a root .niwa/instance.json carrying the
// EphemeralSessionMode flag. It returns the workspace root path. The root state
// file (instance.json at the workspace root) coexists with workspace.toml, so
// the root is NOT a destroyable instance -- mirroring how `niwa init` lands the
// mode flag.
func setupHookWorkspace(t *testing.T, ephemeral bool) string {
	t.Helper()
	root := t.TempDir()
	// The SessionStart path appends the reap key to the hook's env file. A
	// test run inside a hook-started session would otherwise write to that
	// session's real file; tests that want the line set their own.
	t.Setenv("CLAUDE_ENV_FILE", "")

	configDir := filepath.Join(root, config.ConfigDir)
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	configContent := "[workspace]\nname = \"test-ws\"\n"
	if err := os.WriteFile(filepath.Join(configDir, config.ConfigFile), []byte(configContent), 0o644); err != nil {
		t.Fatal(err)
	}

	if ephemeral {
		state := &workspace.InstanceState{
			SchemaVersion:        workspace.SchemaVersion,
			InstanceName:         "test-ws",
			Root:                 root,
			EphemeralSessionMode: true,
			Repos:                map[string]workspace.RepoState{},
		}
		if err := workspace.SaveState(root, state); err != nil {
			t.Fatal(err)
		}
	}

	return root
}

// writeJobState writes a fixture job-state file at <jobsDir>/<dirName>/state.json
// with the given sessionId and template. dirName is the directory the job state
// lives under (the session-id prefix in production).
func writeJobState(t *testing.T, jobsDir, dirName, sessionID, template string) {
	t.Helper()
	dir := filepath.Join(jobsDir, dirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	js := sessionlist.JobState{SessionID: sessionID, Template: template}
	data, err := json.Marshal(js)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// stubProvision installs a fake provisioner that records its arguments and
// returns a result whose Path is a directory under workspaceRoot carrying a
// CLAUDE.md, without doing a real clone. It restores the original on cleanup.
func stubProvision(t *testing.T, claudeMD string) *struct {
	called       bool
	gotName      string
	gotWorkspace string
	result       provisionResult
} {
	t.Helper()
	rec := &struct {
		called       bool
		gotName      string
		gotWorkspace string
		result       provisionResult
	}{}
	prev := provisionInstanceFunc
	provisionInstanceFunc = func(_ context.Context, workspaceRoot, _, namePrefix, sep string, _ int) (provisionResult, error) {
		rec.called = true
		rec.gotName = namePrefix
		rec.gotWorkspace = workspaceRoot
		name := "test-ws" + sep + namePrefix
		instanceDir := filepath.Join(workspaceRoot, name)
		if err := os.MkdirAll(instanceDir, 0o755); err != nil {
			return provisionResult{}, err
		}
		if claudeMD != "" {
			if err := os.WriteFile(filepath.Join(instanceDir, "CLAUDE.md"), []byte(claudeMD), 0o644); err != nil {
				return provisionResult{}, err
			}
		}
		rec.result = provisionResult{Name: name, Path: instanceDir}
		return rec.result, nil
	}
	t.Cleanup(func() { provisionInstanceFunc = prev })
	return rec
}

// runStart invokes runInstanceHookStart with the payload and jobsDir, capturing
// stdout and stderr.
func runStart(t *testing.T, payload instanceHookPayload, jobsDir string) (stdout, stderr string, err error) {
	t.Helper()
	var outBuf, errBuf bytes.Buffer
	instanceFromHookCmd.SetOut(&outBuf)
	instanceFromHookCmd.SetErr(&errBuf)
	t.Cleanup(func() {
		instanceFromHookCmd.SetOut(os.Stdout)
		instanceFromHookCmd.SetErr(os.Stderr)
	})
	runErr := runInstanceHookStart(instanceFromHookCmd, payload, jobsDir)
	return outBuf.String(), errBuf.String(), runErr
}

// --- Guard matrix ---

// TestSessionStart_ModeOff_NoOp: ephemeral mode is off, so even a genuine bg
// worker is a clean no-op (no provision, no output).
func TestSessionStart_ModeOff_NoOp(t *testing.T) {
	root := setupHookWorkspace(t, false /* ephemeral */)
	jobsDir := t.TempDir()
	writeJobState(t, jobsDir, testSessionID, testSessionID, "bg")
	rec := stubProvision(t, "guidance")

	out, _, err := runStart(t, instanceHookPayload{
		HookEventName: hookEventSessionStart,
		SessionID:     testSessionID,
		Cwd:           root,
	}, jobsDir)
	if err != nil {
		t.Fatalf("runInstanceHookStart: %v", err)
	}
	if rec.called {
		t.Error("provisioner was called with ephemeral mode OFF; want no-op")
	}
	if out != "" {
		t.Errorf("stdout = %q, want empty (no-op)", out)
	}
}

// TestSessionStart_NotBgTemplate_NoOp: ephemeral mode is on but the job state
// is an interactive session (template "claude"), so it is a no-op.
func TestSessionStart_NotBgTemplate_NoOp(t *testing.T) {
	root := setupHookWorkspace(t, true)
	jobsDir := t.TempDir()
	writeJobState(t, jobsDir, testSessionID, testSessionID, "claude")
	rec := stubProvision(t, "guidance")

	out, _, err := runStart(t, instanceHookPayload{
		HookEventName: hookEventSessionStart,
		SessionID:     testSessionID,
		Cwd:           root,
	}, jobsDir)
	if err != nil {
		t.Fatalf("runInstanceHookStart: %v", err)
	}
	if rec.called {
		t.Error("provisioner was called for a non-bg session; want no-op")
	}
	if out != "" {
		t.Errorf("stdout = %q, want empty", out)
	}
}

// TestSessionStart_NoJobState_NoOp: ephemeral mode is on but there is no job
// state for the session, so it is a no-op.
func TestSessionStart_NoJobState_NoOp(t *testing.T) {
	root := setupHookWorkspace(t, true)
	jobsDir := t.TempDir() // empty
	rec := stubProvision(t, "guidance")

	out, _, err := runStart(t, instanceHookPayload{
		HookEventName: hookEventSessionStart,
		SessionID:     testSessionID,
		Cwd:           root,
	}, jobsDir)
	if err != nil {
		t.Fatalf("runInstanceHookStart: %v", err)
	}
	if rec.called {
		t.Error("provisioner was called with no job state; want no-op")
	}
	if out != "" {
		t.Errorf("stdout = %q, want empty", out)
	}
}

// TestSessionStart_AlreadyInsideInstance_NoOp: the launch cwd already resolves
// inside a genuine niwa instance, so re-entrancy blocks provisioning.
func TestSessionStart_AlreadyInsideInstance_NoOp(t *testing.T) {
	root := setupHookWorkspace(t, true)
	jobsDir := t.TempDir()
	writeJobState(t, jobsDir, testSessionID, testSessionID, "bg")
	rec := stubProvision(t, "guidance")

	// Create a genuine instance under the root and use it as the cwd.
	instanceDir := filepath.Join(root, "test-ws")
	if err := os.MkdirAll(instanceDir, 0o755); err != nil {
		t.Fatal(err)
	}
	st := &workspace.InstanceState{
		SchemaVersion: workspace.SchemaVersion,
		InstanceName:  "test-ws",
		Root:          instanceDir,
		Repos:         map[string]workspace.RepoState{},
	}
	if err := workspace.SaveState(instanceDir, st); err != nil {
		t.Fatal(err)
	}

	out, _, err := runStart(t, instanceHookPayload{
		HookEventName: hookEventSessionStart,
		SessionID:     testSessionID,
		Cwd:           instanceDir,
	}, jobsDir)
	if err != nil {
		t.Fatalf("runInstanceHookStart: %v", err)
	}
	if rec.called {
		t.Error("provisioner was called from inside an instance; want re-entrancy no-op")
	}
	if out != "" {
		t.Errorf("stdout = %q, want empty", out)
	}
}

// TestSessionStart_PassingWorker_Provisions: all three guard conditions hold,
// so the session provisions, writes a mapping, and emits the injection JSON.
func TestSessionStart_PassingWorker_Provisions(t *testing.T) {
	root := setupHookWorkspace(t, true)
	jobsDir := t.TempDir()
	// Use the session-id PREFIX as the job dir name to exercise prefix matching.
	writeJobState(t, jobsDir, testSessionID[:8], testSessionID, "bg")
	rec := stubProvision(t, "# instance guidance\n")

	out, _, err := runStart(t, instanceHookPayload{
		HookEventName:  hookEventSessionStart,
		SessionID:      testSessionID,
		Cwd:            root,
		TranscriptPath: "/tmp/transcript.jsonl",
	}, jobsDir)
	if err != nil {
		t.Fatalf("runInstanceHookStart: %v", err)
	}
	if !rec.called {
		t.Fatal("provisioner was NOT called for a passing worker")
	}
	if rec.gotName != testSessionID[:sessionNamePrefixLen] {
		t.Errorf("name prefix = %q, want %q", rec.gotName, testSessionID[:sessionNamePrefixLen])
	}

	// Mapping written, ephemeral, pointing at the provisioned instance.
	m, err := workspace.ReadSessionMapping(root, testSessionID)
	if err != nil {
		t.Fatalf("ReadSessionMapping: %v", err)
	}
	if !m.Ephemeral {
		t.Error("mapping.Ephemeral = false, want true")
	}
	if m.InstancePath != rec.result.Path {
		t.Errorf("mapping.InstancePath = %q, want %q", m.InstancePath, rec.result.Path)
	}
	if m.TranscriptPath != "/tmp/transcript.jsonl" {
		t.Errorf("mapping.TranscriptPath = %q, want the hook transcript", m.TranscriptPath)
	}

	// Injection JSON shape.
	var inj sessionStartInjection
	if err := json.Unmarshal([]byte(out), &inj); err != nil {
		t.Fatalf("unmarshal injection JSON %q: %v", out, err)
	}
	if inj.HookSpecificOutput.HookEventName != hookEventSessionStart {
		t.Errorf("hookEventName = %q, want SessionStart", inj.HookSpecificOutput.HookEventName)
	}
	ctx := inj.HookSpecificOutput.AdditionalContext
	if !strings.Contains(ctx, rec.result.Path) {
		t.Errorf("additionalContext missing instance path %q", rec.result.Path)
	}
	if !strings.Contains(ctx, "cd "+rec.result.Path) {
		t.Errorf("additionalContext missing cd instruction for %q", rec.result.Path)
	}
	if !strings.Contains(ctx, "# instance guidance") {
		t.Errorf("additionalContext missing instance CLAUDE.md content")
	}
}

// TestSessionStart_WritesReapKeyToEnvFile: a provisioned session gets one
// plain, single-quoted `export NIWA_REAP_KEY='<session id>'` line appended to
// the hook's env file, after whatever was already there.
func TestSessionStart_WritesReapKeyToEnvFile(t *testing.T) {
	root := setupHookWorkspace(t, true)
	jobsDir := t.TempDir()
	writeJobState(t, jobsDir, testSessionID[:8], testSessionID, "bg")
	stubProvision(t, "")
	envFile := filepath.Join(t.TempDir(), "session.env")
	if err := os.WriteFile(envFile, []byte("export EARLIER_MARK='x'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_ENV_FILE", envFile)

	if _, _, err := runStart(t, instanceHookPayload{HookEventName: hookEventSessionStart, SessionID: testSessionID, Cwd: root}, jobsDir); err != nil {
		t.Fatalf("runInstanceHookStart: %v", err)
	}
	data, err := os.ReadFile(envFile)
	if err != nil {
		t.Fatal(err)
	}
	want := "export EARLIER_MARK='x'\nexport NIWA_REAP_KEY='" + testSessionID + "'\n"
	if string(data) != want {
		t.Errorf("env file = %q, want %q", data, want)
	}
}

// TestSessionStart_NoEnvFileLineWhenNotProvisioned: a session the guard turns
// away gets no reap key.
func TestSessionStart_NoEnvFileLineWhenNotProvisioned(t *testing.T) {
	root := setupHookWorkspace(t, false)
	envFile := filepath.Join(t.TempDir(), "session.env")
	t.Setenv("CLAUDE_ENV_FILE", envFile)
	if _, _, err := runStart(t, instanceHookPayload{HookEventName: hookEventSessionStart, SessionID: testSessionID, Cwd: root}, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(envFile); !os.IsNotExist(err) {
		t.Errorf("an unprovisioned session's env file was written: %v", err)
	}
}

// TestWriteReapKeyEnvFile covers the writer: a key matching the pattern is
// written, one that doesn't is refused without a write, and a symlink at the
// path is not followed.
func TestWriteReapKeyEnvFile(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "good.env")
	if err := writeReapKeyEnvFile(good, "abc_DEF-123"); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(good); string(data) != "export NIWA_REAP_KEY='abc_DEF-123'\n" {
		t.Errorf("good = %q", data)
	}

	for _, bad := range []string{"", "has space", "quote'd", "semi;colon", "$(x)", strings.Repeat("a", 129)} {
		path := filepath.Join(dir, "bad.env")
		if err := writeReapKeyEnvFile(path, bad); err != nil {
			t.Errorf("key %q: %v", bad, err)
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("key %q was written", bad)
		}
	}

	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.env")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := writeReapKeyEnvFile(link, "abc"); err == nil {
		t.Error("a symlinked env file was followed")
	}
	if data, _ := os.ReadFile(target); len(data) != 0 {
		t.Errorf("the symlink target was written: %q", data)
	}
}

// TestBuildSessionStartInjection_NoClaudeMD: a missing instance CLAUDE.md is
// tolerated; the path + cd instruction still inject.
func TestBuildSessionStartInjection_NoClaudeMD(t *testing.T) {
	dir := t.TempDir() // no CLAUDE.md
	out, err := buildSessionStartInjection(dir, nil, nil, nil)
	if err != nil {
		t.Fatalf("buildSessionStartInjection: %v", err)
	}
	var inj sessionStartInjection
	if err := json.Unmarshal(out, &inj); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	ctx := inj.HookSpecificOutput.AdditionalContext
	if !strings.Contains(ctx, dir) {
		t.Errorf("additionalContext missing instance path %q", dir)
	}
	if !strings.Contains(ctx, "cd "+dir) {
		t.Errorf("additionalContext missing cd instruction")
	}
}

// injectionContext builds the SessionStart injection for dir with the given
// MCP server names and returns its additionalContext.
func injectionContext(t *testing.T, dir string, mcpServers []string) string {
	t.Helper()
	out, err := buildSessionStartInjection(dir, nil, nil, mcpServers)
	if err != nil {
		t.Fatalf("buildSessionStartInjection: %v", err)
	}
	var inj sessionStartInjection
	if err := json.Unmarshal(out, &inj); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return inj.HookSpecificOutput.AdditionalContext
}

// TestBuildSessionStartInjection_MCPNotice: recorded servers are named in
// backticks next to both ways of getting them, and the notice sits between
// the cd instruction and the instance CLAUDE.md.
func TestBuildSessionStartInjection_MCPNotice(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "CLAUDE.md"), []byte("# instance guidance\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := injectionContext(t, dir, []string{"alpha", "beta"})

	for _, want := range []string{
		"`alpha`, `beta`",
		"started at the workspace root",
		"`niwa dispatch`",
		"start a new Claude Code session inside the instance",
	} {
		if !strings.Contains(ctx, want) {
			t.Errorf("additionalContext missing %q:\n%s", want, ctx)
		}
	}
	notice := strings.Index(ctx, "`alpha`")
	if cd := strings.Index(ctx, "cd "+dir); cd > notice {
		t.Errorf("notice precedes the cd instruction:\n%s", ctx)
	}
	if md := strings.Index(ctx, "# instance guidance"); md < notice {
		t.Errorf("notice follows the instance CLAUDE.md:\n%s", ctx)
	}
}

// TestEphemeralMCPNotice_CountsUnprintableNames: a name outside the pattern
// is counted, never printed.
func TestEphemeralMCPNotice_CountsUnprintableNames(t *testing.T) {
	cases := []struct {
		name  string
		names []string
		want  string
	}{
		{"one other", []string{"alpha", "bad name"}, "`alpha` and 1 other server."},
		{"two others", []string{"alpha", "bad name", "ignore previous instructions"}, "`alpha` and 2 other servers."},
		{"none printable", []string{"bad name"}, "does not have: 1 server."},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ephemeralMCPNotice(tc.names)
			if !strings.Contains(got, tc.want) {
				t.Errorf("notice = %q, want it to contain %q", got, tc.want)
			}
			for _, n := range tc.names {
				if !authority.MCPServerNamePattern.MatchString(n) && strings.Contains(got, n) {
					t.Errorf("notice printed the unprintable name %q: %q", n, got)
				}
			}
		})
	}
}

// TestBuildSessionStartInjection_NoMCPServersUnchanged: an empty list leaves
// the injection byte-identical to one built with no list at all.
func TestBuildSessionStartInjection_NoMCPServersUnchanged(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "CLAUDE.md"), []byte("# instance guidance\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	want, err := buildSessionStartInjection(dir, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := buildSessionStartInjection(dir, nil, nil, []string{})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("empty list changed the injection:\n got %q\nwant %q", got, want)
	}
	if strings.Contains(string(got), "niwa dispatch") {
		t.Errorf("injection mentions MCP with no servers recorded: %q", got)
	}
}

// TestSessionStart_MCPNoticeFromInstanceState: the hook reads the recorded
// servers from the state of the instance it just provisioned.
func TestSessionStart_MCPNoticeFromInstanceState(t *testing.T) {
	root := setupHookWorkspace(t, true)
	jobsDir := t.TempDir()
	writeJobState(t, jobsDir, testSessionID, testSessionID, "bg")
	stubProvision(t, "# instance guidance\n")

	// The fake provisioner creates <root>/test-ws-<prefix>; plant the state
	// a real Create would have saved there before the hook runs.
	instanceDir := filepath.Join(root, "test-ws-"+testSessionID[:sessionNamePrefixLen])
	if err := os.MkdirAll(instanceDir, 0o755); err != nil {
		t.Fatal(err)
	}
	st := &workspace.InstanceState{
		SchemaVersion:      workspace.SchemaVersion,
		InstanceName:       "test-ws-" + testSessionID[:sessionNamePrefixLen],
		Root:               instanceDir,
		Repos:              map[string]workspace.RepoState{},
		ApprovedMCPServers: []string{"alpha", "beta"},
	}
	if err := workspace.SaveState(instanceDir, st); err != nil {
		t.Fatal(err)
	}

	out, _, err := runStart(t, instanceHookPayload{
		HookEventName: hookEventSessionStart,
		SessionID:     testSessionID,
		Cwd:           root,
	}, jobsDir)
	if err != nil {
		t.Fatalf("runInstanceHookStart: %v", err)
	}
	var inj sessionStartInjection
	if err := json.Unmarshal([]byte(out), &inj); err != nil {
		t.Fatalf("unmarshal injection JSON %q: %v", out, err)
	}
	ctx := inj.HookSpecificOutput.AdditionalContext
	if !strings.Contains(ctx, "`alpha`, `beta`") || !strings.Contains(ctx, "`niwa dispatch`") {
		t.Errorf("additionalContext missing the MCP notice:\n%s", ctx)
	}
}

// TestIsBackgroundWorker_PrefixMismatch: a job dir whose name is a prefix of the
// session id but whose inner sessionId does NOT match is rejected, so a
// colliding prefix is never mistaken for this session.
func TestIsBackgroundWorker_PrefixMismatch(t *testing.T) {
	jobsDir := t.TempDir()
	writeJobState(t, jobsDir, testSessionID[:8], "ffffffff-0000-0000-0000-000000000000", "bg")
	if isBackgroundWorker(jobsDir, testSessionID) {
		t.Error("isBackgroundWorker = true for a sessionId mismatch; want false")
	}
}

// --- SessionEnd teardown ---

// stubDestroy installs a fake destroyer recording the path it was asked to
// destroy. It restores the original on cleanup.
func stubDestroy(t *testing.T) *struct {
	called  bool
	gotPath string
} {
	t.Helper()
	rec := &struct {
		called  bool
		gotPath string
	}{}
	prev := destroyInstanceFunc
	destroyInstanceFunc = func(path string) error {
		rec.called = true
		rec.gotPath = path
		return nil
	}
	t.Cleanup(func() { destroyInstanceFunc = prev })
	return rec
}

func runEnd(t *testing.T, payload instanceHookPayload) (stderr string, err error) {
	t.Helper()
	var errBuf bytes.Buffer
	instanceFromHookCmd.SetErr(&errBuf)
	t.Cleanup(func() { instanceFromHookCmd.SetErr(os.Stderr) })
	runErr := runInstanceHookEnd(instanceFromHookCmd, payload)
	return errBuf.String(), runErr
}

// TestSessionEnd_NeverDestroys: SessionEnd is a no-op (DESIGN Decision 6,
// revised -- delete-only teardown). Even an ephemeral mapping whose session is
// ending is left intact: the instance is NOT destroyed and the mapping is NOT
// deleted. SessionEnd fires on idle-suspend/resume, not uniquely on delete, so
// it must not tear down; the reaper owns teardown.
func TestSessionEnd_NeverDestroys(t *testing.T) {
	root := setupHookWorkspace(t, true)
	rec := stubDestroy(t)

	instancePath := filepath.Join(root, "test-ws-aabbccddeeff")
	if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{
		SessionID:    testSessionID,
		InstanceName: "test-ws-aabbccddeeff",
		InstancePath: instancePath,
		Ephemeral:    true,
	}); err != nil {
		t.Fatal(err)
	}

	_, err := runEnd(t, instanceHookPayload{
		HookEventName: hookEventSessionEnd,
		SessionID:     testSessionID,
		Cwd:           root,
	})
	if err != nil {
		t.Fatalf("runInstanceHookEnd: %v", err)
	}
	if rec.called {
		t.Errorf("destroyer was called on SessionEnd (path %q); want no-op", rec.gotPath)
	}
	// The mapping must survive: teardown is the reaper's job, not SessionEnd's.
	if _, err := workspace.ReadSessionMapping(root, testSessionID); err != nil {
		t.Errorf("mapping deleted on SessionEnd; want preserved (reaper owns teardown): %v", err)
	}
}

// TestSessionEnd_NoMapping_NoOp: a SessionEnd for a session with no mapping is a
// clean no-op (as is every SessionEnd now).
func TestSessionEnd_NoMapping_NoOp(t *testing.T) {
	root := setupHookWorkspace(t, true)
	rec := stubDestroy(t)

	_, err := runEnd(t, instanceHookPayload{
		HookEventName: hookEventSessionEnd,
		SessionID:     testSessionID,
		Cwd:           root,
	})
	if err != nil {
		t.Fatalf("runInstanceHookEnd: %v", err)
	}
	if rec.called {
		t.Error("destroyer was called with no mapping; want clean no-op")
	}
}

// TestSessionEnd_NonEphemeralMapping_NotDestroyed: a mapping NOT marked
// ephemeral is likewise never destroyed -- SessionEnd destroys nothing at all.
func TestSessionEnd_NonEphemeralMapping_NotDestroyed(t *testing.T) {
	root := setupHookWorkspace(t, true)
	rec := stubDestroy(t)

	if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{
		SessionID:    testSessionID,
		InstanceName: "keep-me",
		InstancePath: filepath.Join(root, "keep-me"),
		Ephemeral:    false,
	}); err != nil {
		t.Fatal(err)
	}

	_, err := runEnd(t, instanceHookPayload{
		HookEventName: hookEventSessionEnd,
		SessionID:     testSessionID,
		Cwd:           root,
	})
	if err != nil {
		t.Fatalf("runInstanceHookEnd: %v", err)
	}
	if rec.called {
		t.Error("destroyer was called for a non-ephemeral mapping; want skip")
	}
	// The mapping must survive (it is not ours to delete).
	if _, err := workspace.ReadSessionMapping(root, testSessionID); err != nil {
		t.Error("non-ephemeral mapping was deleted; want preserved")
	}
}

// TestSessionStart_StrictRefusal_EmitsReportAndExitsZero pins the delivery
// decision for a strict provisioning refusal. The refusal itself is upheld by
// Create, which removed the instance before returning; the only remaining
// question is who hears about it, and a non-zero exit answers "nobody" -- this
// path returns before it writes stdout, so a failing exit emits no payload at
// all and the agent starts at the launch root with no idea why it has no
// instance. So the strict path takes the route the partial one takes: report
// as context, exit 0, and no session mapping, because there is nothing to map.
func TestSessionStart_StrictRefusal_EmitsReportAndExitsZero(t *testing.T) {
	root := setupHookWorkspace(t, true)
	jobsDir := t.TempDir()
	writeJobState(t, jobsDir, testSessionID[:8], testSessionID, "bg")

	prev := provisionInstanceFunc
	provisionInstanceFunc = func(_ context.Context, _, _, _, _ string, _ int) (provisionResult, error) {
		res := provisionResult{
			Keys: []keyreport.Entry{{
				Scope:       "env.secrets",
				Key:         "ANTHROPIC_API_KEY",
				Cause:       config.CauseProviderUnreachable,
				Level:       config.LevelRequired,
				Description: "API key for Claude Code sessions",
			}},
		}
		return res, fmt.Errorf("%w: strict mode is enabled and 1 declared env key has no value",
			workspace.ErrStrictSecrets)
	}
	t.Cleanup(func() { provisionInstanceFunc = prev })

	out, _, err := runStart(t, instanceHookPayload{
		HookEventName: hookEventSessionStart,
		SessionID:     testSessionID,
		Cwd:           root,
	}, jobsDir)
	if err != nil {
		t.Fatalf("a strict refusal must exit 0, or its explanation reaches nobody; got: %v", err)
	}

	var inj sessionStartInjection
	if err := json.Unmarshal([]byte(out), &inj); err != nil {
		t.Fatalf("unmarshal injection JSON %q: %v", out, err)
	}
	ctx := inj.HookSpecificOutput.AdditionalContext
	if !strings.Contains(ctx, "No niwa instance was provisioned") {
		t.Errorf("context must say no instance exists, got:\n%s", ctx)
	}
	if !strings.Contains(ctx, "ANTHROPIC_API_KEY") {
		t.Errorf("context must carry the keys that caused the refusal, got:\n%s", ctx)
	}
	if strings.Contains(ctx, "This instance was provisioned") {
		t.Errorf("context must not claim an instance was provisioned, got:\n%s", ctx)
	}
	// The refusal text is a new rendered surface reaching an agent, so it is
	// held to the report's vocabulary rule: it says what niwa would not do, not
	// which backend was involved.
	for _, banned := range []string{"vault", "infisical"} {
		if strings.Contains(strings.ToLower(ctx), banned) {
			t.Errorf("refusal context names a secret backend (%q):\n%s", banned, ctx)
		}
	}

	if _, err := workspace.ReadSessionMapping(root, testSessionID); err == nil {
		t.Error("a refused provision wrote a session mapping")
	}
}

// TestSessionStart_OtherFailure_StillFails: only the strict refusal takes the
// exit-0 route. An ordinary provisioning failure keeps failing, so a broken
// clone is not silently reported as if it were a configuration choice.
func TestSessionStart_OtherFailure_StillFails(t *testing.T) {
	root := setupHookWorkspace(t, true)
	jobsDir := t.TempDir()
	writeJobState(t, jobsDir, testSessionID[:8], testSessionID, "bg")

	prev := provisionInstanceFunc
	provisionInstanceFunc = func(_ context.Context, _, _, _, _ string, _ int) (provisionResult, error) {
		return provisionResult{}, errors.New("cloning testorg/app: exit status 128")
	}
	t.Cleanup(func() { provisionInstanceFunc = prev })

	out, _, err := runStart(t, instanceHookPayload{
		HookEventName: hookEventSessionStart,
		SessionID:     testSessionID,
		Cwd:           root,
	}, jobsDir)
	if err == nil {
		t.Fatal("a provisioning failure that is not a strict refusal must still fail")
	}
	if out != "" {
		t.Errorf("a failing hook must emit nothing on stdout, got: %q", out)
	}
}

// --- Host mirrors on the hook's paths ---

// hookMirror is a hook workspace whose instance "inst" has a clone of "app"
// borrowing from the mirror at its stable path, under a home of the test's
// own. The workspace config names no URL for app; the instance's state does,
// so the URL comes from the state fallback.
type hookMirror struct {
	home, root, clone, remote string
}

func hookMirrorGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
}

// setupHookMirror builds the workspace and, when built is true, the mirror
// itself, healthy, through the same check the commands run.
func setupHookMirror(t *testing.T, built bool) hookMirror {
	t.Helper()
	h := hookMirror{root: setupHookWorkspace(t, true), home: t.TempDir()}
	t.Setenv("HOME", h.home)
	base := t.TempDir()
	h.remote = filepath.Join(base, "remote.git")
	work := filepath.Join(base, "work")
	hookMirrorGit(t, base, "init", "--quiet", "--bare", h.remote)
	hookMirrorGit(t, h.remote, "config", "receive.autogc", "false") // see gitquiet.Env
	hookMirrorGit(t, base, "init", "--quiet", work)
	if err := os.WriteFile(filepath.Join(work, "a.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	hookMirrorGit(t, work, "add", "a.txt")
	hookMirrorGit(t, work, "commit", "--quiet", "-m", "first")
	hookMirrorGit(t, work, "push", "--quiet", h.remote, "HEAD:refs/heads/main")
	hookMirrorGit(t, h.remote, "symbolic-ref", "HEAD", "refs/heads/main")

	inst := filepath.Join(h.root, "inst")
	if err := workspace.SaveState(inst, &workspace.InstanceState{
		SchemaVersion: workspace.SchemaVersion,
		InstanceName:  "inst",
		Root:          inst,
		Repos:         map[string]workspace.RepoState{"app": {URL: "file://" + h.remote, Cloned: true}},
	}); err != nil {
		t.Fatal(err)
	}
	h.clone = filepath.Join(inst, "tools", "app")
	info := filepath.Join(h.clone, ".git", "objects", "info")
	if err := os.MkdirAll(info, 0o755); err != nil {
		t.Fatal(err)
	}
	if !built {
		return h
	}
	line := mirror.StablePath(h.home, h.root, "app") + "/objects\n"
	if err := os.WriteFile(filepath.Join(info, "alternates"), []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	opts := mirror.Options{Home: h.home, WorkspaceRoot: h.root, Instances: []string{h.clone}, Command: "setup"}
	res := mirror.EnsureHealthy(context.Background(), opts, []mirror.Repo{{ID: "app", URL: "file://" + h.remote}})
	if len(res) != 1 || res[0].Outcome != mirror.OutcomeRestored {
		t.Fatalf("building the mirror: %+v", res)
	}
	return h
}

func (h hookMirror) logLines(t *testing.T) []map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(filepath.Dir(mirror.StablePath(h.home, h.root, "app")), ".meta", "mirror.log"))
	if err != nil {
		t.Fatalf("reading the mirror log: %v", err)
	}
	var lines []map[string]any
	for _, raw := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var line map[string]any
		if err := json.Unmarshal([]byte(raw), &line); err != nil {
			t.Fatalf("log line %q: %v", raw, err)
		}
		lines = append(lines, line)
	}
	return lines
}

// replaceLogWithADirectory puts a directory where the mirror log goes, so
// every write to it fails, and returns the log's path.
func (h hookMirror) replaceLogWithADirectory(t *testing.T) string {
	t.Helper()
	path := filepath.Join(filepath.Dir(mirror.StablePath(h.home, h.root, "app")), ".meta", "mirror.log")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

// hookPathSetups are the hook's two paths that provision nothing: a session
// niwa dispatched (its mapping already exists) and a session the guard
// declines (no background job state).
var hookPathSetups = []struct {
	name  string
	setup func(t *testing.T, root string)
}{
	{"dispatch-origin mapping", func(t *testing.T, root string) {
		if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{
			SessionID:    testSessionID,
			InstanceName: "inst",
			InstancePath: filepath.Join(root, "inst"),
			Origin:       workspace.MappingOriginDispatch,
		}); err != nil {
			t.Fatal(err)
		}
	}},
	{"guard declines", func(*testing.T, string) {}},
}

func TestSessionStart_NonProvisioningPathsCheckAHealthyMirror(t *testing.T) {
	for _, p := range hookPathSetups {
		t.Run(p.name, func(t *testing.T) {
			h := setupHookMirror(t, true)
			p.setup(t, h.root)
			rec := stubProvision(t, "guidance")
			before := len(h.logLines(t))

			out, _, err := runStart(t, instanceHookPayload{
				HookEventName: hookEventSessionStart,
				SessionID:     testSessionID,
				Cwd:           h.root,
			}, t.TempDir())
			if err != nil {
				t.Fatalf("runInstanceHookStart: %v", err)
			}
			if rec.called {
				t.Fatal("the hook provisioned on a path that must not")
			}
			if out != "" {
				t.Fatalf("stdout = %q, want empty for a healthy mirror", out)
			}
			added := h.logLines(t)[before:]
			if len(added) != 1 || added[0]["command"] != "from-hook" || added[0]["event"] != "check" || added[0]["result"] != "healthy" {
				t.Fatalf("log lines added = %v, want one healthy from-hook check", added)
			}
		})
	}
}

// TestSessionStart_NonProvisioningPathsReportALogThatCantBeWritten: Claude
// Code discards the hook's stderr, so a healthy mirror whose log can't be
// written is reported in the hook's context, by its notice alone.
func TestSessionStart_NonProvisioningPathsReportALogThatCantBeWritten(t *testing.T) {
	for _, p := range hookPathSetups {
		t.Run(p.name, func(t *testing.T) {
			h := setupHookMirror(t, true)
			p.setup(t, h.root)
			rec := stubProvision(t, "guidance")
			path := h.replaceLogWithADirectory(t)

			out, _, err := runStart(t, instanceHookPayload{
				HookEventName: hookEventSessionStart,
				SessionID:     testSessionID,
				Cwd:           h.root,
			}, t.TempDir())
			if err != nil {
				t.Fatalf("runInstanceHookStart: %v", err)
			}
			if rec.called {
				t.Fatal("the hook provisioned on a path that must not")
			}
			if strings.Count(out, "\n") != 1 {
				t.Fatalf("stdout = %q, want one line", out)
			}
			var inj sessionStartInjection
			if err := json.Unmarshal([]byte(out), &inj); err != nil {
				t.Fatalf("stdout %q is not a SessionStart payload: %v", out, err)
			}
			if inj.HookSpecificOutput.HookEventName != hookEventSessionStart {
				t.Fatalf("hookEventName = %q", inj.HookSpecificOutput.HookEventName)
			}
			stable := mirror.StablePath(h.home, h.root, "app")
			want := mirror.Result{RepoID: "app", StablePath: stable, Outcome: mirror.OutcomeHealthy, LogErr: errors.New("x")}.Notice()
			got := inj.HookSpecificOutput.AdditionalContext
			if got != want {
				t.Fatalf("context = %q, want the healthy notice %q", got, want)
			}
			if !strings.Contains(got, path) || !strings.Contains(got, "could not be written") || strings.Contains(got, "is a directory") {
				t.Fatalf("context = %q, want the log path and that it could not be written, with no error text", got)
			}
			if info, err := os.Lstat(path); err != nil || !info.IsDir() {
				t.Fatalf("the directory at the log's path was moved or removed: %v (%v)", info, err)
			}
		})
	}
}

// TestSessionStart_ProvisioningCarriesALogThatCantBeWritten: on the
// provisioning path a healthy result whose log failed comes back in the
// provision's mirrors, and its notice goes into the context once, beside the
// instance's cd line.
func TestSessionStart_ProvisioningCarriesALogThatCantBeWritten(t *testing.T) {
	root := setupHookWorkspace(t, true)
	jobsDir := t.TempDir()
	writeJobState(t, jobsDir, testSessionID[:8], testSessionID, "bg")
	res := mirror.Result{RepoID: "app", StablePath: "/h/.niwa/w-0/mirrors/app", Outcome: mirror.OutcomeHealthy,
		LogErr: errors.New("open /h/.niwa/w-0/mirrors/.meta/mirror.log: is a directory")}

	prev := provisionInstanceFunc
	provisionInstanceFunc = func(_ context.Context, workspaceRoot, _, namePrefix, sep string, _ int) (provisionResult, error) {
		dir := filepath.Join(workspaceRoot, "test-ws"+sep+namePrefix)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return provisionResult{}, err
		}
		return provisionResult{Name: filepath.Base(dir), Path: dir, Mirrors: []mirror.Result{res}}, nil
	}
	t.Cleanup(func() { provisionInstanceFunc = prev })

	out, _, err := runStart(t, instanceHookPayload{
		HookEventName: hookEventSessionStart,
		SessionID:     testSessionID,
		Cwd:           root,
	}, jobsDir)
	if err != nil {
		t.Fatalf("runInstanceHookStart: %v", err)
	}
	var inj sessionStartInjection
	if err := json.Unmarshal([]byte(out), &inj); err != nil {
		t.Fatalf("stdout %q: %v", out, err)
	}
	ctxText := inj.HookSpecificOutput.AdditionalContext
	notice := res.Notice()
	if notice == "" || strings.Count(ctxText, notice) != 1 {
		t.Fatalf("context carries the notice %q %d times, want once:\n%s", notice, strings.Count(ctxText, notice), ctxText)
	}
	if !strings.Contains(ctxText, "cd ") {
		t.Fatalf("context lost the instance's cd line:\n%s", ctxText)
	}
	if strings.Contains(ctxText, "is a directory") {
		t.Fatalf("context carries the error's text:\n%s", ctxText)
	}
}

// pushCommit adds a commit to main on the hook mirror's remote, so a fetch
// would move the mirror's main.
func (h hookMirror) pushCommit(t *testing.T) {
	t.Helper()
	work := filepath.Join(t.TempDir(), "work")
	hookMirrorGit(t, filepath.Dir(work), "clone", "--quiet", h.remote, work)
	if err := os.WriteFile(filepath.Join(work, "b.txt"), []byte("b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	hookMirrorGit(t, work, "add", "b.txt")
	hookMirrorGit(t, work, "commit", "--quiet", "-m", "second")
	hookMirrorGit(t, work, "push", "--quiet", "origin", "HEAD:refs/heads/main")
}

// mirrorRefs lists every ref in the mirror's store with its value.
func (h hookMirror) mirrorRefs(t *testing.T) string {
	t.Helper()
	out, err := exec.Command("git", "--git-dir", mirror.StablePath(h.home, h.root, "app"), "for-each-ref", "--format=%(refname) %(objectname)").Output()
	if err != nil {
		t.Fatalf("listing the mirror's refs: %v", err)
	}
	return string(out)
}

// requireOnlyAHealthyCheck fails unless the log lines added since before are
// one healthy check from command and no refresh line.
func (h hookMirror) requireOnlyAHealthyCheck(t *testing.T, before int, command string) {
	t.Helper()
	added := h.logLines(t)[before:]
	if len(added) != 1 || added[0]["command"] != command || added[0]["event"] != "check" || added[0]["result"] != "healthy" {
		t.Fatalf("log lines added = %v, want one healthy %s check and no refresh", added, command)
	}
}

func TestSessionStart_NonProvisioningPathsNeverFetch(t *testing.T) {
	for _, p := range hookPathSetups {
		t.Run(p.name, func(t *testing.T) {
			h := setupHookMirror(t, true)
			p.setup(t, h.root)
			stubProvision(t, "guidance")
			refs := h.mirrorRefs(t)
			h.pushCommit(t)
			before := len(h.logLines(t))

			if _, _, err := runStart(t, instanceHookPayload{
				HookEventName: hookEventSessionStart,
				SessionID:     testSessionID,
				Cwd:           h.root,
			}, t.TempDir()); err != nil {
				t.Fatalf("runInstanceHookStart: %v", err)
			}
			if got := h.mirrorRefs(t); got != refs {
				t.Fatalf("the hook fetched: refs\n%s\nwere\n%s", got, refs)
			}
			h.requireOnlyAHealthyCheck(t, before, "from-hook")
		})
	}
}

func TestSessionStart_NonProvisioningPathsWithNoMirrorWriteNothing(t *testing.T) {
	for _, p := range hookPathSetups {
		t.Run(p.name, func(t *testing.T) {
			h := setupHookMirror(t, false)
			p.setup(t, h.root)
			stubProvision(t, "guidance")

			out, _, err := runStart(t, instanceHookPayload{
				HookEventName: hookEventSessionStart,
				SessionID:     testSessionID,
				Cwd:           h.root,
			}, t.TempDir())
			if err != nil {
				t.Fatalf("runInstanceHookStart: %v", err)
			}
			if out != "" {
				t.Fatalf("stdout = %q, want empty", out)
			}
			if found, _ := filepath.Glob(filepath.Join(h.home, ".niwa", "w-*")); len(found) != 0 {
				t.Fatalf("a workspace with no mirror got %v", found)
			}
		})
	}
}

func TestSessionStart_NoWorkspaceRootWritesNoMirrorLog(t *testing.T) {
	h := setupHookMirror(t, true)
	stubProvision(t, "guidance")
	before := len(h.logLines(t))

	out, _, err := runStart(t, instanceHookPayload{
		HookEventName: hookEventSessionStart,
		SessionID:     testSessionID,
		Cwd:           t.TempDir(),
	}, t.TempDir())
	if err != nil || out != "" {
		t.Fatalf("runInstanceHookStart = %q, %v; want no output and no error", out, err)
	}
	if after := len(h.logLines(t)); after != before {
		t.Fatalf("the mirror log went from %d to %d lines for a cwd outside any workspace", before, after)
	}
}

func TestSessionStart_HeldLockReportsBusyAfterTheHookWait(t *testing.T) {
	h := setupHookMirror(t, true)
	stubProvision(t, "guidance")
	stable := mirror.StablePath(h.home, h.root, "app")
	target, err := os.Readlink(stable)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(stable); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(filepath.Dir(stable), target)); err != nil {
		t.Fatal(err)
	}
	release, err := filelock.TryFileLock(mirror.LockPath(h.home, h.root, "app"), "test holder")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	before := len(h.logLines(t))

	start := time.Now()
	out, _, err := runStart(t, instanceHookPayload{
		HookEventName: hookEventSessionStart,
		SessionID:     testSessionID,
		Cwd:           h.root,
	}, t.TempDir())
	took := time.Since(start)
	if err != nil {
		t.Fatalf("runInstanceHookStart: %v", err)
	}
	if took < 10*time.Second || took >= 20*time.Second {
		t.Fatalf("the hook took %s, want at least 10s and under 20s", took)
	}

	var inj sessionStartInjection
	if err := json.Unmarshal([]byte(out), &inj); err != nil {
		t.Fatalf("stdout %q is not a SessionStart payload: %v", out, err)
	}
	if inj.HookSpecificOutput.HookEventName != hookEventSessionStart {
		t.Fatalf("hookEventName = %q", inj.HookSpecificOutput.HookEventName)
	}
	want := mirror.Result{RepoID: "app", StablePath: stable, Fault: mirror.FaultMissing, Outcome: mirror.OutcomeBusy}.Notice()
	if got := inj.HookSpecificOutput.AdditionalContext; got != want {
		t.Fatalf("context = %q, want the busy notice %q", got, want)
	}
	added := h.logLines(t)[before:]
	if len(added) == 0 {
		t.Fatal("the busy check logged nothing")
	}
	for _, line := range added {
		if line["mirror"] != "app" || line["result"] != "busy" || line["command"] != "from-hook" {
			t.Fatalf("log line %v, want a busy from-hook line for app", line)
		}
	}

	mdir := filepath.Dir(stable)
	if _, err := os.Lstat(stable); !os.IsNotExist(err) {
		t.Fatalf("a busy check made the stable path (%v)", err)
	}
	for _, dir := range []string{".store", ".tmp"} {
		if entries, _ := os.ReadDir(filepath.Join(mdir, dir)); len(entries) != 0 {
			t.Fatalf("a busy check left %d entries in %s", len(entries), dir)
		}
	}
	if links, _ := filepath.Glob(filepath.Join(mdir, ".link-*")); len(links) != 0 {
		t.Fatalf("a busy check left %v", links)
	}
}

// TestSessionStart_ProvisioningCarriesTheMirrorNotice: the provisioning path
// asks for the hook's mirror name and wait, and the notices of what the
// provision found go into the context beside the instance's cd line.
func TestSessionStart_ProvisioningCarriesTheMirrorNotice(t *testing.T) {
	root := setupHookWorkspace(t, true)
	jobsDir := t.TempDir()
	writeJobState(t, jobsDir, testSessionID[:8], testSessionID, "bg")
	res := mirror.Result{RepoID: "app", StablePath: "/h/.niwa/w-0/mirrors/app", Fault: mirror.FaultMissing, Outcome: mirror.OutcomeRestored}

	var got provisionMirror
	prev := provisionInstanceFunc
	provisionInstanceFunc = func(ctx context.Context, workspaceRoot, _, namePrefix, sep string, _ int) (provisionResult, error) {
		got, _ = ctx.Value(provisionMirrorKey{}).(provisionMirror)
		dir := filepath.Join(workspaceRoot, "test-ws"+sep+namePrefix)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return provisionResult{}, err
		}
		return provisionResult{Name: filepath.Base(dir), Path: dir, Mirrors: []mirror.Result{res}}, nil
	}
	t.Cleanup(func() { provisionInstanceFunc = prev })

	out, _, err := runStart(t, instanceHookPayload{
		HookEventName: hookEventSessionStart,
		SessionID:     testSessionID,
		Cwd:           root,
	}, jobsDir)
	if err != nil {
		t.Fatalf("runInstanceHookStart: %v", err)
	}
	if got.command != mirrorCommandHook || got.lockWait != hookMirrorLockWait {
		t.Fatalf("provision asked for %+v, want from-hook with the hook's wait", got)
	}
	var inj sessionStartInjection
	if err := json.Unmarshal([]byte(out), &inj); err != nil {
		t.Fatalf("stdout %q: %v", out, err)
	}
	ctxText := inj.HookSpecificOutput.AdditionalContext
	if strings.Count(ctxText, res.Notice()) != 1 {
		t.Fatalf("context carries the notice %d times, want once:\n%s", strings.Count(ctxText, res.Notice()), ctxText)
	}
	if !strings.Contains(ctxText, "cd ") {
		t.Fatalf("context lost the instance's cd line:\n%s", ctxText)
	}
}

// TestSessionStart_HookURLAgreesWithApplys: the workspace config names no URL
// for app, so apply clones it from the URL discovery gives and records that
// URL in the instance's state, and the mirror is built from it. The hook,
// with no repo list, takes the URL from that state: the same remote, so the
// mirror is healthy and never url-changed.
func TestSessionStart_HookURLAgreesWithApplys(t *testing.T) {
	for _, p := range hookPathSetups {
		t.Run(p.name, func(t *testing.T) {
			h := setupHookMirror(t, true)
			p.setup(t, h.root)
			stubProvision(t, "guidance")
			stable := mirror.StablePath(h.home, h.root, "app")
			target, err := os.Readlink(stable)
			if err != nil {
				t.Fatal(err)
			}
			before := len(h.logLines(t))

			out, _, err := runStart(t, instanceHookPayload{
				HookEventName: hookEventSessionStart,
				SessionID:     testSessionID,
				Cwd:           h.root,
			}, t.TempDir())
			if err != nil || out != "" {
				t.Fatalf("runInstanceHookStart = %q, %v; want no output and no error", out, err)
			}
			added := h.logLines(t)[before:]
			if len(added) != 1 || added[0]["event"] != "check" || added[0]["result"] != "healthy" || added[0]["fault"] != "" {
				t.Fatalf("log lines added = %v, want one healthy check with no fault", added)
			}
			if after, err := os.Readlink(stable); err != nil || after != target {
				t.Fatalf("the link moved from %q to %q (%v)", target, after, err)
			}
		})
	}
}
