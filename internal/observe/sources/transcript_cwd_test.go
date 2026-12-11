package sources

import "testing"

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
