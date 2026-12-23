package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A manager reads what its worker said last with niwa sessions <target>
// --last-message, where it ran claude logs before.

// lastMessageTranscript is a Claude Code transcript whose last main-chain
// assistant message is "final" spread over two entries of one message, with
// a tool call between them, an earlier message before it and a subagent's
// message after it.
const lastMessageTranscript = `{"type":"user","turnOrigin":"human","timestamp":"2026-03-04T05:00:00Z","message":{"role":"user","content":"start"}}
{"type":"assistant","timestamp":"2026-03-04T05:01:00Z","message":{"id":"msg_1","role":"assistant","content":[{"type":"text","text":"an earlier message"}]}}
{"type":"user","timestamp":"2026-03-04T05:02:00Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]}}
{"type":"assistant","timestamp":"2026-03-04T05:03:00Z","message":{"id":"msg_2","role":"assistant","content":[{"type":"thinking","thinking":"hidden thought"}]}}
{"type":"assistant","timestamp":"2026-03-04T05:03:01Z","message":{"id":"msg_2","role":"assistant","content":[{"type":"text","text":"final part one"}]}}
{"type":"assistant","timestamp":"2026-03-04T05:03:02Z","message":{"id":"msg_2","role":"assistant","content":[{"type":"tool_use","id":"t2","name":"Bash","input":{"command":"ls"}}]}}
{"type":"assistant","timestamp":"2026-03-04T05:03:03Z","message":{"id":"msg_2","role":"assistant","content":[{"type":"text","text":"final part two\u001b[31m"}]}}
{"type":"assistant","isSidechain":true,"timestamp":"2026-03-04T05:04:00Z","message":{"id":"msg_3","role":"assistant","content":[{"type":"text","text":"a subagent's message"}]}}
`

func TestSessionsLastMessagePrintsTheLastAssistantText(t *testing.T) {
	f := newModeFixture(t, "auto")
	f.writeTranscript(t, lastMessageTranscript)
	out, _, err := runSessionsCommand(t, modeTestSession, "--workspace", f.root, "--last-message")
	if err != nil {
		t.Fatalf("sessions --last-message: %v", err)
	}
	for _, want := range []string{"final part one", "final part two"} {
		if !strings.Contains(out, want) {
			t.Errorf("output %q lacks %q", out, want)
		}
	}
	for _, not := range []string{"an earlier message", "a subagent's message", "hidden thought", "\x1b"} {
		if strings.Contains(out, not) {
			t.Errorf("output %q holds %q", out, not)
		}
	}
}

func TestSessionsLastMessageJSON(t *testing.T) {
	f := newModeFixture(t, "auto")
	f.writeTranscript(t, lastMessageTranscript)
	out, _, err := runSessionsCommand(t, modeTestSession, "--workspace", f.root, "--last-message", "--json")
	if err != nil {
		t.Fatalf("sessions --last-message --json: %v", err)
	}
	if !strings.HasPrefix(out, `{"schema":"niwa.session.message/v1",`) {
		t.Fatalf("not a message document with schema first: %q", out)
	}
	var doc struct {
		Session struct {
			SessionID string `json:"session_id"`
		} `json:"session"`
		At   string `json:"at"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Session.SessionID != modeTestSession || doc.At != "2026-03-04T05:03:03Z" {
		t.Errorf("document = %+v", doc)
	}
	if !strings.Contains(doc.Text, "final part one") || !strings.Contains(doc.Text, "final part two") || strings.Contains(doc.Text, "earlier") {
		t.Errorf("text = %q", doc.Text)
	}
}

func TestSessionsLastMessageRefusesWithoutAMessage(t *testing.T) {
	for _, tc := range []struct {
		name, body, reason string
	}{
		{"no transcript", "", "no-transcript"},
		{"no assistant message", `{"type":"user","turnOrigin":"human","timestamp":"2026-03-04T05:00:00Z","message":{"role":"user","content":"start"}}` + "\n", "no-message"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newModeFixture(t, "auto")
			if tc.body != "" {
				f.writeTranscript(t, tc.body)
			}
			out, _, err := runSessionsCommand(t, modeTestSession, "--workspace", f.root, "--last-message", "--json")
			if err == nil {
				t.Fatalf("want a refusal, got %q", out)
			}
			var doc clidoc.Refusal
			if jerr := json.Unmarshal([]byte(out), &doc); jerr != nil {
				t.Fatalf("not a refusal document: %q", out)
			}
			if doc.Reason != tc.reason {
				t.Errorf("reason = %q, want %q (%s)", doc.Reason, tc.reason, doc.Detail)
			}
		})
	}
}

// --last-message reads only a target's transcript; the listing has none.
func TestSessionsLastMessageNeedsATarget(t *testing.T) {
	sessionsHome(t)
	if _, _, err := runSessionsCommand(t, "--last-message"); err == nil {
		t.Fatal("want a usage refusal for --last-message with no target")
	}
}

// A failed on-reap run says what finishes the removal: the session is
// already gone, a later niwa reap runs the command again, and niwa sessions
// lists the session until a run succeeds. The run that reaches the limit
// says it was the last.
func TestOnReapFailureSaysWhatFinishesTheRemoval(t *testing.T) {
	root := setupHookWorkspace(t, true)
	appendOnReapConfig(t, root, "command = \"sleep 10\"\ntimeout = \"1s\"")
	var buf bytes.Buffer
	step := removalpass.NewOnReapStep(root, &buf)
	step.Settle(workspace.SessionMapping{SessionID: reapDeadSessionID})
	warnings := onReapWarnings(buf.String())
	if len(warnings) != 1 {
		t.Fatalf("output = %q, want one warning", buf.String())
	}
	for _, want := range []string{"timed out after 1s", "niwa reap", "niwa sessions"} {
		if !strings.Contains(warnings[0], want) {
			t.Errorf("warning %q lacks %q", warnings[0], want)
		}
	}

	buf.Reset()
	step = removalpass.NewOnReapStep(root, &buf)
	step.Settle(workspace.SessionMapping{SessionID: reapDeadSessionID, OnReapFailures: removalpass.OnReapFailureLimit - 1})
	if strings.Contains(onReapWarnings(buf.String())[0], "niwa reap") {
		t.Errorf("the last run's warning %q sends the reader to a later reap", buf.String())
	}
}

// TestLastMessageTextDropsInvisibleCharacters checks that the text niwa
// sessions --last-message prints keeps no character a reader can't see:
// zero-width and tag characters, a byte order mark, bidi controls and C0 or
// C1 controls go, and the line and paragraph separators become newlines.
func TestLastMessageTextDropsInvisibleCharacters(t *testing.T) {
	in := "a\u200bb\u200dc\ufeffd\U000E0041e\u202ef\x1b[0mg\u0085h\u2028i\u2029j\tk\nl"
	want := "abcdef[0mgh\ni\nj\tk\nl"
	if got := cleanMessageText(in); got != want {
		t.Errorf("cleanMessageText(%q) = %q, want %q", in, got, want)
	}
}
