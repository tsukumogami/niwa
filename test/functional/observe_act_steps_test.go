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
	"github.com/tsukumogami/niwa/internal/testutil/claudestub"
)

// The steps of session-watcher-act.feature: an armed host's watcher getting
// a dispatched worker that stands on a permission prompt moving, through
// retask's path, against the copy-rule stub of Claude Code.

func registerObserveActSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^the copy-rule claude stub serves the session watcher too$`, theStubServesTheWatcher)
	ctx.Step(`^the retask worker stands on a permission prompt$`, theRetaskWorkerStandsOnAPermissionPrompt)
	ctx.Step(`^the retask worker stands on a permission prompt in a long transcript nobody typed in for 40 minutes$`, theWorkerStandsInALongTranscript)
	ctx.Step(`^the retask worker stands on a permission prompt in a long transcript with an undated prompt from a minute ago$`, theWorkerStandsAfterAnUndatedPrompt)
	ctx.Step(`^the worker's ledger holds an observe entry$`, theWorkersLedgerHoldsAnObserveEntry)
	ctx.Step(`^the worker was stopped and woken in place with the observer's message$`, theWorkerWasWokenWithTheObserversMessage)
	ctx.Step(`^the session watcher's next pass decides "([^"]*)" with reason "([^"]*)" for the retask worker on "([^"]*)"$`, theNextPassDecidesForTheWorker)
	ctx.Step(`^the session watcher is restarted with (\d+) minutes passed since the retask worker's dialog was first seen$`, theWatcherRestartsLaterForTheWorker)
	ctx.Step(`^the session watcher counts no act in the last hour$`, theWatcherCountsNoAct)
	ctx.Step(`^the session watcher notes when the retask worker's act was refused$`, theWatcherNotesTheRefusal)
}

// readUnstickFile reads the watcher's file for id, a session or the host,
// under ~/.niwa/observer/unstick/ into v.
func readUnstickFile(home, id string, v any) error {
	path := filepath.Join(home, ".niwa", "observer", "unstick", id+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, v); err != nil {
		return fmt.Errorf("%s doesn't parse: %w", path, err)
	}
	return nil
}

// theWatcherCountsNoAct reads the host's history of acts. The file is there
// because an act began; one refused before the stop is taken out again.
func theWatcherCountsNoAct(ctx context.Context) error {
	s, _, err := retaskState(ctx)
	if err != nil {
		return err
	}
	var host struct {
		Acts []time.Time `json:"acts"`
	}
	if err := readUnstickFile(s.homeDir, "host", &host); err != nil {
		return err
	}
	if len(host.Acts) != 0 {
		return fmt.Errorf("the host's history holds acts at %v, want none", host.Acts)
	}
	return nil
}

// theWatcherNotesTheRefusal checks the worker's state holds the time its act
// was refused, which the wait before the next try counts from.
func theWatcherNotesTheRefusal(ctx context.Context) error {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	var st struct {
		RefusedAt time.Time `json:"refused_at"`
	}
	if err := readUnstickFile(s.homeDir, rs.sessionID, &st); err != nil {
		return err
	}
	if st.RefusedAt.IsZero() {
		return fmt.Errorf("the worker's state doesn't say when its act was refused")
	}
	return nil
}

func theNextPassDecidesForTheWorker(ctx context.Context, decision, reason, class string) error {
	_, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	return theNextPassDecides(ctx, decision, reason, rs.sessionID, class)
}

func theWatcherRestartsLaterForTheWorker(ctx context.Context, minutes int) error {
	_, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	return theWatcherRestartsLater(ctx, minutes, rs.sessionID)
}

// observerMessageStart is how the observer's fixed wake message begins.
const observerMessageStart = "niwa's observer stopped this session because a dialog stood with nobody there to answer it."

// theStubServesTheWatcher puts wrappers in front of the stub's claude and
// koto that carry the stub's state and log paths themselves. The watcher
// runs with an environment of its own that drops FAKE_CLAUDE_STATE and
// FAKE_CLAUDE_LOG, and its acting runs both programs.
func theStubServesTheWatcher(ctx context.Context) (context.Context, error) {
	_, rs, err := retaskState(ctx)
	if err != nil {
		return ctx, err
	}
	for _, name := range []string{"claude", "koto"} {
		path := filepath.Join(rs.stub.BinDir, name)
		real := path + "-stub.sh"
		if err := os.Rename(path, real); err != nil {
			return ctx, err
		}
		wrapper := fmt.Sprintf("#!/bin/sh\nFAKE_CLAUDE_STATE=%s\nFAKE_CLAUDE_LOG=%s\nexport FAKE_CLAUDE_STATE FAKE_CLAUDE_LOG\nexec /bin/sh %s \"$@\"\n",
			shellQuote(rs.stub.State), shellQuote(rs.stub.Log), shellQuote(real))
		if err := os.WriteFile(path, []byte(wrapper), 0o755); err != nil {
			return ctx, err
		}
	}
	return ctx, nil
}

// theRetaskWorkerStandsOnAPermissionPrompt makes the dispatched worker stand
// on a permission prompt, and ends its transcript on the tool call the prompt
// is for.
func theRetaskWorkerStandsOnAPermissionPrompt(ctx context.Context) error {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	if err := standOnAPermissionPrompt(s, rs); err != nil {
		return err
	}
	path := s.transcriptPath(rs.instancePath, rs.sessionID)
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString(`{"type":"assistant","uuid":"turn-tool","message":{"role":"assistant","stop_reason":"tool_use","content":[{"type":"tool_use","id":"toolu_1","name":"Bash","input":{}}]}}` + "\n")
	return err
}

// standOnAPermissionPrompt has the worker's listing row, its job state and its
// process's status record all say that it waits on a permission prompt, as
// Claude Code does. The watcher acts on no prompt they disagree on.
func standOnAPermissionPrompt(s *testState, rs *retaskScenario) error {
	if err := rs.stub.SetWaitingOn(rs.handle, "permission prompt"); err != nil {
		return err
	}
	if err := nothingInFlight(s, rs.handle); err != nil {
		return err
	}
	pid, err := rs.stub.Pid(rs.handle)
	if err != nil {
		return err
	}
	return writeStatusRecord(s, pid, rs.sessionID, "permission prompt")
}

func theWorkerStandsInALongTranscript(ctx context.Context) error {
	return standInALongTranscript(ctx, "")
}

// theWorkerStandsAfterAnUndatedPrompt has a prompt that carries no time right
// before the tool call, which was written a minute ago. niwa can't place the
// prompt, and takes that minute as the latest it may be from.
func theWorkerStandsAfterAnUndatedPrompt(ctx context.Context) error {
	return standInALongTranscript(ctx, `{"type":"user","uuid":"turn-undated","origin":{"kind":"human"},"message":{"role":"user","content":"go on"}}`+"\n")
}

// longTranscriptBytes is more than the 8 MiB of a transcript niwa reads, so the
// start of the one it is written to is out of reach.
const longTranscriptBytes = 9 << 20

// standInALongTranscript makes the dispatched worker stand on a permission
// prompt, and replaces its transcript with one whose only prompt with a time
// is three hours old and lies beyond what niwa reads. Lines 40 minutes old fill
// what it does read, then come before and the tool call the prompt is for,
// written a minute ago where before isn't empty and 40 minutes ago otherwise.
func standInALongTranscript(ctx context.Context, before string) error {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	if err := standOnAPermissionPrompt(s, rs); err != nil {
		return err
	}
	now := time.Now().UTC()
	quiet, last := now.Add(-40*time.Minute), now.Add(-40*time.Minute)
	if before != "" {
		last = now.Add(-time.Minute)
	}
	stamp := func(at time.Time) string { return at.Format(time.RFC3339Nano) }
	fill := fmt.Sprintf(`{"type":"assistant","timestamp":%q,"message":{"role":"assistant","content":[{"type":"text","text":%q}]}}`+"\n",
		stamp(quiet), strings.Repeat("a", 4000))
	body := fmt.Sprintf(`{"type":"user","uuid":"turn-first","timestamp":%q,"origin":{"kind":"human"},"message":{"role":"user","content":"TASK-ONE"}}`+"\n", stamp(now.Add(-3*time.Hour))) +
		strings.Repeat(fill, longTranscriptBytes/len(fill)) + before +
		fmt.Sprintf(`{"type":"assistant","uuid":"turn-tool","timestamp":%q,"message":{"role":"assistant","stop_reason":"tool_use","content":[{"type":"tool_use","id":"toolu_1","name":"Bash","input":{}}]}}`+"\n", stamp(last))
	path := s.transcriptPath(rs.instancePath, rs.sessionID)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		return err
	}
	return os.Chtimes(path, last, last)
}

// theWorkersLedgerHoldsAnObserveEntry reads the worker's session-state file
// for an observe entry, the record of the watcher's wake.
func theWorkersLedgerHoldsAnObserveEntry(ctx context.Context) error {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	path := filepath.Join(s.workspaceRoot, ".niwa-launch", "session-state", rs.sessionID+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("no session-state file for the worker: %w", err)
	}
	var st struct {
		Ledger []struct {
			At   time.Time `json:"at"`
			Kind string    `json:"kind"`
		} `json:"ledger"`
	}
	if err := json.Unmarshal(data, &st); err != nil {
		return fmt.Errorf("the session-state file doesn't parse: %w", err)
	}
	for _, e := range st.Ledger {
		if e.Kind == "observe" {
			return nil
		}
	}
	return fmt.Errorf("the worker's ledger holds no observe entry: %s", data)
}

// theWorkerWasWokenWithTheObserversMessage checks the stub saw one stop and
// one wake of the worker's own session, and that the wake's prompt, the
// transcript's last, carries the observer's fixed message.
func theWorkerWasWokenWithTheObserversMessage(ctx context.Context) error {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	calls, err := rs.stub.Calls()
	if err != nil {
		return err
	}
	if n := claudestub.Count(calls, "stop", rs.handle); n != 1 {
		return fmt.Errorf("the stub saw %d stops of %s, want 1:\n%s", n, rs.handle, claudestub.Quote(calls))
	}
	if n := claudestub.Count(calls, "--bg", "--resume", rs.sessionID); n != 1 {
		return fmt.Errorf("the stub saw %d wakes of %s, want 1:\n%s", n, rs.sessionID, claudestub.Quote(calls))
	}
	prompts, err := rs.transcriptPrompts(s)
	if err != nil {
		return err
	}
	if len(prompts) == 0 || !strings.Contains(prompts[len(prompts)-1], observerMessageStart) {
		return fmt.Errorf("the worker's transcript holds %q, want it to end with the observer's message", prompts)
	}
	return nil
}
