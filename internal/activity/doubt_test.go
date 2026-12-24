package activity

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// turnOf is what a scan makes of one line's turn, for project_test.go: the
// line decoded through p, then judged. The rules refTurnOf repeats are judge's.
func turnOf(p *projector, line []byte, tooLong bool) (Turn, int) {
	return judge(decodeLine(p, line, tooLong))
}

// refDoubts is what Scan's Doubts and FirstAt were before the projector: every
// line decoded whole, its message with it. The projector drops the message,
// and the scan has to answer as if it hadn't. The rules are noteDoubt's and
// isDoubt's: when those change on purpose, change them here too.
func refDoubts(lines [][]byte) (doubts []Doubt, first time.Time) {
	for _, line := range lines {
		if len(line) == 0 {
			continue
		}
		var e struct {
			entry
			Message shape `json:"message"`
		}
		line = bytes.TrimSpace(line)
		if len(line) > 0 && json.Unmarshal(line, &e) != nil {
			doubts = append(doubts, Doubt{})
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, e.Timestamp)
		dated := err == nil
		if dated {
			if first.IsZero() {
				first = at
			}
			for i := len(doubts) - 1; i >= 0 && doubts[i].At.IsZero(); i-- {
				doubts[i].At = at
			}
		}
		if e.Type != "user" || e.IsSidechain || e.IsCompactSummary {
			continue
		}
		var doubt bool
		switch {
		case e.TurnOrigin == "" && e.PromptSource == "" && e.Origin.Kind == "":
			if strings.HasPrefix(e.PermissionDecision.Source, personDecisionPrefix) {
				doubt = !dated
			} else {
				doubt = !e.Message.toolResult
			}
		case isHuman(e.entry):
			doubt = !dated
		case e.TurnOrigin != "":
			doubt = !slices.Contains(othersOrigins, e.TurnOrigin)
		default:
			doubt = !slices.Contains(othersKinds, e.Origin.Kind)
		}
		if doubt {
			doubts = append(doubts, Doubt{At: at})
		}
	}
	return doubts, first
}

// messageLines are unlabelled user entries whose message is written in each
// way the decoder treats specially. The comment on each group says how it
// reads.
func messageLines() []string {
	const (
		result = `{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"x"}]}`
		text   = `{"role":"user","content":"hello"}`
		at     = `,"timestamp":"2026-12-07T11:00:00Z"`
	)
	user := func(members string) string { return `{"type":"user"` + at + members + `}` }
	// Every letter of a word as an escape: the longest it can be written.
	escaped := func(word string) string {
		var b strings.Builder
		for _, c := range word {
			fmt.Fprintf(&b, `\u%04x`, c)
		}
		return b.String()
	}
	long := strings.Repeat(`a \"type\":\"tool_result\" \\ `, 50)
	// Nested past what the projector follows, so the entry is decoded in full.
	deep := strings.Repeat(`[`, maxProjectDepth) + `"` + long + `"` + strings.Repeat(`]`, maxProjectDepth)
	return []string{
		// Deep lines: a tool result, no doubt, and a prompt, a doubt.
		user(`,"message":{"content":[{"type":"tool_result","content":` + deep + `}]}`),
		user(`,"message":{"content":[{"type":"text","text":` + deep + `}]}`),
		// Bytes that aren't UTF-8 in the text: a tool result, then a prompt.
		user(`,"message":{"content":[{"type":"tool_result","content":"` + "\xff" + `"}]}`),
		user(`,"message":{"content":[{"type":"text","text":"` + "\xff" + `"}]}`),
		// Tool results with long text around the words that say so.
		user(`,"message":{"content":[{"type":"text","text":"` + long + `"},{"type":"tool_result","content":"` + long + `"}]},"` + long + `":"` + long + `"`),
		user(`,"` + escaped("message") + `":{"` + escaped("content") + `":[{"` + escaped("type") + `":"` + escaped("tool_result") + `"}]}`),
		// Tool results: no doubt.
		user(`,"message":` + result),
		user(`,"MESSAGE":` + result),
		user(`,"m\u0065ssage":` + result),
		user(`,"me\u017fsage":` + result),
		user(`,"message":` + text + `,"message":` + result),
		user(`,"message":{"content":[{"type":"text"},{"type":"tool\u005fresult"}]}`),
		user(`,"message":`+result) + "\u2003",
		"\u00a0" + user(`,"message":`+result),
		`{"message":` + result + at + `,"type":"user"}`,
		// Anything else: a doubt.
		user(`,"message":{"content":"` + long + `"}`),
		user(`,"message":{"content":[{"type":"` + long + `","text":"tool_result"}]}`),
		user(``),
		user(`,"message":` + text),
		user(`,"message":` + result + `,"message":` + text),
		user(`,"message":` + result + `,"message":null`),
		user(`,"message":{"content":[{"type":"text","text":"tool_result"}]}`),
		user(`,"message":{"content":[{"type":5},{"type":"tool_result"}]}`),
		user(`,"message":[` + result + `]`),
		user(`,"data":{"message":` + result + `}`),
	}
}

// The scan's doubts and first time are what decoding every line whole gives,
// on the lines where a cheaper reader could part from the decoder.
func TestDoubtsMatchDecoder(t *testing.T) {
	all := slices.Concat(messageLines(), projectLines())
	for _, l := range fixtureLines(t) {
		all = append(all, string(l))
	}
	// Each line alone, so a wrong answer names its line, then all in one
	// scan, where an undated doubt takes a later line's time. The reference
	// splits what was written, since a few of projectLines hold a newline.
	check := func(name, content string) {
		t.Helper()
		res, err := Scan(writeTranscript(t, content), 1<<30)
		if err != nil {
			t.Fatal(err)
		}
		doubts, first := refDoubts(bytes.Split([]byte(content), []byte("\n")))
		if !slices.EqualFunc(res.Doubts, doubts, func(a, b Doubt) bool { return a.At.Equal(b.At) }) || !res.FirstAt.Equal(first) {
			t.Errorf("%s: %d doubts, first at %v; want %d, first at %v", name, len(res.Doubts), res.FirstAt, len(doubts), first)
		}
	}
	for _, l := range messageLines() {
		check(l, l+"\n")
	}
	check("all lines", strings.Join(all, "\n")+"\n")
}

// An unlabelled tool result is no doubt up to the longest line the scan
// decodes. One byte more and nobody can tell what the line is: a doubt, dated
// by the next line with a time.
func TestTooLongToolResultIsADoubt(t *testing.T) {
	const (
		head = `{"type":"user","timestamp":"2026-12-07T11:00:00Z","message":{"content":[{"type":"tool_result","content":"`
		tail = `"}]}}`
		next = `{"type":"assistant","timestamp":"2026-12-07T11:05:00Z"}`
	)
	for _, tc := range []struct {
		size int
		want []Doubt
	}{
		{MaxLine, nil},
		{MaxLine + 1, []Doubt{{At: time.Date(2026, 12, 7, 11, 5, 0, 0, time.UTC)}}},
	} {
		long := head + strings.Repeat("x", tc.size-len(head)-len(tail)) + tail
		res, err := Scan(writeTranscript(t, long+"\n"+next+"\n"), 1<<30)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.EqualFunc(res.Doubts, tc.want, func(a, b Doubt) bool { return a.At.Equal(b.At) }) {
			t.Errorf("a tool result of %d bytes: doubts %v, want %v", tc.size, res.Doubts, tc.want)
		}
	}
}

// An unlabelled tool result after a stop is no doubt, however its message is
// written, and an unlabelled prompt with text is one.
func TestUnlabelledToolResultAfterAStop(t *testing.T) {
	after := stoppedAt.Add(time.Minute)
	for _, tc := range []struct {
		name, message string
		doubts        int
		want          Release
	}{
		{"a tool result", resultMessage, 0, NotReleased},
		{"a prompt with text", textMessage, 1, CantTell},
	} {
		res, err := Scan(writeTranscript(t, line(opening, "human", "human", "the dispatch prompt")+raw(after, tc.message, "")), MaxRead)
		if err != nil {
			t.Fatal(err)
		}
		if got := Released(res, stoppedAt, readNow); len(res.Doubts) != tc.doubts || got != tc.want {
			t.Errorf("%s: %d doubts, Released = %v; want %d, %v", tc.name, len(res.Doubts), got, tc.doubts, tc.want)
		}
	}
}
