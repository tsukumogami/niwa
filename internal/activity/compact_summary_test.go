package activity

import (
	"fmt"
	"strings"
	"testing"
)

// summary is the entry Claude Code writes for a compaction: a user entry with
// isCompactSummary, carrying the turnOrigin of the turn that was running.
func summary(ts, turnOrigin string) string {
	s := fmt.Sprintf(`{"type":"user","isSidechain":false,"isCompactSummary":true,"timestamp":%q,"message":{"role":"user","content":"a summary"}`, ts)
	if turnOrigin != "" {
		s += fmt.Sprintf(`,"turnOrigin":%q`, turnOrigin)
	}
	return s + "}\n"
}

// A compaction summary carries the label of the turn it interrupted, but
// nobody typed it. A person's own turn beside one still counts, and only the
// flag makes an entry a summary, never its text.
func TestCompactSummaryIsNoTurn(t *testing.T) {
	const (
		before = "2026-12-07T10:30:00Z"
		at     = "2026-12-07T10:31:00Z"
		after  = "2026-12-07T10:32:00Z"
	)
	first := line(opening, "human", "human", "go")
	const text = "This session is being continued from a previous conversation"
	cases := []struct {
		name, transcript string
		want             string // the person's time, "" for none
		turns            int
		typed            bool
	}{
		{"in the opening turn", first + summary(at, "human"), "", 1, false},
		{"without a label", first + summary(at, ""), "", 1, false},
		{"in another session's turn", first + line(before, "peer", "peer", "hi") + summary(at, "peer"), "", 2, false},
		{"after a person's turn", first + line(before, "human", "human", "hi") + summary(at, "human"), before, 2, true},
		{"before a person's turn", first + summary(at, "human") + line(after, "human", "human", "hi"), after, 2, true},
		// The summary covers the opening turn, so the first turn after it is
		// a person's and not the dispatch prompt.
		{"first in the transcript", summary(before, "human") + line(at, "human", "human", "hi"), at, 1, true},
		{"first, in another session's turn", summary(before, "peer") + line(at, "human", "human", "hi"), at, 1, true},
		{"first, without a label", summary(before, "") + line(at, "human", "human", "hi"), at, 1, true},
		{"after another session's opening turn", line(opening, "peer", "peer", "hi") + summary(before, "peer") + line(at, "human", "human", "hi"), at, 2, true},
		{"a person's turn that reads like one", first + line(at, "human", "human", text), at, 2, true},
		{"the flag set to false", first + strings.Replace(summary(at, "human"), `Summary":true`, `Summary":false`, 1), at, 2, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := Scan(writeTranscript(t, tc.transcript), MaxRead)
			if err != nil {
				t.Fatal(err)
			}
			if len(res.Turns) != tc.turns {
				t.Errorf("turns = %+v, want %d", res.Turns, tc.turns)
			}
			got := Resolve(res, readNow)
			if tc.want == "" {
				if got.State != StateNone {
					t.Errorf("activity = %+v, want none", got)
				}
			} else if got.State != StateAt || !got.At.Equal(mustTime(t, tc.want)) {
				t.Errorf("activity = %+v, want %s", got, tc.want)
			}
			if typed := PersonTyped(res, readNow); typed != tc.typed {
				t.Errorf("PersonTyped = %v, want %v", typed, tc.typed)
			}
		})
	}
}
