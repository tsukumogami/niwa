package observe

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe/runner"
)

// threePasses records three passes over two sessions: both working, then B
// stopped, then nothing changed.
func threePasses(t *testing.T) string {
	t.Helper()
	home := testHome(t, sessA, sessB)
	r := &fakeReader{listing: runner.Listing{Rows: []runner.Row{busy(sessA, "aaaaaaaa"), busy(sessB, "bbbbbbbb")}}}
	w := newTestWatcher(home, r, &fakeClock{t: time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)})
	ctx := context.Background()
	if err := w.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	r.set(runner.Listing{Rows: []runner.Row{busy(sessA, "aaaaaaaa"), {ID: "bbbbbbbb", SessionID: sessB, State: "stopped"}}}, nil)
	if err := w.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	if err := w.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	return home
}

func TestReadLogRebuildsEveryPass(t *testing.T) {
	home := threePasses(t)
	entries, err := ReadLog(home, LogFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("got %d entries, want 3", len(entries))
	}
	want := [][]Class{
		{ClassWorking, ClassWorking},
		{ClassWorking, ClassCantTell},
		{ClassWorking, ClassCantTell},
	}
	for i, e := range entries {
		if len(e.Readings) != 2 || e.Readings[0].Session != sessA || e.Readings[1].Session != sessB {
			t.Fatalf("pass %d readings = %+v", i, e.Readings)
		}
		for j, r := range e.Readings {
			if r.Class != want[i][j] {
				t.Errorf("pass %d session %d: %q, want %q", i, j, r.Class, want[i][j])
			}
			if r.T.After(e.Pass.T) {
				t.Errorf("pass %d reading is from after the pass", i)
			}
		}
	}
	// The third pass wrote no session line, yet rebuilds both readings from
	// the lines before it.
	if !entries[2].Readings[1].T.Equal(entries[1].Pass.T) {
		t.Errorf("B's reading at pass 3 should be its line from pass 2")
	}
}

func TestReadLogFiltersBySession(t *testing.T) {
	home := threePasses(t)
	for _, filter := range []string{sessB, "bbbb"} {
		entries, err := ReadLog(home, LogFilter{Session: filter})
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 3 {
			t.Fatalf("%q: got %d entries", filter, len(entries))
		}
		for _, e := range entries {
			if len(e.Readings) != 1 || e.Readings[0].Session != sessB {
				t.Fatalf("%q: readings = %+v", filter, e.Readings)
			}
		}
	}
	entries, err := ReadLog(home, LogFilter{Session: "cccc"})
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("an unwatched session matched %d passes", len(entries))
	}
}

func TestWriteLogPrintsJSONLines(t *testing.T) {
	home := threePasses(t)
	entries, err := ReadLog(home, LogFilter{Session: sessA})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := WriteLog(&out, entries); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 6 {
		t.Fatalf("got %d lines:\n%s", len(lines), out.String())
	}
	for i, l := range lines {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatal(err)
		}
		wantKind := "pass"
		if i%2 == 1 {
			wantKind = "session"
		}
		if m["kind"] != wantKind {
			t.Fatalf("line %d kind = %v", i, m["kind"])
		}
	}
	if !strings.Contains(out.String(), `"class":"can't tell"`) && !strings.Contains(out.String(), `"class":"working"`) {
		t.Fatalf("output = %s", out.String())
	}
}

func TestReadLogSkipsTornAndInvalidLines(t *testing.T) {
	home := threePasses(t)
	files, _ := os.ReadDir(hostdir.ObserverRecordDir(home))
	path := hostdir.ObserverRecordDir(home) + "/" + files[0].Name()
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	junk := "not json\n" + `{"kind":"session","session":"../x","t":"2026-11-29T00:10:00Z","class":"working"}` + "\n" +
		`{"kind":"other","t":"2026-11-29T00:10:00Z"}` + "\n" +
		strings.Repeat("x", maxLine+10) + "\n" +
		`{"t":"2026-11-29T00:11:00Z","kind":"pass","pid":1,"unch`
	if _, err := f.WriteString(junk); err != nil {
		t.Fatal(err)
	}
	f.Close()
	entries, err := ReadLog(home, LogFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("got %d entries, want the 3 real passes", len(entries))
	}

	// A watcher appending after the torn line starts a fresh line, so its
	// pass is read whole.
	r := &fakeReader{listing: runner.Listing{Rows: []runner.Row{busy(sessA, "aaaaaaaa"), busy(sessB, "bbbbbbbb")}}}
	w := newTestWatcher(home, r, &fakeClock{t: time.Date(2026, 11, 29, 0, 20, 0, 0, time.UTC)})
	if err := w.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	entries, err = ReadLog(home, LogFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 4 || entries[3].Readings[1].Class != ClassWorking {
		t.Fatalf("the pass after a torn line wasn't read whole: %d entries", len(entries))
	}
}

func TestReadLogRefusesATreeThatIsntPrivate(t *testing.T) {
	t.Run("observer directory", func(t *testing.T) {
		home := threePasses(t)
		if err := os.Chmod(hostdir.ObserverDir(home), 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadLog(home, LogFilter{}); err == nil {
			t.Fatal("read a record under a 0755 observer directory")
		}
	})
	t.Run("record directory", func(t *testing.T) {
		home := threePasses(t)
		if err := os.Chmod(hostdir.ObserverRecordDir(home), 0o711); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadLog(home, LogFilter{}); err == nil {
			t.Fatal("read a 0711 record directory")
		}
	})
	t.Run("day file", func(t *testing.T) {
		home := threePasses(t)
		files, _ := os.ReadDir(hostdir.ObserverRecordDir(home))
		if err := os.Chmod(hostdir.ObserverRecordDir(home)+"/"+files[0].Name(), 0o640); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadLog(home, LogFilter{}); err == nil {
			t.Fatal("read a 0640 day file")
		}
	})
	t.Run("symlinked day file", func(t *testing.T) {
		home := threePasses(t)
		dir := hostdir.ObserverRecordDir(home)
		if err := os.Symlink(dir+"/elsewhere", dir+"/2026-12-01.jsonl"); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadLog(home, LogFilter{}); err == nil {
			t.Fatal("read through a symlinked day file")
		}
	})
	t.Run("no watcher yet", func(t *testing.T) {
		entries, err := ReadLog(t.TempDir(), LogFilter{})
		if err != nil || len(entries) != 0 {
			t.Fatalf("entries %v, err %v", entries, err)
		}
	})
}
