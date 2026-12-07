package activity

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// readNow is the time the fixture reads are made at: after every fixture turn.
var readNow = time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

func mustTime(t *testing.T, s string) time.Time {
	t.Helper()
	at, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		t.Fatal(err)
	}
	return at
}

func resolveFile(t *testing.T, path string, maxBytes int64, now time.Time) Activity {
	t.Helper()
	res, err := Scan(path, maxBytes)
	if err != nil {
		t.Fatalf("scan %s: %v", path, err)
	}
	return Resolve(res, now)
}

// The captured fixtures: what each origin class reads as.
func TestFixtures(t *testing.T) {
	cases := []struct {
		file string
		want Activity
	}{
		// Only the dispatch prompt, other sessions, task notifications, the
		// harness, the SDK, a sidechain and tool results: no person.
		{"origins.jsonl", Activity{State: StateNone}},
		// Keep-alive self-wakes are not a person's.
		{"self-wake.jsonl", Activity{State: StateNone}},
		// Typing, the latest of typed, queued and an accepted suggestion.
		{"typed.jsonl", Activity{State: StateAt, At: mustTime(t, "2026-12-07T10:05:00.250Z")}},
		// Remote Control typing is a person's.
		{"remote-control.jsonl", Activity{State: StateAt, At: mustTime(t, "2026-12-07T10:07:30.500Z")}},
		// A person's approval and refusal count, the later one winning; a
		// setting's, the mode's, the classifier's and a hook's answers don't.
		{"permission.jsonl", Activity{State: StateAt, At: mustTime(t, "2026-12-07T10:04:40.250Z")}},
	}
	for _, tc := range cases {
		t.Run(tc.file, func(t *testing.T) {
			got := resolveFile(t, filepath.Join("testdata", tc.file), MaxRead, readNow)
			if got.State != tc.want.State || !got.At.Equal(tc.want.At) || got.Reason != tc.want.Reason {
				t.Errorf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

// line is one transcript entry, built with the labels given and a message
// body of text.
func line(ts, turnOrigin, originKind, text string) string {
	s := fmt.Sprintf(`{"type":"user","isSidechain":false,"timestamp":%q,"message":{"role":"user","content":%q}`, ts, text)
	if turnOrigin != "" {
		s += fmt.Sprintf(`,"turnOrigin":%q,"promptSource":"typed"`, turnOrigin)
	}
	if originKind != "" {
		s += fmt.Sprintf(`,"origin":{"kind":%q,"body":%q}`, originKind, text)
	}
	return s + "}\n"
}

func writeTranscript(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "s.jsonl")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

const opening = "2026-12-07T10:00:00Z"

func TestOpeningTurnOnly(t *testing.T) {
	p := writeTranscript(t, line(opening, "human", "human", "go"))
	if got := resolveFile(t, p, MaxRead, readNow); got.State != StateNone {
		t.Errorf("got %+v, want none", got)
	}
}

// Builds that write only origin.kind still label a person's turn.
func TestOriginKindWithoutTurnOrigin(t *testing.T) {
	p := writeTranscript(t, line(opening, "", "human", "go")+line("2026-12-07T10:01:00Z", "", "human", "hi"))
	got := resolveFile(t, p, MaxRead, readNow)
	if got.State != StateAt || !got.At.Equal(mustTime(t, "2026-12-07T10:01:00Z")) {
		t.Errorf("got %+v", got)
	}
}

// A missing label or an unparseable line is not a person's.
func TestUnlabelledAndUnparseable(t *testing.T) {
	p := writeTranscript(t, line(opening, "human", "human", "go")+
		`{"type":"user","timestamp":"2026-12-07T10:01:00Z","message":{"content":"x"}}`+"\n"+
		`{"type":"user","turnOrigin":"human","timestamp":"2026-12-07T10:02:00Z"`+"\n"+
		`{"type":"user","turnOrigin":"human","timestamp":"not a time"}`+"\n")
	if got := resolveFile(t, p, MaxRead, readNow); got.State != StateNone {
		t.Errorf("got %+v, want none", got)
	}
}

func TestFutureTurnIgnored(t *testing.T) {
	p := writeTranscript(t, line(opening, "human", "human", "go")+
		line("2026-12-07T11:00:00Z", "human", "human", "real")+
		line("2099-01-01T00:00:00Z", "human", "human", "forged"))
	got := resolveFile(t, p, MaxRead, readNow)
	if got.State != StateAt || !got.At.Equal(mustTime(t, "2026-12-07T11:00:00Z")) {
		t.Errorf("got %+v, want the real turn", got)
	}
	// Within the minute's slack, a turn still counts.
	p = writeTranscript(t, line(opening, "human", "human", "go")+line("2026-12-07T12:00:50Z", "human", "human", "skew"))
	if got := resolveFile(t, p, MaxRead, readNow); got.State != StateAt {
		t.Errorf("got %+v, want at", got)
	}
}

// filler is n bytes of transcript lines that hold no prompt.
func filler(n int) string {
	unit := `{"type":"assistant","timestamp":"2026-12-07T10:00:01Z","message":{"content":"` + strings.Repeat("a", 4000) + `"}}` + "\n"
	return strings.Repeat(unit, n/len(unit)+1)
}

func TestTailRead(t *testing.T) {
	const max = 64 << 10
	early := line(opening, "human", "human", "go") + line("2026-12-07T10:01:00Z", "human", "human", "typed early")

	// The person's turn lies before the tail: beyond-read.
	p := writeTranscript(t, early+filler(2*max))
	if got := resolveFile(t, p, max, readNow); got.State != StateUnknown || got.Reason != ReasonBeyondRead {
		t.Errorf("got %+v, want unknown beyond-read", got)
	}
	// A person's turn inside the tail still reads at.
	p = writeTranscript(t, early+filler(2*max)+line("2026-12-07T11:00:00Z", "human", "human", "late"))
	if got := resolveFile(t, p, max, readNow); got.State != StateAt || !got.At.Equal(mustTime(t, "2026-12-07T11:00:00Z")) {
		t.Errorf("got %+v, want at 11:00", got)
	}
	// In the tail the first human turn is not taken for the opening turn.
	p = writeTranscript(t, filler(2*max)+line("2026-12-07T11:00:00Z", "human", "human", "late"))
	if got := resolveFile(t, p, max, readNow); got.State != StateAt {
		t.Errorf("got %+v, want at", got)
	}
}

// A tail starting mid-line drops that line without error, even when what's
// left of it would parse as a person's turn.
func TestPartialFirstLineDropped(t *testing.T) {
	const max = 4096
	tail := line("2026-12-07T11:00:00Z", "human", "human", "x")
	// A line whose last max-len(tail) bytes begin inside it and hold a
	// complete-looking entry of their own.
	inner := line("2026-12-07T11:30:00Z", "human", "human", "y")
	head := strings.Repeat("b", 2*max) + inner
	content := line(opening, "human", "human", "go") + head + tail
	// Cut the tail so it starts inside the long line, where the inner entry
	// begins: read alone, that rest of the line is a person's turn.
	cut := int64(len(content) - (len(tail) + len(inner)))
	p := writeTranscript(t, content)
	res, err := Scan(p, int64(len(content))-cut)
	if err != nil {
		t.Fatal(err)
	}
	got := Resolve(res, readNow)
	if got.State != StateAt || !got.At.Equal(mustTime(t, "2026-12-07T11:00:00Z")) {
		t.Errorf("got %+v, want only the whole line's turn", got)
	}

	// A tail that starts exactly at a line's beginning keeps that line.
	content = line(opening, "human", "human", "go") + tail
	p = writeTranscript(t, content)
	res, err = Scan(p, int64(len(tail)))
	if err != nil || len(res.Turns) != 1 || res.Whole {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
}

func TestOverlongLineUnreadable(t *testing.T) {
	long := `{"type":"user","turnOrigin":"human","origin":{"kind":"human"},"timestamp":"2026-12-07T11:00:00Z","message":{"content":"` +
		strings.Repeat("c", MaxLine) + `"}}` + "\n"
	p := writeTranscript(t, line(opening, "human", "human", "go")+long+line("2026-12-07T10:30:00Z", "human", "human", "after"))
	res, err := Scan(p, MaxRead)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Turns) != 3 || res.Turns[1].Readable || res.Turns[1].Human {
		t.Fatalf("turns = %+v, want the long line unreadable", res.Turns)
	}
	got := Resolve(res, readNow)
	if got.State != StateAt || !got.At.Equal(mustTime(t, "2026-12-07T10:30:00Z")) {
		t.Errorf("got %+v, want the turn after the long line", got)
	}
}

func TestNonRegularRefused(t *testing.T) {
	dir := t.TempDir()
	target := writeTranscript(t, line(opening, "human", "human", "go"))
	link := filepath.Join(dir, "link.jsonl")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(dir, "fifo.jsonl")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(dir, "dir.jsonl")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{link, fifo, sub} {
		done := make(chan error, 1)
		go func() { _, err := Scan(p, MaxRead); done <- err }()
		select {
		case err := <-done:
			if !errors.Is(err, ErrNotRegular) {
				t.Errorf("%s: err = %v, want ErrNotRegular", filepath.Base(p), err)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: scan blocked", filepath.Base(p))
		}
	}
	if _, err := Scan(filepath.Join(dir, "missing.jsonl"), MaxRead); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing: err = %v", err)
	}
}

// The scan never holds message text: a marker in a typed prompt and in an
// origin body appears nowhere in what Scan and Resolve return.
func TestMarkerNeverSurfaces(t *testing.T) {
	const marker = "MARKER-7f3a91"
	p := writeTranscript(t, line(opening, "human", "human", marker)+line("2026-12-07T10:01:00Z", "human", "human", "say "+marker))
	res, err := Scan(p, MaxRead)
	if err != nil {
		t.Fatal(err)
	}
	got := Resolve(res, readNow)
	if dump := fmt.Sprintf("%#v %#v", res, got); strings.Contains(dump, marker) {
		t.Errorf("marker in scan output: %s", dump)
	}
	if !bytes.Contains([]byte(fmt.Sprint(got.State)), []byte(StateAt)) {
		t.Errorf("got %+v, want at", got)
	}
}
