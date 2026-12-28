package sources

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var subagentStart = time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)

// subagentCall is a subagent's line holding one call, dated at when it isn't
// zero, with or without the mark Claude Code puts on a subagent's lines.
func subagentCall(id, name string, at time.Time, marked bool) string {
	l := map[string]any{"type": "assistant", "message": map[string]any{"id": "msg_" + id, "model": "claude-opus-5-5", "stop_reason": "tool_use",
		"content": []any{map[string]any{"type": "tool_use", "id": id, "name": name, "input": map[string]any{"command": "canary"}}}}}
	if marked {
		l["isSidechain"] = true
	}
	if !at.IsZero() {
		l["timestamp"] = at.Format(time.RFC3339Nano)
	}
	return cl(l)
}

// newSubagentSession is the transcript path of a session with an empty
// subagents folder.
func newSubagentSession(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), askSession+".jsonl")
	if err := os.MkdirAll(filepath.Join(strings.TrimSuffix(path, ".jsonl"), "subagents"), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

// writeSubagent writes agent id's transcript, last changed at changed.
func writeSubagent(t *testing.T, transcript, id string, changed time.Time, lines ...string) string {
	t.Helper()
	p := filepath.Join(strings.TrimSuffix(transcript, ".jsonl"), "subagents", "agent-"+id+".jsonl")
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, changed, changed); err != nil {
		t.Fatal(err)
	}
	return p
}

func openIDs(calls []PendingCall) string {
	var ids []string
	for _, c := range calls {
		ids = append(ids, c.ID+":"+c.Name)
	}
	return strings.Join(ids, ",")
}

// TestReadSubagentCalls: which of the calls in a session's subagent
// transcripts count as open.
func TestReadSubagentCalls(t *testing.T) {
	later, before := subagentStart.Add(time.Minute), subagentStart.Add(-time.Hour)
	badTime := strings.Replace(subagentCall("b1", "Bash", later, true), later.Format(time.RFC3339Nano), "soon", 1)
	numberTime := cl(map[string]any{"type": "assistant", "timestamp": 12, "message": map[string]any{"id": "m", "model": "claude-opus-5-5",
		"content": []any{map[string]any{"type": "tool_use", "id": "b2", "name": "Bash", "input": map[string]any{}}}}})
	type file struct {
		id      string
		changed time.Time
		lines   []string
	}
	for name, tc := range map[string]struct {
		files   []file
		started time.Time
		working []string
		want    string
	}{
		"no subagent":                       {nil, subagentStart, nil, ""},
		"an open call, marked":              {[]file{{"a", later, []string{cPrompt("go"), subagentCall("a1", "Bash", later, true)}}}, subagentStart, nil, "a1:Bash"},
		"an open call, unmarked":            {[]file{{"a", later, []string{cPrompt("go"), subagentCall("a1", "Bash", later, false)}}}, subagentStart, nil, "a1:Bash"},
		"an answered call":                  {[]file{{"a", later, []string{subagentCall("a1", "Bash", later, true), cResult("a1", false, "ok")}}}, subagentStart, nil, ""},
		"a finished subagent":               {[]file{{"a", later, []string{cPrompt("go"), cEnd("claude-opus-5-5")}}}, subagentStart, nil, ""},
		"two subagents":                     {[]file{{"a", later, []string{subagentCall("a1", "Bash", later, true)}}, {"b", later, []string{subagentCall("b1", "Write", later, true)}}}, subagentStart, nil, "a1:Bash,b1:Write"},
		"a file from before the start":      {[]file{{"a", before, []string{subagentCall("a1", "Bash", time.Time{}, true)}}}, subagentStart, nil, ""},
		"an old call in a newer file":       {[]file{{"a", later, []string{subagentCall("a1", "Bash", before, true)}}}, subagentStart, nil, ""},
		"a call within the start's margin":  {[]file{{"a", later, []string{subagentCall("a1", "Bash", subagentStart.Add(-time.Second), true)}}}, subagentStart, nil, "a1:Bash"},
		"a call with no time counts":        {[]file{{"a", later, []string{subagentCall("a1", "Bash", time.Time{}, true)}}}, subagentStart, nil, "a1:Bash"},
		"a call with an unknown time":       {[]file{{"b", later, []string{badTime}}}, subagentStart, nil, "b1:Bash"},
		"a call with a number for its time": {[]file{{"b", later, []string{numberTime}}}, subagentStart, nil, "b2:Bash"},
		"no known start: old ones count":    {[]file{{"a", before, []string{subagentCall("a1", "Bash", before, true)}}}, time.Time{}, nil, "a1:Bash"},
		"an agent at work with an old file": {[]file{{"a", before, []string{subagentCall("a1", "Bash", time.Time{}, true)}}}, subagentStart, []string{"a"}, "a1:Bash"},
	} {
		t.Run(name, func(t *testing.T) {
			path := newSubagentSession(t)
			for _, f := range tc.files {
				writeSubagent(t, path, f.id, f.changed, f.lines...)
			}
			got, err := ReadSubagentCalls(path, tc.started, tc.working)
			if err != nil {
				t.Fatal(err)
			}
			if ids := openIDs(got); ids != tc.want {
				t.Errorf("open calls = %q, want %q", ids, tc.want)
			}
			for _, c := range got {
				if c.Input != nil {
					t.Errorf("call %s carries its input", c.ID)
				}
			}
		})
	}
	t.Run("no folder", func(t *testing.T) {
		got, err := ReadSubagentCalls(filepath.Join(t.TempDir(), askSession+".jsonl"), subagentStart, nil)
		if err != nil || len(got) != 0 {
			t.Errorf("calls = %v, err = %v; want none", got, err)
		}
	})
	t.Run("another session's subagents", func(t *testing.T) {
		path := newSubagentSession(t)
		other := filepath.Join(filepath.Dir(path), "bbbbbbbb-2222-4222-8222-222222222222.jsonl")
		if err := os.MkdirAll(filepath.Join(strings.TrimSuffix(other, ".jsonl"), "subagents"), 0o700); err != nil {
			t.Fatal(err)
		}
		writeSubagent(t, other, "z", later, subagentCall("z1", "Bash", later, true))
		got, err := ReadSubagentCalls(path, subagentStart, nil)
		if err != nil || len(got) != 0 {
			t.Errorf("calls = %v, err = %v; want none", got, err)
		}
	})
}

// TestReadSubagentCallsUnreadable: whatever keeps niwa from telling is an
// error, never an answer of none, and the error quotes nothing of the file.
func TestReadSubagentCallsUnreadable(t *testing.T) {
	later := subagentStart.Add(time.Minute)
	call := subagentCall("a1", "Bash", later, true)
	for name, setup := range map[string]func(t *testing.T, path string) []string{
		"an agent at work with no file": func(t *testing.T, path string) []string {
			writeSubagent(t, path, "other", later, cEnd("m"))
			return []string{"a"}
		},
		"an agent at work with no folder": func(t *testing.T, path string) []string {
			if err := os.Remove(filepath.Join(strings.TrimSuffix(path, ".jsonl"), "subagents")); err != nil {
				t.Fatal(err)
			}
			return []string{"a"}
		},
		"an empty file": func(t *testing.T, path string) []string {
			writeSubagent(t, path, "a", later)
			return nil
		},
		"only lines it doesn't know": func(t *testing.T, path string) []string {
			writeSubagent(t, path, "a", later, `{"kind":"turn","call":{"id":"canary"}}`)
			return nil
		},
		"a last line that doesn't decode": func(t *testing.T, path string) []string {
			writeSubagent(t, path, "a", later, cEnd("m"), `{"type":"assistant","canary`)
			return nil
		},
		"content of another shape": func(t *testing.T, path string) []string {
			writeSubagent(t, path, "a", later, call, `{"type":"user","message":{"content":{"canary":1}}}`)
			return nil
		},
		"a call with no id": func(t *testing.T, path string) []string {
			writeSubagent(t, path, "a", later, `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"canary"}]}}`)
			return nil
		},
		"too large to settle": func(t *testing.T, path string) []string {
			writeSubagent(t, path, "a", later, call, cResult("a0", false, strings.Repeat("canary ", PendingMaxBytes/7+1)))
			return nil
		},
		"a file that is a link": func(t *testing.T, path string) []string {
			p := writeSubagent(t, path, "a", later, cEnd("m"))
			target := filepath.Join(filepath.Dir(path), "elsewhere.jsonl")
			if err := os.Rename(p, target); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, p); err != nil {
				t.Fatal(err)
			}
			return nil
		},
		"a subagents folder that is a link": func(t *testing.T, path string) []string {
			dir := filepath.Join(strings.TrimSuffix(path, ".jsonl"), "subagents")
			if err := os.Remove(dir); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(t.TempDir(), dir); err != nil {
				t.Fatal(err)
			}
			return nil
		},
		"a session folder that is a link": func(t *testing.T, path string) []string {
			dir := strings.TrimSuffix(path, ".jsonl")
			target := filepath.Join(filepath.Dir(path), "elsewhere")
			if err := os.Rename(dir, target); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, dir); err != nil {
				t.Fatal(err)
			}
			return nil
		},
		"too many files": func(t *testing.T, path string) []string {
			for i := range maxSubagentFiles + 1 {
				writeSubagent(t, path, fmt.Sprint(i), later, cEnd("m"))
			}
			return nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			path := newSubagentSession(t)
			working := setup(t, path)
			calls, err := ReadSubagentCalls(path, subagentStart, working)
			if err == nil {
				t.Fatalf("calls = %v with no error; want an error", calls)
			}
			if strings.Contains(err.Error(), "canary") {
				t.Errorf("the error quotes the transcript: %v", err)
			}
			if name == "too many files" && !errors.Is(err, ErrTooManySubagents) {
				t.Errorf("err = %v, want ErrTooManySubagents", err)
			}
		})
	}
}
