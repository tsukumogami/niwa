package functional

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cucumber/godog"
)

// The steps of session-watcher-classes.feature. The dispatch fake claude
// lists every job as done, with a pid and status busy while its running
// marker is there. These scenarios need rows it doesn't write (a session
// waiting on a prompt, a session stopped), so a step here puts a wrapper in
// front of it: the wrapper answers `claude agents` itself, taking a job's row
// from a listed-row file in its job directory when one is there and writing
// the fake's own row otherwise, and passes every other invocation to the
// fake unchanged. The fake's script and its steps are left as they are.

func registerObserveClassesSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^the runner lists session "([^"]*)" as waiting on "([^"]*)"$`, theRunnerListsSessionAsWaitingOn)
	ctx.Step(`^the runner lists session "([^"]*)" as stopped with no process$`, theRunnerListsSessionAsStopped)
	ctx.Step(`^Claude Code's status record for session "([^"]*)" reads waiting on "([^"]*)"$`, theStatusRecordReadsWaitingOn)
	ctx.Step(`^the daemon log settles session "([^"]*)" as "([^"]*)"$`, theDaemonLogSettlesSession)
	ctx.Step(`^the daemon log can't be read$`, theDaemonLogCantBeRead)
	ctx.Step(`^session "([^"]*)" left a transcript whose last turn is the runner's "([^"]*)" error line$`, sessionLeftAnErrorTranscript)
	ctx.Step(`^the session watcher's last reading of session "([^"]*)" is state "([^"]*)" and would have done "([^"]*)"$`, theLastReadingIs)
}

// listedRowWrapper answers `claude agents` from each job's listed-row file
// when it has one, and otherwise as the dispatch fake does; it hands every
// other invocation to the fake, kept beside it as claude-dispatch, and logs
// it in $HOME/claude-runner-calls, so a scenario can tell that nothing was
// stopped, woken or resumed.
const listedRowWrapper = `#!/bin/sh
if [ "$1" != agents ]; then
  printf '%s\n' "$*" >> "$HOME/claude-runner-calls"
  exec "$(dirname "$0")/claude-dispatch" "$@"
fi
printf '%s (cwd %s)\n' "$*" "$(pwd)" >> "$HOME/claude-agents-calls"
printf '['
sep=''
for st in "$HOME"/.claude/jobs/*/state.json; do
  [ -f "$st" ] || continue
  d=$(dirname "$st")
  printf '%s' "$sep"
  if [ -f "$d/listed-row" ]; then
    cat "$d/listed-row"
  else
    id=$(basename "$d")
    sid=$(sed -n 's/.*"sessionId":"\([^"]*\)".*/\1/p' "$st")
    live=''
    [ -f "$d/running" ] && live=',"pid":4242,"status":"busy"'
    printf '{"id":"%s","sessionId":"%s","kind":"background","state":"done"%s}' "$id" "$sid" "$live"
  fi
  sep=','
done
printf ']\n'
`

// listRow puts the wrapper in front of the dispatch fake, once, and writes
// row as the session's listed-row file. A session the runner continued is
// named by its first id here and listed under the one it goes on under.
func listRow(ctx context.Context, sessionID string, row map[string]any) error {
	s, _, err := observeState(ctx)
	if err != nil {
		return err
	}
	if s.pathPrefix == "" {
		return fmt.Errorf("no fake claude is installed")
	}
	fake := filepath.Join(s.pathPrefix, "claude")
	kept := filepath.Join(s.pathPrefix, "claude-dispatch")
	if _, err := os.Stat(kept); os.IsNotExist(err) {
		if err := os.Rename(fake, kept); err != nil {
			return fmt.Errorf("keeping the dispatch fake: %w", err)
		}
		if err := os.WriteFile(fake, []byte(listedRowWrapper), 0o755); err != nil {
			return fmt.Errorf("writing the listing wrapper: %w", err)
		}
	}
	row["id"], row["sessionId"], row["kind"] = sessionID[:8], listedSessionID(s, sessionID), "background"
	data, err := json.Marshal(row)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(s.homeDir, ".claude", "jobs", sessionID[:8], "listed-row"), data, 0o600)
}

func theRunnerListsSessionAsWaitingOn(ctx context.Context, sessionID, waitingFor string) error {
	if err := listRow(ctx, sessionID, map[string]any{"state": "working", "pid": 4242, "status": "waiting", "waitingFor": waitingFor}); err != nil {
		return err
	}
	return nothingInFlight(getState(ctx), sessionID[:8])
}

// nothingInFlight has the job state of the job short say that no subagent and
// nothing else runs beside the turn. Claude Code writes that at every dialog,
// and the watcher takes a job state without it as one it can't judge.
func nothingInFlight(s *testState, short string) error {
	path := filepath.Join(s.homeDir, ".claude", "jobs", short, "state.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("%s doesn't parse: %w", path, err)
	}
	doc["inFlight"] = map[string]any{"tasks": 0, "queued": 0, "kinds": []string{}, "drainableMonitors": 0}
	if data, err = json.Marshal(doc); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

// theStatusRecordReadsWaitingOn writes Claude Code's per-process status
// record, <harness home>/sessions/<pid>.json, for the pid the waiting row
// lists (4242), naming the session and reading status waiting with
// waitingFor, the way the harness writes it while a dialog stands.
func theStatusRecordReadsWaitingOn(ctx context.Context, sessionID, waitingFor string) error {
	s, _, err := observeState(ctx)
	if err != nil {
		return err
	}
	return writeStatusRecord(s, 4242, sessionID, waitingFor)
}

// writeStatusRecord writes the status record of process pid, which stands on
// the dialog waitingFor names since now, with no terminal attached. Claude Code
// gives that time in milliseconds.
func writeStatusRecord(s *testState, pid int, sessionID, waitingFor string) error {
	dir := filepath.Join(s.homeDir, ".claude", "sessions")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(map[string]any{"pid": pid, "sessionId": sessionID, "status": "waiting",
		"waitingFor": waitingFor, "statusUpdatedAt": time.Now().UnixMilli(), "unwatched": true})
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d.json", pid)), data, 0o600)
}

func theRunnerListsSessionAsStopped(ctx context.Context, sessionID string) error {
	return listRow(ctx, sessionID, map[string]any{"state": "stopped"})
}

func daemonLogPath(s *testState) string {
	return filepath.Join(s.homeDir, ".claude", "daemon.log")
}

// theDaemonLogSettlesSession appends the runner's settle line for the
// session's job to the daemon log.
func theDaemonLogSettlesSession(ctx context.Context, sessionID, how string) error {
	s, _, err := observeState(ctx)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(daemonLogPath(s), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = fmt.Fprintf(f, "[2026-11-30T10:00:00.000Z] [bg] bg settled %s (%s)\n", sessionID[:8], how)
	return err
}

// theDaemonLogCantBeRead puts a directory where the daemon log goes: it
// exists, and it isn't a file the watcher will read.
func theDaemonLogCantBeRead(ctx context.Context) error {
	s, _, err := observeState(ctx)
	if err != nil {
		return err
	}
	return os.MkdirAll(daemonLogPath(s), 0o700)
}

// sessionLeftAnErrorTranscript writes the session's transcript ending on the
// line the runner writes in a reply's place when a request fails.
func sessionLeftAnErrorTranscript(ctx context.Context, sessionID, kind string) error {
	s, _, err := observeState(ctx)
	if err != nil {
		return err
	}
	inst, err := markerInstance(s, sessionID)
	if err != nil {
		return err
	}
	path := s.transcriptPath(inst, sessionID)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	body := `{"type":"user","message":{"role":"user","content":"run the tests"}}` + "\n" +
		`{"type":"assistant","isApiErrorMessage":true,"error":"` + kind + `","message":{"role":"assistant","model":"<synthetic>","stop_reason":"stop_sequence","content":[{"type":"text","text":"request failed"}]}}` + "\n"
	return os.WriteFile(path, []byte(body), 0o600)
}

// theLastReadingIs reads `niwa observe log` and checks the session's last
// reading's state and would-have action.
func theLastReadingIs(ctx context.Context, sessionID, state, would string) error {
	s, _, err := observeState(ctx)
	if err != nil {
		return err
	}
	if err := runNiwa(s, s.workspaceRoot, "niwa observe log"); err != nil {
		return err
	}
	if s.exitCode != 0 {
		return fmt.Errorf("niwa observe log exited %d: %s", s.exitCode, s.stderr)
	}
	var last map[string]any
	for _, l := range strings.Split(strings.TrimSpace(s.stdout), "\n") {
		var m map[string]any
		if json.Unmarshal([]byte(l), &m) == nil && m["kind"] == "session" && m["session"] == sessionID {
			last = m
		}
	}
	if last == nil {
		return fmt.Errorf("the record has no reading of session %s:\n%s", sessionID, s.stdout)
	}
	if last["state"] != state || last["would"] != would {
		return fmt.Errorf("the last reading of session %s has state %v and would %v, want %q and %q", sessionID, last["state"], last["would"], state, would)
	}
	return nil
}
