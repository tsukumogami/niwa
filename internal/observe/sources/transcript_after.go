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
	"strings"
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
	// TurnCutAfter is one with a turn after the time asked about that the
	// model didn't end, and no turn that proves the session went on since.
	// Only a read without a turn id gives it.
	TurnCutAfter
	// TurnInterruptedAfter is one that holds Claude Code's marker of a person's
	// interruption after the time asked about, with no turn since that proves the
	// person went on. Claude Code 2.1.353 was seen to leave that marker for a
	// person's Escape and not for a stop by niwa; no other version was looked at.
	// Only a read without a turn id gives it.
	TurnInterruptedAfter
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
		Model      string          `json:"model"`
		StopReason string          `json:"stop_reason"`
		Content    json.RawMessage `json:"content"`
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
// With a turnID the stop is known, and a turn after it counts even when it was
// cut off itself. Without one, a turn cut off after at may be the one the stop
// cut, and a later turn that ended well (a keep-alive's) would hide it. So the
// newest turn that settles it decides:
//
//   - one that holds the marker of a person's interruption, and that the model
//     didn't end, is TurnInterruptedAfter, whatever its prompt's label and
//     whether its prompt is after at or before it;
//   - one the model answered and didn't end is TurnCutAfter, whatever its
//     prompt's label. It ended only when its last answer line has the
//     stop_reason end_turn. When no person's prompt began it, an interruption
//     before it still counts;
//   - one of turnOrigins that the model did end is TurnRanAfter, unless another
//     prompt after it got no answer: then it is TurnAfterUnknown;
//   - one of turnOrigins with no answer is TurnAfterUnknown, unless it is a
//     command Claude Code handles itself, which never gets one.
//
// A line that can't be decoded ends the walk as TurnAfterUnknown then, whatever
// is before it. Where either of these two finds a turn after it that was cut off
// and that no person's prompt began, that turn makes it TurnCutAfter.
// A line withinTurn takes for a note doesn't begin a turn here: an answer Claude
// Code asked for that way after a cut would pass for the end of the turn cut.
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
	case w.settled:
		return w.answer, nil
	case turnID == "" && w.interrupted && !w.ended:
		// The turn the walk ended in began before the time asked about.
		return TurnInterruptedAfter, nil
	case w.cutLater:
		return TurnCutAfter, nil
	case w.reached && w.turn:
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

	// Without a turn id: what was seen of the turn the walk is in, and the
	// answer once a turn settled it.
	model       bool // an answer of the model
	ended       bool // the last of them ended the turn
	interrupted bool // Claude Code's marker of a person's interruption
	cutLater    bool // a turn after this one, not a person's, was cut off
	openLater   bool // a prompt after this turn got no answer
	settled     bool
	answer      TurnAfter
}

// settle ends a walk without a turn id.
func (w *afterWalk) settle(answer TurnAfter) (done bool) {
	if w.cutLater && answer != TurnInterruptedAfter {
		answer = TurnCutAfter
	}
	w.settled, w.answer = true, answer
	return true
}

// prompt looks at the prompt that began the turn the walk was in, for a walk
// without a turn id, and reports whether that turn settles it.
func (w *afterWalk) prompt(l afterLine, raw []byte, dated bool) (done bool) {
	proves := provesTurn(l, raw)
	cut := w.model && !w.ended
	unanswered := !w.model && !ownCommand(l.Message.Content)
	switch {
	case w.interrupted && !w.ended:
		return w.settle(TurnInterruptedAfter)
	case cut && dated && proves:
		return w.settle(TurnCutAfter)
	case cut && !dated, unanswered && proves:
		return w.settle(TurnAfterUnknown)
	case w.answered && dated && proves && w.openLater:
		return w.settle(TurnAfterUnknown)
	case w.answered && dated && proves:
		return w.settle(TurnRanAfter)
	}
	w.cutLater = w.cutLater || cut
	w.openLater = w.openLater || unanswered
	w.model, w.ended, w.interrupted = false, false, false
	return false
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
		return w.turnID == "" && w.settle(TurnAfterUnknown)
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
			if !w.model {
				w.ended = l.Message.StopReason == "end_turn"
			}
			w.answered, w.model = true, true
		}
	case holdsResult(l.Message.Content):
		// A tool's result belongs to the turn that called the tool.
		w.interrupted = w.interrupted || personInterrupted(l.Message.Content)
	case w.turnID != "":
		// The line the turn id names still has to turn up.
		w.turn = w.turn || w.answered && provesTurn(l, raw)
		w.answered = false
	case personInterrupted(l.Message.Content):
		w.interrupted = true
	case withinTurn(l, raw):
		// An answer after it isn't the prompt's own, but the turn goes on.
		w.answered = false
	default:
		done = w.prompt(l, raw, dated)
		w.answered = false
	}
	return done
}

// withinTurn is whether l, a user line read from raw, is one Claude Code writes
// in the middle of a turn: a compaction's summary, or a line it marks as its
// own that names no other sender. A message from another session is marked too,
// and starts a turn.
func withinTurn(l afterLine, raw []byte) bool {
	return l.IsCompactSummary || l.TurnOrigin == "" && l.Origin.Kind == "" && activity.WrittenByClaudeCode(raw)
}

// The start of a command Claude Code handles itself and of what one printed,
// which the model never answers (a skill's command starts another way), and of
// the marker it writes for a turn a person interrupted.
const (
	ownCommandPrefix        = "<command-name>"
	ownCommandOutputPrefix  = "<local-command-stdout>"
	personInterruptedPrefix = "[Request interrupted by user"
)

// ownCommand is whether a prompt's content is a command Claude Code handles, or
// what one printed.
func ownCommand(content json.RawMessage) bool {
	return startsWith(content, ownCommandPrefix) || startsWith(content, ownCommandOutputPrefix)
}

// personInterrupted is whether a user line's content, or a tool's result in it,
// is the marker of a person's interruption.
func personInterrupted(content json.RawMessage) bool {
	if startsWith(content, personInterruptedPrefix) {
		return true
	}
	blocks, _ := contentBlocks(content)
	return slices.ContainsFunc(blocks, func(b callBlock) bool {
		return b.Type == "tool_result" && startsWith(b.Content, personInterruptedPrefix)
	})
}

// startsWith is whether content, a string or blocks whose first is text, starts
// with prefix.
func startsWith(content json.RawMessage, prefix string) bool {
	var text string
	if json.Unmarshal(content, &text) != nil {
		var parts []struct {
			Text string `json:"text"`
		}
		if json.Unmarshal(content, &parts) != nil || len(parts) == 0 {
			return false
		}
		text = parts[0].Text
	}
	return strings.HasPrefix(strings.TrimSpace(text), prefix)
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
