package activity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// typedLine is a human-labelled user entry at t whose message content is the
// JSON value content.
func typedLine(t time.Time, content string) string {
	return fmt.Sprintf(`{"type":"user","isSidechain":false,"timestamp":%q,"turnOrigin":"human","origin":{"kind":"human"},"message":{"role":"user","content":%s}}`,
		t.Format(time.RFC3339Nano), content)
}

func quoted(t *testing.T, s string) string {
	t.Helper()
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func transcriptFile(t *testing.T, lines ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "transcript.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// A person-labelled turn carries the digest of its text, whichever way the
// text is written and whatever characters it holds.
func TestScanDigestsATurnsText(t *testing.T) {
	for name, text := range map[string]string{
		"plain":         "please go on",
		"several lines": "Fix the \"second\" case in `parse`.\n\n\tThen push. <b> & \\n",
		"not ASCII":     "Prüfe die Größe für 東京 und \U0001F680, e\u0301 is not \u00e9\u2028next",
	} {
		escaped := ""
		for _, u := range text {
			if u < 0x10000 {
				escaped += fmt.Sprintf(`\u%04x`, u)
			} else {
				escaped += string(u)
			}
		}
		for form, content := range map[string]string{
			"string":  quoted(t, text),
			"escaped": `"` + escaped + `"`,
			"block":   `[{"type":"text","text":` + quoted(t, text) + `}]`,
		} {
			t.Run(name+"/"+form, func(t *testing.T) {
				res, err := Scan(transcriptFile(t, typedLine(at(0), content)), MaxRead)
				if err != nil || len(res.Turns) != 1 {
					t.Fatalf("scan = %+v, %v; want one turn", res.Turns, err)
				}
				if got := res.Turns[0].Text; got != TextDigest(text) {
					t.Errorf("digest = %q, want that of the text", got)
				}
			})
		}
	}
}

// A turn whose content isn't one text carries no digest, so nothing matches
// it, and neither does a turn nobody labelled as a person's.
func TestScanDigestsOnlyOneText(t *testing.T) {
	other := strings.ReplaceAll(typedLine(at(0), `"go on"`), `"human"`, `"peer"`)
	for name, line := range map[string]string{
		"two texts":       typedLine(at(0), `[{"type":"text","text":"go on"},{"type":"text","text":"and stop"}]`),
		"text and image":  typedLine(at(0), `[{"type":"text","text":"go on"},{"type":"image","source":{}}]`),
		"text no string":  typedLine(at(0), `[{"type":"text","text":7}]`),
		"no text":         typedLine(at(0), `[]`),
		"empty":           typedLine(at(0), `""`),
		"null":            typedLine(at(0), `null`),
		"object":          typedLine(at(0), `{"text":"go on"}`),
		"another session": other,
	} {
		t.Run(name, func(t *testing.T) {
			res, err := Scan(transcriptFile(t, line), MaxRead)
			if err != nil || len(res.Turns) != 1 {
				t.Fatalf("scan = %+v, %v; want one turn", res.Turns, err)
			}
			if got := res.Turns[0].Text; got != "" {
				t.Errorf("digest = %q, want none", got)
			}
		})
	}
}

// sentTurn is a person-labelled turn at t holding text.
func sentTurn(t time.Time, text string) Turn {
	turn := humanTurn(t)
	turn.Text = TextDigest(text)
	return turn
}

// scanned is openedTranscript with the Possible entry a scan records for each
// person-labelled turn.
func scanned(turns ...Turn) Result {
	res := openedTranscript(turns...)
	for i, turn := range res.Turns {
		res.Possible = append(res.Possible, Possible{At: turn.At, Turn: i})
	}
	return res
}

// A turn holding the text a program sent is nobody's once it is settled: it
// leaves no person's turn, no unattributed one and no doubt.
func TestSettleSent(t *testing.T) {
	sentAt := at(time.Hour)
	sent := []Sent{{At: sentAt, Text: TextDigest("the task")}}
	pair := []Entry{program(sentAt), outside(sentAt.Add(2 * time.Second))}
	now := at(2 * time.Hour)
	const landed, slow = 4 * time.Second, 50 * time.Second

	for name, c := range map[string]struct {
		res    Result
		ledger []Entry
		sent   []Sent
		want   []time.Duration // the settled turns, from sentAt
		quiet  bool
	}{
		"the sent turn":        {scanned(sentTurn(sentAt.Add(landed), "the task")), pair, sent, []time.Duration{landed}, true},
		"with no resume entry": {scanned(sentTurn(sentAt.Add(landed), "the task")), pair[:1], sent, []time.Duration{landed}, true},
		"after a slow start":   {scanned(sentTurn(sentAt.Add(slow), "the task")), pair, sent, []time.Duration{slow}, true},
		"another text":         {scanned(sentTurn(sentAt.Add(landed), "a word more")), pair, sent, nil, false},
		"no text to compare":   {scanned(humanTurn(sentAt.Add(landed))), pair, sent, nil, false},
		"no record":            {scanned(sentTurn(sentAt.Add(landed), "the task")), pair, nil, nil, false},
		"a record of an empty digest": {scanned(humanTurn(sentAt.Add(landed))), pair,
			[]Sent{{At: sentAt}}, nil, false},
		"a record of another entry": {scanned(sentTurn(sentAt.Add(landed), "the task")), pair,
			[]Sent{{At: sentAt.Add(time.Nanosecond), Text: TextDigest("the task")}}, nil, false},
		"a resume no program sent": {scanned(sentTurn(sentAt.Add(landed), "the task")), []Entry{outside(sentAt)}, sent, nil, false},
		"outside the window":       {scanned(sentTurn(sentAt.Add(ClaimWindow+time.Second), "the task")), pair, sent, nil, false},
		"a person's turn in the window": {scanned(sentTurn(sentAt.Add(landed), "the task"), sentTurn(sentAt.Add(time.Minute), "wait")),
			pair, sent, nil, false},
		"the same text twice in the window": {scanned(sentTurn(sentAt.Add(landed), "the task"), sentTurn(sentAt.Add(time.Minute), "the task")),
			pair, sent, nil, false},
		"a person's turn later": {scanned(sentTurn(sentAt.Add(landed), "the task"), sentTurn(sentAt.Add(10*time.Minute), "wait")),
			pair, sent, []time.Duration{landed}, false},
		"the same text again later": {scanned(sentTurn(sentAt.Add(landed), "the task"), sentTurn(sentAt.Add(10*time.Minute), "the task")),
			pair, sent, []time.Duration{landed}, false},
		"only a person's turn, the sent one lost": {scanned(sentTurn(sentAt.Add(time.Minute), "wait")), pair, sent, nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			res, ledger, settled := SettleSent(c.res, now, c.ledger, c.sent)
			var got []time.Duration
			for _, s := range settled {
				got = append(got, s.Sub(sentAt))
			}
			if fmt.Sprint(got) != fmt.Sprint(c.want) {
				t.Errorf("settled %v, want %v", got, c.want)
			}
			person := Resolve(res, now, ledger...)
			unattributed := Unattributed(res, now, ledger...)
			maybe := MaybeNewer(res, person, now, ledger...)
			quiet := person.State == StateNone && unattributed.State == StateNone && maybe.IsZero()
			if quiet != c.quiet {
				t.Errorf("person %+v, unattributed %+v, maybe %v; want nothing left: %v", person, unattributed, maybe, c.quiet)
			}
		})
	}
}

// Settling the newest sent turn shows what it hid: an earlier turn a program's
// entry claimed only by its time, or two turns that can't be told apart.
func TestSettleSentShowsAnOlderDoubt(t *testing.T) {
	first, second := at(time.Hour), at(3*time.Hour)
	now := at(4 * time.Hour)
	ledger := []Entry{
		program(first), outside(first.Add(2 * time.Second)),
		program(second), outside(second.Add(2 * time.Second)),
	}
	sent := []Sent{{At: first, Text: TextDigest("one")}, {At: second, Text: TextDigest("two")}}
	newest := sentTurn(second.Add(4*time.Second), "two")
	typed := first.Add(time.Minute)

	t.Run("a person typed and the first prompt was lost", func(t *testing.T) {
		res, left, settled := SettleSent(scanned(sentTurn(typed, "wait"), newest), now, ledger, sent)
		if len(settled) != 1 {
			t.Fatalf("settled %v, want the newest alone", settled)
		}
		if u := Unattributed(res, now, left...); u.State != StateAt || !u.At.Equal(typed) {
			t.Errorf("unattributed = %+v, want the turn at %s", u, typed)
		}
	})
	t.Run("a person typed after the first prompt", func(t *testing.T) {
		res, left, settled := SettleSent(scanned(sentTurn(first.Add(4*time.Second), "one"), sentTurn(typed, "wait"), newest), now, ledger, sent)
		if len(settled) != 1 {
			t.Fatalf("settled %v, want the newest alone", settled)
		}
		if p := Resolve(res, now, left...); p.State != StateUnknown || p.Reason != ReasonAmbiguousClaim {
			t.Errorf("person = %+v, want an ambiguous claim", p)
		}
	})
	t.Run("both sent", func(t *testing.T) {
		res, left, settled := SettleSent(scanned(sentTurn(first.Add(4*time.Second), "one"), newest), now, ledger, sent)
		if len(settled) != 2 || len(left) != 0 {
			t.Fatalf("settled %v, entries left %v; want both and none", settled, left)
		}
		if u := Unattributed(res, now, left...); u.State != StateNone {
			t.Errorf("unattributed = %+v, want none", u)
		}
	})
}

// A turn in the windows of two programs' entries is settled only when records
// of both have its text.
func TestSettleSentInTwoWindows(t *testing.T) {
	first := at(time.Hour)
	second := first.Add(time.Minute)
	ledger := []Entry{program(first), program(second), outside(second.Add(2 * time.Second))}
	res := scanned(sentTurn(second.Add(4*time.Second), "the task"))
	one := Sent{At: first, Text: TextDigest("the task")}
	for name, c := range map[string]struct {
		sent []Sent
		want int
	}{
		"both sent it":            {[]Sent{one, {At: second, Text: TextDigest("the task")}}, 1},
		"the other has no record": {[]Sent{one}, 0},
		"the other sent another":  {[]Sent{one, {At: second, Text: TextDigest("wait")}}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, settled := SettleSent(res, at(2*time.Hour), ledger, c.sent); len(settled) != c.want {
				t.Errorf("settled %v, want %d", settled, c.want)
			}
		})
	}
}

// A turn only a program's entry claims is claimed alone. One with a resume
// entry beside it, an unclaimed one and an old one aren't.
func TestClaimedAlone(t *testing.T) {
	sentAt := at(time.Hour)
	turn := scanned(humanTurn(sentAt.Add(4 * time.Second)))
	for name, c := range map[string]struct {
		since  time.Time
		ledger []Entry
		want   bool
	}{
		"a program's entry alone":  {at(0), []Entry{program(sentAt)}, true},
		"a resume entry beside it": {at(0), []Entry{program(sentAt), outside(sentAt.Add(2 * time.Second))}, false},
		"no entry":                 {at(0), nil, false},
		"dated before":             {sentAt.Add(time.Minute), []Entry{program(sentAt)}, false},
	} {
		t.Run(name, func(t *testing.T) {
			if got := ClaimedAlone(turn, at(2*time.Hour), c.since, c.ledger...); got != c.want {
				t.Errorf("claimed alone: %v, want %v", got, c.want)
			}
		})
	}
}

// SettleSent changes neither the scan nor the ledger it is given.
func TestSettleSentLeavesItsInput(t *testing.T) {
	sentAt := at(time.Hour)
	res := scanned(sentTurn(sentAt.Add(4*time.Second), "the task"))
	ledger := []Entry{program(sentAt), outside(sentAt.Add(2 * time.Second))}
	SettleSent(res, at(2*time.Hour), ledger, []Sent{{At: sentAt, Text: TextDigest("the task")}})
	if !res.Turns[1].Human || len(res.Possible) != 2 || len(ledger) != 2 || !ledger[0].At.Equal(sentAt) {
		t.Errorf("the input changed: %+v, %+v", res, ledger)
	}
}

// ReadBackTo reads until the lines it reached are older than since.
func TestReadBackTo(t *testing.T) {
	// One line a minute for ten hours, each about 1 KiB.
	var lines []string
	for i := range 600 {
		lines = append(lines, typedLine(at(time.Duration(i)*time.Minute), quoted(t, strings.Repeat("x", 900))))
	}
	path := transcriptFile(t, lines...)

	short, err := Scan(path, 16<<10)
	if err != nil {
		t.Fatal(err)
	}
	since := at(8 * time.Hour)
	if ReachesBack(short, since, at(10*time.Hour)) {
		t.Fatal("the short read reaches back two hours")
	}
	res, err := ReadBackTo(t.Context(), path, 16<<10, since, at(10*time.Hour))
	if err != nil || !ReachesBack(res, since, at(10*time.Hour)) || res.Whole {
		t.Errorf("read from %d, whole %v, %v; want a part that reaches back", res.Start, res.Whole, err)
	}
	res, err = ReadBackTo(t.Context(), path, 16<<10, at(-time.Hour), at(10*time.Hour))
	if err != nil || !res.Whole || len(res.Turns) != 600 {
		t.Errorf("read %d turns, whole %v, %v; want all of it", len(res.Turns), res.Whole, err)
	}
	// Starting from nothing grows too. The deadline ends a read that doesn't.
	soon, stop := context.WithTimeout(t.Context(), 20*time.Second)
	defer stop()
	res, err = ReadBackTo(soon, path, 0, since, at(10*time.Hour))
	if err != nil || !ReachesBack(res, since, at(10*time.Hour)) {
		t.Errorf("starting from nothing: read from %d, %v; want a part that reaches back", res.Start, err)
	}

	ended, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := ReadBackTo(ended, path, 16<<10, since, at(10*time.Hour)); !errors.Is(err, context.Canceled) {
		t.Errorf("with its context ended: %v, want context.Canceled", err)
	}
}

// A context that ends while a transcript is being read stops the read.
func TestScanStopsWithItsContext(t *testing.T) {
	path := transcriptFile(t, strings.Repeat(typedLine(at(0), `"go on"`)+"\n", 5000))
	ctx, cancel := context.WithCancel(t.Context())
	reads := 0
	_, err := scanWith(path, MaxRead, at(time.Hour), func() error {
		if reads++; reads == 3 {
			cancel()
		}
		return ctx.Err()
	})
	if !errors.Is(err, context.Canceled) || reads != 3 {
		t.Errorf("read on after %d parts with %v, want it to stop at the third", reads, err)
	}
}

// One line with a wrong old time doesn't make a read reach back.
func TestReachesBackGoesByEveryFirstLine(t *testing.T) {
	since, now := at(0), at(80*time.Hour)
	old, recent := at(-time.Hour), at(time.Hour)
	for name, c := range map[string]struct {
		res  Result
		want bool
	}{
		"whole":             {Result{Whole: true}, true},
		"no dated line":     {Result{}, false},
		"all old":           {Result{FirstAt: old, FirstDated: []time.Time{old, old}}, true},
		"exactly since":     {Result{FirstAt: since, FirstDated: []time.Time{since}}, true},
		"one old, then new": {Result{FirstAt: old, FirstDated: []time.Time{old, recent}}, false},
		"new":               {Result{FirstAt: recent, FirstDated: []time.Time{recent}}, false},
	} {
		if got := ReachesBack(c.res, since, now); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}
