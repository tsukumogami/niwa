package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/testutil/claudestub"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The stopped-worker tests drive retask against a worker Claude Code lists
// with no live process and whose job state reads stopped: the worker niwa
// stop leaves, or one stopped from its prompt. Retask wakes it in place
// unless the transcript, a stop note or the job state says a person is being
// asked something.

// transcript line builders. Each returns one JSON line of the shape Claude
// Code writes, holding only the fields the readers decode.

// tAssistantEnd is an assistant reply that ended the turn on its own.
func tAssistantEnd(model string) string {
	return tLine(map[string]any{
		"type":    "assistant",
		"message": map[string]any{"model": model, "stop_reason": "end_turn", "content": []any{map[string]any{"type": "text", "text": "done"}}},
	})
}

// tToolUse is an assistant line calling one tool.
func tToolUse(model, id, name string) string {
	return tLine(map[string]any{
		"type": "assistant",
		"message": map[string]any{"model": model, "stop_reason": "tool_use", "content": []any{
			map[string]any{"type": "tool_use", "id": id, "name": name, "input": map[string]any{}},
		}},
	})
}

// tToolResult is the user line carrying a tool's result.
func tToolResult(id, text string) string {
	return tLine(map[string]any{
		"type": "user",
		"message": map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "tool_result", "tool_use_id": id, "content": text},
		}},
	})
}

// tUserPrompt is a person's prompt line.
func tUserPrompt(text string) string {
	return tLine(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": text}})
}

func tLine(v map[string]any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// writeTranscriptLines replaces the worker's transcript with lines.
func (rf *retaskFixture) writeTranscriptLines(t *testing.T, lines ...string) {
	t.Helper()
	p := sessionattach.TranscriptPath(rf.home, rf.instancePath(), resumeTestSessionID)
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// setJobFields merges fields into the worker's job state, as Claude Code
// would have left them.
func (rf *retaskFixture) setJobFields(t *testing.T, fields map[string]any) {
	t.Helper()
	p := filepath.Join(rf.home, ".claude", "jobs", retaskTestShort, "state.json")
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	doc := map[string]any{}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	for k, v := range fields {
		doc[k] = v
	}
	if err := rf.stub.WriteJobState(retaskTestShort, doc); err != nil {
		t.Fatal(err)
	}
}

// askText is the text of the question a needsAsk carries in these tests; no
// output may hold it.
const askText = "Which of the two schemas should the migration keep?"

// withNeedsAsk is the needsAsk a worker that asked a question in prose and
// was then stopped keeps in its job state (measured on Claude Code 2.1.335).
var withNeedsAsk = map[string]any{"needsAsk": map[string]any{"id": "ask-1", "text": askText}}

// stoppedWorker is the setup of a worker niwa stop left: listed, no process,
// job state stopped.
func stoppedWorker(_ *retaskFixture, s *retaskSetup) {
	s.Session.Alive = false
	s.Session.State = "stopped"
}

// TestRetaskWakesStoppedWorker: a listed worker with no live process, whose
// job state reads stopped and whose transcript ends on a clean end_turn, is
// woken in place under the same session id and short id, and its saved
// options equal the launch record's after the wake.
func TestRetaskWakesStoppedWorker(t *testing.T) {
	rf := newRetaskFixture(t, stoppedWorker)
	rf.writeTranscriptLines(t,
		tUserPrompt("first task"),
		tAssistantEnd("claude-opus-5-5"),
	)
	stdout, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
	if err != nil {
		t.Fatalf("retask of a stopped worker: %v\nstderr:\n%s", err, stderr)
	}
	calls := rf.stubCalls(t)
	stops, rms, wakes := actionCount(calls)
	if stops != 0 || rms != 0 || wakes != 1 {
		t.Fatalf("stub log holds %d stop, %d rm and %d wake calls, want 0, 0 and 1:\n%s", stops, rms, wakes, claudestub.Quote(calls))
	}
	want := []string{"--bg", "--resume", resumeTestSessionID, "--", retaskTestPrompt}
	if got := wakeCalls(calls)[0]; !slices.Equal(got, want) {
		t.Errorf("wake argv %q, want %q", got, want)
	}
	for _, w := range []string{resumeTestSessionID, "niwa sessions " + resumeTestInstance + " --last-message"} {
		if !strings.Contains(stdout, w) {
			t.Errorf("stdout lacks %q:\n%s", w, stdout)
		}
	}
	if sid, err := rf.stub.SessionID(retaskTestShort); err != nil || sid != resumeTestSessionID {
		t.Errorf("short id %s names session %q (%v) after the wake, want %s", retaskTestShort, sid, err, resumeTestSessionID)
	}
	entries, err := rf.stub.JobEntries()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0] != retaskTestShort {
		t.Errorf("job entries %q after the wake, want only %s", entries, retaskTestShort)
	}
	opts, err := readSavedOptions(filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "jobs"), resumeTestSessionID)
	if err != nil {
		t.Fatalf("reading the saved options after the wake: %v", err)
	}
	if !slices.Equal(opts, recordRespawn(rf.rec)) {
		t.Errorf("saved options %q after the wake, want the record's %q", opts, recordRespawn(rf.rec))
	}
	if got := rf.transcriptPrompts(t, resumeTestSessionID); !slices.Contains(got, retaskTestPrompt) {
		t.Errorf("transcript prompts %q, want %s among them", got, retaskTestPrompt)
	}
}

// TestRetaskBusyNoProcessWithStopNoteWakes: a worker left stopped by an
// earlier retask whose wake started a copy keeps a job state that reads busy
// (working, active) while the listing shows no pid and no status. It carries
// retask's own stop note, so it is a stopped worker with an entry: retask wakes
// it in place, with or without --interrupt, and runs no stop.
func TestRetaskBusyNoProcessWithStopNoteWakes(t *testing.T) {
	for _, tc := range []struct {
		name      string
		interrupt bool
	}{
		{"plain", false},
		{"interrupt", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rf := newRetaskFixture(t, func(_ *retaskFixture, s *retaskSetup) {
				s.Session.Alive = false
				s.Session.Status = ""
				s.Session.State = "working"
				s.Session.Tempo = "active"
			})
			claudeSessionsDir(t)
			if err := workspace.WriteStopNote(rf.root, workspace.StopNote{
				SessionID:  resumeTestSessionID,
				PriorClass: "busy",
			}); err != nil {
				t.Fatal(err)
			}
			run := rf.run
			if tc.interrupt {
				run = rf.runInterrupt
			}
			_, stderr, err := run(t, resumeTestInstance, retaskTestPrompt)
			if err != nil {
				t.Fatalf("retask of a busy-reading worker with no process and a stop note: %v\nstderr:\n%s", err, stderr)
			}
			calls := rf.stubCalls(t)
			stops, _, wakes := actionCount(calls)
			if stops != 0 || wakes != 1 {
				t.Fatalf("stub log holds %d stop and %d wake calls, want 0 and 1:\n%s", stops, wakes, claudestub.Quote(calls))
			}
			if got := wakeCalls(calls)[0]; slices.Contains(got, "--interrupt") {
				t.Errorf("wake argv %q carries a flag, want none", got)
			}
		})
	}
}
