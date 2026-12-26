package activity

import (
	"strings"
	"testing"
	"time"
)

// unlabelledOpenings are the ways a prompt with no label can open a
// transcript, the first line written at at.
func unlabelledOpenings(at time.Time) map[string]string {
	output := `{"content":"<local-command-stdout>ok</local-command-stdout>"}`
	caveat := raw(at, `{"content":"<local-command-caveat>x</local-command-caveat>"}`, `,"isMeta":true`)
	return map[string]string{
		"a command in a user entry":          userCommand(at, ""),
		"a command marked local":             userCommand(at, `,"rowSource":"local"`),
		"a command in a system entry":        localCommand(at, ""),
		"a prompt with no label":             raw(at, textMessage, ""),
		"a prompt in a text block":           raw(at, `{"content":[{"type":"text","text":"hello"}]}`, ""),
		"a caveat, a command and its output": caveat + userCommand(at, "") + raw(at, output, ""),
		"two commands":                       localCommand(at, "") + userCommand(at, ""),
		"a command after a peer's message":   line(stamp(at), "peer", "peer", "x") + userCommand(at, ""),
		"a command after a tool result":      raw(at, resultMessage, "") + userCommand(at, ""),
	}
}

// After an entry with no label that opened the transcript, the first turn
// labelled as a person's isn't the opening one: it counts like any other.
func TestFirstMessageAfterAnUnlabelledOpening(t *testing.T) {
	opened, at := ago(2*time.Hour), ago(time.Hour)
	sent := ProgramEntries(at.Add(-3 * time.Second))
	for name, start := range unlabelledOpenings(opened) {
		res := scanWritten(t, start+replyAt(opened)+typedAt(at), readNow)
		if a := Resolve(res, readNow); a.State != StateAt || !a.At.Equal(at) {
			t.Errorf("%s: activity = %+v, want the first message", name, a)
		}
		if got := Released(res, opened.Add(time.Minute), readNow); got != WasReleased {
			t.Errorf("%s: Released = %v, want WasReleased", name, got)
		}
		// When niwa sent that message, its ledger entry claims it, and not
		// the one a person typed next.
		if a := Resolve(res, readNow, sent...); a.State != StateNone {
			t.Errorf("%s: activity = %+v after niwa's own first message, want none", name, a)
		}
		next := at.Add(10 * time.Minute)
		res = scanWritten(t, start+typedAt(at)+typedAt(next), readNow)
		if a := Resolve(res, readNow, sent...); a.State != StateAt || !a.At.Equal(next) {
			t.Errorf("%s: activity = %+v, want the second message", name, a)
		}
	}
}

// The entry with no label is nobody's activity itself, whatever follows it.
func TestUnlabelledOpeningIsNoActivity(t *testing.T) {
	at := ago(time.Hour)
	for name, start := range map[string]string{
		"a command in a user entry":   userCommand(at, ""),
		"a command in a system entry": localCommand(at, ""),
		"a prompt with no label":      raw(at, textMessage, ""),
	} {
		res := scanWritten(t, start+replyAt(at), readNow)
		a := Resolve(res, readNow)
		if a.State != StateNone {
			t.Errorf("%s: activity = %+v, want none", name, a)
		}
		if got := MaybeNewer(res, a, readNow); !got.IsZero() {
			t.Errorf("%s: maybe active at %v, want none", name, got)
		}
	}
}

// The first turn labelled as a person's stays the opening one, a dispatch
// prompt that counts as nothing, when what comes before it is no prompt with
// no label: an entry Claude Code marked as its own, a line that isn't a
// prompt, a turn somebody else's label names, or a line nothing can be read of.
// What comes after it changes nothing.
func TestDispatchPromptStaysTheOpeningTurn(t *testing.T) {
	before, at := ago(2*time.Hour), ago(time.Hour)
	sidechain := func(l string) string {
		return strings.Replace(l, `"isSidechain":false`, `"isSidechain":true`, 1)
	}
	for name, start := range map[string]string{
		"nothing":                       "",
		"a caveat":                      raw(before, `{"content":"<local-command-caveat>x</local-command-caveat>"}`, `,"isMeta":true`),
		"a note by the harness":         raw(before, textMessage, `,"rowSource":"harness"`),
		"an entry of a tool call":       raw(before, textMessage, `,"sourceToolUseID":"t1"`),
		"a marked command":              userCommand(before, `,"isMeta":true`),
		"a marked local command":        localCommand(before, `,"isMeta":true`),
		"a local command's output":      systemLine(before, "local_command", `,"content":"<local-command-stdout>ok</local-command-stdout>"`),
		"another system entry":          systemLine(before, "turn_duration", ""),
		"an automatic compaction":       compaction(before, `,"compactMetadata":{"trigger":"auto"}`),
		"a compaction somebody ordered": compaction(before, `,"compactMetadata":{"trigger":"manual"}`),
		"a tool result":                 raw(before, resultMessage, ""),
		"another session's message":     line(stamp(before), "peer", "peer", "x"),
		"a command by another session":  line(stamp(before), "peer", "peer", "<command-name>/model</command-name>"),
		"a prompt on a sidechain":       sidechain(raw(before, textMessage, "")),
		"a command on a sidechain":      sidechain(userCommand(before, "")),
		"a line that can't be read":     "{\n",
		"a line over 1 MiB":             `{"x":"` + strings.Repeat("m", MaxLine) + `"}` + "\n",
	} {
		for after, end := range map[string]string{
			"":                                    "",
			" and then a command":                 userCommand(at.Add(time.Minute), ""),
			" and then a prompt with no label":    raw(at.Add(time.Minute), textMessage, ""),
			" and then a command in a system row": localCommand(at.Add(time.Minute), ""),
		} {
			res := scanWritten(t, start+typedAt(at)+end, readNow)
			if a := Resolve(res, readNow); a.State != StateNone {
				t.Errorf("%s%s: activity = %+v, want none", name, after, a)
			}
		}
	}
}

// Whether a person typed the turn a command runs in is judged more strictly:
// the first turn with a person's label never passes, whatever opened the
// transcript, and the second does.
func TestPersonTypedAfterAnUnlabelledOpening(t *testing.T) {
	opened, at := ago(2*time.Hour), ago(time.Hour)
	for name, start := range unlabelledOpenings(opened) {
		if PersonTyped(scanWritten(t, start+typedAt(at), readNow), readNow) {
			t.Errorf("%s: the first message read as typed by a person", name)
		}
		if !PersonTyped(scanWritten(t, start+typedAt(at)+typedAt(at.Add(time.Minute)), readNow), readNow) {
			t.Errorf("%s: the second message didn't read as typed by a person", name)
		}
	}
}
