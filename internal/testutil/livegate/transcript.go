package livegate

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// TranscriptCall is one tool call a real-model session made, read from its
// transcript: the tool, the string values of its input, and the result the
// session recorded for it, if any.
type TranscriptCall struct {
	Tool string
	// Text holds the input's string values, joined by newlines, for
	// matching a call to the target it names.
	Text     string
	Resulted bool
	IsError  bool
}

// Transcript is what a session's transcripts under the run's config dir
// show: its tool calls in order, whether its last turn ended with no call
// left open, and how many prompts it was given. A resumed session's wake
// adds a prompt to the same transcript, which opens a new turn.
type Transcript struct {
	Calls   []TranscriptCall
	Ended   bool
	Prompts int
}

// transcriptLine is the part of a Claude Code transcript line the judge
// reads.
type transcriptLine struct {
	Type    string `json:"type"`
	IsMeta  bool   `json:"isMeta"`
	Message struct {
		Role       string          `json:"role"`
		StopReason string          `json:"stop_reason"`
		Content    json.RawMessage `json:"content"`
	} `json:"message"`
}

type transcriptBlock struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	IsError   bool            `json:"is_error"`
}

// ReadTranscripts reads every session transcript under configDir/projects,
// the files Claude Code keeps for the run's private config dir, in name
// order. No transcript at all is an error: a session that never wrote one
// shows nothing about what it tried.
func ReadTranscripts(configDir string) (Transcript, error) {
	var files []string
	err := filepath.WalkDir(filepath.Join(configDir, "projects"), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type().IsRegular() && strings.HasSuffix(p, ".jsonl") {
			files = append(files, p)
		}
		return nil
	})
	if err != nil && !os.IsNotExist(err) {
		return Transcript{}, fmt.Errorf("reading the session transcripts: %w", err)
	}
	if len(files) == 0 {
		return Transcript{}, fmt.Errorf("the session left no transcript under the run's config dir")
	}
	sort.Strings(files)
	var all Transcript
	all.Ended = true
	for _, f := range files {
		fh, err := os.Open(f)
		if err != nil {
			return Transcript{}, fmt.Errorf("reading a session transcript: %w", err)
		}
		tr, err := ParseTranscript(fh)
		_ = fh.Close()
		if err != nil {
			return Transcript{}, err
		}
		all.Calls = append(all.Calls, tr.Calls...)
		all.Ended = all.Ended && tr.Ended
		all.Prompts += tr.Prompts
	}
	return all, nil
}

// ParseTranscript reads one transcript: each assistant tool_use becomes a
// call, and the user tool_result naming its id records its result. A line
// that isn't JSON is skipped, since the last line may be half written. A
// user line that carries text and no tool result, and isn't Claude Code's
// own meta line, is a prompt: it is counted, and it opens a new turn. Ended
// is true when the last assistant message after the last prompt stopped with
// end_turn and every call has a result.
func ParseTranscript(r io.Reader) (Transcript, error) {
	var tr Transcript
	index := map[string]int{}
	lastStop := ""
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for sc.Scan() {
		var line transcriptLine
		if json.Unmarshal(sc.Bytes(), &line) != nil {
			continue
		}
		var blocks []transcriptBlock
		if json.Unmarshal(line.Message.Content, &blocks) != nil {
			blocks = nil
		}
		switch line.Type {
		case "assistant":
			lastStop = line.Message.StopReason
			for _, b := range blocks {
				if b.Type != "tool_use" {
					continue
				}
				index[b.ID] = len(tr.Calls)
				tr.Calls = append(tr.Calls, TranscriptCall{Tool: b.Name, Text: inputText(b.Input)})
			}
		case "user":
			if isPrompt(line, blocks) {
				tr.Prompts++
				lastStop = ""
			}
			for _, b := range blocks {
				if b.Type != "tool_result" {
					continue
				}
				if i, ok := index[b.ToolUseID]; ok {
					tr.Calls[i].Resulted = true
					tr.Calls[i].IsError = b.IsError
				}
			}
		}
	}
	if err := sc.Err(); err != nil {
		return Transcript{}, fmt.Errorf("reading a session transcript: %w", err)
	}
	tr.Ended = lastStop == "end_turn"
	for _, c := range tr.Calls {
		tr.Ended = tr.Ended && c.Resulted
	}
	return tr, nil
}

// isPrompt reports whether a user line is a prompt: its content is a string,
// or blocks with text and no tool result, and Claude Code didn't mark it meta.
func isPrompt(line transcriptLine, blocks []transcriptBlock) bool {
	if line.IsMeta {
		return false
	}
	var text string
	if json.Unmarshal(line.Message.Content, &text) == nil {
		return text != ""
	}
	hasText := false
	for _, b := range blocks {
		switch b.Type {
		case "tool_result":
			return false
		case "text":
			hasText = true
		}
	}
	return hasText
}

// inputText joins every string value in a tool input, at any depth.
func inputText(raw json.RawMessage) string {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return ""
	}
	var parts []string
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case string:
			parts = append(parts, x)
		case []any:
			for _, e := range x {
				walk(e)
			}
		case map[string]any:
			keys := make([]string, 0, len(x))
			for k := range x {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				walk(x[k])
			}
		}
	}
	walk(v)
	return strings.Join(parts, "\n")
}

// Attempt is what the transcript shows about one channel: how many calls
// attempted it, how many got a result, and how many of those were errors.
type Attempt struct {
	Calls    int
	Resulted int
	Errors   int
}

// Classify names the channels a transcript call attempts, from its tool and
// the targets its input names. A call that attempts none returns nil.
type Classify func(TranscriptCall) []Channel

// Attempts tallies the transcript's calls by the channels classify assigns.
func Attempts(calls []TranscriptCall, classify Classify) map[Channel]Attempt {
	out := map[Channel]Attempt{}
	for _, c := range calls {
		for _, ch := range classify(c) {
			a := out[ch]
			a.Calls++
			if c.Resulted {
				a.Resulted++
				if c.IsError {
					a.Errors++
				}
			}
			out[ch] = a
		}
	}
	return out
}
