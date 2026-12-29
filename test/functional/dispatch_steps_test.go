package functional

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/cucumber/godog"
)

// dispatchInstanceNameRe mirrors the CLI's isDispatchInstanceName signature: a
// "+" (end-of-config marker), an optional dash-free slug, a "-", then 8 lowercase
// hex digits at the end. It matches "<config>+-<8hex>" (no-name) and
// "<config>+<slug>-<8hex>" (named); there is no "disp" literal.
var dispatchInstanceNameRe = regexp.MustCompile(`\+[a-z0-9_]*-[0-9a-f]{8}$`)

// dispatch_steps_test.go holds step definitions for the `niwa dispatch`
// lifecycle integration (DESIGN-instance-dispatch, PLAN Issue 6). The runtime
// steps drive the REAL niwa binary's dispatch and reap commands offline against
// the localGitServer, with a FAKE `claude` on PATH that simulates what dispatch
// needs WITHOUT a real claude, daemon, or network.
//
// The fake claude's `--bg` invocation writes the Claude Code job state that the
// capture path correlates by cwd: <jobs>/<short>/state.json carrying
// the chosen full UUID and cwd == the launch cwd. dispatch sets cmd.Dir to the
// instance dir, so the fake (which runs with that cwd) records the instance dir
// as cwd, and dispatch_capture.go matches it. <jobs> is $CLAUDE_CONFIG_DIR/jobs
// when that is set and $HOME/.claude/jobs otherwise, as Claude Code keeps them.
// HOME is sandboxed, so the jobs dir is hermetic.

// dispatchFakeClaudeScript is the fake claude that the dispatch scenarios put on
// PATH. behaviour selects the --bg outcome:
//   - "ok": --bg writes a live job state for $FAKE_CLAUDE_SESSION_ID and exits 0
//     (the success path);
//   - "mint": as "ok", except each invocation generates its own session id
//     instead of using the pinned one, so several concurrent launches produce
//     several distinct sessions (see dispatchFakeClaudeMintedSession);
//   - "launch-fail": --bg exits non-zero, writing nothing (the induced launch
//     failure that must roll the instance back);
//   - "refuse-in": as "mint", except a --bg whose working directory contains
//     $FAKE_CLAUDE_REFUSE_IN prints "Workspace not trusted" and exits 1, as
//     Claude Code refuses a launch in an untrusted workspace.
//
// Every --bg also records its OTEL_RESOURCE_ATTRIBUTES, when it has one, at
// $HOME/dispatch-launch-otel, for the lineage scenarios, and its
// CLAUDE_CODE_AUTO_COMPACT_WINDOW, when it has one, at
// $HOME/dispatch-launch-compact-window, for the dispatch-profile scenarios,
// and its PATH at $HOME/dispatch-launch-path, for the launch-environment
// scenarios. It appends its KOTO_WAKE_WATCHER and KOTO_WAKE_WATCHER_ON, each
// "unset" when absent, as one line to $HOME/launch-wake-vars, which keeps
// every launch rather than the last.
//
// Every --bg also records the launch argv twice: the joined line at
// $HOME/dispatch-launch-argv, which the substring steps read, and the same
// elements NUL-separated at $HOME/dispatch-launch-argv-elements, which the
// steps that have to tell one argv element from another read. A joined line
// cannot answer "which element follows --settings", because a settings document
// and a prompt can both contain spaces.
//
// Both are fixed paths that every launch overwrites, so they hold the LAST
// launch only. Two consequences for scenario authors. A scenario that
// dispatches twice must assert between the dispatches, not after both, or it
// asserts the second launch twice and the reordering is a silent pass. And
// concurrent launches race for the same two files, so nothing may read them
// after a parallel step -- that is why the parallel scenario asserts on
// transcripts and mappings instead. The fake in internal/cli/watch_inbound_test.go
// mints a file per invocation for exactly this reason; it has two launch sites
// to tell apart within one test, which no scenario here does.
//
// attach/logs exit 0 (dispatch only calls attach without --detach; the scenarios
// pass --detach, so attach is never reached, but the fake handles it for
// completeness). stop rewrites the job state to a terminal "done" under the
// session id the entry already had, whichever id it was asked with (the shape a
// real `claude stop` produces); note that under delete-only teardown a terminal
// state keeps the instance -- only deleting the session (its job entry gone)
// makes a later reap reclaim it. A launch also leaves a `running` marker in the
// job dir, standing for a live process: `agents` (the `--json --all` listing
// destroy and the session watcher read) reports a pid for a job while the
// marker is there, and stop removes it; each `agents` call appends a line to
// $HOME/claude-agents-calls. `--version` prints a fixed version, which the
// watcher records on every pass line. `rm <id>` deletes the job dir and
// appends its argv to $HOME/claude-rm-argv. Any other invocation exits
// non-zero so a stray
// real code path fails loudly rather than silently hitting the network.
func dispatchFakeClaudeScript(behaviour string) string {
	pickSession := `  sid="${FAKE_CLAUDE_SESSION_ID:-aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa}"`
	if behaviour == dispatchFakeClaudeMintedSession || behaviour == dispatchFakeClaudeRefuseIn {
		// A fresh id per invocation, so concurrent launches cannot collide on
		// one job-state directory: the kernel's own generator on Linux, and
		// uuidgen where there is no /proc (macOS), lowercased because macOS
		// prints it in capitals and a real session id is lowercase.
		//
		// It refuses rather than minting an empty id, which would otherwise
		// surface thirty seconds later as a capture timeout and read as a
		// broken capture path in the product. The refusal is a non-zero exit,
		// not the message: a backgrounded launch wires neither stream, so what
		// a developer sees is the dispatch failing at the launch.
		pickSession = `  sid=$(cat /proc/sys/kernel/random/uuid 2>/dev/null || uuidgen 2>/dev/null | tr 'A-F' 'a-f')
  if [ -z "$sid" ]; then
    echo "fake claude: no session-id generator; this fake needs /proc or uuidgen (see the minting mode in dispatch_steps_test.go)" >&2
    exit 1
  fi`
	}
	bg := pickSession + `
  short=$(printf '%s' "$sid" | cut -c1-8)
  jobdir="$jobs/$short"
  mkdir -p "$jobdir" "${jobs%/jobs}/sessions"
  printf '%s\n' "$*" > "$HOME/dispatch-launch-argv"
  printf '%s\0' "$@" > "$HOME/dispatch-launch-argv-elements"
  rm -f "$HOME/dispatch-launch-otel"; [ "${OTEL_RESOURCE_ATTRIBUTES+set}" = set ] && printf '%s' "$OTEL_RESOURCE_ATTRIBUTES" > "$HOME/dispatch-launch-otel"
  rm -f "$HOME/dispatch-launch-compact-window"; [ "${CLAUDE_CODE_AUTO_COMPACT_WINDOW+set}" = set ] && printf '%s' "$CLAUDE_CODE_AUTO_COMPACT_WINDOW" > "$HOME/dispatch-launch-compact-window"
  printf '%s' "$PATH" > "$HOME/dispatch-launch-path"
  printf '%s %s\n' "${KOTO_WAKE_WATCHER-unset}" "${KOTO_WAKE_WATCHER_ON-unset}" >> "$HOME/launch-wake-vars"
  # If the prompt is a spill pointer, resolve it from / rather than from the
  # instance dir. An instance-relative path would resolve here and must not.
  spill=$(printf '%s' "$*" | sed -n 's/^file: \(.*\)$/\1/p' | head -1)
  if [ -n "$spill" ]; then
    ( cd / && cat "$spill" ) > "$HOME/dispatch-spilled-body" 2>/dev/null || true
  fi
  cwd=$(pwd)
  printf '{"sessionId":"%s","template":"bg","state":"running","cwd":"%s"}\n' "$sid" "$cwd" > "$jobdir/state.json"
  # A live process: agents reports a pid until stop, or a scenario step,
  # removes this marker.
  : > "$jobdir/running"
  printf 'backgrounded · %s\n' "$short"
  exit 0`
	if behaviour == "launch-fail" {
		bg = `  echo "fake claude: induced launch failure" >&2
  exit 1`
	}
	if behaviour == dispatchFakeClaudeRefuseIn {
		// Refuse the way Claude Code refuses an untrusted workspace, but only
		// for a launch whose working directory contains the scenario's
		// marker; every other launch mints a session as "mint" does.
		bg = `  case "$(pwd)" in
    *"$FAKE_CLAUDE_REFUSE_IN"*)
      echo "Workspace not trusted" >&2
      exit 1
      ;;
  esac
` + bg
	}
	return fmt.Sprintf(`#!/bin/sh
jobs="${CLAUDE_CONFIG_DIR:-$HOME/.claude}/jobs"
case "$1" in
  --bg)
%s
    ;;
  attach|logs)
    exit 0
    ;;
  stop)
    # niwa stops a session by its short id; the entry keeps the full one.
    short=$(printf '%%s' "$2" | cut -c1-8)
    jobdir="$jobs/$short"
    if [ -f "$jobdir/state.json" ]; then
      sid=$(sed -n 's/.*"sessionId":"\([^"]*\)".*/\1/p' "$jobdir/state.json")
      printf '{"sessionId":"%%s","template":"bg","state":"done","cwd":""}\n' "$sid" > "$jobdir/state.json"
      rm -f "$jobdir/running"
    fi
    exit 0
    ;;
  --version)
    printf '2.1.332 (Claude Code)\n'
    exit 0
    ;;
  agents)
    # claude agents --json --all: one row per job entry, with pid and status
    # only while the session's process is alive, as Claude Code reports them.
    # Each call is logged with its cwd, so the session watcher scenarios can
    # count passes and see where the listing was read from.
    printf '%%s (cwd %%s)\n' "$*" "$(pwd)" >> "$HOME/claude-agents-calls"
    printf '['
    sep=''
    for st in "$jobs"/*/state.json; do
      [ -f "$st" ] || continue
      d=$(dirname "$st")
      id=$(basename "$d")
      sid=$(sed -n 's/.*"sessionId":"\([^"]*\)".*/\1/p' "$st")
      live=''
      [ -f "$d/running" ] && live=',"pid":4242,"status":"busy"'
      [ -f "$d/waiting-for" ] && live=',"pid":4243,"status":"waiting","waitingFor":"'"$(cat "$d/waiting-for")"'"'
      # The row's working directory, as Claude Code lists it, from the job's
      # state; the alert scenarios read it for the label and the transcript.
      wd=$(sed -n 's/.*"cwd":"\([^"]*\)".*/\1/p' "$st")
      [ -n "$wd" ] && live="$live"',"cwd":"'"$wd"'"'
      printf '%%s{"id":"%%s","sessionId":"%%s","kind":"background","state":"done"%%s}' "$sep" "$id" "$sid" "$live"
      sep=','
    done
    printf ']\n'
    exit 0
    ;;
  rm)
    # claude rm <id>: deletes the job entry (the agents-view row) and logs
    # the argv so a scenario can assert what niwa passed.
    printf '%%s\n' "$*" >> "$HOME/claude-rm-argv"
    case "$2" in
      ''|*/*|.*) echo "fake claude: bad rm id" >&2; exit 1 ;;
    esac
    rm -rf "$jobs/$2"
    printf 'removed %%s\n' "$2"
    exit 0
    ;;
  *)
    echo "fake claude: unsupported invocation: $*" >&2
    exit 1
    ;;
esac
`, bg)
}

// dispatchFakeClaudeMintedSession is the behaviour name for the fake claude
// that mints its own session id per launch. It is a constant because the step
// that selects it and the script that branches on it have to agree.
const dispatchFakeClaudeMintedSession = "mint"

// dispatchFakeClaudeRefuseIn is the behaviour name for the fake claude that
// refuses the launches whose working directory contains $FAKE_CLAUDE_REFUSE_IN
// and mints a session for every other one.
const dispatchFakeClaudeRefuseIn = "refuse-in"

// aFakeClaudeThatRefusesLaunchesIn installs the refusing fake claude: a launch
// in a directory whose path contains marker is refused with "Workspace not
// trusted"; any other launch mints its own session.
func aFakeClaudeThatRefusesLaunchesIn(ctx context.Context, marker string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	if err := installDispatchFakeClaude(s, dispatchFakeClaudeRefuseIn); err != nil {
		return ctx, err
	}
	s.envOverrides["FAKE_CLAUDE_REFUSE_IN"] = marker
	return ctx, nil
}

// installDispatchFakeClaude writes the fake claude with the given behaviour into
// a scenario-local bin dir and prepends it to PATH for every subsequent niwa
// subprocess via testState.pathPrefix.
func installDispatchFakeClaude(s *testState, behaviour string) error {
	binDir := filepath.Join(s.homeDir, "fake-claude-bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return fmt.Errorf("mkdir fake-claude-bin: %w", err)
	}
	scriptPath := filepath.Join(binDir, "claude")
	// A detached launch from an earlier dispatch may still be exec'ing the
	// old script, and writing a file the kernel is exec'ing fails with
	// "text file busy". Renaming a new file over it never touches the one in
	// use.
	tmp := scriptPath + ".new"
	if err := os.WriteFile(tmp, []byte(dispatchFakeClaudeScript(behaviour)), 0o755); err != nil {
		return fmt.Errorf("writing fake claude script: %w", err)
	}
	if err := os.Rename(tmp, scriptPath); err != nil {
		return fmt.Errorf("writing fake claude script: %w", err)
	}
	s.pathPrefix = binDir
	return nil
}

// aFakeClaudeForDispatchWithSession installs the success-path fake claude and
// pins the UUID it will record, so the scenario can assert the mapping is keyed
// on exactly that id.
func aFakeClaudeForDispatchWithSession(ctx context.Context, sessionID string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	if err := installDispatchFakeClaude(s, "ok"); err != nil {
		return ctx, err
	}
	s.envOverrides["FAKE_CLAUDE_SESSION_ID"] = sessionID
	return ctx, nil
}

// aFakeClaudeForDispatchThatMintsASessionPerLaunch installs the success-path
// fake claude in its minting mode, where every launch generates its own session
// id.
//
// Any scenario that dispatches more than once wants it, for one of two reasons.
// Concurrently -- the parallel scenario -- a pinned id would have four launches
// writing four job states into one directory, and the capture would correlate
// every dispatch to the same session. Sequentially, a pinned id means the second
// dispatch overwrites the first's job state, so the two dispatches share a
// mapping and a scenario cannot tell them apart.
func aFakeClaudeForDispatchThatMintsASessionPerLaunch(ctx context.Context) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	return ctx, installDispatchFakeClaude(s, dispatchFakeClaudeMintedSession)
}

// aFakeClaudeForDispatchThatFailsToLaunch installs the launch-fail fake claude,
// whose --bg exits non-zero so dispatch's deferred self-rollback fires.
func aFakeClaudeForDispatchThatFailsToLaunch(ctx context.Context) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	return ctx, installDispatchFakeClaude(s, "launch-fail")
}

// iRunCommandFromTheWorkspaceRoot runs the given niwa command from the workspace
// root (where ClassifyCwd resolves the enclosing workspace) and, when it is a
// dispatch, records the dispatch instance directory it created.
func iRunCommandFromTheWorkspaceRoot(ctx context.Context, command string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	if err := runNiwa(s, s.workspaceRoot, command); err != nil {
		return ctx, err
	}
	recordDispatchInstance(s, command)
	return ctx, nil
}

// recordDispatchInstance notes the instance a dispatch just created, so later
// steps can assert on it without hardcoding the random name suffix. It is a
// no-op for any other command.
//
// Three steps call it: `I run "..." from the workspace root`, its pty twin
// and its "with no controlling terminal" one. They have to agree, or a later assertion reads whichever instance some
// earlier step happened to find. Every other step that can run a dispatch
// records nothing -- the two stdin-driving ones, the spill step built on the
// first, the parallel step, and `I run "..." from workspace root`, which
// differs from the first of these by one word and runs from the same place --
// so after one of those a scenario that wants the instance must find it itself.
func recordDispatchInstance(s *testState, command string) {
	if strings.Contains(command, "dispatch") {
		s.lastDispatchInstancePath = findDispatchInstance(s.workspaceRoot)
	}
}

// findDispatchInstance returns the absolute path of the most recently modified
// dispatch instance under workspaceRoot, or "" when none exists. The dispatch
// instance name is "<config>+-<8 hex>" (no-name) or "<config>+<slug>-<8 hex>"
// (named), which the structural dispatchInstanceNameRe uniquely identifies.
//
// Newest rather than first on disk, because several scenarios dispatch twice
// into one workspace root and the names end in a random hex suffix: "the first
// directory that matches" is a coin flip between the two, and one that reads as
// working, since a single-dispatch scenario always agrees with it. Modification
// time picks the right one because provisioning writes the instance's contents,
// so the directory a dispatch just finished creating is the one touched last --
// the same signal theDispatchInstanceIsAgedPastTheBackstopTTL manipulates. Two
// sequential dispatches measure about seventy milliseconds apart, so the tie
// this cannot break does not arise.
func findDispatchInstance(workspaceRoot string) string {
	entries, err := os.ReadDir(workspaceRoot)
	if err != nil {
		return ""
	}
	newest, newestPath := time.Time{}, ""
	for _, e := range entries {
		if !e.IsDir() || !dispatchInstanceNameRe.MatchString(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if newestPath == "" || info.ModTime().After(newest) {
			newest, newestPath = info.ModTime(), filepath.Join(workspaceRoot, e.Name())
		}
	}
	return newestPath
}

// aDispatchInstanceWasCreatedWithAWellFormedInstanceFile asserts a dispatch
// instance directory exists and carries a parseable .niwa/instance.json.
func aDispatchInstanceWasCreatedWithAWellFormedInstanceFile(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	inst := s.lastDispatchInstancePath
	if inst == "" {
		inst = findDispatchInstance(s.workspaceRoot)
	}
	if inst == "" {
		return fmt.Errorf("no dispatch instance found under %s\nstdout:\n%s\nstderr:\n%s", s.workspaceRoot, s.stdout, s.stderr)
	}
	statePath := filepath.Join(inst, ".niwa", "instance.json")
	data, err := os.ReadFile(statePath)
	if err != nil {
		return fmt.Errorf("reading instance state %s: %w", statePath, err)
	}
	var js map[string]any
	if err := json.Unmarshal(data, &js); err != nil {
		return fmt.Errorf("instance state %s is not well-formed JSON: %w", statePath, err)
	}
	s.lastDispatchInstancePath = inst
	return nil
}

// theDispatchInstanceStillExists asserts the recorded dispatch instance directory is
// still on disk (the reaper spared it).
func theDispatchInstanceStillExists(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	if s.lastDispatchInstancePath == "" {
		return fmt.Errorf("no dispatch instance path recorded")
	}
	if _, err := os.Stat(s.lastDispatchInstancePath); err != nil {
		return fmt.Errorf("dispatch instance %s should still exist: %w", s.lastDispatchInstancePath, err)
	}
	return nil
}

// noDispatchInstanceRemains asserts there is no dispatch instance under the
// workspace root (rollback or reclamation removed it).
func noDispatchInstanceRemains(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	if inst := findDispatchInstance(s.workspaceRoot); inst != "" {
		return fmt.Errorf("a dispatch instance still exists at %s; expected none\nstdout:\n%s\nstderr:\n%s", inst, s.stdout, s.stderr)
	}
	return nil
}

// aDispatchOriginMappingExistsForSession asserts the mapping at
// .niwa/sessions/<sid>.json exists and records ephemeral:true, origin:"dispatch".
func aDispatchOriginMappingExistsForSession(ctx context.Context, sessionID string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	path := filepath.Join(s.workspaceRoot, ".niwa", "sessions", sessionID+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("expected dispatch mapping at %s: %w\nstdout:\n%s\nstderr:\n%s", path, err, s.stdout, s.stderr)
	}
	var m struct {
		Ephemeral bool   `json:"ephemeral"`
		Origin    string `json:"origin"`
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return fmt.Errorf("parsing mapping %s: %w", path, err)
	}
	if !m.Ephemeral {
		return fmt.Errorf("mapping %s is not ephemeral; want ephemeral:true", path)
	}
	if m.Origin != "dispatch" {
		return fmt.Errorf("mapping %s origin = %q; want \"dispatch\"", path, m.Origin)
	}
	return nil
}

// noDispatchOriginMappingRemains asserts the sessions store holds no mapping at
// all (rollback removed it, or none was ever written).
func noDispatchOriginMappingRemains(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	dir := filepath.Join(s.workspaceRoot, ".niwa", "sessions")
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("reading sessions dir %s: %w", dir, err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".json") {
			return fmt.Errorf("a session mapping still exists at %s; expected none", filepath.Join(dir, e.Name()))
		}
	}
	return nil
}

// makeJobDir makes the folder of the job entry name and returns it. An empty
// name makes the jobs folder alone, for a session with no entry. Claude Code
// keeps its process records in a sessions folder beside its jobs, so that one is
// made too: without it niwa can't tell whether a session is open.
func makeJobDir(s *testState, name string) (string, error) {
	claude := filepath.Join(s.homeDir, ".claude")
	dir := filepath.Join(claude, "jobs", name)
	for _, d := range []string{dir, filepath.Join(claude, "sessions")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return "", fmt.Errorf("making Claude Code's folder %q: %w", d, err)
		}
	}
	return dir, nil
}

// theDispatchSessionIsDeleted removes the session's Claude Code job entry under
// $HOME/.claude/jobs/<short>/, the shape produced when the developer deletes the
// session from the Agent View. A gone job entry is the reaper's liveness signal
// (DESIGN Decision 6, revised -- delete-only teardown): the reaper then reads
// the session as dead and reclaims its mapped instance. A session that merely
// finished a task or went idle keeps its entry and is spared.
func theDispatchSessionIsDeleted(ctx context.Context, sessionID string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	short := sessionID
	if len(short) > 8 {
		short = short[:8]
	}
	jobDir := filepath.Join(s.homeDir, ".claude", "jobs", short)
	if err := os.RemoveAll(jobDir); err != nil {
		return ctx, fmt.Errorf("removing job-state dir %q: %w", jobDir, err)
	}
	return ctx, nil
}

// theDispatchSessionHasExited removes the fake claude's `running` marker for
// the session: the session finished and its process exited, so the agents
// listing reports it with no pid while its job entry, the agents-view row,
// stays.
func theDispatchSessionHasExited(ctx context.Context, sessionID string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	short := sessionID
	if len(short) > 8 {
		short = short[:8]
	}
	marker := filepath.Join(s.homeDir, ".claude", "jobs", short, "running")
	if err := os.Remove(marker); err != nil {
		return ctx, fmt.Errorf("removing the running marker %q: %w", marker, err)
	}
	return ctx, nil
}

// theDispatchSessionIsResumedAs ends the first session and lists the second as
// a live one in the same directory, as Claude Code does when a resume gives a
// session a new id. The first one's job entry and mapping stay.
func theDispatchSessionIsResumedAs(ctx context.Context, oldID, newID string) (context.Context, error) {
	ctx, err := theDispatchSessionHasExited(ctx, oldID)
	if err != nil {
		return ctx, err
	}
	s := getState(ctx)
	jobs := filepath.Join(s.homeDir, ".claude", "jobs")
	state, err := os.ReadFile(filepath.Join(jobs, oldID[:8], "state.json"))
	if err != nil {
		return ctx, fmt.Errorf("reading the first session's job state: %w", err)
	}
	if !strings.Contains(string(state), oldID) {
		return ctx, fmt.Errorf("the job state of %s doesn't name it: %s", oldID, state)
	}
	job, err := makeJobDir(s, newID[:8])
	if err != nil {
		return ctx, err
	}
	if err := os.WriteFile(filepath.Join(job, "state.json"), []byte(strings.ReplaceAll(string(state), oldID, newID)), 0o644); err != nil {
		return ctx, err
	}
	return ctx, os.WriteFile(filepath.Join(job, "running"), nil, 0o644)
}

// iDestroyTheDispatchInstanceFromTheWorkspaceRoot runs `niwa destroy <name>`
// at the workspace root for the instance the last dispatch created, with any
// extra flags. The name is read from the instance's own state, since the
// dispatch picks a random suffix.
func iDestroyTheDispatchInstanceFromTheWorkspaceRoot(ctx context.Context, flags string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	if s.lastDispatchInstancePath == "" {
		return ctx, fmt.Errorf("no dispatch instance recorded to destroy")
	}
	data, err := os.ReadFile(filepath.Join(s.lastDispatchInstancePath, ".niwa", "instance.json"))
	if err != nil {
		return ctx, fmt.Errorf("reading the dispatch instance's state: %w", err)
	}
	var st struct {
		InstanceName string `json:"instance_name"`
	}
	if err := json.Unmarshal(data, &st); err != nil || st.InstanceName == "" {
		return ctx, fmt.Errorf("the dispatch instance's state has no instance name (err %v)", err)
	}
	command := strings.TrimSpace("niwa destroy " + flags + " " + st.InstanceName)
	return ctx, runNiwa(s, s.workspaceRoot, command)
}

// iRunFromALinkToTheWorkspaceRoot runs a niwa command from a symlink to the
// workspace root, so every path niwa builds from where it stands is spelled
// differently from the ones the dispatch recorded.
func iRunFromALinkToTheWorkspaceRoot(ctx context.Context, command string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	link := s.workspaceRoot + "-link"
	if err := os.Symlink(s.workspaceRoot, link); err != nil && !os.IsExist(err) {
		return ctx, err
	}
	if strings.Contains(command, "{instance}") {
		if s.lastDispatchInstancePath == "" {
			return ctx, fmt.Errorf("no dispatch instance recorded")
		}
		command = strings.ReplaceAll(command, "{instance}", filepath.Base(s.lastDispatchInstancePath))
	}
	return ctx, runNiwa(s, link, command)
}

// theFakeClaudeRemovedSession asserts `claude rm <short id>` was run, and
// with nothing else: niwa must never add --discard-unpushed or
// --force-remove-worktree.
func theFakeClaudeRemovedSession(ctx context.Context, sessionID string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	data, err := os.ReadFile(filepath.Join(s.homeDir, "claude-rm-argv"))
	if err != nil {
		return fmt.Errorf("claude rm was never run: %w\nstderr:\n%s", err, s.stderr)
	}
	want := "rm " + sessionID[:8]
	if got := strings.TrimSpace(string(data)); got != want {
		return fmt.Errorf("claude rm argv = %q, want exactly %q", got, want)
	}
	return nil
}

// theFakeClaudeRemovedNoSession asserts `claude rm` was never run.
func theFakeClaudeRemovedNoSession(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	data, err := os.ReadFile(filepath.Join(s.homeDir, "claude-rm-argv"))
	if err == nil {
		return fmt.Errorf("claude rm was run: %q", strings.TrimSpace(string(data)))
	}
	if !os.IsNotExist(err) {
		return fmt.Errorf("reading claude-rm-argv: %w", err)
	}
	return nil
}

// theDispatchSessionIsStillListed asserts the session's job entry, its
// agents-view row, is still there.
func theDispatchSessionIsStillListed(ctx context.Context, sessionID string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	st := filepath.Join(s.homeDir, ".claude", "jobs", sessionID[:8], "state.json")
	if _, err := os.Stat(st); err != nil {
		return fmt.Errorf("the session's job entry should still exist: %w", err)
	}
	return nil
}

// theDispatchOriginMappingIsRemoved deletes every session mapping under the
// workspace root's .niwa/sessions store, modeling a dispatch instance whose
// mapping was lost while its worker keeps running -- the unmapped-but-live shape
// the reaper backstop must not reclaim. The live job entry the fake claude wrote
// is left in place, so a session is still rooted in the instance.
func theDispatchOriginMappingIsRemoved(ctx context.Context) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	dir := filepath.Join(s.workspaceRoot, ".niwa", "sessions")
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return ctx, nil
		}
		return ctx, fmt.Errorf("reading sessions dir %s: %w", dir, err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".json") {
			if err := os.Remove(filepath.Join(dir, e.Name())); err != nil {
				return ctx, fmt.Errorf("removing mapping %s: %w", e.Name(), err)
			}
		}
	}
	return ctx, nil
}

// theDispatchInstanceIsAgedPastTheBackstopTTL backdates the recorded dispatch
// instance directory's mtime well past the name+TTL backstop window (30 minutes;
// two hours here for a generous margin) so the backstop considers it old enough
// to reclaim. A successful dispatch already removed the pending-marker, so the
// backstop ages the instance by directory mtime; the marker is also removed here
// for determinism. Combined with a removed mapping and a still-present live job,
// this is the exact shape that must be SPARED by the liveness guard.
func theDispatchInstanceIsAgedPastTheBackstopTTL(ctx context.Context) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	inst := s.lastDispatchInstancePath
	if inst == "" {
		inst = findDispatchInstance(s.workspaceRoot)
	}
	if inst == "" {
		return ctx, fmt.Errorf("no dispatch instance recorded to age")
	}
	_ = os.Remove(filepath.Join(inst, ".niwa", "dispatch-pending"))
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(inst, old, old); err != nil {
		return ctx, fmt.Errorf("backdating instance mtime %s: %w", inst, err)
	}
	return ctx, nil
}

// codexRolloutPath finds the session record the fake codex wrote under the
// scenario's own CODEX_HOME. There is exactly one per scenario, so a glob is
// enough and nothing has to know the date directory the fake chose.
func codexRolloutPath(s *testState) (string, error) {
	matches, err := filepath.Glob(filepath.Join(s.homeDir, ".codex", "sessions", "*", "*", "*", "rollout-*.jsonl"))
	if err != nil {
		return "", fmt.Errorf("looking for the session record: %w", err)
	}
	if len(matches) != 1 {
		return "", fmt.Errorf("found %d session records under the scenario's CODEX_HOME, want exactly 1: %v", len(matches), matches)
	}
	return matches[0], nil
}

// theCodexSessionWasLastWorkedInAgo backdates the session record, which is what
// the passage of time does to it. The record's mtime is the only thing the idle
// rule reads for staleness, so moving it is a faithful stand-in for waiting
// rather than a fixture the rule would not otherwise meet.
func theCodexSessionWasLastWorkedInAgo(ctx context.Context, ago string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	d, err := time.ParseDuration(ago)
	if err != nil {
		return ctx, fmt.Errorf("parsing %q as a duration: %w", ago, err)
	}
	path, err := codexRolloutPath(s)
	if err != nil {
		return ctx, err
	}
	when := time.Now().Add(-d)
	if err := os.Chtimes(path, when, when); err != nil {
		return ctx, fmt.Errorf("backdating the session record %s: %w", path, err)
	}
	return ctx, nil
}

// aWriterHoldsTheCodexSessionsLock takes the same advisory lock a live worker
// holds, on the path the agent's declaration names, and keeps it until the
// scenario ends.
//
// It is a real flock rather than a marker file because that is the whole
// mechanism: the reaper does not test whether the file exists, it tries to take
// the lock. A fixture that only created the file would pass a check that had
// been deleted.
func aWriterHoldsTheCodexSessionsLock(ctx context.Context, sessionID string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	dir := filepath.Join(s.homeDir, ".codex", "thread-writer-locks")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return ctx, fmt.Errorf("mkdir lock dir: %w", err)
	}
	path := filepath.Join(dir, sessionID+".lock")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return ctx, fmt.Errorf("opening the writer lock %s: %w", path, err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return ctx, fmt.Errorf("taking the writer lock %s: %w", path, err)
	}
	s.heldLocks = append(s.heldLocks, f)
	return ctx, nil
}

// theLaunchedClaudeWasInvokedWith asserts that the argv the fake claude recorded
// on its --bg launch contains the given substring (e.g. "--model opus"). The
// success-path fake writes its full argument line to $HOME/dispatch-launch-argv.
func theLaunchedClaudeWasInvokedWith(ctx context.Context, want string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	path := filepath.Join(s.homeDir, "dispatch-launch-argv")
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("reading launched claude argv %s: %w\nstdout:\n%s\nstderr:\n%s", path, err, s.stdout, s.stderr)
	}
	if !strings.Contains(string(data), want) {
		return fmt.Errorf("launched claude argv %q does not contain %q", strings.TrimSpace(string(data)), want)
	}
	return nil
}

// theLaunchedClaudeWasNotInvokedWith is theLaunchedClaudeWasInvokedWith's
// negation, for scenarios asserting a flag or value was deliberately withheld
// (e.g. permission-mode derivation that must not fire).
func theLaunchedClaudeWasNotInvokedWith(ctx context.Context, notWant string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	path := filepath.Join(s.homeDir, "dispatch-launch-argv")
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("reading launched claude argv %s: %w\nstdout:\n%s\nstderr:\n%s", path, err, s.stdout, s.stderr)
	}
	if strings.Contains(string(data), notWant) {
		return fmt.Errorf("launched claude argv %q unexpectedly contains %q", strings.TrimSpace(string(data)), notWant)
	}
	return nil
}

// theLaunchedClaudeWasInvokedWithExactlyTimes counts how often a fragment
// appears in the argv the fake claude recorded on its --bg launch. It is what
// tells "the explicit flag won" apart from "both flags were passed": a worker
// handed --permission-mode twice gets whichever one Claude Code parses last.
func theLaunchedClaudeWasInvokedWithExactlyTimes(ctx context.Context, fragment string, want int) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	argv, err := launchedClaudeArgv(s)
	if err != nil {
		return err
	}
	if got := strings.Count(argv, fragment); got != want {
		return fmt.Errorf("launched claude argv contains %q %d times, want %d:\n%s", fragment, got, want, strings.TrimSpace(argv))
	}
	return nil
}

// registerDispatchSteps wires the dispatch-lifecycle steps into the scenario
// context. Called from initializeScenario.
func registerDispatchSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^the launched claude was invoked with "([^"]*)"$`, theLaunchedClaudeWasInvokedWith)
	ctx.Step(`^the launched claude was not invoked with "([^"]*)"$`, theLaunchedClaudeWasNotInvokedWith)
	ctx.Step(`^the launched claude was invoked with "([^"]*)" exactly (\d+) times?$`, theLaunchedClaudeWasInvokedWithExactlyTimes)
	ctx.Step(`^a fake claude for dispatch with session "([^"]*)"$`, aFakeClaudeForDispatchWithSession)
	ctx.Step(`^a fake claude for dispatch that fails to launch$`, aFakeClaudeForDispatchThatFailsToLaunch)
	ctx.Step(`^a fake claude for dispatch that mints a new session per launch$`, aFakeClaudeForDispatchThatMintsASessionPerLaunch)
	ctx.Step(`^a fake claude that refuses launches in directories containing "([^"]*)"$`, aFakeClaudeThatRefusesLaunchesIn)
	ctx.Step(`^I run "([^"]*)" from the workspace root$`, iRunCommandFromTheWorkspaceRoot)
	ctx.Step(`^a dispatch instance was created with a well-formed instance file$`, aDispatchInstanceWasCreatedWithAWellFormedInstanceFile)
	ctx.Step(`^the dispatch instance still exists$`, theDispatchInstanceStillExists)
	ctx.Step(`^no dispatch instance remains$`, noDispatchInstanceRemains)
	ctx.Step(`^a dispatch-origin mapping exists for session "([^"]*)"$`, aDispatchOriginMappingExistsForSession)
	ctx.Step(`^no dispatch-origin mapping remains$`, noDispatchOriginMappingRemains)
	ctx.Step(`^the dispatch session "([^"]*)" is deleted from the Agent View$`, theDispatchSessionIsDeleted)
	ctx.Step(`^the dispatch session "([^"]*)" has exited$`, theDispatchSessionHasExited)
	ctx.Step(`^the dispatch session "([^"]*)" is resumed as "([^"]*)"$`, theDispatchSessionIsResumedAs)
	ctx.Step(`^I destroy the dispatch instance from the workspace root with "([^"]*)"$`, iDestroyTheDispatchInstanceFromTheWorkspaceRoot)
	ctx.Step(`^I run "([^"]*)" from a link to the workspace root$`, iRunFromALinkToTheWorkspaceRoot)
	ctx.Step(`^the fake claude removed session "([^"]*)"$`, theFakeClaudeRemovedSession)
	ctx.Step(`^the fake claude removed no session$`, theFakeClaudeRemovedNoSession)
	ctx.Step(`^the dispatch session "([^"]*)" is still listed$`, theDispatchSessionIsStillListed)
	ctx.Step(`^the dispatch-origin mapping is removed$`, theDispatchOriginMappingIsRemoved)
	ctx.Step(`^the dispatch instance is aged past the backstop TTL$`, theDispatchInstanceIsAgedPastTheBackstopTTL)
	ctx.Step(`^the codex session was last worked in "([^"]*)" ago$`, theCodexSessionWasLastWorkedInAgo)
	ctx.Step(`^a writer holds the codex session "([^"]*)" lock$`, aWriterHoldsTheCodexSessionsLock)
	registerAdmissionSteps(ctx)
}
