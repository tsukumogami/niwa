package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/activity"
	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/testutil/claudestub"
	"github.com/tsukumogami/niwa/internal/workspace"
	"github.com/tsukumogami/niwa/internal/worktree"
)

// The tests of the record niwa retask keeps of the turn it sends: who asked for
// it and the digest of its text as Claude Code was handed it.

// retaskingAgent is an agent session niwa identified by its caller key.
var retaskingAgent = attribution.Attribution{Kind: attribution.Agent, Session: blockChildSession, Evidence: "its caller key"}

// retaskedBy places the caller of the test's retasks.
func retaskedBy(t *testing.T, by attribution.Attribution) {
	t.Helper()
	prev := retaskPlace
	t.Cleanup(func() { retaskPlace = prev })
	retaskPlace = func(string) attribution.Attribution { return by }
}

// sentText is the last wake's prompt as the stub was handed it, with everything
// niwa put around the task.
func (rf *retaskFixture) sentText(t *testing.T) string {
	t.Helper()
	text := ""
	for _, c := range rf.stubCalls(t) {
		if claudestub.HasPrefix(c, "--bg") {
			text = c[len(c)-1]
		}
	}
	if text == "" {
		t.Fatal("no wake carried a prompt")
	}
	return text
}

// recordedTurn is the one turn the worker's file holds.
func (rf *retaskFixture) recordedTurn(t *testing.T) workspace.RetaskTurn {
	t.Helper()
	turns, err := workspace.ReadRetaskTurns(rf.root, resumeTestSessionID)
	if err != nil {
		t.Fatalf("reading the retask's record: %v", err)
	}
	if len(turns) != 1 {
		t.Fatalf("the file holds %d turns, want the one the retask sent", len(turns))
	}
	return turns[0]
}

// assertAccountsFor fails unless the record accounts for text, stored as the
// woken session's turn: nothing a person may have typed is left.
func (rf *retaskFixture) assertAccountsFor(t *testing.T, turn workspace.RetaskTurn, text string) {
	t.Helper()
	var body []byte
	for _, l := range []struct {
		at   time.Time
		text string
	}{{turn.At.Add(-100 * time.Hour), "first task"}, {turn.At.Add(3 * time.Second), text}} {
		b, err := json.Marshal(map[string]any{
			"type": "user", "timestamp": l.at.UTC().Format(time.RFC3339Nano),
			"turnOrigin": "human", "promptSource": "typed",
			"origin":  map[string]any{"kind": "human"},
			"message": map[string]any{"role": "user", "content": l.text},
		})
		if err != nil {
			t.Fatal(err)
		}
		body = append(append(body, b...), '\n')
	}
	path := filepath.Join(t.TempDir(), "transcript.jsonl")
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	now := turn.At.Add(10 * time.Minute)
	res, err := activity.ReadBackTo(t.Context(), path, 0, now.Add(-72*time.Hour), now)
	if err != nil {
		t.Fatal(err)
	}
	st, err := workspace.ReadSessionState(rf.root, resumeTestSessionID)
	if err != nil {
		t.Fatal(err)
	}
	none := activity.Activity{State: activity.StateNone}
	person, unattributed, ok := sessionlist.ActivityApartFromRetasks(res, now, now.Add(-72*time.Hour), st, []workspace.RetaskTurn{turn})
	if !ok || person != none || unattributed != none {
		t.Errorf("apart from the retask's turn: person %+v, unattributed %+v, accounted for %v; want none, none, true", person, unattributed, ok)
	}
}

// TestRetaskRecordsTheTurnItSends: the record holds who asked, the time of the
// wake's ledger entry and the digest of the text as Claude Code was handed it,
// whatever niwa put in front of the task and whatever characters it has. It
// never holds the text.
func TestRetaskRecordsTheTurnItSends(t *testing.T) {
	const quoted = "Fix the \"second\" case in `parse`.\nThen push."
	for _, tc := range []struct {
		name   string
		prompt string
		mod    func(*retaskFixture, *retaskSetup)
		// before changes the fixture and returns text the prompt must carry
		// ahead of the task.
		before func(*testing.T, *retaskFixture) string
	}{
		{"a live worker", quoted, nil, func(*testing.T, *retaskFixture) string { return resumeLineStopped }},
		{"a stopped worker", quoted, stoppedWorker, func(*testing.T, *retaskFixture) string { return resumeLineWoken }},
		{"text that isn't ASCII", "Prüfe «naïve» → 東京, <b>&amp;</b> und 🙂\u2028weiter", stoppedWorker,
			func(*testing.T, *retaskFixture) string { return resumeLineWoken }},
		{"a worker whose last turns ran in a worktree", quoted, stoppedWorker, func(t *testing.T, rf *retaskFixture) string {
			wt := rf.addWorktree(t, "abcd1234", worktree.SessionStatusActive)
			rf.writeTranscriptLines(t,
				withCwd(t, tUserPrompt("first task"), rf.instancePath()),
				withCwd(t, tAssistantEnd("claude-opus-5-5"), wt),
			)
			return worktreeNote(wt, rf.instancePath(), rf.instancePath())
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rf := newRetaskFixture(t, tc.mod)
			ahead := tc.before(t, rf)
			retaskedBy(t, retaskingAgent)
			if _, stderr, err := rf.run(t, resumeTestInstance, tc.prompt); err != nil {
				t.Fatalf("retask: %v\n%s", err, stderr)
			}
			text := rf.sentText(t)
			if !strings.HasSuffix(text, ahead+tc.prompt) {
				t.Fatalf("the wake carried\n%q\nwant it to end with\n%q", text, ahead+tc.prompt)
			}
			turn := rf.recordedTurn(t)
			ledger := ledgerOf(t, rf.root, resumeTestSessionID)
			if len(ledger) != 1 || !ledger[0].At.Equal(turn.At) {
				t.Errorf("the record is dated %s, want the ledger entry's time: %+v", turn.At, ledger)
			}
			if turn.By != retaskingAgent {
				t.Errorf("the record names %+v, want %+v", turn.By, retaskingAgent)
			}
			if want := activity.TextDigest(text); turn.TextSHA256 != want {
				t.Errorf("the record's digest is %s, want that of the text sent, %s", turn.TextSHA256, want)
			}
			rf.assertAccountsFor(t, turn, text)

			path, err := workspace.RetaskTurnsPath(rf.root, resumeTestSessionID)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var doc struct {
				Turns []map[string]any `json:"turns"`
			}
			if err := json.Unmarshal(raw, &doc); err != nil {
				t.Fatal(err)
			}
			for _, m := range doc.Turns {
				for k := range m {
					if k != "at" && k != "by" && k != "text_sha256" {
						t.Errorf("the record holds %q beside the time, the caller and the digest", k)
					}
				}
			}
		})
	}
}

// TestRetaskRecordNamesItsCaller: a person's retask and one whose caller niwa
// couldn't place are recorded as what they are, so neither reads as an agent's.
func TestRetaskRecordNamesItsCaller(t *testing.T) {
	for _, by := range []attribution.Attribution{
		suitePerson,
		{Kind: attribution.Unknown, Evidence: "no controlling terminal"},
		{Kind: attribution.Agent, Evidence: "an agent ancestor"},
	} {
		t.Run(string(by.Kind)+" "+by.Evidence, func(t *testing.T) {
			rf := newRetaskFixture(t, stoppedWorker)
			retaskedBy(t, by)
			if _, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err != nil {
				t.Fatalf("retask: %v\n%s", err, stderr)
			}
			if turn := rf.recordedTurn(t); turn.By != by || turn.By.Identified() {
				t.Errorf("the record names %+v, want %+v, not an identified agent", turn.By, by)
			}
		})
	}
}

// TestOnlyRetaskRecordsItsTurn: a wake of niwa's own that goes through the same
// core leaves no record.
func TestOnlyRetaskRecordsItsTurn(t *testing.T) {
	rf := newRetaskFixture(t, nil)
	retaskedBy(t, retaskingAgent)
	res, err := retaskCore(context.Background(), ledgerWatchView(rf), retaskCaller{Kind: retaskCallerWatch, Prompt: retaskTestPrompt})
	if err != nil || res.Outcome != retaskDelivered {
		t.Fatalf("core = %+v, %v; want delivered", res, err)
	}
	if turns, err := workspace.ReadRetaskTurns(rf.root, resumeTestSessionID); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a watch continuation recorded %+v (%v), want no file", turns, err)
	}
}

// TestRetaskGoesOutWithoutItsRecord: a record that can't be written is said and
// stops nothing.
func TestRetaskGoesOutWithoutItsRecord(t *testing.T) {
	rf := newRetaskFixture(t, stoppedWorker)
	retaskedBy(t, retaskingAgent)
	path, err := workspace.RetaskTurnsPath(rf.root, resumeTestSessionID)
	if err != nil {
		t.Fatal(err)
	}
	// A folder that holds something can't be replaced by the file.
	if err := os.MkdirAll(filepath.Join(path, "in the way"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(workspace.SessionStateDir(rf.root), 0o700); err != nil {
		t.Fatal(err)
	}
	var said bytes.Buffer
	prev := retaskHookErrOut
	t.Cleanup(func() { retaskHookErrOut = prev })
	retaskHookErrOut = &said
	if _, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err != nil {
		t.Fatalf("retask: %v\n%s", err, stderr)
	}
	if text := rf.sentText(t); !strings.HasSuffix(text, retaskTestPrompt) {
		t.Errorf("the wake carried %q, want the task", text)
	}
	if !strings.Contains(said.String(), "couldn't be recorded") || strings.Contains(said.String(), retaskTestPrompt) {
		t.Errorf("stderr says %q, want that the record failed, without the task", said.String())
	}
}
