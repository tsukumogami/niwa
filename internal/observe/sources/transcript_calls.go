package sources

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/tsukumogami/niwa/internal/hostdir"
)

// PendingCall is a tool call the transcript's last turn made and that no
// result answered. Interrupted is set when the only result is the marker
// Claude Code writes, when a stopped session is resumed, in place of a result
// it never recorded.
type PendingCall struct {
	ID          string
	Name        string
	Interrupted bool
}

// interruptedPrefixes are the starts of the text Claude Code writes as the
// result of a call a stop cut: the first is what Claude Code 2.1.335 writes
// when it resumes such a session, the second an earlier build's wording for a
// call a person interrupted. A result that starts with either is no answer.
var interruptedPrefixes = []string{
	"[Tool call interrupted",
	"[Request interrupted by user",
}

// callLine is the part of a transcript line ReadPendingCalls decodes: the
// line's kind, whether it is a subagent's, the model, the stop reason and the
// content blocks' kinds, ids, tool names and, for a result, whether it is
// an error and its content, which is read only to compare its start with the
// interrupted marker.
type callLine struct {
	Type        string `json:"type"`
	IsSidechain bool   `json:"isSidechain"`
	Message     struct {
		Model      string          `json:"model"`
		StopReason string          `json:"stop_reason"`
		Content    json.RawMessage `json:"content"`
	} `json:"message"`
}

type callBlock struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	ToolUseID string          `json:"tool_use_id"`
	IsError   bool            `json:"is_error"`
	Content   json.RawMessage `json:"content"`
}

// syntheticModel is the model Claude Code names on a line it wrote itself
// rather than the model's reply.
const syntheticModel = "<synthetic>"

// ReadPendingCalls reads the last TailBytes of the transcript at path and
// returns the calls its last main-chain turn left unanswered. The file must
// be a regular file the user owns, opened without following a symlink.
//
// It walks the turn lines back from the end, passing over subagent lines,
// lines that don't decode, the runner's bookkeeping lines and lines Claude
// Code wrote itself (model "<synthetic>"):
//   - an assistant reply that ended the turn (end_turn) means nothing is
//     pending;
//   - a person's prompt means nothing is pending;
//   - a result is noted against its call id, as an answer or, when it is
//     only the interrupted marker, as no answer;
//   - the first assistant line carrying tool calls ends the walk: each of its
//     calls with no answer noted is pending.
//
// A tail that holds no turn line is no pending call.
func ReadPendingCalls(path string) ([]PendingCall, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, errors.New("the transcript path is not absolute and clean")
	}
	tail, err := readTail(path, TailBytes, "the transcript")
	if err != nil {
		return nil, err
	}
	return pendingCalls(tail), nil
}

// pendingCalls judges a tail: see ReadPendingCalls.
func pendingCalls(tail []byte) []PendingCall {
	answered := map[string]bool{}
	interrupted := map[string]bool{}
	lines := bytes.Split(tail, []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		line := bytes.TrimSpace(lines[i])
		if len(line) == 0 {
			continue
		}
		var l callLine
		if json.Unmarshal(line, &l) != nil {
			continue
		}
		if l.IsSidechain || (l.Type != "user" && l.Type != "assistant") {
			continue
		}
		blocks, isText := contentBlocks(l.Message.Content)
		switch l.Type {
		case "assistant":
			if l.Message.Model == syntheticModel {
				continue
			}
			var calls []PendingCall
			for _, b := range blocks {
				if b.Type == "tool_use" && b.ID != "" {
					calls = append(calls, PendingCall{ID: b.ID, Name: b.Name})
				}
			}
			if len(calls) == 0 {
				if l.Message.StopReason == "end_turn" {
					return nil
				}
				// A reply that is only thinking or text before the calls
				// it ends on: keep walking back to the calls' line.
				continue
			}
			var out []PendingCall
			for _, c := range calls {
				if answered[c.ID] {
					continue
				}
				c.Interrupted = interrupted[c.ID]
				out = append(out, c)
			}
			return out
		case "user":
			if isText {
				return nil
			}
			results := false
			for _, b := range blocks {
				if b.Type != "tool_result" || b.ToolUseID == "" {
					continue
				}
				results = true
				if b.IsError && isInterruptedMarker(b.Content) {
					interrupted[b.ToolUseID] = true
				} else {
					answered[b.ToolUseID] = true
				}
			}
			if !results {
				// A prompt given as blocks (text, an image): a person's
				// turn, so nothing before it is pending.
				return nil
			}
		}
	}
	return nil
}

// contentBlocks decodes a message's content: its blocks, or isText when the
// content is a plain string (a person's prompt).
func contentBlocks(raw json.RawMessage) (blocks []callBlock, isText bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil, false
	}
	if raw[0] == '"' {
		return nil, true
	}
	_ = json.Unmarshal(raw, &blocks)
	return blocks, false
}

// isInterruptedMarker reports whether a result's content is only the
// interrupted marker: a string, or text blocks, whose text starts with one
// of interruptedPrefixes.
func isInterruptedMarker(raw json.RawMessage) bool {
	var text string
	if json.Unmarshal(raw, &text) != nil {
		var parts []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(raw, &parts) != nil || len(parts) == 0 {
			return false
		}
		for _, p := range parts {
			if p.Type != "text" {
				return false
			}
		}
		text = parts[0].Text
	}
	text = strings.TrimSpace(text)
	for _, p := range interruptedPrefixes {
		if strings.HasPrefix(text, p) {
			return true
		}
	}
	return false
}

// HeadBytes is how much of a transcript's start ReadFirstModel reads. The
// first reply comes after the first prompt and the runner's opening lines,
// well inside it.
const HeadBytes = 256 << 10

// ErrNoModel is returned by ReadFirstModel when the transcript's head holds
// no model reply.
var ErrNoModel = errors.New("the transcript's start names no model")

// ReadFirstModel returns the model of the first main-chain assistant reply in
// the transcript at path, read from its first HeadBytes: the model the
// session first ran on. Lines Claude Code wrote itself (model
// "<synthetic>") are passed over. The file must be a regular file the user
// owns, opened without following a symlink.
func ReadFirstModel(path string) (string, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return "", errors.New("the transcript path is not absolute and clean")
	}
	head, err := readHead(path, HeadBytes, "the transcript")
	if err != nil {
		return "", err
	}
	for _, line := range bytes.Split(head, []byte("\n")) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var l callLine
		if json.Unmarshal(line, &l) != nil {
			continue
		}
		if l.IsSidechain || l.Type != "assistant" {
			continue
		}
		if m := l.Message.Model; m != "" && m != syntheticModel {
			return m, nil
		}
	}
	return "", ErrNoModel
}

// readHead returns the first max bytes of path, cut at the last line
// boundary when the file is longer. what names the file in errors.
func readHead(path string, max int64, what string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("opening %s (only a regular file is read, never through a symlink): %w", what, err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("inspecting %s: %w", what, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", what)
	}
	if !hostdir.OwnedByUser(info) {
		return nil, fmt.Errorf("%s is not owned by the current user", what)
	}
	data, err := io.ReadAll(io.LimitReader(f, max))
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", what, err)
	}
	if info.Size() > max {
		if i := bytes.LastIndexByte(data, '\n'); i >= 0 {
			data = data[:i+1]
		}
	}
	return data, nil
}
