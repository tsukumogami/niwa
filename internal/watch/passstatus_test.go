package watch

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
)

// TestNextPassStatus_Streak folds failed, failed, waiting, failed, ok and
// checks the streak after each: failed raises it and starts failing_since on
// the first failure only, waiting leaves it alone and starts waiting_since,
// ok resets both.
func TestNextPassStatus_Streak(t *testing.T) {
	t0 := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	at := func(i int) time.Time { return t0.Add(time.Duration(i) * 10 * time.Minute) }
	pass := func(i int, o PassOutcome) PassResult {
		r := PassResult{Start: at(i), End: at(i).Add(time.Minute), Outcome: o}
		if o == OutcomeFailed {
			r.Err = errors.New("niwa watch: resolving GitHub login (check auth): 401")
		}
		return r
	}

	steps := []struct {
		outcome      PassOutcome
		wantFailures int
		wantSince    *time.Time
		wantWaiting  *time.Time
	}{
		{OutcomeFailed, 1, ptr(at(0)), nil},
		{OutcomeFailed, 2, ptr(at(0)), nil},
		{OutcomeWaiting, 2, ptr(at(0)), ptr(at(2))},
		{OutcomeWaiting, 2, ptr(at(0)), ptr(at(2))},
		{OutcomeFailed, 3, ptr(at(0)), nil},
		{OutcomeOK, 0, nil, nil},
		{OutcomeFailed, 1, ptr(at(6)), nil},
		{OutcomeWaiting, 1, ptr(at(6)), ptr(at(7))},
		{OutcomeOK, 0, nil, nil},
	}
	var prev *PassStatus
	for i, s := range steps {
		next := NextPassStatus(prev, pass(i, s.outcome))
		if next.Outcome != s.outcome {
			t.Fatalf("step %d: outcome %q, want %q", i, next.Outcome, s.outcome)
		}
		if next.ConsecutiveFailures != s.wantFailures {
			t.Errorf("step %d (%s): consecutive_failures %d, want %d", i, s.outcome, next.ConsecutiveFailures, s.wantFailures)
		}
		if !sameTime(next.FailingSince, s.wantSince) {
			t.Errorf("step %d (%s): failing_since %v, want %v", i, s.outcome, next.FailingSince, s.wantSince)
		}
		if !sameTime(next.WaitingSince, s.wantWaiting) {
			t.Errorf("step %d (%s): waiting_since %v, want %v", i, s.outcome, next.WaitingSince, s.wantWaiting)
		}
		if s.outcome == OutcomeFailed && next.Error == "" {
			t.Errorf("step %d: a failed pass recorded no error", i)
		}
		if s.outcome == OutcomeOK && next.Error != "" {
			t.Errorf("step %d: an ok pass recorded error %q", i, next.Error)
		}
		prev = &next
	}
}

func TestNextPassStatus_Fields(t *testing.T) {
	start := time.Date(2026, 12, 7, 10, 0, 0, 0, time.FixedZone("x", 7200))
	st := NextPassStatus(nil, PassResult{
		Start: start, End: start.Add(2 * time.Minute), Outcome: OutcomeOK,
		Staged: 2, Deferred: 1,
	})
	if !st.LastStart.Equal(start) || st.LastStart.Location() != time.UTC {
		t.Errorf("last_start %v, want %v in UTC", st.LastStart, start)
	}
	if !st.LastEnd.Equal(start.Add(2 * time.Minute)) {
		t.Errorf("last_end %v", st.LastEnd)
	}
	if st.Staged != 2 || st.Deferred != 1 || st.Scheduled {
		t.Errorf("counts/scheduled = %d/%d/%v", st.Staged, st.Deferred, st.Scheduled)
	}
}

func TestSanitizeErrorLine(t *testing.T) {
	cases := map[string]string{
		"plain":                             "plain",
		"first line\nsecond line":           "first line",
		"first\r\nsecond":                   "first",
		"bad \x1b[31mred\x1b[0m text\x07":   "bad [31mred[0m text",
		"c1 \u009b31m here":                 "c1 31m here",
		"  padded  ":                        "padded",
		"niwa watch: staging a/b#1: boom\n": "niwa watch: staging a/b#1: boom",
	}
	for in, want := range cases {
		if got := SanitizeErrorLine(in); got != want {
			t.Errorf("SanitizeErrorLine(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestPassStatus_SaveLoad writes the record and reads it back: 0600 in a 0700
// key directory, and a missing record reads as no record.
func TestPassStatus_SaveLoad(t *testing.T) {
	home := t.TempDir()
	root := t.TempDir()

	got, err := LoadPassStatus(home, root)
	if err != nil || got != nil {
		t.Fatalf("missing record: got %v, %v; want nil, nil", got, err)
	}

	start := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	if err := RecordPass(home, root, PassResult{
		Start: start, End: start.Add(time.Minute), Outcome: OutcomeFailed,
		Err: errors.New("boom\ndetail"), Staged: 1,
	}); err != nil {
		t.Fatalf("RecordPass: %v", err)
	}
	if err := RecordPass(home, root, PassResult{
		Start: start.Add(time.Hour), End: start.Add(time.Hour + time.Minute), Outcome: OutcomeFailed,
		Err: errors.New("boom again"),
	}); err != nil {
		t.Fatalf("RecordPass: %v", err)
	}

	path := PassStatusPath(home, root)
	if want := filepath.Join(hostdir.WorkspaceDir(home, root), "watch-status.json"); path != want {
		t.Errorf("PassStatusPath = %q, want %q", path, want)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("record mode %04o, want 0600", info.Mode().Perm())
	}
	dinfo, err := os.Stat(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if dinfo.Mode().Perm() != 0o700 {
		t.Errorf("key directory mode %04o, want 0700", dinfo.Mode().Perm())
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Errorf("key directory holds %d entries, want only the record (no temp file left)", len(entries))
	}

	got, err = LoadPassStatus(home, root)
	if err != nil || got == nil {
		t.Fatalf("LoadPassStatus: %v, %v", got, err)
	}
	if got.Outcome != OutcomeFailed || got.ConsecutiveFailures != 2 || got.Error != "boom again" {
		t.Errorf("record = %+v", got)
	}
	if got.FailingSince == nil || !got.FailingSince.Equal(start) {
		t.Errorf("failing_since %v, want %v", got.FailingSince, start)
	}
}

// TestRecordPass_ReplacesUnreadableRecord: a corrupt record doesn't block the
// next one; the streak starts again.
func TestRecordPass_ReplacesUnreadableRecord(t *testing.T) {
	home := t.TempDir()
	root := t.TempDir()
	path := PassStatusPath(home, root)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadPassStatus(home, root); err == nil {
		t.Fatal("a corrupt record must read as an error")
	}
	start := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	if err := RecordPass(home, root, PassResult{Start: start, End: start, Outcome: OutcomeFailed, Err: errors.New("x")}); err != nil {
		t.Fatal(err)
	}
	got, err := LoadPassStatus(home, root)
	if err != nil || got.ConsecutiveFailures != 1 {
		t.Fatalf("got %+v, %v; want a fresh streak of 1", got, err)
	}
}

func ptr(t time.Time) *time.Time { return &t }

func sameTime(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Equal(*b)
}

// TestSanitizeErrorLine_FormatAndInvalidUTF8: a bidi override, a zero-width
// mark and an invalid UTF-8 byte don't survive, nor does a C1 control.
func TestSanitizeErrorLine_FormatAndInvalidUTF8(t *testing.T) {
	in := "ok ‮evil‬ zero​width bad\xffbyte c1\u0085x tab\there"
	got := SanitizeErrorLine(in)
	for _, r := range []string{"‮", "‬", "​", "\xff", "�", "\u0085", "\t"} {
		if strings.Contains(got, r) {
			t.Errorf("SanitizeErrorLine(%q) = %q still holds %q", in, got, r)
		}
	}
	if want := "ok evil zerowidth badbyte c1 x tab here"; got != want {
		t.Errorf("SanitizeErrorLine(%q) = %q, want %q", in, got, want)
	}
}
