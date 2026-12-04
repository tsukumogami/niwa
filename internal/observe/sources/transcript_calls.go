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
	// Input is the call's input as the transcript holds it, a JSON value. It
	// is read for pending calls only and never written anywhere.
	Input json.RawMessage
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
	IsMeta      bool   `json:"isMeta"`
	Message     struct {
		ID         string          `json:"id"`
		Model      string          `json:"model"`
		StopReason string          `json:"stop_reason"`
		Content    json.RawMessage `json:"content"`
	} `json:"message"`
}

type callBlock struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	IsError   bool            `json:"is_error"`
	Content   json.RawMessage `json:"content"`
}

// syntheticModel is the model Claude Code names on a line it wrote itself
// rather than the model's reply.
const syntheticModel = "<synthetic>"

// ErrPendingUnknown is returned by ReadPendingCalls when the part of the
// transcript it reads doesn't reach back to where the last turn's calls are
// settled: the last line alone is longer than TailBytes, or the walk back
// ran off the start of a tail cut from a longer file. Unanswered calls may
// lie before it, so a caller must not read it as none.
var ErrPendingUnknown = errors.New("the transcript's last turn starts before the part read, so its unanswered calls can't be told")

// ReadPendingCalls reads the last TailBytes of the transcript at path and
// returns the calls its last main-chain turn left unanswered. The file must
// be a regular file the user owns, opened without following a symlink.
//
// It walks the turn lines back from the end, passing over subagent lines,
// lines that don't decode, the runner's bookkeeping lines, lines Claude Code
// marks as its own (isMeta) and lines Claude Code wrote itself (model
// "<synthetic>"):
//   - an assistant reply that ended the turn (end_turn) means nothing is
//     pending;
//   - a person's prompt means nothing is pending;
//   - a result is noted against its call id, as an answer or, when it is
//     only the interrupted marker, as no answer;
//   - the first assistant line carrying tool calls ends the walk, with the
//     calls of the lines before it that belong to the same reply (Claude
//     Code writes each block of a reply as its own line, sharing the reply's
//     message id, and may write a result between them): each of those calls
//     with no answer noted is pending.
//
// A whole file that holds no turn line is no pending call. A tail cut from a
// longer file that the walk runs off is ErrPendingUnknown.
func ReadPendingCalls(path string) ([]PendingCall, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, errors.New("the transcript path is not absolute and clean")
	}
	tail, cut, err := readTailCut(path, TailBytes, "the transcript")
	if err != nil {
		return nil, err
	}
	calls, known := pendingCalls(tail, cut)
	if !known {
		return nil, ErrPendingUnknown
	}
	return calls, nil
}

// pendingCalls judges a tail: see ReadPendingCalls. cut says lines before the
// tail weren't read; known is false when the answer may lie in them.
func pendingCalls(tail []byte, cut bool) (calls []PendingCall, known bool) {
	answered := map[string]bool{}
	interrupted := map[string]bool{}
	lines := bytes.Split(tail, []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		l, ok := mainChainLine(lines[i])
		if !ok {
			continue
		}
		blocks, isText := contentBlocks(l.Message.Content)
		switch l.Type {
		case "assistant":
			if l.Message.Model == syntheticModel {
				continue
			}
			calls := toolCalls(blocks)
			if len(calls) == 0 {
				if l.Message.StopReason == "end_turn" {
					return nil, true
				}
				// A reply that is only thinking or text before the calls
				// it ends on: keep walking back to the calls' line.
				continue
			}
			calls, known := replyCalls(lines[:i], l.Message.ID, calls, cut, answered, interrupted)
			if !known {
				return nil, false
			}
			var out []PendingCall
			for _, c := range calls {
				if answered[c.ID] {
					continue
				}
				c.Interrupted = interrupted[c.ID]
				out = append(out, c)
			}
			return out, true
		case "user":
			if isText || !noteResults(blocks, answered, interrupted) {
				// A person's prompt, as a string or as blocks (text, an
				// image): nothing before it is pending.
				return nil, true
			}
		}
	}
	return nil, !cut
}

// noteResults notes each tool result among blocks against its call id, as an
// answer or, when it is only the interrupted marker, as no answer. It reports
// whether blocks held a result: a user line without one is a person's prompt.
func noteResults(blocks []callBlock, answered, interrupted map[string]bool) bool {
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
	return results
}

// mainChainLine decodes a transcript line that is a main-chain turn line: a user
// or assistant line that isn't a subagent's and that Claude Code didn't mark
// as its own (isMeta). ok is false for any other line.
func mainChainLine(raw []byte) (l callLine, ok bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || json.Unmarshal(raw, &l) != nil {
		return l, false
	}
	if l.IsSidechain || l.IsMeta || (l.Type != "user" && l.Type != "assistant") {
		return l, false
	}
	return l, true
}

// toolCalls are the tool_use blocks among blocks, as calls.
func toolCalls(blocks []callBlock) []PendingCall {
	var calls []PendingCall
	for _, b := range blocks {
		if b.Type == "tool_use" && b.ID != "" {
			calls = append(calls, PendingCall{ID: b.ID, Name: b.Name, Input: b.Input})
		}
	}
	return calls
}

// replyCalls gathers the calls of one reply: last are those of its last
// line, and earlier the tail's lines before it, walked back to the first
// line that isn't the reply's. Claude Code writes each block of a reply as
// its own line, so parallel calls sit on lines of their own, and a call that
// runs while the reply is still streaming has its result written between
// them: the walk passes over such a result line, noting its answers in
// answered and interrupted as pendingCalls does, and over lines Claude Code
// wrote itself. It stops at an assistant line of another message id and at a
// person's prompt. A reply with no message id is its last line alone. known
// is false when the walk runs off the start of a cut tail, where more of the
// reply may lie.
func replyCalls(earlier [][]byte, msgID string, last []PendingCall, cut bool, answered, interrupted map[string]bool) (calls []PendingCall, known bool) {
	calls = last
	if msgID == "" {
		return calls, true
	}
	for j := len(earlier) - 1; j >= 0; j-- {
		l, ok := mainChainLine(earlier[j])
		if !ok {
			continue
		}
		blocks, isText := contentBlocks(l.Message.Content)
		switch {
		case l.Type == "assistant" && l.Message.Model == syntheticModel:
			continue
		case l.Type == "assistant" && l.Message.ID == msgID:
			calls = append(toolCalls(blocks), calls...)
		case l.Type == "user" && !isText && noteResults(blocks, answered, interrupted):
			continue
		default:
			return calls, true
		}
	}
	return calls, !cut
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
