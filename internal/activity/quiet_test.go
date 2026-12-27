package activity

import (
	"os"
	"strings"
	"testing"
	"time"
)

// tail is a scan that reached back to first, and the unknown activity it
// resolves to.
func tail(first time.Time) (Result, Activity) {
	res := Result{FirstAt: first}
	if !first.IsZero() {
		res.FirstDated = []time.Time{first}
	}
	return res, Activity{State: StateUnknown, Reason: ReasonBeyondRead}
}

func TestQuietBeyondRead(t *testing.T) {
	for _, within := range []time.Duration{15 * time.Minute, 30 * time.Minute} {
		t.Run(within.String(), func(t *testing.T) {
			for name, tc := range map[string]struct {
				first time.Time
				want  bool
			}{
				"older":          {readNow.Add(-within - time.Nanosecond), true},
				"exactly within": {readNow.Add(-within), true},
				"newer":          {readNow.Add(-within + time.Nanosecond), false},
				"now":            {readNow, false},
				"in the future":  {readNow.Add(time.Hour), false},
				"no dated line":  {time.Time{}, false},
			} {
				res, a := tail(tc.first)
				if got := QuietBeyondRead(res, a, readNow, within); got != tc.want {
					t.Errorf("%s: got %v, want %v", name, got, tc.want)
				}
			}
			// Only an unknown the read's reach explains is settled, however
			// old the part that was read.
			old, _ := tail(readNow.Add(-24 * time.Hour))
			for _, a := range []Activity{
				{},
				{State: StateNone},
				{State: StateAt, At: readNow.Add(-time.Minute)},
				{State: StateUnknown},
				{State: StateUnknown, Reason: ReasonAmbiguousClaim},
				{State: StateUnknown, Reason: "no-transcript"},
			} {
				if QuietBeyondRead(old, a, readNow, within) {
					t.Errorf("settled %+v", a)
				}
			}
		})
	}
}

// The part the read didn't reach is judged by the latest of the first ten dated
// lines, so wrong old times before a right one don't make it look old. Ten of
// them do, which is the limit of this, and an eleventh line isn't looked at. A
// line dated ahead after the first one is passed over, and one dated within
// FutureSlack of now is as new as now.
func TestQuietBeyondReadGoesByTheFirstTenDatedLines(t *testing.T) {
	const within = 30 * time.Minute
	reply := func(ago time.Duration) string {
		return `{"type":"assistant","timestamp":"` + readNow.Add(-ago).Format(time.RFC3339Nano) + `"}` + "\n"
	}
	wrong := func(n int) string { return strings.Repeat(reply(48*time.Hour), n) }
	undated := strings.Repeat(`{"type":"progress"}`+"\n", 20)
	recent, old := reply(within-time.Second), reply(within)
	for name, tc := range map[string]struct {
		tail string
		want bool
	}{
		"one wrong line, then a recent one":             {wrong(1) + recent, false},
		"nine wrong lines, then a recent one":           {wrong(9) + recent, false},
		"ten wrong lines, then a recent one":            {wrong(10) + recent, true},
		"undated lines among them aren't counted":       {wrong(1) + undated + wrong(8) + recent, false},
		"a recent line, then nine wrong ones":           {recent + wrong(9), false},
		"ten old lines, then a recent one":              {strings.Repeat(old, 10) + recent, true},
		"fewer than ten, all old":                       {wrong(1) + old, true},
		"fewer than ten, the last a second too new":     {wrong(3) + recent, false},
		"an old line, then one dated ahead":             {old + reply(-time.Hour), true},
		"an old line, one dated ahead and a recent one": {old + reply(-time.Hour) + recent, false},
		"an old line, then one half a minute ahead":     {old + reply(-FutureSlack/2), false},
		"the very first line dated ahead":               {reply(-time.Hour) + old, false},
	} {
		res, err := Scan(writeTranscript(t, reply(72*time.Hour)+tc.tail), int64(len(tc.tail)))
		if err != nil {
			t.Fatal(err)
		}
		if res.Whole {
			t.Fatalf("%s: the read reached the start", name)
		}
		if got := QuietBeyondRead(res, Resolve(res, readNow), readNow, within); got != tc.want {
			t.Errorf("%s: got %v, want %v", name, got, tc.want)
		}
	}
}

// What Resolve passes over isn't taken as old when it could be a person's: a
// line that can't be read, a person's turn or answer dated ahead and an answer
// with no time count as new until a dated line after them, or the file's last
// write when none follows, says otherwise. So does a recent turn a ledger entry
// claims, by its own time. The file here was last written at readNow.
func TestQuietBeyondReadPassedOver(t *testing.T) {
	const within = 15 * time.Minute
	stamp := func(ago time.Duration) string { return readNow.Add(-ago).Format(time.RFC3339Nano) }
	reply := func(ago time.Duration) string {
		return `{"type":"assistant","timestamp":"` + stamp(ago) + `"}` + "\n"
	}
	long := `{"type":"user","turnOrigin":"human","timestamp":"` + stamp(time.Minute) + `","x":"` + strings.Repeat("m", MaxLine) + `"}` + "\n"
	answer := `{"type":"user","timestamp":"` + stamp(-time.Hour) + `","permissionDecision":{"source":"user_temporary"}}` + "\n"
	undated := `{"type":"user","permissionDecision":{"source":"user_temporary"}}` + "\n"
	typed := func(ago time.Duration) string { return line(stamp(ago), "human", "human", "hi") }
	// claims is a ledger entry whose window opens just before a turn that old.
	claims := func(ago time.Duration, outside bool) []Entry {
		return []Entry{{At: readNow.Add(-ago - 3*time.Second), OutsideResume: outside}}
	}
	for name, tc := range map[string]struct {
		tail   string
		want   bool
		ledger []Entry
	}{
		"only old lines":                        {tail: reply(time.Hour), want: true},
		"a long line at the end":                {tail: long},
		"a long line before a new one":          {tail: long + reply(time.Minute)},
		"a long line before an old one":         {tail: long + reply(within), want: true},
		"two long lines before an old one":      {tail: long + long + reply(within), want: true},
		"a long line before an undated one":     {tail: long + `{"type":"progress"}` + "\n"},
		"one placed long line and one unplaced": {tail: long + reply(within) + long},
		"a line that isn't JSON":                {tail: "{\n"},
		"a person's turn with no time":          {tail: line("", "human", "human", "hi")},
		"a person's turn dated ahead":           {tail: typed(-time.Hour)},
		"another session's turn dated ahead":    {tail: line(stamp(-time.Hour), "peer", "peer", "hi"), want: true},
		"a person's answer dated ahead":         {tail: answer},
		"a person's answer with no time":        {tail: undated},
		"a new turn a program's entry claims":   {tail: typed(time.Minute), ledger: claims(time.Minute, false)},
		"a new turn an outside resume claims":   {tail: typed(time.Minute), ledger: claims(time.Minute, true)},
		"an old turn a program's entry claims":  {tail: typed(within), ledger: claims(within, false), want: true},
	} {
		t.Run(name, func(t *testing.T) {
			body := reply(2*time.Hour) + tc.tail
			unread := reply(3 * time.Hour)
			path := writeTranscript(t, unread+body)
			if err := os.Chtimes(path, readNow, readNow); err != nil {
				t.Fatal(err)
			}
			res, err := Scan(path, int64(len(body)))
			if err != nil {
				t.Fatal(err)
			}
			a := Resolve(res, readNow, tc.ledger...)
			if a.State != StateUnknown || a.Reason != ReasonBeyondRead {
				t.Fatalf("activity = %+v, want beyond-read", a)
			}
			if got := QuietBeyondRead(res, a, readNow, within); got != tc.want {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

// FirstAt is the first dated line the read reached, of any kind: a line with
// no time, one that can't be read and one over the limit are passed over, and
// a compaction summary, which is no turn, still sets it.
func TestScanFirstAt(t *testing.T) {
	const (
		first = "2026-12-07T10:30:00Z"
		later = "2026-12-07T10:40:00Z"
	)
	reply := func(ts string) string { return `{"type":"assistant","timestamp":"` + ts + `"}` + "\n" }
	last := line(later, "human", "human", "hi")
	for name, tc := range map[string]struct {
		transcript string
		read       int64
		want       string // "" for none
	}{
		"a prompt":            {line(first, "human", "human", "go") + last, MaxRead, first},
		"a reply":             {reply(first) + last, MaxRead, first},
		"a summary":           {summary(first, "human") + last, MaxRead, first},
		"no time":             {`{"type":"progress"}` + "\n" + reply(first) + last, MaxRead, first},
		"a time not a time":   {reply("soon") + reply(first) + last, MaxRead, first},
		"unreadable":          {"{\n" + reply(first) + last, MaxRead, first},
		"over the limit":      {`{"timestamp":"` + first + `","x":"` + strings.Repeat("m", MaxLine) + `"}` + "\n" + last, MaxRead, later},
		"before the tail":     {reply(first) + last, int64(len(last)) + 5, later},
		"nothing dated":       {`{"type":"progress"}` + "\n", MaxRead, ""},
		"an empty transcript": {"", MaxRead, ""},
	} {
		res, err := Scan(writeTranscript(t, tc.transcript), tc.read)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var want time.Time
		if tc.want != "" {
			want = mustTime(t, tc.want)
		}
		if !res.FirstAt.Equal(want) {
			t.Errorf("%s: FirstAt = %v, want %v", name, res.FirstAt, want)
		}
	}
}
