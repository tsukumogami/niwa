package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

// The tests here cover the rule that a retask wake carries a Claude
// session's authority block only when it changed since the session last saw
// it: the wake reads the session's transcript, and a block that is already in
// the session's context since its last compaction is left out.

// seenTranscript writes a transcript of lines, written the way Claude Code
// writes them, and returns its path.
func seenTranscript(t *testing.T, lines ...any) string {
	t.Helper()
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	for _, l := range lines {
		if err := enc.Encode(l); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(t.TempDir(), dispatchTestSessionID+".jsonl")
	if err := os.WriteFile(path, b.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// seenPrompt is the main-chain user line a prompt makes.
func seenPrompt(text string) map[string]any {
	return map[string]any{"type": "user", "isSidechain": false, "message": map[string]any{"role": "user", "content": text}}
}

// seenHookContext is the attachment line a SessionStart hook's added context
// makes.
func seenHookContext(text string) map[string]any {
	return map[string]any{"type": "attachment", "isSidechain": false, "attachment": map[string]any{"type": "hook_additional_context", "content": []string{text}}}
}

// seenReply is the assistant line that ends a turn.
var seenReply = map[string]any{"type": "assistant", "isSidechain": false, "message": map[string]any{"role": "assistant", "stop_reason": "end_turn", "content": []any{map[string]any{"type": "text", "text": "done"}}}}

// seenCompaction is the line a compaction writes.
var seenCompaction = map[string]any{"type": "system", "subtype": "compact_boundary", "isSidechain": false, "content": "Conversation compacted"}

// TestRetaskWakeLeavesOutABlockTheSessionHolds: a session whose transcript
// already holds its current block, from the launch prompt or from the hook,
// is woken with the task alone. The wake still leaves the marker, so a build
// that fires the resume hook on the wake adds no block either.
func TestRetaskWakeLeavesOutABlockTheSessionHolds(t *testing.T) {
	for name, line := range map[string]func(block string) map[string]any{
		"launch prompt": func(block string) map[string]any { return seenPrompt(block + "\nfirst task") },
		"hook context":  func(block string) map[string]any { return seenHookContext("layout\n\n" + block) },
	} {
		t.Run(name, func(t *testing.T) {
			root, inst, _ := hookDispatch(t, r8aExample)
			block := sessionAuthorityBlock(root, inst, dispatchTestSessionID)
			if block == "" {
				t.Fatal("the dispatched session has no block")
			}
			transcript := seenTranscript(t, line(block), seenReply)
			if got := claudeWakeWith(t, root, inst, transcript, retaskBlockTask); got != retaskBlockTask {
				t.Fatalf("a wake of a session that holds its unchanged block sent\n%q\nwant the task alone", got)
			}
			if text := hookContext(t, inst, dispatchTestSessionID, "resume"); strings.Contains(text, authority.BlockHeader) {
				t.Errorf("the resume hook printed the block on a wake that left it out:\n%s", text)
			}
		})
	}
}

// TestRetaskWakeSendsAChangedBlock: the block goes ahead of the task when the
// session's transcript holds no copy of it as it reads now: a grant that
// changed since the session saw it, a record that no longer reads, a block
// seen only before a compaction, and a transcript that isn't there.
func TestRetaskWakeSendsAChangedBlock(t *testing.T) {
	cases := map[string]func(t *testing.T, root, inst, block string) string{
		"grant changed since": func(t *testing.T, _, _, block string) string {
			old := strings.Replace(block, "\nLevel: ", "\nLevel: was-", 1)
			if old == block {
				t.Fatal("the block has no Level line to change")
			}
			return seenTranscript(t, seenPrompt(old+"\nfirst task"), seenReply)
		},
		"record no longer reads": func(t *testing.T, _, inst, block string) string {
			path := seenTranscript(t, seenPrompt(block+"\nfirst task"), seenReply)
			writeRawRecord(t, inst, "{broken")
			return path
		},
		"seen before a compaction": func(t *testing.T, _, _, block string) string {
			return seenTranscript(t, seenPrompt(block+"\nfirst task"), seenReply, seenCompaction, seenPrompt("summary"), seenReply)
		},
		"transcript missing": func(t *testing.T, _, _, _ string) string {
			return filepath.Join(t.TempDir(), "gone.jsonl")
		},
		"transcript unknown": func(*testing.T, string, string, string) string { return "" },
	}
	for name, transcript := range cases {
		t.Run(name, func(t *testing.T) {
			root, inst, _ := hookDispatch(t, r8aExample)
			path := transcript(t, root, inst, sessionAuthorityBlock(root, inst, dispatchTestSessionID))
			now := sessionAuthorityBlock(root, inst, dispatchTestSessionID)
			if got, want := claudeWakeWith(t, root, inst, path, retaskBlockTask), now+"\n"+retaskBlockTask; got != want {
				t.Errorf("the wake sent\n%q\nwant the block as it reads now ahead of the task\n%q", got, want)
			}
		})
	}
}
