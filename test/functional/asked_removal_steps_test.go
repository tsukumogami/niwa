package functional

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/cucumber/godog"
)

// Steps for a removal somebody asks for by name while a workflow run in the
// instance isn't finished. The run is a directory under the sandboxed home,
// outside the instance, and the pre-removal command answers for it as a
// workspace's own check would.

func registerAskedRemovalSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^an unfinished run "([^"]*)" the pre-removal command keeps its worker's instance for until the sessions ended$`, anUnfinishedRunKeepsTheInstance)
	ctx.Step(`^the unfinished run "([^"]*)" is as it was$`, theUnfinishedRunIsAsItWas)
	ctx.Step(`^the pre-removal command last heard the sessions ended as "([^"]*)"$`, thePreRemovalCommandLastHeard)
	ctx.Step(`^a session record niwa can't parse is in the workspace$`, aSessionRecordNiwaCantParse)
	ctx.Step(`^the session record niwa can't parse is removed$`, theSessionRecordNiwaCantParseIsRemoved)
}

// unfinishedRunFiles is what an unfinished run holds, and must still hold
// once its instance is removed.
var unfinishedRunFiles = map[string]string{
	"state": "implementation\n",
	"log":   "entry\nanalysis\nimplementation\n",
}

func runDir(s *testState, run string) string { return filepath.Join(s.homeDir, "runs", run) }

// sessionsEndedLog holds the NIWA_REMOVE_SESSIONS_ENDED of every ask, one
// bracketed value a line.
func sessionsEndedLog(s *testState) string { return filepath.Join(s.homeDir, "sessions-ended.log") }

func anUnfinishedRunKeepsTheInstance(ctx context.Context, run string) error {
	s := getState(ctx)
	if s == nil {
		return errors.New("no test state")
	}
	if err := os.MkdirAll(runDir(s, run), 0o755); err != nil {
		return err
	}
	for name, content := range unfinishedRunFiles {
		if err := os.WriteFile(filepath.Join(runDir(s, run), name), []byte(content), 0o644); err != nil {
			return err
		}
	}
	return writePreRemovalScript(s, fmt.Sprintf(`printf '[%%s]\n' "${NIWA_REMOVE_SESSIONS_ENDED-unset}" >> '%s'
if [ "${NIWA_REMOVE_SESSIONS_ENDED-}" != 1 ]; then
  echo "needed: session %s has an unfinished run"
  exit 1
fi
`, sessionsEndedLog(s), run))
}

func theUnfinishedRunIsAsItWas(ctx context.Context, run string) error {
	s := getState(ctx)
	if s == nil {
		return errors.New("no test state")
	}
	for name, want := range unfinishedRunFiles {
		got, err := os.ReadFile(filepath.Join(runDir(s, run), name))
		if err != nil {
			return err
		}
		if string(got) != want {
			return fmt.Errorf("the run's %s holds %q, want %q", name, got, want)
		}
	}
	return nil
}

func thePreRemovalCommandLastHeard(ctx context.Context, want string) error {
	s := getState(ctx)
	if s == nil {
		return errors.New("no test state")
	}
	data, err := os.ReadFile(sessionsEndedLog(s))
	if err != nil {
		return fmt.Errorf("the pre-removal command never ran: %w", err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if last := lines[len(lines)-1]; last != "["+want+"]" {
		return fmt.Errorf("the pre-removal command heard %q; want the last to be %q", lines, want)
	}
	return nil
}

// damagedSessionRecord is a session record cut off part way through.
func damagedSessionRecord(s *testState) string {
	return filepath.Join(s.workspaceRoot, ".niwa", "sessions", "dddddddd-dddd-4ddd-8ddd-dddddddddddd.json")
}

func aSessionRecordNiwaCantParse(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return errors.New("no test state")
	}
	// A workspace that never dispatched has no session records yet.
	if err := os.MkdirAll(filepath.Dir(damagedSessionRecord(s)), 0o700); err != nil {
		return err
	}
	return os.WriteFile(damagedSessionRecord(s), []byte(`{"session_id":`), 0o600)
}

func theSessionRecordNiwaCantParseIsRemoved(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return errors.New("no test state")
	}
	return os.Remove(damagedSessionRecord(s))
}
