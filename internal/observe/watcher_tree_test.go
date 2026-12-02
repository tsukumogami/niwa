package observe

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe/runner"
)

func doneRow(session, id string) runner.Row {
	return runner.Row{ID: id, SessionID: session, State: "done"}
}

// cleanTranscript writes a transcript whose last turn ended cleanly and
// returns its path.
func cleanTranscript(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "t.jsonl")
	body := `{"type":"user","message":{}}` + "\n" + `{"type":"assistant","message":{"stop_reason":"end_turn"}}` + "\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestPassAsksForTreesOnceAndOnlyForStoppedSessions holds a pass to one Trees
// call naming every session whose row has no live process, and none for a
// working session or one with two rows.
func TestPassAsksForTreesOnceAndOnlyForStoppedSessions(t *testing.T) {
	const sessC = "cccccccc-3333-4333-8333-333333333333"
	home := testHome(t, sessA, sessB, sessC)
	r := &fakeReader{listing: runner.Listing{Rows: []runner.Row{
		busy(sessA, "aaaaaaaa"),
		doneRow(sessB, "bbbbbbbb"),
		doneRow(sessC, "cccccccc"), doneRow(sessC, "cccccccd"),
	}}}
	var calls [][]TreeQuery
	transcript := cleanTranscript(t)
	w := NewWatcher(Config{
		Home: home, Reader: r, PID: 77, Now: (&fakeClock{t: time.Now()}).now,
		Trees: func(_ context.Context, q []TreeQuery) map[string]TreeReading {
			calls = append(calls, q)
			return map[string]TreeReading{sessB: {Tree: TreeQuiet}}
		},
		Transcript: func(Marker) string { return transcript },
	}, "v")
	if err := w.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	want := [][]TreeQuery{{{Session: sessB, Instance: "/ws/inst-1"}}}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("Trees calls = %+v, want %+v", calls, want)
	}
	got := map[any]map[string]any{}
	for _, l := range recordLines(t, home) {
		got[l["session"]] = l
	}
	if got[sessB]["class"] != string(ClassFinished) || got[sessC]["reason"] != ReasonDuplicateRows || got[sessA]["class"] != string(ClassWorking) {
		t.Fatalf("record = %v", got)
	}
	markers, _ := ReadMarkers(hostdir.ObserverWatchedDir(home))
	var left []string
	for _, m := range markers {
		left = append(left, m.SessionID)
	}
	if !reflect.DeepEqual(left, []string{sessA, sessC}) {
		t.Fatalf("markers left = %v, want the finished session's removed", left)
	}
}

// TestPassWithoutATreeReaderCantTell reads every tree as unreadable when no
// reader is given, or when the reader leaves a session out, and never calls
// a stopped session finished then.
func TestPassWithoutATreeReaderCantTell(t *testing.T) {
	for name, trees := range map[string]func(context.Context, []TreeQuery) map[string]TreeReading{
		"no reader":        nil,
		"session left out": func(context.Context, []TreeQuery) map[string]TreeReading { return nil },
		"an unreadable tree": func(context.Context, []TreeQuery) map[string]TreeReading {
			return map[string]TreeReading{sessA: {Tree: TreeUnreadable}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			home := testHome(t, sessA)
			transcript := cleanTranscript(t)
			w := NewWatcher(Config{
				Home: home, Reader: &fakeReader{listing: runner.Listing{Rows: []runner.Row{doneRow(sessA, "aaaaaaaa")}}},
				PID: 77, Now: (&fakeClock{t: time.Now()}).now, Trees: trees,
				Transcript: func(Marker) string { return transcript },
			}, "v")
			if err := w.Pass(context.Background()); err != nil {
				t.Fatal(err)
			}
			lines := recordLines(t, home)
			if lines[0]["class"] != string(ClassCantTell) || lines[0]["reason"] != ReasonTreeUnreadable {
				t.Fatalf("reading = %v", lines[0])
			}
			if m, _ := ReadMarkers(hostdir.ObserverWatchedDir(home)); len(m) != 1 {
				t.Fatalf("the marker went: %v", m)
			}
		})
	}
}

// TestPassReadsTheTranscriptOnlyForADoneQuietSession keeps the transcript
// unopened while the tree is busy, and says can't tell when it can't be
// named.
func TestPassReadsTheTranscriptOnlyForADoneQuietSession(t *testing.T) {
	home := testHome(t, sessA)
	reads := 0
	tree := TreeBusy
	w := NewWatcher(Config{
		Home: home, Reader: &fakeReader{listing: runner.Listing{Rows: []runner.Row{doneRow(sessA, "aaaaaaaa")}}},
		PID: 77, Now: (&fakeClock{t: time.Now()}).now,
		Trees: func(context.Context, []TreeQuery) map[string]TreeReading {
			return map[string]TreeReading{sessA: {Tree: tree}}
		},
		Transcript: func(Marker) string { reads++; return "" },
	}, "v")
	if err := w.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	if reads != 0 {
		t.Fatalf("a busy tree's transcript was read %d times", reads)
	}
	tree = TreeQuiet
	if err := w.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	lines := recordLines(t, home)
	last := lines[len(lines)-2]
	if reads != 1 || last["reason"] != ReasonTranscriptUnreadable {
		t.Fatalf("reads = %d, last reading = %v", reads, last)
	}
}
