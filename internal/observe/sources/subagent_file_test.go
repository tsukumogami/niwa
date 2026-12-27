package sources

import "testing"

// TestReadPendingCallsSubagentFile: a subagent's own transcript, every line of
// it marked as a subagent's, with a call no result answered. The reader of a
// session's own calls passes those lines over, so it has no answer about the
// file and must not give "nothing open" as one.
func TestReadPendingCallsSubagentFile(t *testing.T) {
	path := writeLines(t,
		cl(map[string]any{"type": "user", "isSidechain": true, "message": map[string]any{"role": "user", "content": "go"}}),
		cCalls("claude-opus-5-5", true, [2]string{"s1", "Bash"}),
	)
	calls, err := ReadPendingCalls(path)
	if len(calls) == 0 && err == nil {
		t.Errorf("the file holds the open call s1, but the reader skips subagents' calls and reads the file as nothing open")
	}
}
