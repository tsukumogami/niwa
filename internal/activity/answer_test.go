package activity

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// answer is a tool result entry whose permissionDecision.source is source,
// with a tool result body of text.
func answer(ts, source string, sidechain bool, text string) string {
	return fmt.Sprintf(`{"type":"user","isSidechain":%t,"timestamp":%q,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t","content":%q}]},"permissionDecision":{"decision":"accept","source":%q}}`+"\n",
		sidechain, ts, text, source)
}

func TestAnswers(t *testing.T) {
	typed := mustTime(t, "2026-12-07T10:01:00Z")
	later := mustTime(t, "2026-12-07T10:02:00Z")
	cases := []struct {
		name    string
		content string
		ledger  []time.Time
		want    Activity
	}{
		{
			name:    "an approval after the typed turn moves activity to it",
			content: line(opening, "human", "human", "go") + line("2026-12-07T10:01:00Z", "human", "human", "hi") + answer("2026-12-07T10:02:00Z", "user_temporary", false, "ok"),
			want:    Activity{State: StateAt, At: later},
		},
		{
			name:    "a refusal counts like an approval",
			content: line(opening, "human", "human", "go") + line("2026-12-07T10:01:00Z", "human", "human", "hi") + answer("2026-12-07T10:02:00Z", "user_reject", false, "no"),
			want:    Activity{State: StateAt, At: later},
		},
		{
			name:    "an approval before the typed turn leaves the typed turn",
			content: line(opening, "human", "human", "go") + answer("2026-12-07T10:00:30Z", "user_temporary", false, "ok") + line("2026-12-07T10:01:00Z", "human", "human", "hi"),
			want:    Activity{State: StateAt, At: typed},
		},
		{
			name:    "a setting's answer doesn't count",
			content: line(opening, "human", "human", "go") + line("2026-12-07T10:01:00Z", "human", "human", "hi") + answer("2026-12-07T10:02:00Z", "config", false, "ok"),
			want:    Activity{State: StateAt, At: typed},
		},
		{
			name:    "a hook's answer doesn't count",
			content: line(opening, "human", "human", "go") + line("2026-12-07T10:01:00Z", "human", "human", "hi") + answer("2026-12-07T10:02:00Z", "hook", false, "no"),
			want:    Activity{State: StateAt, At: typed},
		},
		{
			name:    "a sidechain's answer doesn't count",
			content: line(opening, "human", "human", "go") + answer("2026-12-07T10:02:00Z", "user_temporary", true, "ok"),
			want:    Activity{State: StateNone},
		},
		{
			name:    "an answer is the activity when nobody typed",
			content: line(opening, "human", "human", "go") + answer("2026-12-07T10:02:00Z", "user_temporary", false, "ok"),
			want:    Activity{State: StateAt, At: later},
		},
		{
			name:    "an answer dated past the slack doesn't count",
			content: line(opening, "human", "human", "go") + answer("2099-01-01T00:00:00Z", "user_temporary", false, "ok"),
			want:    Activity{State: StateNone},
		},
		{
			name:    "a ledger entry just before an answer claims nothing",
			content: line(opening, "human", "human", "go") + answer("2026-12-07T10:02:00Z", "user_reject", false, "no"),
			ledger:  []time.Time{later.Add(-3 * time.Second)},
			want:    Activity{State: StateAt, At: later},
		},
		{
			name: "an answer newer than an ambiguous turn settles the read",
			content: line(opening, "human", "human", "go") + line("2026-12-07T10:01:00Z", "human", "human", "a") +
				line("2026-12-07T10:01:10Z", "human", "human", "b") + answer("2026-12-07T10:02:00Z", "user_temporary", false, "ok"),
			ledger: []time.Time{typed.Add(-time.Second)},
			want:   Activity{State: StateAt, At: later},
		},
		{
			name: "an answer older than an ambiguous turn leaves it unknown",
			content: line(opening, "human", "human", "go") + answer("2026-12-07T10:00:30Z", "user_temporary", false, "ok") +
				line("2026-12-07T10:01:00Z", "human", "human", "a") + line("2026-12-07T10:01:10Z", "human", "human", "b"),
			ledger: []time.Time{typed.Add(-time.Second)},
			want:   Activity{State: StateUnknown, Reason: ReasonAmbiguousClaim},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := Scan(writeTranscript(t, tc.content), MaxRead)
			if err != nil {
				t.Fatal(err)
			}
			got := Resolve(res, readNow, ProgramEntries(tc.ledger...)...)
			if got.State != tc.want.State || !got.At.Equal(tc.want.At) || got.Reason != tc.want.Reason {
				t.Errorf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

// An answer in the tail of a transcript longer than the read gives the
// activity rather than beyond-read.
func TestAnswerInTail(t *testing.T) {
	content := line(opening, "human", "human", "go") + filler(64<<10) + answer("2026-12-07T10:02:00Z", "user_temporary", false, "ok")
	res, err := Scan(writeTranscript(t, content), 32<<10)
	if err != nil {
		t.Fatal(err)
	}
	if got := Resolve(res, readNow); got.State != StateAt || !got.At.Equal(mustTime(t, "2026-12-07T10:02:00Z")) {
		t.Errorf("got %+v, want at the answer", got)
	}
}

// Answering a prompt isn't typing one: PersonTyped ignores answers, so a
// claimed typed turn followed by a person's approval is still no person's turn.
func TestAnswerIsNotATypedTurn(t *testing.T) {
	typed := mustTime(t, "2026-12-07T10:01:00Z")
	content := line(opening, "human", "human", "go") + line("2026-12-07T10:01:00Z", "human", "human", "retask") +
		answer("2026-12-07T10:02:00Z", "user_temporary", false, "ok")
	res, err := Scan(writeTranscript(t, content), MaxRead)
	if err != nil {
		t.Fatal(err)
	}
	if PersonTyped(res, readNow, ProgramEntries(typed.Add(-3*time.Second))...) {
		t.Error("a claimed typed turn followed by an approval read as a person's turn")
	}
	if !PersonTyped(res, readNow) {
		t.Error("an unclaimed typed turn followed by an approval didn't read as a person's turn")
	}
}

// The tool result body of an answer never reaches what Scan returns.
func TestAnswerBodyNeverSurfaces(t *testing.T) {
	const marker = "MARKER-a9c2d4"
	res, err := Scan(writeTranscript(t, line(opening, "human", "human", "go")+answer("2026-12-07T10:02:00Z", "user_temporary", false, marker)), MaxRead)
	if err != nil {
		t.Fatal(err)
	}
	if dump := fmt.Sprintf("%#v", res); strings.Contains(dump, marker) {
		t.Errorf("marker in scan output: %s", dump)
	}
	if len(res.Answers) != 1 {
		t.Errorf("answers = %v, want one", res.Answers)
	}
}
