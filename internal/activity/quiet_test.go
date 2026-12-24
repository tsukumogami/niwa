package activity

import (
	"strings"
	"testing"
	"time"
)

// tail is a scan that reached back to first, and the unknown activity it
// resolves to.
func tail(first time.Time) (Result, Activity) {
	return Result{FirstAt: first}, Activity{State: StateUnknown, Reason: ReasonBeyondRead}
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

// What Resolve passes over because it can't place it in time isn't taken as
// old: a line that can't be read counts as new until a dated line after it
// says otherwise, and so does a person's turn or answer dated ahead.
func TestQuietBeyondReadUnplacedLines(t *testing.T) {
	const within = 15 * time.Minute
	stamp := func(ago time.Duration) string { return readNow.Add(-ago).Format(time.RFC3339Nano) }
	reply := func(ago time.Duration) string {
		return `{"type":"assistant","timestamp":"` + stamp(ago) + `"}` + "\n"
	}
	long := `{"type":"user","turnOrigin":"human","timestamp":"` + stamp(time.Minute) + `","x":"` + strings.Repeat("m", MaxLine) + `"}` + "\n"
	answer := `{"type":"user","timestamp":"` + stamp(-time.Hour) + `","permissionDecision":{"source":"user_temporary"}}` + "\n"
	for name, tc := range map[string]struct {
		tail string
		want bool
	}{
		"only old lines":                        {reply(time.Hour), true},
		"a long line at the end":                {long, false},
		"a long line before a new one":          {long + reply(time.Minute), false},
		"a long line before an old one":         {long + reply(within), true},
		"two long lines before an old one":      {long + long + reply(within), true},
		"a long line before an undated one":     {long + `{"type":"progress"}` + "\n", false},
		"one placed long line and one unplaced": {long + reply(within) + long, false},
		"a line that isn't JSON":                {"{\n", false},
		"a person's turn with no time":          {line("", "human", "human", "hi"), false},
		"a person's turn dated ahead":           {line(stamp(-time.Hour), "human", "human", "hi"), false},
		"another session's turn dated ahead":    {line(stamp(-time.Hour), "peer", "peer", "hi"), true},
		"a person's answer dated ahead":         {answer, false},
	} {
		t.Run(name, func(t *testing.T) {
			body := reply(2*time.Hour) + tc.tail
			unread := reply(3 * time.Hour)
			res, err := Scan(writeTranscript(t, unread+body), int64(len(body)))
			if err != nil {
				t.Fatal(err)
			}
			a := Resolve(res, readNow)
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
