package sources

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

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
	// Written is when the line holding the call was written, zero when the
	// line gives no time that reads.
	Written time.Time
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
	// Timestamp stays raw, so a value of another type costs only the time.
	Timestamp json.RawMessage `json:"timestamp"`
	Message   struct {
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

// PendingMaxBytes is the most of a transcript's end ReadPendingCalls reads.
// The line before a session's first reply is its startup context, often a few
// hundred kilobytes, and a call's result can be larger still.
const PendingMaxBytes = 4 << 20

// ErrPendingUnknown is returned by ReadPendingCalls when the last
// PendingMaxBytes of the transcript don't reach back to where the last turn's
// calls are settled: the last line alone is longer, or the walk back ran off
// the start of a tail cut from a longer file. Unanswered calls may lie before
// it, so a caller must not read it as none. errNoTurnRead is one too.
var ErrPendingUnknown = errors.New("the transcript's unanswered calls can't be told from the part read")

// errNoTurnRead is ErrPendingUnknown for a file read whole: nothing in it says
// whether a call is open, and that is no answer of none.
var errNoTurnRead = fmt.Errorf("%w: it holds no turn this reader can judge", ErrPendingUnknown)

// ReadPendingCalls reads the end of the transcript at path and returns the
// calls its last main-chain turn left unanswered. The file must be a regular
// file the user owns, opened without following a symlink.
//
// It reads the last TailBytes, and while those don't settle the answer reads
// again from twice as far back, up to PendingMaxBytes. The file is opened
// once and every read ends where the file ended then, so lines written in
// between don't change the answer.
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
// A whole file that holds no turn line is no pending call. One whose only turn
// lines are a subagent's is ErrPendingUnknown: it isn't a session's transcript,
// and its calls were passed over, not found answered (ReadSubagentCalls reads
// such a file). A tail cut from a longer file that the walk runs off is read
// again from further back, and is ErrPendingUnknown once PendingMaxBytes have
// been read.
func ReadPendingCalls(path string) ([]PendingCall, error) {
	return (*PendingReader)(nil).Read(path)
}

// chain says whose turn lines a walk reads.
type chain int

const (
	// mainChain is the session's own turns; a subagent's lines among them are
	// passed over.
	mainChain chain = iota
	// subagentChain is a subagent's own file, where every turn line is the
	// subagent's, marked isSidechain or not. Its walk is stricter: a line that
	// doesn't decode, or a message whose content has another shape, may hide
	// an open call, so it makes the answer unknown.
	subagentChain
	// mainChainStrict is mainChain's turns, read as strictly as
	// subagentChain's.
	mainChainStrict
)

// pendingFrom is ReadPendingCalls over the first size bytes of f.
func pendingFrom(f io.ReaderAt, size int64) ([]PendingCall, error) {
	return pendingOf(f, size, mainChain)
}

// pendingOf is pendingFrom for the turns of c, read c's way.
func pendingOf(f io.ReaderAt, size int64, c chain) ([]PendingCall, error) {
	for n := int64(TailBytes); ; n *= 2 {
		tail, cut, err := tailAt(f, size, n, "the transcript")
		if err != nil {
			return nil, err
		}
		if calls, known := pendingCalls(tail, cut, c); known {
			return calls, nil
		}
		if !cut {
			return nil, errNoTurnRead
		}
		if n >= PendingMaxBytes {
			return nil, ErrPendingUnknown
		}
	}
}

// PendingReader is ReadPendingCalls for a caller that reads the same
// transcripts again and again: it answers from its last read of a file while
// the file's size and modification time are unchanged, so a transcript that
// takes the full PendingMaxBytes costs that once and not on every read. A
// read that failed is never remembered. The zero value is ready to use, a nil
// PendingReader reads and remembers nothing, and both are safe for concurrent
// use. A caller must not change the calls it returns.
type PendingReader struct {
	mu   sync.Mutex
	seen map[pendingKey]*pendingSeen
}

// pendingKey is a transcript and the way it was read.
type pendingKey struct {
	path  string
	chain chain
}

// pendingSeen is one transcript's last read: the file it was, and the answer.
type pendingSeen struct {
	info  os.FileInfo
	calls []PendingCall
	err   error // nil or ErrPendingUnknown
	used  bool  // read since the last Sweep
}

// Read is ReadPendingCalls for the transcript at path.
func (r *PendingReader) Read(path string) ([]PendingCall, error) {
	return r.read(pendingKey{path, mainChain})
}

// ReadStrict is Read for a caller that acts on what isn't there. Read passes
// over a line it can't judge, and such a line may hold another open call; here
// it makes the answer ErrPendingUnknown, and so does a file with no turn.
func (r *PendingReader) ReadStrict(path string) ([]PendingCall, error) {
	return r.read(pendingKey{path, mainChainStrict})
}

func (r *PendingReader) read(key pendingKey) ([]PendingCall, error) {
	path := key.path
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, errors.New("the transcript path is not absolute and clean")
	}
	if r == nil {
		r = new(PendingReader)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	f, info, err := openOwned(path, "the transcript")
	if err != nil {
		delete(r.seen, key)
		return nil, err
	}
	defer f.Close()
	if s := r.seen[key]; s != nil && os.SameFile(s.info, info) && s.info.Size() == info.Size() && s.info.ModTime().Equal(info.ModTime()) {
		s.used = true
		return s.calls, s.err
	}
	calls, err := pendingOf(f, info.Size(), key.chain)
	if err != nil && !errors.Is(err, ErrPendingUnknown) {
		delete(r.seen, key)
		return nil, err
	}
	if r.seen == nil {
		r.seen = map[pendingKey]*pendingSeen{}
	}
	r.seen[key] = &pendingSeen{info: info, calls: calls, err: err, used: true}
	return calls, err
}

// Sweep forgets the transcripts not read since the last Sweep. A caller that
// reads in passes calls it once a pass, so what is remembered stays with the
// transcripts it still reads.
func (r *PendingReader) Sweep() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for key, s := range r.seen {
		if !s.used {
			delete(r.seen, key)
			continue
		}
		s.used = false
	}
}

// pendingCalls judges a tail: see ReadPendingCalls. cut says lines before the
// tail weren't read; known is false when the answer may lie in them.
func pendingCalls(tail []byte, cut bool, c chain) (calls []PendingCall, known bool) {
	passedOver := false // a subagent's turn line, met on the main chain
	answered := map[string]bool{}
	interrupted := map[string]bool{}
	lines := bytes.Split(tail, []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		l, kind := chainLine(lines[i], c)
		switch kind {
		case lineUnread:
			return nil, false
		case lineOfSubagent:
			passedOver = true
			continue
		case lineOther:
			continue
		}
		blocks, isText := contentBlocks(l.Message.Content)
		switch l.Type {
		case "assistant":
			if l.Message.Model == syntheticModel {
				continue
			}
			calls := toolCalls(l, blocks)
			if len(calls) == 0 {
				if l.Message.StopReason == "end_turn" {
					return nil, true
				}
				// A reply that is only thinking or text before the calls
				// it ends on: keep walking back to the calls' line.
				continue
			}
			calls, known := replyCalls(lines[:i], c, l.Message.ID, calls, cut, answered, interrupted)
			if !known {
				return nil, false
			}
			var out []PendingCall
			for _, call := range calls {
				if answered[call.ID] {
					continue
				}
				call.Interrupted = interrupted[call.ID]
				out = append(out, call)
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
	return nil, !cut && !passedOver && c == mainChain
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

// lineKind is what a transcript line is to a walk.
type lineKind int

const (
	// lineTurn is a user or assistant line of the turns being read.
	lineTurn lineKind = iota
	// lineOfSubagent is a subagent's turn line, met on the main chain.
	lineOfSubagent
	// lineOther is a line the walk passes over: blank, the runner's
	// bookkeeping, or one Claude Code marked as its own (isMeta).
	lineOther
	// lineUnread is a line a strict walk can't judge.
	lineUnread
)

// chainLine decodes a transcript line and says what it is to a walk of c.
func chainLine(raw []byte, c chain) (l callLine, kind lineKind) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return l, lineOther
	}
	err := json.Unmarshal(raw, &l)
	// A line of another kind may give a field callLine names another shape,
	// "message" as a string say. Its kind is decoded all the same.
	var shape *json.UnmarshalTypeError
	if errors.As(err, &shape) && l.Type != "" && l.Type != "user" && l.Type != "assistant" {
		return l, lineOther
	}
	if err != nil {
		if c != mainChain {
			return l, lineUnread
		}
		return l, lineOther
	}
	switch {
	case l.IsMeta || (l.Type != "user" && l.Type != "assistant"):
		return l, lineOther
	case c != subagentChain && l.IsSidechain:
		return l, lineOfSubagent
	case c != mainChain && !knownContent(l.Message.Content):
		return l, lineUnread
	}
	return l, lineTurn
}

// knownContent reports whether a message's content is a string or a list of
// blocks that each name their type, the two shapes contentBlocks judges, with
// an id on every call and every result.
func knownContent(raw json.RawMessage) bool {
	raw = bytes.TrimSpace(raw)
	if len(raw) > 0 && raw[0] == '"' {
		return true
	}
	var blocks []callBlock
	if json.Unmarshal(raw, &blocks) != nil || len(blocks) == 0 {
		return false
	}
	for _, b := range blocks {
		if b.Type == "" || (b.Type == "tool_use" && b.ID == "") || (b.Type == "tool_result" && b.ToolUseID == "") {
			return false
		}
	}
	return true
}

// toolCalls are the tool_use blocks among l's blocks, as calls.
func toolCalls(l callLine, blocks []callBlock) []PendingCall {
	written := lineTime(l.Timestamp)
	var calls []PendingCall
	for _, b := range blocks {
		if b.Type == "tool_use" && b.ID != "" {
			calls = append(calls, PendingCall{ID: b.ID, Name: b.Name, Input: b.Input, Written: written})
		}
	}
	return calls
}

// lineTime is a transcript line's timestamp, zero when it has none that reads.
func lineTime(raw json.RawMessage) time.Time {
	var text string
	if json.Unmarshal(raw, &text) != nil {
		return time.Time{}
	}
	at, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		return time.Time{}
	}
	return at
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
func replyCalls(earlier [][]byte, c chain, msgID string, last []PendingCall, cut bool, answered, interrupted map[string]bool) (calls []PendingCall, known bool) {
	calls = last
	if msgID == "" {
		return calls, true
	}
	for j := len(earlier) - 1; j >= 0; j-- {
		l, kind := chainLine(earlier[j], c)
		if kind == lineUnread {
			return nil, false
		}
		if kind != lineTurn {
			continue
		}
		blocks, isText := contentBlocks(l.Message.Content)
		switch {
		case l.Type == "assistant" && l.Message.Model == syntheticModel:
			continue
		case l.Type == "assistant" && l.Message.ID == msgID:
			calls = append(toolCalls(l, blocks), calls...)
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

// FirstModelScanBytes bounds how far into a transcript ReadFirstModel looks
// for the first reply. The scan stops at that reply, so the bound only
// matters for a file that has none: it keeps a pathological transcript from
// being read whole. The first reply's place varies with what Claude Code
// writes before it (hook output, attachments, the opening prompt). Across
// 2,038 transcripts on one host in December 2026 it sat a median of about
// 200 KiB in and at most about 525 KiB, with nearly 3 in 10 past 256 KiB.
// 32 MiB leaves room for sixty times that.
const FirstModelScanBytes = 32 << 20

// ErrNoModel is returned by ReadFirstModel and ReadLastModel when the part of
// the transcript they read, FirstModelScanBytes from its start or
// LastModelMaxBytes from its end, holds no model reply.
var ErrNoModel = errors.New("the part of the transcript read names no model")

// assistantMark is a byte string every assistant line holds; a line without
// it is skipped without decoding.
var assistantMark = []byte(`"assistant"`)

// ReadFirstModel returns the model of the first main-chain assistant reply in
// the transcript at path, scanning line by line from the start and stopping
// at that reply or after FirstModelScanBytes: the model the session first ran
// on. Lines Claude Code wrote itself (model "<synthetic>") are passed over. A
// line the bound cuts is incomplete and is not read. The file must be a
// regular file the user owns, opened without following a symlink.
func ReadFirstModel(path string) (string, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return "", errors.New("the transcript path is not absolute and clean")
	}
	f, err := openOwnedRegular(path, "the transcript")
	if err != nil {
		return "", err
	}
	defer f.Close()
	r := bufio.NewReader(io.LimitReader(f, FirstModelScanBytes))
	for {
		line, readErr := r.ReadBytes('\n')
		if readErr != nil && readErr != io.EOF {
			return "", fmt.Errorf("reading the transcript: %w", readErr)
		}
		if m, ok := firstModelOf(line); ok {
			return m, nil
		}
		if readErr == io.EOF {
			return "", ErrNoModel
		}
	}
}

// firstModelOf returns the model of line when it is a main-chain assistant
// reply naming a real model.
func firstModelOf(line []byte) (string, bool) {
	line = bytes.TrimSpace(line)
	if len(line) == 0 || !bytes.Contains(line, assistantMark) {
		return "", false
	}
	var l callLine
	if json.Unmarshal(line, &l) != nil {
		return "", false
	}
	if l.IsSidechain || l.Type != "assistant" {
		return "", false
	}
	if m := l.Message.Model; m != "" && m != syntheticModel {
		return m, true
	}
	return "", false
}

// openOwnedRegular opens path read-only without following a symlink, and
// returns it only when it is a regular file the current user owns. what
// names the file in errors.
func openOwnedRegular(path, what string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("opening %s (only a regular file is read, never through a symlink): %w", what, err)
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("inspecting %s: %w", what, err)
	}
	if !info.Mode().IsRegular() {
		f.Close()
		return nil, fmt.Errorf("%s is not a regular file", what)
	}
	if !hostdir.OwnedByUser(info) {
		f.Close()
		return nil, fmt.Errorf("%s is not owned by the current user", what)
	}
	return f, nil
}
