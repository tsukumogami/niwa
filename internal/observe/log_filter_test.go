package observe

import (
	"strings"
	"testing"
	"time"
)

func TestParseLogTime(t *testing.T) {
	for _, tc := range []struct {
		value string
		end   bool
		want  time.Time
	}{
		{"2026-12-03T14:05:00Z", false, time.Date(2026, 12, 3, 14, 5, 0, 0, time.UTC)},
		{"2026-12-03T14:05:00+02:00", true, time.Date(2026, 12, 3, 12, 5, 0, 0, time.UTC)},
		{"2026-12-03", false, time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)},
		{"2026-12-03", true, time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC).Add(-time.Nanosecond)},
	} {
		got, err := ParseLogTime(tc.value, tc.end)
		if err != nil || !got.Equal(tc.want) {
			t.Errorf("ParseLogTime(%q, %v) = %v, %v; want %v", tc.value, tc.end, got, err, tc.want)
		}
	}
	for _, bad := range []string{"yesterday", "2026-13-01", "12/03/2026", "2026-12-03 14:05"} {
		_, err := ParseLogTime(bad, false)
		if err == nil || !strings.Contains(err.Error(), "RFC 3339") || !strings.Contains(err.Error(), "a date") {
			t.Errorf("ParseLogTime(%q) error = %v", bad, err)
		}
	}
}

// TestReadLogFiltersByTime keeps the passes inside the span, each end
// included, with every reading rebuilt from lines before the span.
func TestReadLogFiltersByTime(t *testing.T) {
	home := testHome(t)
	writeDay(t, home, "2026-12-01",
		sessionJSON(sessA, "2026-12-01T10:00:00Z", ClassWorking),
		passJSON("2026-12-01T10:00:00Z"),
		passJSON("2026-12-01T10:02:00Z", "aaaaaaaa"),
	)
	writeDay(t, home, "2026-12-02",
		passJSON("2026-12-02T10:00:00Z", "aaaaaaaa"),
		sessionJSON(sessA, "2026-12-02T10:02:00Z", ClassFinished),
		passJSON("2026-12-02T10:02:00Z"),
	)
	count := func(f LogFilter) []LogEntry {
		t.Helper()
		entries, err := ReadLog(home, f)
		if err != nil {
			t.Fatal(err)
		}
		return entries
	}
	at := func(s string) time.Time { v, _ := time.Parse(time.RFC3339, s); return v }
	if got := count(LogFilter{}); len(got) != 4 {
		t.Fatalf("no filter: %d passes", len(got))
	}
	got := count(LogFilter{Since: at("2026-12-01T10:02:00Z"), Until: at("2026-12-02T10:00:00Z")})
	if len(got) != 2 || !got[0].Pass.T.Equal(at("2026-12-01T10:02:00Z")) {
		t.Fatalf("span: %+v", got)
	}
	// The reading in the span comes from a line written before it.
	if len(got[1].Readings) != 1 || got[1].Readings[0].Class != ClassWorking {
		t.Fatalf("reading rebuilt across the span's start: %+v", got[1].Readings)
	}
	day, _ := ParseLogTime("2026-12-02", true)
	if got := count(LogFilter{Until: day}); len(got) != 4 {
		t.Fatalf("--until a date takes in its day: %d passes", len(got))
	}
	since, _ := ParseLogTime("2026-12-02", false)
	if got := count(LogFilter{Since: since, Session: "aaaa"}); len(got) != 2 || got[1].Readings[0].Class != ClassFinished {
		t.Fatalf("--since with --session: %+v", got)
	}
}

// TestReadLogKeepsPendingLinesInTheirDay holds the rebuild to one day file per
// pass: session lines a compacted day keeps, with no pass line after them,
// are readings for later passes but not lines a later day's pass wrote.
func TestReadLogKeepsPendingLinesInTheirDay(t *testing.T) {
	home := testHome(t)
	writeDay(t, home, "2026-12-01", sessionJSON(sessA, "2026-12-01T10:00:00Z", ClassFinished))
	writeDay(t, home, "2026-12-02", sessionJSON(sessB, "2026-12-02T10:00:00Z", ClassWorking), passJSON("2026-12-02T10:00:00Z"))
	entries, err := ReadLog(home, LogFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("entries = %+v", entries)
	}
	for _, r := range entries[0].Readings {
		if r.Session == sessA {
			t.Fatalf("a compacted day's line was read as the next day's pass: %+v", entries[0].Readings)
		}
	}
}
