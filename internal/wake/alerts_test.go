package wake

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var alertTestAt = time.Date(2026, 12, 18, 10, 6, 0, 0, time.UTC)

func testAlertMarks() AlertMarks {
	return AlertMarks{SessionID: "sess-1", Marks: map[string]AlertMark{
		"running-overdue": {Key: "w-1", State: AlertSent, Tries: 1, At: alertTestAt},
		"wake-limit":      {Key: "2026-12-18T09:00:00Z", State: AlertRetry, Tries: 2, Fault: "unreachable", At: alertTestAt},
	}}
}

// Marks round-trip as a private file under ~/.niwa/wake/alerts/.
func TestAlertMarksRoundTrip(t *testing.T) {
	home := t.TempDir()
	if _, err := ReadAlertMarks(home, "sess-1"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("read of no marks = %v, want not exist", err)
	}
	if err := WriteAlertMarks(home, HeldPassLock(home), testAlertMarks()); err != nil {
		t.Fatal(err)
	}
	got, err := ReadAlertMarks(home, "sess-1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Schema != AlertMarksSchema || len(got.Marks) != 2 {
		t.Fatalf("marks = %+v", got)
	}
	if m := got.Marks["wake-limit"]; m.State != AlertRetry || m.Tries != 2 || m.Fault != "unreachable" || !m.At.Equal(alertTestAt) {
		t.Fatalf("wake-limit mark = %+v", m)
	}
	path, _ := AlertMarksPath(home, "sess-1")
	if filepath.Dir(path) != filepath.Join(home, ".niwa", "wake", "alerts") {
		t.Fatalf("path = %s", path)
	}
	for p, want := range map[string]os.FileMode{path: 0o600, AlertsDir(home): 0o700} {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != want {
			t.Errorf("%s mode = %v, want %v", p, fi.Mode().Perm(), want)
		}
	}
}

// EnsureTree makes the alerts directory private beside the records.
func TestEnsureTreeMakesTheAlertsDir(t *testing.T) {
	home := t.TempDir()
	if err := EnsureTree(home); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(AlertsDir(home))
	if err != nil {
		t.Fatal(err)
	}
	if !fi.IsDir() || fi.Mode().Perm() != 0o700 {
		t.Fatalf("alerts dir = %v", fi.Mode())
	}
}

// A write needs the pass lock's proof for the same home.
func TestWriteAlertMarksNeedsThePassLock(t *testing.T) {
	home := t.TempDir()
	for name, lock := range map[string]PassLock{"no proof": {}, "another home's": HeldPassLock(t.TempDir())} {
		if err := WriteAlertMarks(home, lock, testAlertMarks()); err == nil {
			t.Errorf("%s: the write went through", name)
		}
	}
	if _, err := ReadAlertMarks(home, "sess-1"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("marks were written without the lock: %v", err)
	}
}

// The read is strict: bad JSON, another schema or session, an unknown state,
// a bad kind, key or try count, a missing time and a file over the cap are
// each refused.
func TestReadAlertMarksIsStrict(t *testing.T) {
	good := `"schema":"niwa.wake.alerts/v1","session_id":"sess-1"`
	cases := map[string]string{
		"bad json":        `{`,
		"another schema":  `{"schema":"x","session_id":"sess-1","marks":{}}`,
		"another session": `{"schema":"niwa.wake.alerts/v1","session_id":"sess-2","marks":{}}`,
		"unknown state":   `{` + good + `,"marks":{"wake-limit":{"key":"k","state":"queued","tries":1,"at":"2026-12-18T10:06:00Z"}}}`,
		"bad kind":        `{` + good + `,"marks":{"Wake Limit":{"key":"k","state":"sent","tries":1,"at":"2026-12-18T10:06:00Z"}}}`,
		"no key":          `{` + good + `,"marks":{"wake-limit":{"key":"","state":"sent","tries":1,"at":"2026-12-18T10:06:00Z"}}}`,
		"too many tries":  `{` + good + `,"marks":{"wake-limit":{"key":"k","state":"retry","tries":4,"at":"2026-12-18T10:06:00Z"}}}`,
		"no time":         `{` + good + `,"marks":{"wake-limit":{"key":"k","state":"sent","tries":1}}}`,
		"over the cap":    `{` + good + `,"marks":{},"pad":"` + strings.Repeat("x", maxAlertMarks) + `"}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			if err := EnsureTree(home); err != nil {
				t.Fatal(err)
			}
			path, _ := AlertMarksPath(home, "sess-1")
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := ReadAlertMarks(home, "sess-1")
			if err == nil || errors.Is(err, os.ErrNotExist) {
				t.Fatalf("read = %v, want a refusal", err)
			}
		})
	}
	t.Run("a mark with an unknown state isn't written", func(t *testing.T) {
		home := t.TempDir()
		m := testAlertMarks()
		m.Marks["outcome-lost"] = AlertMark{Key: "w-1", State: "queued", Tries: 1, At: alertTestAt}
		if err := WriteAlertMarks(home, HeldPassLock(home), m); err == nil {
			t.Fatal("a mark with an unknown state was written")
		}
	})
	t.Run("a session id outside the grammar", func(t *testing.T) {
		if _, err := AlertMarksPath(t.TempDir(), "../x"); err == nil {
			t.Fatal("a bad id named a path")
		}
	})
}

// An alerted line round-trips with its kind as the reason and its outcome.
func TestAlertedLogLine(t *testing.T) {
	home := t.TempDir()
	if err := AppendLog(home, Entry{At: alertTestAt, Event: EventAlerted, SessionID: "sess-1", WaitID: "w-1", Reason: "running-overdue", Outcome: AlertSent}); err != nil {
		t.Fatal(err)
	}
	entries, err := ReadLog(home)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Event != "alerted" || entries[0].Reason != "running-overdue" || entries[0].Outcome != "sent" || entries[0].WaitID != "w-1" {
		t.Fatalf("log = %+v", entries)
	}
}
