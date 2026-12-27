package activity

import (
	"bytes"
	"encoding/json"
	"slices"
	"time"
)

// Doubt is a main-chain line that might have been a person's turn or answer
// and that nothing on it settles: a line that couldn't be read, a prompt with
// no label, one whose labels aren't among those known to be somebody else's,
// or a turn or answer with no readable time.
//
// At is when the line was written. A line with no time of its own takes the
// time of the next dated line, since it was written no later than that; it is
// zero when no dated line follows, and the line may then be as new as the
// read.
type Doubt struct {
	At time.Time
}

// after reports whether the doubtful line may have been written after since.
func (d Doubt) after(since time.Time) bool {
	return d.At.IsZero() || d.At.After(since)
}

// shape is what kind of content a user entry's message holds, read so a
// prompt with no label can be told from a tool result. The text is never
// kept. A longer word looked for here also raises longestShapeWord.
type shape struct {
	toolResult bool
}

// UnmarshalJSON never fails: a message in a form the scan doesn't know is not
// a tool result, so an unlabelled entry holding one is a doubt.
func (s *shape) UnmarshalJSON(data []byte) error {
	*s = shape{}
	var m struct {
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(data, &m) != nil || !bytes.HasPrefix(bytes.TrimSpace(m.Content), []byte("[")) {
		return nil
	}
	var blocks []struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(m.Content, &blocks) != nil {
		return nil
	}
	for _, b := range blocks {
		if b.Type == "tool_result" {
			s.toolResult = true
			return nil
		}
	}
	return nil
}

// longestShapeWord is the most bytes a JSON string can take and still be one
// of the words a shape is found by (message, content, type and tool_result):
// the longest of them with every letter written as an escape.
const longestShapeWord = len(`\u0000`) * len("tool_result")

// holdsToolResult reports whether the message on line is a tool result. line
// is one the decoder took. Tool results are most of a transcript, so the
// message text is emptied before the decoder runs again.
func holdsToolResult(p *projector, line []byte) bool {
	var m struct {
		Message shape `json:"message"`
	}
	return json.Unmarshal(p.emptied(bytes.TrimSpace(line), longestShapeWord), &m) == nil && m.Message.toolResult
}

// othersOrigins are the turnOrigin values, and othersKinds the origin.kind
// values on a build that writes no turnOrigin, that say something other than a
// person wrote the prompt. A value outside them and labelHuman is a doubt: a
// later Claude Code may label a person's turn in a way this niwa doesn't know.
var (
	othersOrigins = []string{"scheduled", "peer", "task_notification", "system", "sdk"}
	othersKinds   = []string{"task-notification"}
)

// noteDoubt records what line, decoded through p as e, adds to r's doubts, and
// reports whether it is one. ok is false for a line that couldn't be decoded.
func (r *Result) noteDoubt(p *projector, line []byte, e entry, ok bool) bool {
	at := lineTime(e, ok)
	dated := !at.IsZero()
	if dated {
		for i := len(r.Doubts) - 1; i >= 0 && r.Doubts[i].At.IsZero(); i-- {
			r.Doubts[i].At = at
		}
	}
	doubt := !ok || isDoubt(p, line, e, dated)
	if doubt {
		r.Doubts = append(r.Doubts, Doubt{At: at})
	}
	return doubt
}

// isDoubt reports whether line, decoded through p as e, might have been a
// person's turn or answer without the line settling it. A user entry with no
// label is one unless it holds a tool result or a dated answer, so a slash
// command's is, and so is one Claude Code marked as its own. A compaction's
// summary never might: Claude Code writes it, whatever label it carries.
func isDoubt(p *projector, line []byte, e entry, dated bool) bool {
	if e.Type != "user" || e.IsSidechain || e.IsCompactSummary {
		return false
	}
	switch {
	case e.TurnOrigin == "" && e.PromptSource == "" && e.Origin.Kind == "":
		if personAnswered(e) {
			return !dated
		}
		return !holdsToolResult(p, line)
	case isHuman(e):
		return !dated
	case e.TurnOrigin != "":
		return !slices.Contains(othersOrigins, e.TurnOrigin)
	}
	return !slices.Contains(othersKinds, e.Origin.Kind)
}

// Release is whether somebody deliberately took a session up again after a
// given time, as Released judges it.
type Release int

const (
	// NotReleased says nothing after the time was a person's or a deliberate
	// command's.
	NotReleased Release = iota
	// WasReleased says a person's turn or answer, or a turn a deliberate
	// command sent, came after the time.
	WasReleased
	// CantTell says something after the time might have been one, or the read
	// didn't reach back to the time.
	CantTell
)

// Released judges, at time now, whether a scan and the session's ledger show a
// deliberate use of the session after since. It is what decides whether a stop
// a person asked for still stands, so it answers WasReleased only on something
// it is sure of, and that wins wherever it sits: a doubtful line beside a
// person's own turn takes nothing away from the turn.
//
// These release: a person's turn no ledger entry claims, a person's answer to
// a permission prompt, and a turn claimed by a Deliberate entry itself newer
// than since. These don't: a turn labelled as somebody else's (a self-wake,
// another session's message, a task notification, the harness), an answer to a
// permission prompt that isn't a person's (personAnswered), and a turn claimed
// by any other entry, one written before since included, whose turn may land
// after it. Everything else dated after since leaves it in doubt: an
// ambiguous or unattributed turn, the transcript's opening turn, a turn or
// answer dated more than FutureSlack after now, and every Doubt. So does a
// read that doesn't reach back to since.
func Released(res Result, since, now time.Time, ledger ...Entry) Release {
	limit := now.Add(FutureSlack)
	doubt := false
	for _, at := range res.Answers {
		if !at.After(since) {
			continue
		}
		if !at.After(limit) {
			return WasReleased
		}
		doubt = true
	}

	turns := candidates(res, now)
	claimed, ambiguous, unattributed, by := claimBy(turns, ledger)
	judged := map[int]bool{}
	for i, t := range turns {
		judged[t.index] = true
		if !t.at.After(since) {
			continue
		}
		switch {
		case ambiguous[i] || unattributed[i]:
			doubt = true
		case !claimed[i], by[i].Deliberate && by[i].At.After(since):
			return WasReleased
		}
	}
	// The human-labelled turns that are no candidate: the opening turn, and
	// one dated too far ahead.
	for i, t := range res.Turns {
		if t.Readable && t.Human && !judged[i] && t.At.After(since) {
			doubt = true
		}
	}
	for _, d := range res.Doubts {
		if d.after(since) {
			doubt = true
		}
	}
	if !res.Whole && (res.FirstAt.IsZero() || res.FirstAt.After(since)) {
		doubt = true
	}
	if doubt {
		return CantTell
	}
	return NotReleased
}
