package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// ---- The removal gate ----
//
// These tests run real commands under /bin/sh in a scratch workspace. Every
// command is a neutral shell one-liner, and the environment they record holds
// only fake values the test sets. Nothing here reads or removes anything
// outside t.TempDir().

// appendBeforeRemoveConfig adds a [session.before_remove] table to the
// workspace config under root. body is the table's lines.
func appendBeforeRemoveConfig(t *testing.T, root, body string) {
	t.Helper()
	f, err := os.OpenFile(sessionlist.WorkspaceConfigPath(root), os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := fmt.Fprintf(f, "\n[session.before_remove]\n%s\n", body); err != nil {
		t.Fatal(err)
	}
}

// setBeforeRemoveCommand replaces the workspace config's [session.before_remove]
// table with one holding command, by rewriting the file from its base.
func setBeforeRemoveCommand(t *testing.T, root, base, command string) {
	t.Helper()
	if err := os.WriteFile(sessionlist.WorkspaceConfigPath(root), []byte(base), 0o644); err != nil {
		t.Fatal(err)
	}
	appendBeforeRemoveConfig(t, root, fmt.Sprintf("command = %q", command))
}

// reapableInstance makes one mapped ephemeral instance whose session's job
// entry is gone, so the reap targets it, and returns its path.
func reapableInstance(t *testing.T, root, name, sessionID string) string {
	t.Helper()
	inst := makeReapInstance(t, root, name)
	mapEphemeral(t, root, sessionID, inst, true)
	return inst
}

// keptLines returns the gate's spare lines in out.
func keptLines(out string) []string {
	var lines []string
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "niwa: kept ") {
			lines = append(lines, l)
		}
	}
	return lines
}

// TestRemovalGate_RefusalSparesAndExitZeroRemoves: a command that prints a
// reason and exits 1 keeps a reapable instance and its mapping, says why on
// the reap's stderr, and leaves the on-reap failure count alone across
// repeated reaps; once the command exits 0, the next reap removes it.
func TestRemovalGate_RefusalSparesAndExitZeroRemoves(t *testing.T) {
	root := setupHookWorkspace(t, true)
	base, err := os.ReadFile(sessionlist.WorkspaceConfigPath(root))
	if err != nil {
		t.Fatal(err)
	}
	jobsDir := emptyJobsRoot(t)
	inst := reapableInstance(t, root, "test-ws-kept", reapDeadSessionID)
	stubDestroyRemoving(t)
	out := captureReapStderr(t)

	setBeforeRemoveCommand(t, string(root), string(base), "echo 'some detail'; echo 'kept by test'; exit 1")
	for i := 0; i < 3; i++ {
		n, err := reapWorkspace(root, jobsDir, time.Now())
		if err != nil {
			t.Fatalf("reap %d: %v", i, err)
		}
		if n != 0 {
			t.Fatalf("reap %d reclaimed %d instance(s); the gate kept it", i, n)
		}
	}
	if _, err := os.Stat(inst); err != nil {
		t.Fatalf("instance gone after a refusing gate: %v", err)
	}
	m, err := workspace.ReadSessionMapping(root, reapDeadSessionID)
	if err != nil {
		t.Fatalf("mapping gone after a refusing gate: %v", err)
	}
	if m.OnReapFailures != 0 {
		t.Errorf("on-reap failure count = %d after spares, want 0", m.OnReapFailures)
	}
	kept := keptLines(out.String())
	if len(kept) != 3 {
		t.Fatalf("spare lines = %q, want one per reap", kept)
	}
	want := `niwa: kept test-ws-kept: held: reason from before_remove: "kept by test"`
	if kept[0] != want {
		t.Errorf("spare line = %q, want %q", kept[0], want)
	}
	if strings.Contains(out.String(), "some detail") {
		t.Errorf("the command's own output reached niwa's stream: %q", out.String())
	}

	setBeforeRemoveCommand(t, root, string(base), "exit 0")
	n, err := reapWorkspace(root, jobsDir, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("reap with an allowing gate reclaimed %d, want 1", n)
	}
	if _, err := os.Stat(inst); !os.IsNotExist(err) {
		t.Errorf("instance still on disk after an allowing gate: %v", err)
	}
	if _, err := workspace.ReadSessionMapping(root, reapDeadSessionID); err == nil {
		t.Error("mapping still present after the instance was removed")
	}
}

// TestRemovalGate_NothingDeclaredStartsNoProcess: with no
// [session.before_remove], the reap removes the instance as it does today and
// the gate starts no shell at all.
func TestRemovalGate_NothingDeclaredStartsNoProcess(t *testing.T) {
	root := setupHookWorkspace(t, true)
	inst := reapableInstance(t, root, "test-ws-plain", reapDeadSessionID)
	destroyed := stubDestroyAll(t)
	out := captureReapStderr(t)

	log := filepath.Join(t.TempDir(), "shell.log")
	stub := filepath.Join(t.TempDir(), "sh")
	if err := os.WriteFile(stub, []byte("#!/bin/sh\necho run >> '"+log+"'\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	prev := removalpass.OnReapShell
	removalpass.OnReapShell = stub
	t.Cleanup(func() { removalpass.OnReapShell = prev })

	n, err := reapWorkspace(root, emptyJobsRoot(t), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 || len(*destroyed) != 1 || (*destroyed)[0] != inst {
		t.Fatalf("reaped %d, destroyed %v; want the instance removed as today", n, *destroyed)
	}
	if _, err := os.Stat(log); !os.IsNotExist(err) {
		t.Error("a shell started with nothing declared")
	}
	if kept := keptLines(out.String()); len(kept) != 0 {
		t.Errorf("spare lines with nothing declared: %q", kept)
	}
}

// TestRemovalGate_FixedEnvironment: the command sees exactly PATH, HOME,
// NIWA_REMOVE_PATH, NIWA_REMOVE_STEP, NIWA_SESSION_IDS, NIWA_VERSION,
// NIWA_REMOVE_SESSIONS_ENDED and the declared names
// that are set, runs from the workspace root, and reads end of file on stdin.
func TestRemovalGate_FixedEnvironment(t *testing.T) {
	root := setupHookWorkspace(t, true)
	dir := t.TempDir()
	envOut := filepath.Join(dir, "env.txt")
	cwdOut := filepath.Join(dir, "cwd.txt")
	stdinOut := filepath.Join(dir, "stdin.txt")
	appendBeforeRemoveConfig(t, root, fmt.Sprintf(`command = "env > '%s'; pwd -P > '%s'; cat > '%s'; exit 1"
env = ["LISTED_MARK", "UNSET_LISTED_MARK"]`, envOut, cwdOut, stdinOut))
	t.Setenv("LISTED_MARK", "listed-fake")
	t.Setenv("UNSET_LISTED_MARK", "")
	os.Unsetenv("UNSET_LISTED_MARK")
	t.Setenv("UNRELATED_MARK", "unrelated-fake")
	t.Setenv("NIWA_VERSION", "9.9.9") // niwa's own version replaces it

	inst := reapableInstance(t, root, "test-ws-env", reapDeadSessionID)
	mapEphemeral(t, root, reapLiveSessionID, inst, true) // a second mapping to the same instance
	stubDestroyAll(t)
	captureReapStderr(t)

	if _, err := reapWorkspace(root, emptyJobsRoot(t), time.Now()); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(envOut)
	if err != nil {
		t.Fatalf("the command did not run: %v", err)
	}
	got := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		k, v, _ := strings.Cut(line, "=")
		got[k] = v
	}
	// The shell itself may add PWD, SHLVL and _; anything else is a leak.
	for _, shellOwn := range []string{"PWD", "SHLVL", "_", "OLDPWD"} {
		delete(got, shellOwn)
	}
	ids := strings.Fields(got["NIWA_SESSION_IDS"])
	if len(ids) != 2 {
		t.Errorf("NIWA_SESSION_IDS = %q, want both mapped ids", got["NIWA_SESSION_IDS"])
	}
	delete(got, "NIWA_SESSION_IDS")
	want := map[string]string{
		"PATH":             removalpass.ConfiguredCommandPATH(root),
		"HOME":             os.Getenv("HOME"),
		"NIWA_REMOVE_PATH": inst,
		"NIWA_REMOVE_STEP": "reap",
		"NIWA_VERSION":     enginebase.Version(),
		"LISTED_MARK":      "listed-fake",
		// Both mapped sessions read gone, so the reap says they ended.
		"NIWA_REMOVE_SESSIONS_ENDED": "1",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
		delete(got, k)
	}
	if len(got) != 0 {
		t.Errorf("unexpected variables reached the command: %v", got)
	}

	cwd, _ := os.ReadFile(cwdOut)
	wantRoot, _ := filepath.EvalSymlinks(root)
	if strings.TrimSpace(string(cwd)) != wantRoot {
		t.Errorf("working directory = %q, want %q", strings.TrimSpace(string(cwd)), wantRoot)
	}
	if in, _ := os.ReadFile(stdinOut); len(in) != 0 {
		t.Errorf("stdin carried %q, want end of file", in)
	}
}

// TestRemovalGate_ReasonIsBoundedAndSanitized: only the last non-empty output
// line is quoted, cut to 200 bytes, with control characters and bidi
// overrides replaced.
func TestRemovalGate_ReasonIsBoundedAndSanitized(t *testing.T) {
	root := setupHookWorkspace(t, true)
	reapableInstance(t, root, "test-ws-long", reapDeadSessionID)
	stubDestroyAll(t)
	out := captureReapStderr(t)
	appendBeforeRemoveConfig(t, root, `command = "printf 'first\\n'; printf 'a\\033[31mred\\342\\200\\256x%0300d\\n' 0; exit 3"`)

	if _, err := reapWorkspace(root, emptyJobsRoot(t), time.Now()); err != nil {
		t.Fatal(err)
	}
	kept := keptLines(out.String())
	if len(kept) != 1 {
		t.Fatalf("spare lines = %q, want one", kept)
	}
	reason := strings.TrimPrefix(kept[0], "niwa: kept test-ws-long: held: reason from before_remove: ")
	if reason == kept[0] {
		t.Fatalf("spare line has no quoted reason: %q", kept[0])
	}
	if strings.Contains(kept[0], "first") {
		t.Errorf("an earlier output line was quoted: %q", kept[0])
	}
	if strings.ContainsRune(kept[0], '\x1b') || strings.ContainsRune(kept[0], '‮') {
		t.Errorf("a control character or bidi override reached the line: %q", kept[0])
	}
	unquoted := strings.Trim(reason, `"`)
	if len(unquoted) > removalpass.MaxRemovalGateReasonBytes {
		t.Errorf("reason is %d bytes, want at most %d", len(unquoted), removalpass.MaxRemovalGateReasonBytes)
	}
	if !strings.HasSuffix(unquoted, "...") {
		t.Errorf("a cut reason should end with ...: %q", unquoted)
	}
}

// TestRemovalGate_TimeoutAndStartFailureSpare: a command past its timeout,
// and a shell that can't start, both keep the instance and say which.
func TestRemovalGate_TimeoutAndStartFailureSpare(t *testing.T) {
	t.Run("timeout", func(t *testing.T) {
		root := setupHookWorkspace(t, true)
		inst := reapableInstance(t, root, "test-ws-slow", reapDeadSessionID)
		destroyed := stubDestroyAll(t)
		out := captureReapStderr(t)
		appendBeforeRemoveConfig(t, root, "command = \"sleep 5\"\ntimeout = \"1s\"")

		start := time.Now()
		if _, err := reapWorkspace(root, emptyJobsRoot(t), time.Now()); err != nil {
			t.Fatal(err)
		}
		if elapsed := time.Since(start); elapsed > 4*time.Second {
			t.Errorf("the reap took %s; the run should be cut at its 1s timeout", elapsed)
		}
		if len(*destroyed) != 0 {
			t.Errorf("destroyed %v after a timeout, want %s kept", *destroyed, inst)
		}
		if kept := keptLines(out.String()); len(kept) != 1 || !strings.Contains(kept[0], "timed out after 1s") {
			t.Errorf("spare lines = %q, want one naming the timeout", kept)
		}
	})
	t.Run("start failure", func(t *testing.T) {
		root := setupHookWorkspace(t, true)
		reapableInstance(t, root, "test-ws-nostart", reapDeadSessionID)
		destroyed := stubDestroyAll(t)
		out := captureReapStderr(t)
		appendBeforeRemoveConfig(t, root, `command = "exit 0"`)
		prev := removalpass.OnReapShell
		removalpass.OnReapShell = filepath.Join(t.TempDir(), "no-such-shell")
		t.Cleanup(func() { removalpass.OnReapShell = prev })

		if _, err := reapWorkspace(root, emptyJobsRoot(t), time.Now()); err != nil {
			t.Fatal(err)
		}
		if len(*destroyed) != 0 {
			t.Errorf("destroyed %v when the command could not start", *destroyed)
		}
		if kept := keptLines(out.String()); len(kept) != 1 || !strings.Contains(kept[0], "could not start") {
			t.Errorf("spare lines = %q, want one naming the start failure", kept)
		}
	})
}

// TestRemovalGate_CheckReturnsTheReasonWithoutPrinting: check gives a caller
// the verdict and the reason and prints nothing, so destroy can list reasons
// its own way; ask prints the same reason after the instance name.
func TestRemovalGate_CheckReturnsTheReasonWithoutPrinting(t *testing.T) {
	root := setupHookWorkspace(t, true)
	appendBeforeRemoveConfig(t, root, `command = "echo 'run in progress'; exit 1"`)
	inst := filepath.Join(root, "test-ws-check")

	var out strings.Builder
	gate := removalpass.NewRemovalGate(root, removalpass.RemoveStepDestroy, &out)
	allowed, reason := gate.Check(inst, nil)
	if allowed {
		t.Fatal("check allowed a path the command refused")
	}
	if reason != `reason from before_remove: "run in progress"` {
		t.Errorf("reason = %q", reason)
	}
	if out.Len() != 0 {
		t.Errorf("check printed %q; it must print nothing", out.String())
	}
	if gate.Ask(inst, nil) {
		t.Fatal("ask allowed a path the command refused")
	}
	if want := "niwa: kept test-ws-check: " + reason + "\n"; out.String() != want {
		t.Errorf("ask printed %q, want %q", out.String(), want)
	}
}

// TestRemovalGate_SpentBudgetKeepsWithoutRunning: once a pass's budget is
// spent, the next path is kept without starting the command, and the reason
// says the time ran out.
func TestRemovalGate_SpentBudgetKeepsWithoutRunning(t *testing.T) {
	root := setupHookWorkspace(t, true)
	log := filepath.Join(t.TempDir(), "runs.log")
	appendBeforeRemoveConfig(t, root, fmt.Sprintf(`command = "echo run >> '%s'; sleep 1; exit 0"`, log))

	gate := removalpass.NewRemovalGate(root, removalpass.RemoveStepReap, &strings.Builder{})
	gate.Budget = 500 * time.Millisecond
	if allowed, _ := gate.Check(filepath.Join(root, "first"), nil); allowed {
		t.Fatal("the first run outlived the budget and should have been cut")
	}
	allowed, reason := gate.Check(filepath.Join(root, "second"), nil)
	if allowed || !strings.Contains(reason, "time ran out") {
		t.Errorf("second check = %v, %q; want kept because the time ran out", allowed, reason)
	}
	if runs := onReapRuns(t, log); len(runs) != 1 {
		t.Errorf("the command ran %d times, want 1 (the second path must not start it)", len(runs))
	}
}

// TestRemovalGate_UnreadableConfigKeeps: a workspace configuration that
// exists but doesn't parse keeps every path and says why.
func TestRemovalGate_UnreadableConfigKeeps(t *testing.T) {
	root := setupHookWorkspace(t, true)
	if err := os.WriteFile(sessionlist.WorkspaceConfigPath(root), []byte("[workspace\nname = "), 0o644); err != nil {
		t.Fatal(err)
	}
	gate := removalpass.NewRemovalGate(root, removalpass.RemoveStepReap, &strings.Builder{})
	allowed, reason := gate.Check(filepath.Join(root, "any"), nil)
	if allowed || !strings.Contains(reason, "could not read [session.before_remove]") {
		t.Errorf("check = %v, %q; want kept because the configuration can't be read", allowed, reason)
	}
}

// TestRemovalGate_SilentNonZeroNamesTheStatus: a command that exits non-zero
// with no output still gets a reason.
func TestRemovalGate_SilentNonZeroNamesTheStatus(t *testing.T) {
	root := setupHookWorkspace(t, true)
	reapableInstance(t, root, "test-ws-quiet", reapDeadSessionID)
	stubDestroyAll(t)
	out := captureReapStderr(t)
	appendBeforeRemoveConfig(t, root, `command = "exit 7"`)

	if _, err := reapWorkspace(root, emptyJobsRoot(t), time.Now()); err != nil {
		t.Fatal(err)
	}
	if kept := keptLines(out.String()); len(kept) != 1 || !strings.HasSuffix(kept[0], "before_remove exited with status 7") {
		t.Errorf("spare lines = %q, want one naming status 7", kept)
	}
}

// ---- The backstop and the watch discard ----

// backstopInstance makes one unmapped, dispatch-named instance whose marker is
// past the backstop's TTL, so the backstop targets it, and returns its path.
func backstopInstance(t *testing.T, root, name string) string {
	t.Helper()
	inst := makeReapInstance(t, root, name)
	writeDispatchMarkerAt(t, inst, time.Now().Add(-2*removalpass.DispatchBackstopTTL))
	return inst
}

// gateLogCommand returns a command fragment that appends one line per run --
// "<NIWA_REMOVE_STEP>|<NIWA_SESSION_IDS>" -- to a log file, and the file. The
// steps that use it (the backstop, the staged-review discard, the worktree
// sweep) never tell the gate the sessions ended, so it also forges
// NIWA_REMOVE_SESSIONS_ENDED=1 in niwa's environment and checks the gate saw
// it empty (forgeEnded).
func gateLogCommand(t *testing.T) (command, logPath string) {
	t.Helper()
	logPath = filepath.Join(t.TempDir(), "gate.log")
	return forgeEnded(t) + fmt.Sprintf(`printf '%%s|%%s\n' "$NIWA_REMOVE_STEP" "$NIWA_SESSION_IDS" >> '%s'`, logPath), logPath
}

// stubShellLogging points removalpass.OnReapShell at a script that logs each start and
// exits 1, and returns the log, which exists only if something started.
func stubShellLogging(t *testing.T) string {
	t.Helper()
	log := filepath.Join(t.TempDir(), "shell.log")
	stub := filepath.Join(t.TempDir(), "sh")
	if err := os.WriteFile(stub, []byte("#!/bin/sh\necho run >> '"+log+"'\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	prev := removalpass.OnReapShell
	removalpass.OnReapShell = stub
	t.Cleanup(func() { removalpass.OnReapShell = prev })
	return log
}

// TestRemovalGate_BackstopRefusalKeepsAndExitZeroRemoves: a command that
// prints a reason and exits 1 keeps an unmapped, past-TTL dispatch instance
// the backstop targets, and says why; the command saw step reap-backstop and
// no session ids. Once the command exits 0, the backstop removes it.
func TestRemovalGate_BackstopRefusalKeepsAndExitZeroRemoves(t *testing.T) {
	root := setupHookWorkspace(t, true)
	base, err := os.ReadFile(sessionlist.WorkspaceConfigPath(root))
	if err != nil {
		t.Fatal(err)
	}
	inst := backstopInstance(t, root, dispInstOld)
	stubDestroyRemoving(t)
	out := captureReapStderr(t)
	logCmd, log := gateLogCommand(t)

	setBeforeRemoveCommand(t, root, string(base), logCmd+"; echo 'kept by test'; exit 1")
	n, err := reapBackstop(root, t.TempDir(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("backstop reclaimed %d instance(s); the gate kept it", n)
	}
	if _, err := os.Stat(inst); err != nil {
		t.Fatalf("instance gone after a refusing gate: %v", err)
	}
	want := `niwa: kept ` + dispInstOld + `: held: reason from before_remove: "kept by test"`
	if kept := keptLines(out.String()); len(kept) != 1 || kept[0] != want {
		t.Errorf("spare lines = %q, want [%q]", kept, want)
	}
	if runs := onReapRuns(t, log); len(runs) != 1 || runs[0] != removalpass.RemoveStepReapBackstop+"|" {
		t.Errorf("gate runs = %q, want one with step %s and no session ids", runs, removalpass.RemoveStepReapBackstop)
	}

	setBeforeRemoveCommand(t, root, string(base), logCmd+"; exit 0")
	n, err = reapBackstop(root, t.TempDir(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("backstop with an allowing gate reclaimed %d, want 1", n)
	}
	if _, err := os.Stat(inst); !os.IsNotExist(err) {
		t.Errorf("instance still on disk after an allowing gate: %v", err)
	}
	if runs := onReapRuns(t, log); len(runs) != 2 || runs[1] != removalpass.RemoveStepReapBackstop+"|" {
		t.Errorf("gate runs = %q, want a second with step %s and no session ids", runs, removalpass.RemoveStepReapBackstop)
	}
}

// TestRemovalGate_WatchDiscardRefusalKeepsAndExitZeroDiscards: niwa watch's
// discard of a staged review whose session is gone asks the gate first. A
// refusal keeps the instance and the staged record, prints the spare line and
// runs no on-reap command; the command saw step watch-discard and the review's
// session id. Once the command exits 0 the review is discarded as before and
// on-reap runs.
func TestRemovalGate_WatchDiscardRefusalKeepsAndExitZeroDiscards(t *testing.T) {
	root := setupDispatchWorkspace(t)
	lockTestHome(t) // other tests leave job entries in the shared home
	makeJobsDir(t)
	onReapCmd, onReapLog := onReapLogCommand(t)
	appendOnReapConfig(t, root, fmt.Sprintf("command = %q", onReapCmd))
	base, err := os.ReadFile(sessionlist.WorkspaceConfigPath(root))
	if err != nil {
		t.Fatal(err)
	}
	inst := filepath.Join(root, "test-ws-review")
	if err := os.MkdirAll(inst, 0o755); err != nil {
		t.Fatal(err)
	}
	rec := watch.StagedRecord{Handle: "gone0001", Owner: "acme", Repo: "api", Number: 1, InstancePath: inst, DispatchedSHA: "aaaa111", SessionID: reapDeadSessionID, ReapKey: onReapDispatchID}
	if err := watch.SaveStagedRecord(root, rec); err != nil {
		t.Fatal(err)
	}
	origLive := stagedInstanceLiveFunc
	stagedInstanceLiveFunc = func(_, _ string) bool { return false }
	t.Cleanup(func() { stagedInstanceLiveFunc = origLive })
	stubDestroyRemoving(t)
	logCmd, log := gateLogCommand(t)

	setBeforeRemoveCommand(t, root, string(base), logCmd+"; echo 'kept by test'; exit 1")
	var out bytes.Buffer
	pruneStagedRecords(context.Background(), &out, root, &fakeFreshnessClient{}, map[string]bool{}, nil)
	if _, err := os.Stat(inst); err != nil {
		t.Fatalf("instance gone after a refusing gate: %v", err)
	}
	if handles, _ := watch.ListStagedHandles(root); !equalStrings(handles, []string{"gone0001"}) {
		t.Errorf("records left = %v, want the kept review's record", handles)
	}
	want := `niwa: kept test-ws-review: reason from before_remove: "kept by test"`
	if kept := keptLines(out.String()); len(kept) != 1 || kept[0] != want {
		t.Errorf("spare lines = %q, want [%q]", kept, want)
	}
	if strings.Contains(out.String(), "discarding staged review") {
		t.Errorf("a kept review was reported discarded: %q", out.String())
	}
	if runs := onReapRuns(t, log); len(runs) != 1 || runs[0] != removeStepWatchDiscard+"|"+reapDeadSessionID {
		t.Errorf("gate runs = %q, want one with step %s and the review's session id", runs, removeStepWatchDiscard)
	}
	if runs := onReapRuns(t, onReapLog); len(runs) != 0 {
		t.Errorf("on-reap ran %q for a kept review; it runs only after a discard", runs)
	}

	setBeforeRemoveCommand(t, root, string(base), logCmd+"; exit 0")
	out.Reset()
	pruneStagedRecords(context.Background(), &out, root, &fakeFreshnessClient{}, map[string]bool{}, nil)
	if _, err := os.Stat(inst); !os.IsNotExist(err) {
		t.Errorf("instance still on disk after an allowing gate: %v", err)
	}
	if handles, _ := watch.ListStagedHandles(root); len(handles) != 0 {
		t.Errorf("records left = %v, want the review discarded", handles)
	}
	if kept := keptLines(out.String()); len(kept) != 0 {
		t.Errorf("spare lines with an allowing gate: %q", kept)
	}
	if runs := onReapRuns(t, onReapLog); len(runs) != 1 {
		t.Errorf("on-reap runs = %q, want one after the discard", runs)
	}
}

// TestRemovalGate_BackstopAndDiscardWithNothingDeclared: with no
// [session.before_remove], the backstop removes its instance and the watch
// discard discards its review as before, and no shell starts for the gate.
func TestRemovalGate_BackstopAndDiscardWithNothingDeclared(t *testing.T) {
	root := setupHookWorkspace(t, true)
	lockTestHome(t) // other tests leave job entries in the shared home
	makeJobsDir(t)
	inst := backstopInstance(t, root, dispInstOld)
	review := filepath.Join(root, "test-ws-review")
	if err := watch.SaveStagedRecord(root, watch.StagedRecord{Handle: "gone0001", Owner: "acme", Repo: "api", Number: 1, InstancePath: review, SessionID: reapDeadSessionID}); err != nil {
		t.Fatal(err)
	}
	origLive := stagedInstanceLiveFunc
	stagedInstanceLiveFunc = func(_, _ string) bool { return false }
	t.Cleanup(func() { stagedInstanceLiveFunc = origLive })
	destroyed := stubDestroyAll(t)
	out := captureReapStderr(t)
	shellLog := stubShellLogging(t)

	n, err := reapBackstop(root, t.TempDir(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("backstop reclaimed %d, want 1", n)
	}
	var watchOut bytes.Buffer
	pruneStagedRecords(context.Background(), &watchOut, root, &fakeFreshnessClient{}, map[string]bool{}, nil)
	if want := []string{inst, review}; !equalStrings(*destroyed, want) {
		t.Errorf("destroyed = %v, want %v", *destroyed, want)
	}
	if handles, _ := watch.ListStagedHandles(root); len(handles) != 0 {
		t.Errorf("records left = %v, want the review discarded", handles)
	}
	if _, err := os.Stat(shellLog); !os.IsNotExist(err) {
		t.Error("a shell started with nothing declared")
	}
	if kept := keptLines(out.String() + watchOut.String()); len(kept) != 0 {
		t.Errorf("spare lines with nothing declared: %q", kept)
	}
}

// TestRemovalGate_BackstopWithinTimeoutAndStartFailure: a command that sleeps
// 2 seconds and exits 0 under a 10-second timeout lets the backstop remove
// its instance; a shell that can't start keeps it and says so.
func TestRemovalGate_BackstopWithinTimeoutAndStartFailure(t *testing.T) {
	t.Run("within timeout", func(t *testing.T) {
		root := setupHookWorkspace(t, true)
		inst := backstopInstance(t, root, dispInstOld)
		destroyed := stubDestroyAll(t)
		out := captureReapStderr(t)
		appendBeforeRemoveConfig(t, root, "command = \"sleep 2; exit 0\"\ntimeout = \"10s\"")

		n, err := reapBackstop(root, t.TempDir(), time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if n != 1 || len(*destroyed) != 1 || (*destroyed)[0] != inst {
			t.Fatalf("reclaimed %d, destroyed %v; want %s removed", n, *destroyed, inst)
		}
		if kept := keptLines(out.String()); len(kept) != 0 {
			t.Errorf("spare lines = %q, want none", kept)
		}
	})
	t.Run("start failure", func(t *testing.T) {
		root := setupHookWorkspace(t, true)
		inst := backstopInstance(t, root, dispInstOld)
		destroyed := stubDestroyAll(t)
		out := captureReapStderr(t)
		appendBeforeRemoveConfig(t, root, `command = "exit 0"`)
		prev := removalpass.OnReapShell
		removalpass.OnReapShell = filepath.Join(t.TempDir(), "no-such-shell")
		t.Cleanup(func() { removalpass.OnReapShell = prev })

		n, err := reapBackstop(root, t.TempDir(), time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if n != 0 || len(*destroyed) != 0 {
			t.Fatalf("reclaimed %d, destroyed %v; want %s kept when the command could not start", n, *destroyed, inst)
		}
		kept := keptLines(out.String())
		if len(kept) != 1 || !strings.HasPrefix(kept[0], "niwa: kept "+dispInstOld+": ") || !strings.Contains(kept[0], "could not start") {
			t.Errorf("spare lines = %q, want one naming the start failure", kept)
		}
	})
}

// backstopBudgetInstances makes four backstop targets for the budget tests.
func backstopBudgetInstances(t *testing.T, root string) {
	t.Helper()
	for _, name := range []string{"test-ws+-0000a001", "test-ws+-0000a002", "test-ws+-0000a003", "test-ws+-0000a004"} {
		backstopInstance(t, root, name)
	}
}

// checkBackstopBudget runs one backstop pass over four targets whose command
// never answers in time, and checks that three runs were cut by their timeout
// and kept their instances, and the fourth kept its instance without running
// because the step's time ran out. firstTimeout is what the first two lines
// name; thirdTimeout is what the third names, or empty when whatever was left
// of the budget on the real clock can't be known exactly.
func checkBackstopBudget(t *testing.T, root, firstTimeout, thirdTimeout string, maxElapsed time.Duration) {
	t.Helper()
	destroyed := stubDestroyAll(t)
	out := captureReapStderr(t)

	before := removalpass.ConfiguredCommandStarts.Load()
	start := time.Now()
	n, err := reapBackstop(root, t.TempDir(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed > maxElapsed {
		t.Errorf("the backstop took %s, want at most %s", elapsed, maxElapsed)
	}
	if n != 0 || len(*destroyed) != 0 {
		t.Fatalf("reclaimed %d, destroyed %v; want every instance kept", n, *destroyed)
	}
	kept := keptLines(out.String())
	if len(kept) != 4 {
		t.Fatalf("spare lines = %q, want one per instance", kept)
	}
	timedOut, ranOut := 0, 0
	for i, line := range kept {
		switch {
		case strings.Contains(line, "before_remove timed out after "):
			timedOut++
			if i < 2 && !strings.HasSuffix(line, "timed out after "+firstTimeout) {
				t.Errorf("line %d = %q, want it cut at %s", i, line, firstTimeout)
			}
			if i == 2 && thirdTimeout != "" && !strings.HasSuffix(line, "timed out after "+thirdTimeout) {
				t.Errorf("line %d = %q, want it cut at the %s left of the budget", i, line, thirdTimeout)
			}
		case strings.Contains(line, "time ran out"):
			ranOut++
		default:
			t.Errorf("unexpected spare line %q", line)
		}
	}
	if timedOut != 3 || ranOut != 1 || !strings.Contains(kept[3], "time ran out") {
		t.Errorf("timed out %d, time ran out %d, want 3 then 1:\n%s", timedOut, ranOut, out.String())
	}
	if runs := removalpass.ConfiguredCommandStarts.Load() - before; runs != 3 {
		t.Errorf("the command started %d times, want 3 (the fourth must not start)", runs)
	}
}

// TestRemovalGate_BackstopBudget is the rule with nothing replaced: the real
// clock, the real kill, the 30-second budget, and no timeout declared, so each
// run gets the 10-second default. The first three runs are cut and keep their
// instances; the fourth doesn't start, since the budget is spent. The command
// is an exec, so a sleep that ended early would show as a signal or an exit
// status on its own spare line rather than as a shell that carried on and
// exited 0. A pass that ignored the budget would run all four for 10 seconds
// each, which is where the limit on the elapsed time comes from.
func TestRemovalGate_BackstopBudget(t *testing.T) {
	if testing.Short() {
		t.Skip("takes 30 seconds")
	}
	root := setupHookWorkspace(t, true)
	backstopBudgetInstances(t, root)
	appendBeforeRemoveConfig(t, root, `command = "exec sleep 300"`)
	checkBackstopBudget(t, root, "10s", "", 40*time.Second)
}

// TestRemovalGate_BackstopBudgetScaled is the same rule at a scale fast
// enough for every run: a 2.5-second budget and a 1-second timeout, so the
// third run gets exactly the 500ms left. The budget is counted on a clock that
// moves one timeout per started run, so how long niwa takes between the runs
// on a loaded host can't use up a run's turn;
// TestRemovalGate_BudgetCountsTimeBetweenRuns covers that time. The limit on
// the elapsed time only tells a pass that cut its runs from one that waited
// for a 300-second sleep.
func TestRemovalGate_BackstopBudgetScaled(t *testing.T) {
	prev := removalpass.DefaultRemovalGateBudget
	removalpass.DefaultRemovalGateBudget = 2500 * time.Millisecond
	t.Cleanup(func() { removalpass.DefaultRemovalGateBudget = prev })
	base, before := time.Now(), removalpass.ConfiguredCommandStarts.Load()
	stubRemovalGateClock(t, func() time.Time {
		return base.Add(time.Duration(removalpass.ConfiguredCommandStarts.Load()-before) * time.Second)
	})
	root := setupHookWorkspace(t, true)
	backstopBudgetInstances(t, root)
	appendBeforeRemoveConfig(t, root, "command = \"exec sleep 300\"\ntimeout = \"1s\"")
	checkBackstopBudget(t, root, "1s", "500ms", 60*time.Second)
}

// stubRemovalGateClock counts gates' budgets on now for the test.
func stubRemovalGateClock(t *testing.T, now func() time.Time) {
	t.Helper()
	prev := removalpass.RemovalGateNow
	removalpass.RemovalGateNow = now
	t.Cleanup(func() { removalpass.RemovalGateNow = prev })
}

// TestRemovalGate_BudgetCountsTimeBetweenRuns: the budget is wall time from
// the pass's first run, so niwa's own work between two runs spends it too. The
// first run allows its path at once; the clock then passes the budget with
// nothing running, and the second path is kept without being asked about,
// though the command would have allowed it.
func TestRemovalGate_BudgetCountsTimeBetweenRuns(t *testing.T) {
	now := time.Now()
	stubRemovalGateClock(t, func() time.Time { return now })
	root := setupHookWorkspace(t, true)
	appendBeforeRemoveConfig(t, root, `command = "exit 0"`)
	gate := removalpass.NewRemovalGate(root, removalpass.RemoveStepReap, &bytes.Buffer{})

	if allowed, reason := gate.Check(filepath.Join(root, "test-ws-first"), nil); !allowed {
		t.Fatalf("the first path was kept: %s", reason)
	}
	now = now.Add(removalpass.DefaultRemovalGateBudget)
	before := removalpass.ConfiguredCommandStarts.Load()
	allowed, reason := gate.Check(filepath.Join(root, "test-ws-late"), nil)
	if allowed || !strings.Contains(reason, "time ran out") {
		t.Errorf("late path: allowed %v, reason %q; want it kept because the time ran out", allowed, reason)
	}
	if runs := removalpass.ConfiguredCommandStarts.Load() - before; runs != 0 {
		t.Errorf("the command started %d times after the budget was spent, want 0", runs)
	}
}

// TestRemovalGate_ExitZeroDuringTheKillKeeps: a shell that exits 0 while its
// timeout's kill is under way never answered in time, so its instance is kept.
// The stubbed kill lets the shell go, waits until it has exited and been
// reaped, and then returns what a real kill can return at that point: nil when
// its signal was sent just before the exit, ESRCH when the group was already
// gone.
func TestRemovalGate_ExitZeroDuringTheKillKeeps(t *testing.T) {
	for _, c := range []struct {
		name    string
		killErr error
	}{
		{"signal sent", nil},
		{"group already gone", syscall.ESRCH},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := setupHookWorkspace(t, true)
			inst := backstopInstance(t, root, dispInstOld)
			destroyed := stubDestroyAll(t)
			out := captureReapStderr(t)
			release := filepath.Join(t.TempDir(), "release")
			appendBeforeRemoveConfig(t, root, fmt.Sprintf(
				"command = \"while [ ! -e '%s' ]; do sleep 0.05; done; exit 0\"\ntimeout = \"1s\"", release))

			var reaped atomic.Bool
			prev := removalpass.KillConfiguredCommand
			removalpass.KillConfiguredCommand = func(shellPid int) error {
				if err := os.WriteFile(release, nil, 0o644); err != nil {
					t.Error(err)
				}
				for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
					if errors.Is(syscall.Kill(shellPid, 0), syscall.ESRCH) {
						reaped.Store(true)
						return c.killErr
					}
				}
				return prev(shellPid)
			}
			t.Cleanup(func() { removalpass.KillConfiguredCommand = prev })

			n, err := reapBackstop(root, t.TempDir(), time.Now())
			if err != nil {
				t.Fatal(err)
			}
			if !reaped.Load() {
				t.Fatal("the shell didn't exit during the kill, so this run shows nothing")
			}
			if n != 0 || len(*destroyed) != 0 {
				t.Errorf("reclaimed %d, destroyed %v; want %s kept", n, *destroyed, inst)
			}
			if kept := keptLines(out.String()); len(kept) != 1 || !strings.Contains(kept[0], "timed out after 1s") {
				t.Errorf("spare lines = %q, want one naming the timeout", kept)
			}
		})
	}
}

// TestRemovalGate_TimeoutKillsTheGroup: the kill niwa ships leaves no process
// of a timed-out run's group behind, the shell's background child included.
// The wrapper only holds the kill until that child is up, so a loaded host
// can't cut the run before there is a group to kill, and then calls the
// shipped kill.
func TestRemovalGate_TimeoutKillsTheGroup(t *testing.T) {
	root := setupHookWorkspace(t, true)
	up := filepath.Join(t.TempDir(), "up")
	appendBeforeRemoveConfig(t, root, fmt.Sprintf(
		"command = \"(: > '%s'; exec sleep 300) & exec sleep 300\"\ntimeout = \"1s\"", up))
	var shell atomic.Int64
	shipped := removalpass.KillConfiguredCommand
	removalpass.KillConfiguredCommand = func(shellPid int) error {
		for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if _, err := os.Stat(up); err == nil {
				shell.Store(int64(shellPid))
				break
			}
		}
		return shipped(shellPid)
	}
	t.Cleanup(func() { removalpass.KillConfiguredCommand = shipped })
	gate := removalpass.NewRemovalGate(root, removalpass.RemoveStepReap, &bytes.Buffer{})

	if allowed, reason := gate.Check(filepath.Join(root, "test-ws-slow"), nil); allowed || !strings.Contains(reason, "timed out after 1s") {
		t.Errorf("allowed %v, reason %q; want it kept on the timeout", allowed, reason)
	}
	pgid := int(shell.Load())
	if pgid == 0 {
		t.Fatal("the background child never started, so this run shows nothing")
	}
	if !pgidGone(pgid) {
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
		t.Errorf("process group %d outlived the timeout", pgid)
	}
}
