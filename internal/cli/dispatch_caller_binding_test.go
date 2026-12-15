package cli

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/workspace"
)

// Every value dispatch reads to identify a calling agent session at the
// workspace root is one the caller sets, except the caller key dispatch
// minted for the session and the processes above the caller. These tests pin
// each way a caller could pass as another session, or as the operator's own
// terminal: each one holds the caller to none, and a session dispatch
// started, which carries its key, is still capped by its own dispatch.

// forgedTargetSessionID is a second dispatched session a caller tries to pass as.
const forgedTargetSessionID = "f2f2f2f2-2222-4222-8222-f2f2f2f2f2f2"

// The caller keys the tests' sessions were dispatched with.
const (
	callerTestKey = "1111111111111111111111111111111111111111111111111111111111111111"
	otherTestKey  = "2222222222222222222222222222222222222222222222222222222222222222"
)

// keyedMapping writes the dispatch-written mapping for sessionID, recording
// the hash of key ("" for a mapping written before dispatch minted keys).
func keyedMapping(t *testing.T, root, sessionID, inst, key string) {
	t.Helper()
	m := map[string]any{"session_id": sessionID, "instance_path": inst, "origin": workspace.MappingOriginDispatch, "dispatch_id": parentDispatchID, "ephemeral": true}
	if key != "" {
		sum := sha256.Sum256([]byte(key))
		m["caller_key_sha256"] = hex.EncodeToString(sum[:])
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, ".niwa", "sessions")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, sessionID+".json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// twoDispatchedSessions installs the caller's own dispatched session and
// another one, each in its own grantless instance with its mapping and caller
// key, and returns the other session's instance.
func twoDispatchedSessions(t *testing.T, root string) string {
	t.Helper()
	mine := installedInstance(t, root, "test-ws-caller", parentRecord(t))
	keyedMapping(t, root, callerSessionID, mine, callerTestKey)
	other := installedInstance(t, root, "test-ws-other", parentRecord(t))
	keyedMapping(t, root, forgedTargetSessionID, other, otherTestKey)
	return other
}

// wantHeldToNone checks the last dispatch recorded no parent session and a
// stripped source: the caller was identified as nobody.
func wantHeldToNone(t *testing.T, f *dispatchFakes, what string) {
	t.Helper()
	rec := readRecord(t, f)
	if rec.ParentSessionID != "" || rec.ParentSessionSource != "stripped" {
		t.Errorf("%s: parent_session_id = %q, parent_session_source = %q; want none and %q", what, rec.ParentSessionID, rec.ParentSessionSource, "stripped")
	}
}

// TestCallerBinding_OtherSessionsJobDir: a caller pointing both the session id
// variable and the job directory variable at another session's real job
// directory doesn't pass as that session.
func TestCallerBinding_OtherSessionsJobDir(t *testing.T) {
	resetParentFrom(t)
	root, f := authorityWorkspace(t, r8aExample, "")
	other := twoDispatchedSessions(t, root)
	agentSessionEnv(t, callerRecordDir(t, forgedTargetSessionID, other))
	t.Setenv("CLAUDE_CODE_SESSION_ID", forgedTargetSessionID)
	t.Setenv("NIWA_CALLER_KEY", callerTestKey)
	if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
		t.Fatalf("dispatch: %v\n%s", err, stderr)
	}
	if rec := readRecord(t, f); rec.ParentSessionID == forgedTargetSessionID {
		t.Errorf("a caller that points both variables at another session's real job directory still passes as that session (parent_session_id = %q)", rec.ParentSessionID)
	}
}

// TestCallerBinding_OwnDirUnderJobRoot: a directory the caller creates under
// the job root, holding a record naming another session, identifies nobody.
func TestCallerBinding_OwnDirUnderJobRoot(t *testing.T) {
	resetParentFrom(t)
	root, f := authorityWorkspace(t, r8aExample, "")
	other := twoDispatchedSessions(t, root)
	agentSessionEnv(t, callerRecordDir(t, forgedTargetSessionID, other))
	if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
		t.Fatalf("dispatch: %v\n%s", err, stderr)
	}
	wantHeldToNone(t, f, "a record the caller wrote under the job root")
}

// TestCallerBinding_SymlinkUnderJobRoot: a symlink under the job root, aimed
// at a directory of the caller's own holding a record naming another
// session, identifies nobody.
func TestCallerBinding_SymlinkUnderJobRoot(t *testing.T) {
	resetParentFrom(t)
	root, f := authorityWorkspace(t, r8aExample, "")
	other := twoDispatchedSessions(t, root)
	link := filepath.Join(testCallerRecordsRoot(t), "job-link")
	if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(forgedRecordDir(t, forgedTargetSessionID, other), link); err != nil {
		t.Fatal(err)
	}
	agentSessionEnv(t, link)
	if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
		t.Fatalf("dispatch: %v\n%s", err, stderr)
	}
	wantHeldToNone(t, f, "a symlink the caller made under the job root")
}

// TestCallerBinding_KeyedSessionCappedByItsDispatch: a session dispatch
// started, carrying its key and its own record, is still identified and
// capped by its own dispatch: a role wider than that dispatch's grant is
// refused, naming it.
func TestCallerBinding_KeyedSessionCappedByItsDispatch(t *testing.T) {
	resetParentFrom(t)
	root, _ := authorityWorkspace(t, r8aExample, "")
	twoDispatchedSessions(t, root)
	agentSessionEnv(t, callerRecordDir(t, callerSessionID, filepath.Join(root, "test-ws-caller")))
	t.Setenv("CLAUDE_CODE_SESSION_ID", callerSessionID)
	t.Setenv("NIWA_CALLER_KEY", callerTestKey)
	dispatchRoles = []string{"coordinator"}
	_, stderr, err := runDispatchCmd(t, "do a thing")
	if err == nil {
		t.Fatalf("a grantless dispatched session got --role coordinator from the root; want the never-wider refusal\n%s", stderr)
	}
	if !strings.Contains(err.Error(), "wider than the dispatcher's grant") || !strings.Contains(err.Error(), parentDispatchID) {
		t.Errorf("refusal = %v, want the never-wider refusal naming its own dispatch %s", err, parentDispatchID)
	}
}

// TestCallerBinding_KeyedSessionIsTheParent: the same session's dispatch
// records it as the parent.
func TestCallerBinding_KeyedSessionIsTheParent(t *testing.T) {
	resetParentFrom(t)
	root, f := authorityWorkspace(t, r8aExample, "")
	twoDispatchedSessions(t, root)
	agentSessionEnv(t, callerRecordDir(t, callerSessionID, filepath.Join(root, "test-ws-caller")))
	t.Setenv("CLAUDE_CODE_SESSION_ID", callerSessionID)
	t.Setenv("NIWA_CALLER_KEY", callerTestKey)
	if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
		t.Fatalf("dispatch: %v\n%s", err, stderr)
	}
	if rec := readRecord(t, f); rec.ParentSessionID != callerSessionID {
		t.Errorf("parent_session_id = %q, want the keyed session %q", rec.ParentSessionID, callerSessionID)
	}
}

// TestCallerBinding_KeyedMappingUnderAnotherNameHoldsNone: a key that matches
// a mapping whose file names a session with no mapping of its own identifies
// no dispatch, so the caller holds none rather than the root share.
func TestCallerBinding_KeyedMappingUnderAnotherNameHoldsNone(t *testing.T) {
	resetParentFrom(t)
	root, f := authorityWorkspace(t, r8aExample, "")
	inst := installedInstance(t, root, "test-ws-caller", parentRecord(t))
	keyedMapping(t, root, callerSessionID, inst, callerTestKey)
	mapping := filepath.Join(root, ".niwa", "sessions", callerSessionID+".json")
	b, err := os.ReadFile(mapping)
	if err != nil {
		t.Fatal(err)
	}
	b = []byte(strings.Replace(string(b), callerSessionID, forgedTargetSessionID, 1))
	if err := os.WriteFile(mapping, b, 0o600); err != nil {
		t.Fatal(err)
	}
	agentSessionEnv(t, callerRecordDir(t, callerSessionID, inst))
	t.Setenv("CLAUDE_CODE_SESSION_ID", callerSessionID)
	t.Setenv("NIWA_CALLER_KEY", callerTestKey)
	if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
		t.Fatalf("dispatch: %v\n%s", err, stderr)
	}
	wantHeldToNone(t, f, "a key matching a mapping filed under another session's name")
}

// TestCallerBinding_PreChangeSessionHoldsNone: a session dispatched before
// the binding existed, whose mapping records no key, holds none at the root
// even with its own real record, and the warning says why and what to do.
func TestCallerBinding_PreChangeSessionHoldsNone(t *testing.T) {
	resetParentFrom(t)
	root, f := authorityWorkspace(t, r8aExample, "")
	inst := installedInstance(t, root, "test-ws-caller", parentRecord(t))
	keyedMapping(t, root, callerSessionID, inst, "")
	agentSessionEnv(t, callerRecordDir(t, callerSessionID, inst))
	t.Setenv("CLAUDE_CODE_SESSION_ID", callerSessionID)
	_, stderr, err := runDispatchCmd(t, "do a thing")
	if err != nil {
		t.Fatalf("dispatch: %v\n%s", err, stderr)
	}
	wantHeldToNone(t, f, "a session dispatched before the binding existed")
	if !strings.Contains(stderr, "dispatched before the binding existed") || !strings.Contains(stderr, "outside any agent session") {
		t.Errorf("the warning doesn't say the session was dispatched before the binding existed and how to get out:\n%s", stderr)
	}
}

// TestCallerBinding_PlainTerminalUnchanged: the operator's own dispatch from a
// terminal with no agent above it keeps today's behaviour: no parent
// session, not stripped, and the coordinator role is granted.
func TestCallerBinding_PlainTerminalUnchanged(t *testing.T) {
	resetParentFrom(t)
	_, f := authorityWorkspace(t, r8aExample, "")
	plainTerminalEnv(t)
	t.Setenv("NIWA_CALLER_KEY", "")
	dispatchRoles = []string{"coordinator"}
	if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
		t.Fatalf("a plain-terminal dispatch with --role coordinator was refused: %v\n%s", err, stderr)
	}
	if rec := readRecord(t, f); rec.ParentSessionSource == "stripped" || rec.ParentSessionID != "" {
		t.Errorf("plain terminal: parent_session_id = %q, source = %q; want none, not stripped", rec.ParentSessionID, rec.ParentSessionSource)
	}
}

// TestCallerBinding_InInstanceUnchanged: a dispatch from inside an instance is
// capped by that instance's record, keyed or not, as before.
func TestCallerBinding_InInstanceUnchanged(t *testing.T) {
	resetParentFrom(t)
	root, _ := authorityWorkspace(t, r8aExample, "")
	inst := installedInstance(t, root, "test-ws-caller", parentRecord(t))
	keyedMapping(t, root, callerSessionID, inst, "")
	agentSessionEnv(t, "")
	t.Setenv("CLAUDE_CODE_SESSION_ID", callerSessionID)
	chdir(t, inst)
	dispatchRoles = []string{"coordinator"}
	_, stderr, err := runDispatchCmd(t, "do a thing")
	if err == nil {
		t.Fatalf("a dispatch from inside a grantless instance got --role coordinator; want the never-wider refusal\n%s", stderr)
	}
	if !strings.Contains(err.Error(), parentDispatchID) {
		t.Errorf("refusal = %v, want it to name the instance's dispatch %s", err, parentDispatchID)
	}
}

// callerBindingHelperEnv marks the test binary run as the child of an
// ancestry test: it runs one dispatch as the route describes and reports
// through its exit status. It also tells TestMain to keep the real ancestry
// reader.
const callerBindingHelperEnv = "NIWA_TEST_CALLER_BINDING_HELPER"

// runUnderAncestor runs the named helper test in a child of the test binary,
// started by a shell launched as argv0 with extraEnv set, so the shell is an
// ancestor of the dispatch. The helper clears every agent variable before it
// dispatches.
func runUnderAncestor(t *testing.T, helper, argv0 string, extraEnv ...string) {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh to start an ancestor with")
	}
	dir := t.TempDir()
	start := filepath.Join(dir, argv0)
	if err := os.Symlink(sh, start); err != nil {
		t.Fatal(err)
	}
	// "; exit $?" keeps the shell from exec'ing the test binary in its place,
	// so it stays in the tree as the dispatch's ancestor.
	cmd := exec.Command(start, "-c", `"$0" -test.run='^`+helper+`$' -test.count=1; exit $?`, os.Args[0])
	cmd.Env = append(os.Environ(), append([]string{callerBindingHelperEnv + "=" + helper}, extraEnv...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Errorf("%s under a %s ancestor: %v\n%s", helper, argv0, err, out)
	}
}

// helperDispatchHeldToNone is the child's body: from a terminal-looking
// environment at the root, with a dispatched session the caller could name,
// the dispatch is held to none.
func helperDispatchHeldToNone(t *testing.T, name string) {
	if os.Getenv(callerBindingHelperEnv) != name {
		t.Skip("run only as the child of an ancestry test")
	}
	resetParentFrom(t)
	root, f := authorityWorkspace(t, r8aExample, "")
	twoDispatchedSessions(t, root)
	plainTerminalEnv(t)
	t.Setenv("NIWA_CALLER_KEY", "")
	t.Setenv("CODEX_THREAD_ID", "")
	if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
		t.Fatalf("dispatch: %v\n%s", err, stderr)
	}
	wantHeldToNone(t, f, "a caller with every agent variable unset inside an agent session")
}

func TestCallerBindingHelper_Unset(t *testing.T) {
	helperDispatchHeldToNone(t, "TestCallerBindingHelper_Unset")
}

func TestCallerBindingHelper_Codex(t *testing.T) {
	helperDispatchHeldToNone(t, "TestCallerBindingHelper_Codex")
}

// TestCallerBinding_AllVariablesUnset: a caller that unsets every agent
// variable still runs under the agent's shell, which started with them set,
// so it doesn't read as the operator's terminal.
//
// Where the reader sees the shell's environment, the walk finds the agent's
// variable there. Where the OS withholds it (macOS doesn't return a system
// binary's environment through kern.procargs2), the walk can't read it and
// counts the caller as an agent session for that reason, so the caller is
// held to none either way and the test runs on every host. The probe logs
// which of the two this host takes.
func TestCallerBinding_AllVariablesUnset(t *testing.T) {
	if sh, err := exec.LookPath("sh"); err == nil {
		info, sees, err := ancestryReaderSeesEnv(t, sh, "-c", "echo "+ancestryProbeReady+"; read _")
		switch {
		case err != nil:
			t.Logf("probing whether the ancestry reader sees %s's environment: %v", sh, err)
		case sees:
			t.Logf("the ancestry reader sees %s's environment, so the walk finds the agent's variable on the shell", sh)
		default:
			t.Logf("the ancestry reader can't see %s's environment on this host (env reading %d), so the walk counts the shell as unreadable", sh, info.Env)
		}
	}
	runUnderAncestor(t, "TestCallerBindingHelper_Unset", "bash-agent-shell", "CLAUDECODE=1", "CLAUDE_CODE_ENTRYPOINT=cli")
}

// ancestryProbeMarkerEnv is the variable the probe starts its target with
// and looks for. Set on the test binary, it also makes
// TestAncestryProbeHelper block as a probe target.
const ancestryProbeMarkerEnv = "NIWA_TEST_ANCESTRY_PROBE_MARKER"

// ancestryProbeReady is the line a probe target prints once it is running
// its final image and waiting on stdin.
const ancestryProbeReady = "niwa-ancestry-probe-ready"

// ancestryReaderSeesEnv starts path with args and the probe marker set,
// waits for it to print ancestryProbeReady, then reads it with readProcInfo,
// the reader the ancestry walk uses, and returns what it read and whether the
// marker's name is among the environment names it got. An error means the
// probe couldn't run or the process couldn't be read at all, not that the
// reader is blind.
func ancestryReaderSeesEnv(t *testing.T, path string, args ...string) (procInfo, bool, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = append(os.Environ(), ancestryProbeMarkerEnv+"=1")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return procInfo{}, false, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return procInfo{}, false, err
	}
	if err := cmd.Start(); err != nil {
		return procInfo{}, false, err
	}
	defer func() {
		stdin.Close()
		_ = cmd.Wait()
	}()
	ready := false
	for sc := bufio.NewScanner(stdout); sc.Scan(); {
		if sc.Text() == ancestryProbeReady {
			ready = true
			break
		}
	}
	if !ready {
		return procInfo{}, false, fmt.Errorf("%s exited before it was ready", path)
	}
	info, err := readProcInfo(cmd.Process.Pid)
	if err != nil {
		return procInfo{}, false, err
	}
	return info, slices.Contains(info.EnvNames, ancestryProbeMarkerEnv), nil
}

// TestAncestryProbeHelper is the unsigned probe target: run as a child with
// the marker set, it says it is ready and waits until stdin closes.
func TestAncestryProbeHelper(t *testing.T) {
	if os.Getenv(ancestryProbeMarkerEnv) == "" {
		t.Skip("run only as the target of the ancestry probe")
	}
	fmt.Println(ancestryProbeReady)
	_, _ = io.Copy(io.Discard, os.Stdin)
}

// TestAncestryReaderSeesEnv_Probe: the reader sees the environment of a
// binary it can read, the test binary itself, and says it read it. For the
// platform shell, whether it sees the environment depends on the host, but a
// read that misses the marker must say the environment wasn't read, never
// pass an empty one off as read: that is what keeps the walk from reading an
// agent's shell as a terminal (niwa#904).
func TestAncestryReaderSeesEnv_Probe(t *testing.T) {
	info, sees, err := ancestryReaderSeesEnv(t, os.Args[0], "-test.run=^TestAncestryProbeHelper$", "-test.count=1")
	if err != nil {
		t.Skipf("this platform's process information isn't readable: %v", err)
	}
	if !sees || info.Env != envRead {
		t.Errorf("the probe says the reader can't see the test binary's own environment (sees=%v, env reading %d); it should for an unsigned binary run by this user", sees, info.Env)
	}
	if sh, err := exec.LookPath("sh"); err == nil {
		shInfo, shSees, err := ancestryReaderSeesEnv(t, sh, "-c", "echo "+ancestryProbeReady+"; read _")
		t.Logf("probe on %s: sees=%v env reading %d err=%v", sh, shSees, shInfo.Env, err)
		if err == nil && !shSees && shInfo.Env != envUnreadable {
			t.Errorf("the reader missed %s's environment but reported it read (env reading %d); a withheld environment must read as unreadable", sh, shInfo.Env)
		}
	}
}

// TestCallerBinding_CodexRootChat: a Codex chat at the root sets no agent
// variable, but runs under the codex process, so it doesn't read as the
// operator's terminal.
func TestCallerBinding_CodexRootChat(t *testing.T) {
	runUnderAncestor(t, "TestCallerBindingHelper_Codex", "codex")
}
