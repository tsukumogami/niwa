package activity

import (
	"os"
	"strings"
	"testing"
	"time"
)

// ago is a time before readNow, when these made-up transcripts are read.
func ago(d time.Duration) time.Time { return readNow.Add(-d) }

func typedAt(at time.Time) string { return line(at.Format(time.RFC3339Nano), "human", "human", "hi") }

func answeredAt(at time.Time) string {
	return answer(at.Format(time.RFC3339Nano), "user_temporary", false, "x")
}

func replyAt(at time.Time) string {
	return `{"type":"assistant","timestamp":"` + at.Format(time.RFC3339Nano) + `"}` + "\n"
}

// scanWritten scans content as a transcript last written at modified.
func scanWritten(t *testing.T, content string, modified time.Time) Result {
	t.Helper()
	path := writeTranscript(t, content)
	if err := os.Chtimes(path, modified, modified); err != nil {
		t.Fatal(err)
	}
	res, err := scanAt(path, MaxRead, readNow)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// uncountable are entries that may be a person's and that Resolve passes over.
func uncountable() map[string]string {
	ahead := readNow.AddDate(1, 0, 0)
	return map[string]string{
		"over 1 MiB":         `{"x":"` + strings.Repeat("m", MaxLine) + `"}` + "\n",
		"undecodable":        "{\n",
		"undated turn":       line("", "human", "human", "hi"),
		"undated answer":     `{"type":"user","permissionDecision":{"source":"user_temporary"}}` + "\n",
		"turn dated ahead":   typedAt(ahead),
		"answer dated ahead": answeredAt(ahead),
	}
}

// Where an uncountable entry's bound comes from: the next dated line, else the
// file's last write, never earlier than the dated line before it. A write or a
// line ahead of the read bounds nothing.
func TestMaybeNewerBound(t *testing.T) {
	opened, known, before, after := ago(5*time.Hour), ago(4*time.Hour), ago(2*time.Hour), ago(time.Hour)
	ahead := readNow.Add(2 * time.Hour)
	head := typedAt(opened) + typedAt(known) + replyAt(before)
	written := ago(10 * time.Minute)
	for kind, entry := range uncountable() {
		for name, tc := range map[string]struct {
			tail     string
			modified time.Time
			want     time.Time
		}{
			"followed by a dated line":              {entry + replyAt(after), written, after},
			"followed by two":                       {entry + replyAt(after) + replyAt(ago(time.Minute)), written, after},
			"twice, with a line between":            {entry + replyAt(after) + entry, written, written},
			"last in the file":                      {entry, written, written},
			"followed by an undated line":           {entry + `{"type":"progress"}` + "\n", written, written},
			"followed by a line ahead, then by one": {entry + replyAt(ahead) + replyAt(after), written, after},
			"last, written ahead of now":            {entry, ahead, before},
			"last, written before the line above":   {entry, known, before},
			"followed by a line from before it":     {entry + replyAt(known), written, before},
			"last after a line ahead":               {replyAt(ahead) + entry, ahead, before},
		} {
			t.Run(kind+" "+name, func(t *testing.T) {
				res := scanWritten(t, head+tc.tail, tc.modified)
				a := Resolve(res, readNow)
				if a.State != StateAt || !a.At.Equal(known) {
					t.Fatalf("activity = %+v, want the turn at %v", a, known)
				}
				if got := MaybeNewer(res, a, readNow); !got.Equal(tc.want) {
					t.Errorf("got %v, want %v", got, tc.want)
				}
			})
		}
	}
}

// With nothing dated around it and a write ahead of now, nothing says when an
// entry was written, and it holds nothing.
func TestMaybeNewerNothingBounds(t *testing.T) {
	res := scanWritten(t, "{\n", readNow.Add(time.Hour))
	if got := MaybeNewer(res, Resolve(res, readNow), readNow); !got.IsZero() {
		t.Errorf("got %v, want none", got)
	}
	// Once now reaches the write, it bounds the entry.
	if got, want := MaybeNewer(res, Activity{State: StateNone}, readNow.Add(time.Hour)), readNow.Add(time.Hour); !got.Equal(want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// Entries known to be older than the latest turn, the turns and answers
// Resolve counts, the opening turn, and prompts that aren't labelled a
// person's say nothing newer.
func TestMaybeNewerNothingNewer(t *testing.T) {
	head := typedAt(ago(5 * time.Hour))
	cases := map[string]string{
		"only the opening turn":           head,
		"counted turns and answers":       head + typedAt(ago(3*time.Hour)) + answeredAt(ago(2*time.Hour)) + typedAt(ago(time.Hour)),
		"another session's turn":          head + line(ago(time.Minute).Format(time.RFC3339Nano), "peer", "peer", "hi"),
		"a tool result nobody answered":   head + answer(ago(time.Minute).Format(time.RFC3339Nano), "config", false, "x"),
		"a compaction summary, last line": head + summary(ago(time.Minute).Format(time.RFC3339Nano), "human"),
	}
	for kind, entry := range uncountable() {
		cases[kind+" before the latest turn"] = head + entry + typedAt(ago(time.Hour))
		cases[kind+" before a line as old as it"] = head + typedAt(ago(time.Hour)) + entry + replyAt(ago(time.Hour))
	}
	for name, content := range cases {
		res := scanWritten(t, content, readNow)
		if got := MaybeNewer(res, Resolve(res, readNow), readNow); !got.IsZero() {
			t.Errorf("%s: got %v, want none", name, got)
		}
	}
}

// A claimed turn is taken as the program's own prompt only within 30 seconds
// after a program's entry, whichever entry claimed it. An outside resume or a
// dropped entry isn't a program's.
func TestMaybeNewerClaimedTurn(t *testing.T) {
	turn := ago(5 * time.Minute)
	sent := func(before time.Duration) Entry { return Entry{At: turn.Add(-before)} }
	hook := func(before time.Duration) Entry { return Entry{At: turn.Add(-before), OutsideResume: true} }
	res := scanWritten(t, typedAt(ago(5*time.Hour))+typedAt(turn), readNow)
	for name, tc := range map[string]struct {
		ledger []Entry
		held   bool
	}{
		"6 seconds after":                         {[]Entry{sent(6 * time.Second)}, false},
		"30 seconds after":                        {[]Entry{sent(OwnPromptWindow)}, false},
		"just over 30 seconds after":              {[]Entry{sent(OwnPromptWindow + time.Nanosecond)}, true},
		"at the claim window's end":               {[]Entry{sent(ClaimWindow)}, true},
		"a relaunch the hook recorded too":        {[]Entry{sent(6 * time.Second), hook(4 * time.Second)}, false},
		"such a relaunch, with the turn far away": {[]Entry{sent(40 * time.Second), hook(4 * time.Second)}, true},
		"an outside resume on its own":            {[]Entry{hook(4 * time.Second)}, true},
		"an earlier prompt that never arrived":    {[]Entry{sent(63 * time.Second), sent(3 * time.Second)}, false},
		"an outside resume before niwa's prompt":  {[]Entry{hook(63 * time.Second), sent(3 * time.Second)}, false},
		"two prompts, neither close":              {[]Entry{sent(100 * time.Second), sent(40 * time.Second)}, true},
		"a prompt sent after the turn":            {[]Entry{sent(63 * time.Second), sent(-3 * time.Second)}, true},
		"an entry the ledger dropped":             {[]Entry{{At: turn.Add(-4 * time.Second), EvictedThrough: true}}, true},
	} {
		a := Resolve(res, readNow, tc.ledger...)
		if a.State != StateNone {
			t.Fatalf("%s: activity = %+v, want none", name, a)
		}
		got := MaybeNewer(res, a, readNow, tc.ledger...)
		if held := got.Equal(turn); held != tc.held || !held && !got.IsZero() {
			t.Errorf("%s: got %v, want held %v", name, got, tc.held)
		}
	}
}

// A hold on an entry with no time used to last as long as the read held it.
// It now ends once the entry's bound is old enough.
func TestQuietBeyondReadEnds(t *testing.T) {
	const within = 15 * time.Minute
	for kind, entry := range uncountable() {
		for name, tc := range map[string]struct {
			tail     string
			modified time.Time
			bound    time.Time
		}{
			"last in the file":         {entry, ago(time.Minute), ago(time.Minute)},
			"followed by a dated line": {entry + replyAt(ago(2*time.Minute)), readNow, ago(2 * time.Minute)},
		} {
			res := scanWritten(t, replyAt(ago(time.Hour))+tc.tail, tc.modified)
			res.Whole = false
			a := Resolve(res, readNow)
			end := tc.bound.Add(within)
			if QuietBeyondRead(res, a, end.Add(-time.Second), within) {
				t.Errorf("%s %s: quiet a second early", kind, name)
			}
			if !QuietBeyondRead(res, a, end, within) {
				t.Errorf("%s %s: still not quiet at the end", kind, name)
			}
		}
	}
}

// Beside an ambiguous claim, an older answer niwa can date isn't an entry it
// can't count.
func TestMaybeNewerAnswerBesideAnAmbiguousClaim(t *testing.T) {
	sent := ago(5 * time.Minute)
	res := scanWritten(t, typedAt(ago(5*time.Hour))+answeredAt(ago(time.Hour))+
		typedAt(sent.Add(3*time.Second))+typedAt(sent.Add(time.Minute)), readNow)
	ledger := ProgramEntries(sent)
	a := Resolve(res, readNow, ledger...)
	if a.State != StateUnknown || a.Reason != ReasonAmbiguousClaim {
		t.Fatalf("activity = %+v, want an ambiguous claim", a)
	}
	if got := MaybeNewer(res, a, readNow, ledger...); !got.IsZero() {
		t.Errorf("got %v, want none", got)
	}
}
