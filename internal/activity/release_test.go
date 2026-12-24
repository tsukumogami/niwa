package activity

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// The tests in this file cover Released: which lines and ledger entries after
// a stop show somebody took the session up again, which don't, and which leave
// it in doubt.

// stoppedAt is the time every test's stop is dated: half an hour before
// readNow, an hour and a half after the opening turn.
var stoppedAt = readNow.Add(-30 * time.Minute)

func stamp(t time.Time) string { return t.Format(time.RFC3339Nano) }

// raw is one user line at t with the given extra fields and message.
func raw(t time.Time, message, extra string) string {
	return fmt.Sprintf(`{"type":"user","isSidechain":false,"timestamp":%q,"message":%s%s}`+"\n", stamp(t), message, extra)
}

const (
	textMessage   = `{"role":"user","content":"hello"}`
	resultMessage = `{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"x"}]}`
)

func TestReleased(t *testing.T) {
	before, after := stoppedAt.Add(-time.Minute), stoppedAt.Add(time.Minute)
	human := func(at time.Time) string { return line(stamp(at), "human", "human", "go on") }
	other := func(origin string) string { return line(stamp(after), origin, origin, "x") }
	cases := []struct {
		name   string
		lines  string
		ledger []Entry
		want   Release
	}{
		{"nothing after the stop", human(before), nil, NotReleased},

		// Somebody took it up again.
		{"a person's turn", human(after), nil, WasReleased},
		{"a person's turn on a build with no turnOrigin", line(stamp(after), "", "human", "go on"), nil, WasReleased},
		{"a person's answer to a prompt", raw(after, resultMessage, `,"permissionDecision":{"decision":"accept","source":"user_temporary"}`), nil, WasReleased},
		{"a turn a deliberate command after the stop sent", human(after.Add(5 * time.Second)), []Entry{{At: after, Deliberate: true}}, WasReleased},
		{"a person's turn beside a doubtful line", raw(after, textMessage, "") + human(after.Add(time.Minute)), nil, WasReleased},

		// Somebody else's turns.
		{"a task notification", other("task_notification"), nil, NotReleased},
		{"a scheduled self-wake", other("scheduled"), nil, NotReleased},
		{"another session's message", other("peer"), nil, NotReleased},
		{"the harness", other("system"), nil, NotReleased},
		{"a program over the sdk", other("sdk"), nil, NotReleased},
		{"a task notification on a build with no turnOrigin", line(stamp(after), "", "task-notification", "x"), nil, NotReleased},
		{"a tool result", raw(after, resultMessage, ""), nil, NotReleased},
		{"a setting's answer to a prompt", raw(after, resultMessage, `,"permissionDecision":{"decision":"accept","source":"config"}`), nil, NotReleased},
		{"a sidechain prompt", strings.Replace(raw(after, textMessage, ""), `"isSidechain":false`, `"isSidechain":true`, 1), nil, NotReleased},
		{"a turn a program sent", human(after.Add(5 * time.Second)), []Entry{{At: after}}, NotReleased},
		{"a turn a command before the stop sent", human(after), []Entry{{At: before, Deliberate: true}}, NotReleased},
		{"a deliberate entry whose turn never landed", "", []Entry{{At: after, Deliberate: true}}, NotReleased},

		{"a compaction's summary with no label", summary(stamp(after), ""), nil, NotReleased},
		{"a compaction's summary in a person's turn", summary(stamp(after), "human"), nil, NotReleased},
		{"a compaction's summary with an unknown label", summary(stamp(after), "telepathy"), nil, NotReleased},
		{"a compaction's summary with no readable time", summary("not a time", "human"), nil, NotReleased},
		{"an unreadable line before a summary before the stop", "{not json\n" + summary(stamp(before), "human"), nil, NotReleased},

		// What niwa can't name.
		{"a prompt with no label", raw(after, textMessage, ""), nil, CantTell},
		{"a prompt whose message has an unknown form", raw(after, `7`, ""), nil, CantTell},
		{"a turn with an unknown label", other("telepathy"), nil, CantTell},
		{"a turn with an unknown kind", line(stamp(after), "", "telepathy", "x"), nil, CantTell},
		{"a line that can't be read", "{not json\n", nil, CantTell},
		{"a person's turn with no readable time", strings.Replace(human(after), stamp(after), "not a time", 1), nil, CantTell},
		{"a person's answer with no readable time", strings.Replace(raw(after, resultMessage, `,"permissionDecision":{"source":"user_temporary"}`), stamp(after), "not a time", 1), nil, CantTell},
		{"a turn dated past the slack", human(readNow.Add(time.Hour)), nil, CantTell},
		{"an answer dated past the slack", raw(readNow.Add(time.Hour), resultMessage, `,"permissionDecision":{"source":"user_temporary"}`), nil, CantTell},
		{"a resume outside niwa", human(after.Add(5 * time.Second)), []Entry{{At: after, OutsideResume: true}}, CantTell},
		{"two turns one program's entry may have sent", human(after.Add(5*time.Second)) + human(after.Add(9*time.Second)), []Entry{{At: after}}, CantTell},

		// The same lines before the stop say nothing about after it.
		{"a person's answer before the stop", raw(before, resultMessage, `,"permissionDecision":{"decision":"accept","source":"user_temporary"}`), nil, NotReleased},
		{"a doubtful line before the stop", raw(before, textMessage, ""), nil, NotReleased},
		{"an unreadable line before a dated one before the stop", "{not json\n" + human(before), nil, NotReleased},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := Scan(writeTranscript(t, line(opening, "human", "human", "the dispatch prompt")+tc.lines), MaxRead)
			if err != nil {
				t.Fatal(err)
			}
			if got := Released(res, stoppedAt, readNow, tc.ledger...); got != tc.want {
				t.Errorf("Released = %v, want %v (scan %+v)", got, tc.want, res)
			}
		})
	}
}

// The opening turn is the dispatch prompt, not a person's: one newer than the
// stop leaves it in doubt.
func TestReleasedOpeningTurnAfterTheStop(t *testing.T) {
	res, err := Scan(writeTranscript(t, line(stamp(stoppedAt.Add(time.Minute)), "human", "human", "go")), MaxRead)
	if err != nil {
		t.Fatal(err)
	}
	if got := Released(res, stoppedAt, readNow); got != CantTell {
		t.Errorf("Released = %v, want CantTell", got)
	}
}

// A tail read that starts after the stop can't say what came between; one
// that reaches back past the stop can.
func TestReleasedTailRead(t *testing.T) {
	other := func(at time.Time) string {
		return line(stamp(at), "scheduled", "scheduled", strings.Repeat("x", 400))
	}
	lines := line(opening, "human", "human", "go")
	for i := range 20 {
		lines += other(stoppedAt.Add(time.Duration(i-10) * time.Minute))
	}
	p := writeTranscript(t, lines)
	for _, tc := range []struct {
		bytes int64
		want  Release
	}{{1500, CantTell}, {int64(len(lines)) - 700, NotReleased}, {MaxRead, NotReleased}} {
		res, err := Scan(p, tc.bytes)
		if err != nil {
			t.Fatal(err)
		}
		if got := Released(res, stoppedAt, readNow); got != tc.want {
			t.Errorf("a read of %d bytes: Released = %v, want %v (first at %v)", tc.bytes, got, tc.want, res.FirstAt)
		}
	}
}
