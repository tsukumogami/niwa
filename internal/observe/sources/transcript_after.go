package sources

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/tsukumogami/niwa/internal/activity"
)

// TurnAfter is what a transcript says about the time after a session was
// stopped.
type TurnAfter int

const (
	// TurnAfterUnknown is a transcript that doesn't settle it.
	TurnAfterUnknown TurnAfter = iota
	// NoLineAfter is a transcript with no user or assistant line after the
	// stop.
	NoLineAfter
	// TurnRanAfter is one with a turn after the stop: a prompt and the
	// model's answer to it.
	TurnRanAfter
)

// turnOrigins are the origin labels of a prompt that proves a turn once the
// model answered it. A keep-alive's prompt (scheduled) may ask for nothing, so
// its answer doesn't say the work went on, and no other label is known to say
// it (internal/activity/testdata/README.md has the labels).
var turnOrigins = []string{"human", "sdk"}

// afterLine is the part of a transcript line ReadTurnAfter decodes.
type afterLine struct {
	Type       string `json:"type"`
	Timestamp  string `json:"timestamp"`
	TurnOrigin string `json:"turnOrigin"`
	Origin     struct {
		Kind string `json:"kind"`
	} `json:"origin"`
	IsSidechain      bool `json:"isSidechain"`
	IsCompactSummary bool `json:"isCompactSummary"`
	APIError         bool `json:"isApiErrorMessage"`
	Message          struct {
		Model   string          `json:"model"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

// ReadTurnAfter reads what the transcript at path holds after a session was
// stopped: after the line turnID names, or, with turnID empty, in the lines
// dated after at. With a turnID, at isn't looked at.
//
// A turn ran only when a prompt labelled with one of turnOrigins is followed
// by an answer of the model, both on the main chain, with no other prompt
// between them: an answer after another prompt may be that one's. A line that
// can't be decoded counts as another prompt, since it may be one. So does a
// line Claude Code wrote: after a command it handles itself, the answer that
// comes later isn't the command's. Whether a skill's command is followed by such
// a line with the skill's text isn't known, as no captured line shows it
// (internal/activity/testdata/README.md); if it is, that turn settles nothing
// here. Every other
// user or assistant line after the stop (a tool result, a note Claude Code
// wrote, an API error) settles nothing, and neither does a transcript whose
// last turnIDMaxRead bytes don't reach back to the stop.
//
// The file is opened as ReadTurnEnd opens it, and nothing of a message's text
// is kept.
func ReadTurnAfter(path, turnID string, at time.Time) (TurnAfter, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return TurnAfterUnknown, errors.New("the transcript path is not absolute and clean")
	}
	f, info, err := openOwned(path, "the transcript")
	if err != nil {
		return TurnAfterUnknown, err
	}
	defer f.Close()
	if turnID == "" && at.IsZero() {
		return TurnAfterUnknown, nil
	}
	w := afterWalk{turnID: turnID, at: at}
	whole, err := walkBack(f, info.Size(), w.line)
	switch {
	case err != nil:
		return TurnAfterUnknown, err
	case w.reached && w.turn, w.turn && turnID == "":
		return TurnRanAfter, nil
	case w.other || w.turn:
		return TurnAfterUnknown, nil
	case w.reached, whole && turnID == "":
		return NoLineAfter, nil
	}
	return TurnAfterUnknown, nil
}

// afterWalk is what ReadTurnAfter has seen on its way back from the end.
type afterWalk struct {
	turnID string
	at     time.Time

	// answered is set while every line looked at since the latest answer
	// belongs to the turn that answer ends.
	answered bool
	turn     bool // a turn after the stop
	other    bool // a line after the stop, or one that may be
	reached  bool // the walk got back to the stop
}

// line looks at the next line back and reports whether the walk is done.
func (w *afterWalk) line(raw []byte) (done bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return false
	}
	if w.turnID != "" && turnIDOf(raw) == w.turnID {
		w.reached = true
		return true
	}
	var l afterLine
	if json.Unmarshal(raw, &l) != nil {
		w.other, w.answered = true, false
		return false
	}
	if l.IsSidechain || (l.Type != "user" && l.Type != "assistant") {
		return false
	}
	dated := true
	if w.turnID == "" {
		at, err := time.Parse(time.RFC3339Nano, l.Timestamp)
		dated = err == nil
		if dated && !at.After(w.at) {
			w.reached = true
			return true
		}
	}
	w.other = true
	switch {
	case l.Type == "assistant":
		if l.Message.Model != "" && l.Message.Model != syntheticModel && !l.APIError {
			w.answered = true
		}
	case holdsResult(l.Message.Content):
		// A tool's result belongs to the turn that called the tool.
	default:
		if w.answered && dated && provesTurn(l, raw) {
			w.turn = true
		}
		w.answered = false
	}
	// Without a turn id a dated turn settles it. With one, the line it names
	// still has to turn up.
	return w.turn && w.turnID == ""
}

// provesTurn is whether l, a prompt read from raw, is one that proves a turn
// when the model answers it.
func provesTurn(l afterLine, raw []byte) bool {
	origin := l.TurnOrigin
	if origin == "" {
		// Builds that write no turnOrigin.
		origin = l.Origin.Kind
	}
	return slices.Contains(turnOrigins, origin) && !l.IsCompactSummary && !activity.WrittenByClaudeCode(raw)
}

// holdsResult is whether a user line's content holds a tool's result.
func holdsResult(content json.RawMessage) bool {
	blocks, _ := contentBlocks(content)
	return slices.ContainsFunc(blocks, func(b callBlock) bool { return b.Type == "tool_result" })
}

// walkBack hands f's lines to line from the last one back, until line reports
// it is done or turnIDMaxRead bytes were read. whole is whether every line was
// handed over. It reads as ReadLastTurnID does.
func walkBack(f *os.File, size int64, line func([]byte) (done bool)) (whole bool, err error) {
	// head is the start of a line whose beginning lies before pos.
	var head []byte
	for pos := size; pos > 0; {
		if size-pos >= turnIDMaxRead {
			return false, nil
		}
		n := min(int64(turnIDChunk), pos, turnIDMaxRead-(size-pos))
		pos -= n
		block := make([]byte, n, n+int64(len(head)))
		if _, err := f.ReadAt(block, pos); err != nil && err != io.EOF {
			return false, fmt.Errorf("reading the transcript: %w", err)
		}
		lines := bytes.Split(append(block, head...), []byte("\n"))
		first := 0
		if pos > 0 {
			first = 1
		}
		for i := len(lines) - 1; i >= first; i-- {
			if line(lines[i]) {
				return false, nil
			}
		}
		head = lines[0]
	}
	return true, nil
}
