package sources

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// bookkeepingLines are made-up lines of each kind Claude Code writes beside
// the turns, by name. They have the fields its version 2.1.358 writes, except
// those named "odd": no version is known to write these, but the kinds aren't
// niwa's and can change.
func bookkeepingLines() map[string]string {
	const at = "2026-12-20T10:00:05Z"
	line := func(kind string, fields map[string]any) string {
		l := map[string]any{"type": kind, "sessionId": "s1"}
		for k, v := range fields {
			l[k] = v
		}
		return cl(l)
	}
	// What a request held: an earlier reply with a call no result follows.
	asked := map[string]any{"id": "msg_other", "role": "assistant", "model": "claude-opus-5-5", "stop_reason": "tool_use",
		"content": []any{map[string]any{"type": "tool_use", "id": "not-this-one", "name": "AskUserQuestion", "input": map[string]any{}}}}
	linked := map[string]any{"uuid": "u9", "parentUuid": "u8", "isSidechain": false, "timestamp": at, "version": "2.1.358"}
	with := func(more map[string]any) map[string]any {
		for k, v := range linked {
			more[k] = v
		}
		return more
	}
	return map[string]string{
		"bridge-session": line("bridge-session", map[string]any{"bridgeSessionId": "cse_fixture", "lastSequenceNum": 16}),
		"bridge-session with an owner": line("bridge-session", map[string]any{"bridgeSessionId": "cse_fixture", "lastSequenceNum": 16,
			"noHistoryBackfill": true, "ownerAccountUuid": "invented-account", "ownerOrganizationUuid": "invented-organization"}),
		"attachment":                        line("attachment", with(map[string]any{"attachment": map[string]any{"type": "invented"}})),
		"attachment with its rendered form": line("attachment", with(map[string]any{"attachment": map[string]any{"type": "invented"}, "rendered": "invented", "renderedRole": "user"})),
		"system":                            line("system", with(map[string]any{"subtype": "invented", "content": "invented"})),
		"system after a compaction": line("system", map[string]any{"subtype": "compact_boundary", "uuid": "u9", "parentUuid": nil, "logicalParentUuid": "u8",
			"compactMetadata": map[string]any{"trigger": "auto"}, "isSidechain": false, "timestamp": at, "version": "2.1.358"}),
		"call-started": line("call-started", map[string]any{"toolUseId": "t1", "name": "Bash", "input": map[string]any{"command": "invented"},
			"lastRowUuid": "u2", "promptUuid": "u1", "timestamp": at}),
		"api-request-blob with a list of content": line("api-request-blob", map[string]any{"hash": "h1", "message": map[string]any{"role": "assistant", "content": asked["content"]}}),
		"api-request-blob with text as content":   line("api-request-blob", map[string]any{"hash": "h1", "message": map[string]any{"role": "user", "content": "invented"}}),
		"odd api-request-blob, a whole reply":     line("api-request-blob", map[string]any{"hash": "h1", "message": asked}),
		"odd api-request-blob, a list":            line("api-request-blob", map[string]any{"hash": "h1", "message": []any{asked}}),
		"odd api-request-blob, a string":          line("api-request-blob", map[string]any{"hash": "h1", "message": cl(asked)}),
		"odd api-request-blob, other parts":       line("api-request-blob", map[string]any{"hash": "h1", "message": map[string]any{"id": 7, "model": nil, "content": map[string]any{"a": 1}}}),
		"a large api-request-blob": line("api-request-blob", map[string]any{"hash": "h1",
			"message": map[string]any{"role": "user", "content": strings.Repeat("x", 3*TailBytes)}}),
		"api-request": line("api-request", map[string]any{"account": "invented", "base": "h0", "cacheControl": map[string]any{}, "echoWireToolInputs": false,
			"id": "r1", "keep": 3, "params": map[string]any{}, "querySource": "invented", "requestDigest": "d1", "shapeHash": "h2", "tail": []any{"h1"},
			"thread": "main", "timestamp": at, "version": 1}),
		"api-request-route":   line("api-request-route", map[string]any{"credential": "invented", "provider": "invented"}),
		"api-request-shape":   line("api-request-shape", map[string]any{"hash": "h2"}),
		"tools-used":          line("tools-used", map[string]any{"tools": []any{"Bash"}}),
		"data-flow-records":   line("data-flow-records", map[string]any{"records": []any{}, "v": 1, "delta": true}),
		"queue-operation":     line("queue-operation", map[string]any{"operation": "enqueue", "timestamp": at, "content": "invented"}),
		"session-owner":       line("session-owner", map[string]any{"owner": "invented"}),
		"permission-mode":     line("permission-mode", map[string]any{"permissionMode": "default"}),
		"mode":                line("mode", map[string]any{"mode": "normal"}),
		"custom-title":        line("custom-title", map[string]any{"customTitle": "invented"}),
		"agent-name":          line("agent-name", map[string]any{"agentName": "invented"}),
		"atis-latch":          line("atis-latch", map[string]any{"value": true}),
		"last-prompt":         line("last-prompt", map[string]any{"lastPrompt": "invented", "leafUuid": "u2"}),
		"pr-link":             line("pr-link", map[string]any{"prNumber": 7, "prRepository": "invented/invented", "prUrl": "https://example.invalid/7", "timestamp": at}),
		"history-suppression": line("history-suppression", map[string]any{"cause": "invented", "ts": 7}),
		"file-history-delta":  cl(map[string]any{"type": "file-history-delta", "messageId": "m1", "timestamp": at}),
		"file-history-snapshot": cl(map[string]any{"type": "file-history-snapshot", "messageId": "m1", "timestamp": at,
			"snapshot": map[string]any{}, "isSnapshotUpdate": false}),
		"odd kind niwa doesn't know": line("invented-kind", map[string]any{"message": 7, "isMeta": "invented", "isSidechain": 7}),
	}
}

// TestBookkeepingLinesHideNoCall: a line of any kind but user and assistant
// changes nothing about which calls are open, wherever it stands. A strict
// read that took one for a line it can't judge would leave every session that
// writes such lines alone: with Remote Control on, each has bridge-session
// ones.
func TestBookkeepingLinesHideNoCall(t *testing.T) {
	const want = "t2,t3"
	prompt, first, answer := cPrompt("go"), cReply("msg_1", "t1", "Read", nil), cResult("t1", false, "ok")
	second, third := cReply("msg_1", "t2", "Bash", nil), cReply("msg_1", "t3", "Bash", nil)
	for name, l := range bookkeepingLines() {
		for place, lines := range map[string][]string{
			"at the start":       {l, prompt, first, answer, second, third},
			"before the reply":   {prompt, l, first, answer, second, third},
			"before a result":    {prompt, first, l, answer, second, third},
			"between two calls":  {prompt, first, answer, second, l, third},
			"as the last line":   {prompt, first, answer, second, third, l},
			"everywhere at once": {l, prompt, l, first, l, answer, l, second, l, third, l, l},
		} {
			t.Run(name+" "+place, func(t *testing.T) {
				r := new(PendingReader)
				path := writeLines(t, lines...)
				if got, err := r.Read(path); err != nil || pendingIDsOf(got) != want {
					t.Errorf("Read = %q, %v; want %q", pendingIDsOf(got), err, want)
				}
				if got, err := r.ReadStrict(path); err != nil || pendingIDsOf(got) != want {
					t.Errorf("ReadStrict = %q, %v; want %q", pendingIDsOf(got), err, want)
				}
				session := newSubagentSession(t)
				writeSubagent(t, session, "a1", subagentStart.Add(time.Minute), lines...)
				got, err := ReadSubagentCalls(session, subagentStart, []string{"a1"})
				if err != nil || pendingIDsOf(got) != want {
					t.Errorf("ReadSubagentCalls = %q, %v; want %q", pendingIDsOf(got), err, want)
				}
			})
		}
	}
}

// TestStrictReadsRecordedShapes: the strict read judges every line of the
// activity package's transcripts, whose shapes are Claude Code's own, and
// finds the calls the plain one does after each of them.
func TestStrictReadsRecordedShapes(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "..", "activity", "testdata", "*.jsonl"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no transcripts found: %v", err)
	}
	open := 0
	for _, file := range files {
		t.Run(filepath.Base(file), func(t *testing.T) {
			data, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			turn := false
			var before []string
			for i, raw := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
				before = append(before, string(raw))
				l, kind := chainLine(raw, mainChainStrict)
				if kind == lineUnread {
					t.Errorf("line %d, of type %q, can't be judged", i+1, l.Type)
				}
				turn = turn || kind == lineTurn
				path := writeLines(t, before...)
				r := new(PendingReader)
				plain, err := r.Read(path)
				if err != nil {
					t.Fatal(err)
				}
				strict, err := r.ReadStrict(path)
				if !turn {
					if !errors.Is(err, ErrPendingUnknown) {
						t.Errorf("after line %d, with no turn yet: %v, want ErrPendingUnknown", i+1, err)
					}
					continue
				}
				if err != nil || pendingIDsOf(strict) != pendingIDsOf(plain) {
					t.Errorf("after line %d: strict = %q, %v; plain = %q", i+1, pendingIDsOf(strict), err, pendingIDsOf(plain))
				}
				open += len(strict)
			}
		})
	}
	if open == 0 {
		t.Error("no transcript had an open call at any line")
	}
}
