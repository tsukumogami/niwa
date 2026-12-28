package removalpass_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/testutil/fixturews"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// line is one made-up transcript entry, with the labels Claude Code puts on
// typing, which a prompt niwa sends carries too.
type line struct {
	at   time.Time
	text string
}

// sentTurn is one record of a turn niwa retask sent, as its file holds it.
type sentTurn struct {
	At     time.Time         `json:"at"`
	By     map[string]string `json:"by"`
	SHA256 string            `json:"text_sha256"`
}

// woken is a stopped worker an agent's niwa retask woke an hour ago. A test
// changes one fact of it before it asks what holds the worker's instance.
type woken struct {
	w     *fixturews.Workspace
	now   time.Time
	at    time.Time // when retask wrote its ledger entry
	text  string    // what retask sent
	lines []line
	sent  []sentTurn
	job   map[string]any
}

// newWoken is a worker that did its task, was stopped, and was woken by a
// retask an identified agent session ran: niwa's ledger entry, the entry the
// resumed session's hook adds two seconds later, the turn four seconds after
// the first, and the record of what was sent. Its work is over.
func newWoken(t *testing.T) *woken {
	t.Helper()
	w := fixturews.New(t)
	w.Use(t)
	now := time.Now().UTC().Truncate(time.Second)
	at := now.Add(-time.Hour).Add(123456789 * time.Nanosecond)
	text := "Please also fix the \"second\" case in `parse`.\nThen push."
	k := &woken{w: w, now: now, at: at, text: text,
		lines: []line{{now.Add(-100 * time.Hour), "do the task"}, {at.Add(4 * time.Second), text}},
		sent:  []sentTurn{{At: at, By: agentCaller(w.Running.ID), SHA256: sum(text)}},
		job: map[string]any{
			"sessionId": w.Stopped.ID, "template": "bg", "state": "stopped", "cwd": w.Stopped.Dir,
			"name": "worker", "createdAt": fixturews.Created.Format(time.RFC3339),
		},
	}
	k.retask(t, at)
	k.hook(t, at.Add(2*time.Second))
	return k
}

func agentCaller(id string) map[string]string {
	return map[string]string{"kind": "agent", "session": id, "evidence": "its caller key"}
}

func sum(text string) string {
	s := sha256.Sum256([]byte(text))
	return hex.EncodeToString(s[:])
}

// retask writes niwa retask's own ledger entry.
func (k *woken) retask(t *testing.T, at time.Time) {
	t.Helper()
	if err := workspace.AppendSessionLedger(t.Context(), k.w.Root, k.w.Stopped.ID, "test", workspace.LedgerKindRetask, at); err != nil {
		t.Fatal(err)
	}
}

// hook writes the entry the hook of a resumed session writes, whoever resumed
// it.
func (k *woken) hook(t *testing.T, at time.Time) {
	t.Helper()
	if err := workspace.AppendOutsideResume(t.Context(), k.w.Root, k.w.Stopped.ID, "test", at, nil); err != nil {
		t.Fatal(err)
	}
}

// recordPath is where the records of sent turns are.
func (k *woken) recordPath() string {
	return filepath.Join(workspace.SessionStateDir(k.w.Root), k.w.Stopped.ID+".retask-turns")
}

// facts writes the transcript, the records and the job state, and reads the
// worker's facts as a removal pass does.
func (k *woken) facts(t *testing.T) []removal.SessionFacts {
	t.Helper()
	var body strings.Builder
	for _, l := range k.lines {
		body.WriteString(transcriptLine(t, l))
	}
	writeFile(t, k.w.TranscriptPath(k.w.Stopped), body.String())
	if k.sent != nil {
		writeFile(t, k.recordPath(), marshal(t, map[string]any{"session_id": k.w.Stopped.ID, "turns": k.sent}))
	}
	if k.job != nil {
		writeFile(t, k.w.JobPath(k.w.Stopped), marshal(t, k.job))
	}
	return k.read(t, context.Background())
}

// read reads the worker's facts from what is on disk.
func (k *woken) read(t *testing.T, ctx context.Context) []removal.SessionFacts {
	t.Helper()
	jobs, err := removal.ResolveJobsRoot(os.LookupEnv, k.w.Home)
	if err != nil {
		t.Fatal(err)
	}
	facts, read := removalpass.UnitSessionFacts(ctx, k.w.Root, k.w.Stopped.Dir, jobs, k.now, io.Discard)
	if !read || len(facts) != 1 {
		t.Fatalf("facts %+v, read %v; want the one session", facts, read)
	}
	return facts
}

// holds is what keeps the worker's instance.
func (k *woken) holds(t *testing.T) []removal.Check {
	t.Helper()
	return removal.SessionKeeps(k.facts(t), k.now)
}

func transcriptLine(t *testing.T, l line) string {
	t.Helper()
	return marshal(t, map[string]any{
		"type": "user", "isSidechain": false, "timestamp": l.at.Format(time.RFC3339Nano),
		"turnOrigin": "human", "promptSource": "typed", "origin": map[string]string{"kind": "human"},
		"message": map[string]string{"role": "user", "content": l.text},
	}) + "\n"
}

func marshal(t *testing.T, doc any) string {
	t.Helper()
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A worker an agent's niwa retask woke, whose work is over, is held by
// nothing.
func TestRetaskByAnAgentHoldsNothing(t *testing.T) {
	k := newWoken(t)
	if held := k.holds(t); len(held) != 0 {
		t.Errorf("the worker keeps its instance for 72 hours after that wake: %+v", held)
	}
}
