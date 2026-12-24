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
