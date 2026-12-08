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

// The steps of session-watcher-decision.feature: the decision lines a pass
// writes for a session standing on a dialog, and the state the observer keeps
// for it under ~/.niwa/observer/unstick/.

func registerObserveDecisionSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^the session watcher's next pass decides "([^"]*)" with reason "([^"]*)" for session "([^"]*)" on "([^"]*)"$`, theNextPassDecides)
	ctx.Step(`^the session watcher keeps the first-seen time of the session's first decision for session "([^"]*)", readable by its owner only$`, theWatcherKeepsFirstSeen)
}

// sessionDecisions reads `niwa observe log` and returns the newest decision
// line for the session that a pass after the restart wrote, the first
// decision line the log holds for the session, and the log's output.
func sessionDecisions(s *testState, o *observeScenario, sessionID string) (newest, first map[string]any, out string, err error) {
	if err := runNiwa(s, s.workspaceRoot, "niwa observe log"); err != nil {
		return nil, nil, "", err
	}
	if s.exitCode != 0 {
		return nil, nil, "", fmt.Errorf("niwa observe log exited %d: %s", s.exitCode, s.stderr)
	}
	passes := 0
	for _, l := range strings.Split(strings.TrimSpace(s.stdout), "\n") {
		if l == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			return nil, nil, "", fmt.Errorf("niwa observe log printed a line that isn't JSON: %q", l)
		}
		switch m["kind"] {
		case "pass":
			passes++
		case "decision":
			// A pass's decision lines follow its pass line in the log.
			if m["session"] != sessionID {
				continue
			}
			if first == nil {
				first = m
			}
			if passes > o.passesBefore {
				newest = m
			}
		}
	}
	return newest, first, s.stdout, nil
}

// theNextPassDecides waits up to thirty seconds for a pass after the restart
// to print a decision line for the session, and checks its class, decision
// and reason. It keeps the time of the session's first decision line, the
// first pass that classed it on the dialog.
func theNextPassDecides(ctx context.Context, decision, reason, sessionID, class string) error {
	s, o, err := observeState(ctx)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		d, first, out, err := sessionDecisions(s, o, sessionID)
		if err != nil {
			return err
		}
		if d != nil {
			if d["decision"] != decision || d["reason"] != reason || d["class"] != class {
				return fmt.Errorf("the pass after the restart decided %v for session %s, want %q, %q on %q:\n%s", d, sessionID, decision, reason, class, out)
			}
			o.decisionAt, _ = first["t"].(string)
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("no pass after the restart decided for session %s within thirty seconds:\n%s", sessionID, out)
		}
		time.Sleep(300 * time.Millisecond)
	}
}

// theWatcherKeepsFirstSeen reads the session's unstick state and checks its
// schema, that its first_seen is the time of the session's first decision
// line (the first pass over the dialog), and that only its owner can reach
// it.
func theWatcherKeepsFirstSeen(ctx context.Context, sessionID string) error {
	s, o, err := observeState(ctx)
	if err != nil {
		return err
	}
	path := filepath.Join(s.homeDir, ".niwa", "observer", "unstick", sessionID+".json")
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("no unstick state for session %s: %w", sessionID, err)
	}
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		return fmt.Errorf("the unstick state %s has mode %04o, which others can reach", path, perm)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var st struct {
		Schema    string `json:"schema"`
		FirstSeen string `json:"first_seen"`
	}
	if err := json.Unmarshal(data, &st); err != nil {
		return fmt.Errorf("the unstick state %s doesn't parse: %w", path, err)
	}
	if st.Schema != "niwa.observe.unstick/v1" {
		return fmt.Errorf("the unstick state has schema %q", st.Schema)
	}
	seen, err1 := time.Parse(time.RFC3339Nano, st.FirstSeen)
	at, err2 := time.Parse(time.RFC3339Nano, o.decisionAt)
	if err1 != nil || err2 != nil || !seen.Equal(at) {
		return fmt.Errorf("first_seen %q, want the first decision's pass time %q", st.FirstSeen, o.decisionAt)
	}
	return nil
}
