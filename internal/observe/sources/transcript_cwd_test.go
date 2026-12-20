package sources

import (
	"errors"
	"strings"
	"testing"
)

func TestReadLastCwd(t *testing.T) {
	for name, tc := range map[string]struct {
		lines []string
		want  string
	}{
		"last line's cwd": {[]string{
			`{"type":"user","cwd":"/inst","message":{"content":"do it"}}`,
			`{"type":"assistant","cwd":"/inst/.niwa/worktrees/niwa-a","message":{"stop_reason":"end_turn"}}`,
		}, "/inst/.niwa/worktrees/niwa-a"},
		"subagent lines passed over": {[]string{
			`{"type":"assistant","cwd":"/inst/.niwa/worktrees/niwa-a","message":{"stop_reason":"tool_use"}}`,
			`{"type":"assistant","isSidechain":true,"cwd":"/elsewhere","message":{"stop_reason":"tool_use"}}`,
		}, "/inst/.niwa/worktrees/niwa-a"},
		"lines without a cwd passed over": {[]string{
			`{"type":"user","cwd":"/inst/.niwa/worktrees/niwa-a","message":{"content":"do it"}}`,
			summaryLine,
			`not json`,
		}, "/inst/.niwa/worktrees/niwa-a"},
		"no cwd anywhere": {[]string{userLine, cleanLine}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := ReadLastCwd(writeTranscript(t, tc.lines...))
			if err != nil || got != tc.want {
				t.Errorf("ReadLastCwd = %q, %v; want %q, nil", got, err, tc.want)
			}
		})
	}
	if _, err := ReadLastCwd("relative/session.jsonl"); err == nil {
		t.Error("ReadLastCwd read a relative path")
	}
}

func TestReadLastTurnID(t *testing.T) {
	for name, tc := range map[string]struct {
		lines []string
		want  string
	}{
		"last turn line's uuid": {[]string{
			`{"type":"user","uuid":"u-1","message":{"content":"do it"}}`,
			`{"type":"assistant","uuid":"a-2","message":{"stop_reason":"tool_use"}}`,
		}, "a-2"},
		"subagent and bookkeeping lines passed over": {[]string{
			`{"type":"assistant","uuid":"a-2","message":{"stop_reason":"tool_use"}}`,
			`{"type":"assistant","isSidechain":true,"uuid":"s-3","message":{"stop_reason":"tool_use"}}`,
			`{"type":"summary","uuid":"x-4"}`,
			`not json`,
		}, "a-2"},
		"no uuid anywhere": {[]string{userLine, cleanLine}, ""},
		// Claude Code writes attachment lines far larger than the tail
		// after a turn: the turn before them is still found.
		"a turn followed by one line longer than the tail": {[]string{
			`{"type":"user","uuid":"u-1","message":{"content":"do it"}}`,
			bigLine("attachment", 3*TailBytes),
		}, "u-1"},
		"a turn followed by more than a chunk of long lines": {[]string{
			`{"type":"user","uuid":"u-1","message":{"content":"do it"}}`,
			`{"type":"user","uuid":"u-2","message":{"content":"right before the stop"}}`,
			bigLine("attachment", turnIDChunk/2),
			bigLine("attachment", turnIDChunk),
			bigLine("api-request-blob", turnIDChunk+17),
		}, "u-2"},
		"a turn line that spans a chunk boundary": {[]string{
			`{"type":"user","uuid":"u-1","message":{"content":"do it"}}`,
			bigTurn("u-2", turnIDChunk+5),
			bigLine("attachment", turnIDChunk-3),
		}, "u-2"},
		"only long lines with no turn": {[]string{
			bigLine("attachment", turnIDChunk+1),
			bigLine("attachment", 2*TailBytes),
		}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := ReadLastTurnID(writeTranscript(t, tc.lines...))
			if err != nil || got != tc.want {
				t.Errorf("ReadLastTurnID = %q, %v; want %q, nil", got, err, tc.want)
			}
		})
	}
	if _, err := ReadLastTurnID("relative/session.jsonl"); err == nil {
		t.Error("ReadLastTurnID read a relative path")
	}
}

// bigLine is a transcript line of typ about n bytes long that isn't a turn.
func bigLine(typ string, n int) string {
	return `{"type":"` + typ + `","uuid":"x","pad":"` + strings.Repeat("p", n) + `"}`
}

// bigTurn is a main-chain user turn line with uuid id, about n bytes long.
func bigTurn(id string, n int) string {
	return `{"type":"user","uuid":"` + id + `","message":{"content":"` + strings.Repeat("t", n) + `"}}`
}

// A transcript whose last turn line is further back than the bound: the walk
// stops there and says so, rather than reading the whole file.
func TestReadLastTurnIDStopsAtItsBound(t *testing.T) {
	keep := turnIDMaxRead
	turnIDMaxRead = 3 * turnIDChunk
	t.Cleanup(func() { turnIDMaxRead = keep })
	beyond := writeTranscript(t,
		`{"type":"user","uuid":"u-1","message":{"content":"do it"}}`,
		bigLine("attachment", 2*turnIDChunk),
		bigLine("attachment", 2*turnIDChunk),
	)
	if got, err := ReadLastTurnID(beyond); !errors.Is(err, ErrTurnBeyondBound) || got != "" {
		t.Errorf("ReadLastTurnID = %q, %v; want \"\", ErrTurnBeyondBound", got, err)
	}
	within := writeTranscript(t,
		`{"type":"user","uuid":"u-1","message":{"content":"do it"}}`,
		bigLine("attachment", 2*turnIDChunk),
	)
	if got, err := ReadLastTurnID(within); err != nil || got != "u-1" {
		t.Errorf("ReadLastTurnID = %q, %v; want u-1, nil", got, err)
	}
}
