package gaterecord

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

const (
	sessA = "00000000-0000-4000-8000-00000000000a"
	sessB = "00000000-0000-4000-8000-00000000000b"
	sessC = "00000000-0000-4000-8000-00000000000c"
	disp1 = "00000000-0000-4000-8000-0000000000d1"
	disp2 = "00000000-0000-4000-8000-0000000000d2"
)

var t0 = time.Date(2026, 5, 4, 3, 2, 1, 0, time.UTC)

func at(min int) time.Time { return t0.Add(time.Duration(min) * time.Minute) }

func step(session string, min int, needs ...Need) Entry {
	return Entry{Time: at(min), Session: session, Dispatch: disp1, Instance: "inst", Kind: KindStep, Verdict: "none",
		State: "bound", Level: "autonomous", Steps: []Step{{Operation: "pr-merge", Verdict: "none", Needs: needs, Reason: "holds merge-pr"}}}
}

func answer(session string, min int, held ...string) Entry {
	return Entry{Time: at(min), Session: session, Dispatch: disp1, Instance: "inst", Kind: KindAnswer,
		State: "bound", Level: "autonomous", Authorities: held}
}

func mustAppend(t *testing.T, dir string, es ...Entry) {
	t.Helper()
	for _, e := range es {
		if err := Append(dir, e); err != nil {
			t.Fatalf("Append: %v", err)
		}
	}
}

func mustRead(t *testing.T, dir, session string) Record {
	t.Helper()
	r, err := ReadSession(context.Background(), dir, session)
	if err != nil {
		t.Fatalf("ReadSession: %v", err)
	}
	return r
}

func recordDir(t *testing.T) string { return Dir(t.TempDir()) }

func file(dir, session string) string { return filepath.Join(dir, session+".jsonl") }

func exists(path string) bool { _, err := os.Lstat(path); return err == nil }

func TestAppendAndReadBack(t *testing.T) {
	dir := recordDir(t)
	mustAppend(t, dir, step(sessA, 2, Need{"merge-pr", true}), answer(sessA, 1, "merge-pr"))
	r := mustRead(t, dir, sessA)
	if len(r.Entries) != 2 || r.Unread != 0 || !slices.Equal(r.Sessions, []string{sessA}) {
		t.Fatalf("got %+v", r)
	}
	if r.Entries[0].Kind != KindAnswer || r.Entries[1].Kind != KindStep {
		t.Error("entries aren't in time order")
	}
	want := step(sessA, 2, Need{"merge-pr", true})
	want.V = Version
	got, _ := json.Marshal(r.Entries[1].Entry)
	exp, _ := json.Marshal(want)
	if string(got) != string(exp) {
		t.Errorf("entry = %s\nwant %s", got, exp)
	}
	for path, mode := range map[string]os.FileMode{dir: 0o700, file(dir, sessA): 0o600} {
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != mode {
			t.Errorf("%s: mode %v, err %v, want %v", path, info.Mode().Perm(), err, mode)
		}
	}
}

func TestReadWithNoRecord(t *testing.T) {
	dir := recordDir(t)
	if r := mustRead(t, dir, sessA); len(r.Entries) != 0 || len(r.Sessions) != 1 {
		t.Errorf("got %+v", r)
	}
	if exists(dir) {
		t.Error("reading made the folder")
	}
}

// Only a lowercase UUID names a file, so no id reaches another one.
func TestSessionIDsThatNameNoFile(t *testing.T) {
	dir := recordDir(t)
	for _, id := range []string{"", "../" + sessA, strings.ToUpper(sessA), sessA + "\n", sessA + ".jsonl", "removed-on", "12345678"} {
		e := step(sessA, 0)
		e.Session = id
		if Append(dir, e) == nil {
			t.Errorf("Append took session %q", id)
		}
		if _, err := ReadSession(context.Background(), dir, id); err == nil {
			t.Errorf("ReadSession took session %q", id)
		}
	}
	if exists(dir) {
		t.Error("a refused id made the folder")
	}
}

func TestAppendCleansAndBoundsFields(t *testing.T) {
	dir := recordDir(t)
	e := step(sessA, 0, Need{"a\x1b[31m", true})
	e.Instance = "in\nst\u202e" + strings.Repeat("é", 200)
	e.Steps[0].Reason = strings.Repeat("r", 5000)
	mustAppend(t, dir, e)
	raw, _ := os.ReadFile(file(dir, sessA))
	if n := strings.Count(string(raw), "\n"); n != 2 {
		t.Errorf("entry spans %d newlines, want 2", n)
	}
	got := mustRead(t, dir, sessA).Entries[0]
	if !strings.HasPrefix(got.Instance, "in?st?é") || len(got.Instance) > maxField {
		t.Errorf("instance = %q", got.Instance)
	}
	if len(got.Steps[0].Reason) != MaxReason || got.Steps[0].Needs[0].Authority != "a?[31m" {
		t.Errorf("step = %+v", got.Steps[0])
	}
}

func TestSetSteps(t *testing.T) {
	var e Entry
	e.SetSteps([]Step{{Operation: "a"}, {Operation: "a"}, {Operation: "a", Needs: []Need{{"x", true}}}})
	if len(e.Steps) != 2 || e.More != 0 {
		t.Errorf("repeats: %+v more %d", e.Steps, e.More)
	}
	var many []Step
	for i := range MaxSteps + 3 {
		many = append(many, Step{Operation: fmt.Sprint(i), Verdict: "none"})
	}
	many[MaxSteps+2].Verdict = "deny"
	e.SetSteps(many)
	if len(e.Steps) != MaxSteps || e.More != 3 || e.Steps[0].Verdict != "deny" {
		t.Errorf("many: %+v more %d", e.Steps, e.More)
	}
}

// An entry cut off at any byte loses only itself.
func TestEntryCutAtEveryByte(t *testing.T) {
	dir := recordDir(t)
	mustAppend(t, dir, step(sessA, 1))
	first, _ := os.ReadFile(file(dir, sessA))
	mustAppend(t, dir, step(sessA, 2))
	two, _ := os.ReadFile(file(dir, sessA))
	for cut := len(first); cut <= len(two); cut++ {
		if err := os.WriteFile(file(dir, sessA), two[:cut], 0o600); err != nil {
			t.Fatal(err)
		}
		mustAppend(t, dir, step(sessA, 3))
		r := mustRead(t, dir, sessA)
		whole := cut >= len(two)-1
		wantEntries, wantUnread := 2, 1
		if whole {
			wantEntries, wantUnread = 3, 0
		} else if cut <= len(first)+1 {
			wantUnread = 0
		}
		if len(r.Entries) != wantEntries || r.Unread != wantUnread {
			t.Fatalf("cut at %d of %d: %d entries, %d unread; want %d and %d", cut, len(two), len(r.Entries), r.Unread, wantEntries, wantUnread)
		}
	}
}

func TestLinesThatAreNoEntry(t *testing.T) {
	dir := recordDir(t)
	mustAppend(t, dir, step(sessA, 1))
	f, _ := os.OpenFile(file(dir, sessA), os.O_APPEND|os.O_WRONLY, 0)
	fmt.Fprintf(f, "\n%s\n", `{"v":1,"time":"2026-05-04T03:09:01Z","session":"`+sessA+`","entry":"later-word","new":[1]}`)
	fmt.Fprintf(f, "\n%s\n", `{"v":1,"time":"2026-05-04T03:09:01Z","session":"`+sessB+`","entry":"step"}`)
	fmt.Fprint(f, "\nnot json\n\nnull\n\n{}\n")
	f.Close()
	r := mustRead(t, dir, sessA)
	if len(r.Entries) != 2 || r.Unread != 4 {
		t.Fatalf("%d entries, %d unread; want 2 and 4", len(r.Entries), r.Unread)
	}
	if e := r.Entries[1]; e.Kind != "later-word" || !strings.Contains(string(e.Raw), `"new":[1]`) {
		t.Errorf("an unknown kind wasn't passed on: %+v", e)
	}
}

func TestRotation(t *testing.T) {
	dir := recordDir(t)
	const n = 6000
	for i := range n {
		mustAppend(t, dir, step(sessA, i))
	}
	for _, name := range []string{file(dir, sessA), file(dir, sessA) + ".1"} {
		if info, err := os.Stat(name); err != nil || info.Size() > MaxFileSize {
			t.Errorf("%s: %v, err %v", name, info, err)
		}
	}
	r := mustRead(t, dir, sessA)
	if r.Unread != 0 || len(r.Entries) >= n || len(r.Entries) < 1000 {
		t.Fatalf("%d entries, %d unread", len(r.Entries), r.Unread)
	}
	for i, e := range r.Entries {
		if want := at(n - len(r.Entries) + i); !e.Time.Equal(want) {
			t.Fatalf("entry %d is of %v, want %v: the newest entries aren't all there, once each", i, e.Time, want)
		}
	}
}

func TestParallelWriters(t *testing.T) {
	dir := recordDir(t)
	var wg sync.WaitGroup
	const writers, each = 8, 40
	for w := range writers {
		wg.Go(func() {
			for i := range each {
				e := step(sessA, w*each+i)
				// Busy is allowed on a loaded machine; a lost entry isn't.
				for {
					err := Append(dir, e)
					if errors.Is(err, errBusy) {
						continue
					}
					if err != nil {
						t.Errorf("Append: %v", err)
					}
					break
				}
			}
		})
	}
	wg.Wait()
	if r := mustRead(t, dir, sessA); len(r.Entries) != writers*each || r.Unread != 0 {
		t.Errorf("%d entries, %d unread, want %d and 0", len(r.Entries), r.Unread, writers*each)
	}
}

// On macOS an open that creates the file can answer ENOENT while another
// writer creates it.
func TestAppendWhenTheOpenFindsNoFile(t *testing.T) {
	// with appends one entry and runs before ahead of each open, whose
	// answer is before's error when it has one.
	with := func(dir string, before func(try int) error) (tries int, err error) {
		err = appendWith(func(d int, name string, flags int) (*os.File, unix.Stat_t, error) {
			tries++
			if err := before(tries); err != nil {
				return nil, unix.Stat_t{}, err
			}
			return openFile(d, name, flags)
		}, dir, step(sessA, 1))
		return tries, err
	}
	t.Run("once", func(t *testing.T) {
		dir := recordDir(t)
		tries, err := with(dir, func(try int) error {
			if try == 1 {
				return unix.ENOENT
			}
			return nil
		})
		if err != nil || tries != 2 {
			t.Fatalf("Append: %v after %d tries, want no error after 2", err, tries)
		}
		if r := mustRead(t, dir, sessA); len(r.Entries) != 1 || r.Unread != 0 {
			t.Errorf("%d entries, %d unread, want 1 and 0", len(r.Entries), r.Unread)
		}
	})
	t.Run("folder gone", func(t *testing.T) {
		dir := recordDir(t)
		tries, err := with(dir, func(try int) error {
			if try == 1 {
				if err := os.Remove(dir); err != nil {
					t.Fatal(err)
				}
			}
			return nil
		})
		if !errors.Is(err, unix.ENOENT) || tries != maxReopen {
			t.Errorf("Append: %v after %d tries, want ENOENT after %d", err, tries, maxReopen)
		}
	})
	t.Run("another error", func(t *testing.T) {
		tries, err := with(recordDir(t), func(int) error { return unix.EACCES })
		if !errors.Is(err, unix.EACCES) || tries != 1 {
			t.Errorf("Append: %v after %d tries, want EACCES after 1", err, tries)
		}
	})
}

// A write that fails or waits is dropped within the limit.
func TestAppendWithinGivesUp(t *testing.T) {
	const limit = 100 * time.Millisecond
	timed := func(t *testing.T, dir string) {
		t.Helper()
		start := time.Now()
		AppendWithin(limit, dir, step(sessA, 1))
		if d := time.Since(start); d > limit+400*time.Millisecond {
			t.Errorf("held the caller for %v", d)
		}
	}
	t.Run("held lock", func(t *testing.T) {
		dir := recordDir(t)
		mustAppend(t, dir, step(sessA, 0))
		f, err := os.Open(file(dir, sessA))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := unix.Flock(int(f.Fd()), unix.LOCK_EX); err != nil {
			t.Fatal(err)
		}
		if err := Append(dir, step(sessA, 1)); !errors.Is(err, errBusy) {
			t.Errorf("err = %v, want busy", err)
		}
		timed(t, dir)
		if r := mustRead(t, dir, sessA); len(r.Entries) != 1 {
			t.Errorf("%d entries", len(r.Entries))
		}
	})
	t.Run("unwritable folder", func(t *testing.T) {
		if os.Getuid() == 0 {
			t.Skip("root writes anywhere")
		}
		dir := recordDir(t)
		if err := errors.Join(os.MkdirAll(dir, 0o700), os.Chmod(dir, 0o500)); err != nil {
			t.Fatal(err)
		}
		timed(t, dir)
		if exists(file(dir, sessA)) {
			t.Error("wrote into an unwritable folder")
		}
	})
	t.Run("no home", func(t *testing.T) { timed(t, Dir("")) })
}

// A full disk takes some of an entry's bytes and then fails the write, which
// a file size limit does too. The limit is a process's own, so a child sets
// it. The entry is longer than the limit, since macOS holds an append's length
// against the limit without the file's own size. The next entry, once there is
// room, is read whole.
func TestFullDisk(t *testing.T) {
	const env = "NIWA_TEST_GATERECORD_FULL"
	if dir := os.Getenv(env); dir != "" {
		signal.Ignore(syscall.SIGXFSZ)
		info, err := os.Stat(file(dir, sessA))
		if err != nil {
			t.Fatal(err)
		}
		room := uint64(info.Size()) + 40
		if err := unix.Setrlimit(unix.RLIMIT_FSIZE, &unix.Rlimit{Cur: room, Max: room}); err != nil {
			t.Fatal(err)
		}
		long := step(sessA, 2)
		long.Steps[0].Reason = strings.Repeat("r", MaxReason)
		if Append(dir, long) == nil {
			t.Error("the write didn't fail")
		}
		AppendWithin(time.Second, dir, long)
		return
	}
	dir := recordDir(t)
	mustAppend(t, dir, step(sessA, 1))
	cmd := exec.Command(os.Args[0], "-test.run=^TestFullDisk$")
	cmd.Env = append(os.Environ(), env+"="+dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("child: %v\n%s", err, out)
	}
	mustAppend(t, dir, step(sessA, 3))
	// macOS cuts both of the child's writes, Linux takes nothing of the second.
	if r := mustRead(t, dir, sessA); len(r.Entries) != 2 || r.Unread < 1 || r.Unread > 2 {
		t.Errorf("%d entries, %d unread, want 2 and 1 or 2", len(r.Entries), r.Unread)
	}
}

func TestLinksAndFoldersInTheWay(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "target")
	if err := os.WriteFile(outside, []byte("keep\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Run("a link at the file", func(t *testing.T) {
		dir := recordDir(t)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, file(dir, sessA)); err != nil {
			t.Fatal(err)
		}
		if Append(dir, step(sessA, 1)) == nil {
			t.Error("wrote through a link")
		}
		if r := mustRead(t, dir, sessA); len(r.Entries)+r.Unread != 0 {
			t.Errorf("read through a link: %+v", r)
		}
	})
	t.Run("a fifo at the file", func(t *testing.T) {
		dir := recordDir(t)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Mkfifo(file(dir, sessA), 0o600); err != nil {
			t.Fatal(err)
		}
		if Append(dir, step(sessA, 1)) == nil {
			t.Error("wrote to a fifo")
		}
		mustRead(t, dir, sessA)
	})
	t.Run("a link at the folder", func(t *testing.T) {
		dir, elsewhere := recordDir(t), t.TempDir()
		if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(elsewhere, dir); err != nil {
			t.Fatal(err)
		}
		if Append(dir, step(sessA, 1)) == nil {
			t.Error("wrote through a linked folder")
		}
		if _, err := ReadSession(context.Background(), dir, sessA); err == nil {
			t.Error("read through a linked folder")
		}
	})
	if b, _ := os.ReadFile(outside); string(b) != "keep\n" {
		t.Errorf("the linked file changed: %q", b)
	}
}

func TestUnreadableFileIsAnError(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads anything")
	}
	dir := recordDir(t)
	mustAppend(t, dir, step(sessA, 1))
	if err := os.Chmod(file(dir, sessA), 0); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadSession(context.Background(), dir, sessA); err == nil {
		t.Error("an unreadable file read as no record")
	}
}

// A session that was resumed under another id is read by either.
func TestSessionsOfOneDispatch(t *testing.T) {
	dir := recordDir(t)
	other := step(sessC, 3, Need{"merge-pr", true})
	other.Dispatch = disp2
	mustAppend(t, dir, answer(sessA, 1, "merge-pr"), step(sessB, 2, Need{"merge-pr", false}), other)
	for _, tc := range []struct {
		ask  string
		want []string
	}{{sessA, []string{sessA, sessB}}, {sessB, []string{sessB, sessA}}, {sessC, []string{sessC}}} {
		r := mustRead(t, dir, tc.ask)
		if !slices.Equal(r.Sessions, tc.want) {
			t.Errorf("%s: sessions %v, want %v", tc.ask, r.Sessions, tc.want)
		}
		if tc.ask != sessC && (len(r.Entries) != 2 || !slices.Equal(r.Entries[1].Disagrees, []string{DisagreesAuthority})) {
			t.Errorf("%s: a step wasn't compared with the answer under the other id: %+v", tc.ask, r.Entries)
		}
	}
	// A dispatch id in the text of another entry ties nothing.
	odd := step(sessC, 4)
	odd.Dispatch, odd.Steps[0].Reason = "", disp1
	mustAppend(t, dir, odd)
	if r := mustRead(t, dir, sessA); len(r.Sessions) != 2 {
		t.Errorf("sessions %v", r.Sessions)
	}
}

func TestDisagrees(t *testing.T) {
	held, lacks := Need{"merge-pr", true}, Need{"merge-pr", false}
	with := func(e Entry, f func(*Entry)) Entry { f(&e); return e }
	for name, tc := range map[string]struct {
		entries []Entry
		want    []string
	}{
		"same":                       {[]Entry{answer(sessA, 1, "merge-pr"), step(sessA, 2, held)}, nil},
		"both lack it":               {[]Entry{answer(sessA, 1), step(sessA, 2, lacks)}, nil},
		"answer had it":              {[]Entry{answer(sessA, 1, "merge-pr"), step(sessA, 2, lacks)}, []string{DisagreesAuthority}},
		"gate had it":                {[]Entry{answer(sessA, 1), step(sessA, 2, held)}, []string{DisagreesAuthority}},
		"one of two needs":           {[]Entry{answer(sessA, 1, "merge-pr"), step(sessA, 2, held, Need{"close-issue", true})}, []string{DisagreesAuthority}},
		"two needs, one held":        {[]Entry{answer(sessA, 1, "merge-pr"), step(sessA, 2, held, Need{"close-issue", false})}, nil},
		"no answer before":           {[]Entry{step(sessA, 2, held), answer(sessA, 3)}, nil},
		"only the last answer":       {[]Entry{answer(sessA, 1), answer(sessA, 2, "merge-pr"), step(sessA, 3, held)}, nil},
		"refused though held":        {[]Entry{answer(sessA, 1, "merge-pr"), with(step(sessA, 2, held), func(e *Entry) { e.Verdict, e.Steps[0].Verdict = "deny", "deny" })}, nil},
		"level":                      {[]Entry{answer(sessA, 1, "merge-pr"), with(step(sessA, 2, held), func(e *Entry) { e.Level = "strict" })}, []string{DisagreesLevel}},
		"level and authority":        {[]Entry{answer(sessA, 1), with(step(sessA, 2, held), func(e *Entry) { e.Level = "strict" })}, []string{DisagreesLevel, DisagreesAuthority}},
		"state":                      {[]Entry{answer(sessA, 1, "merge-pr"), with(step(sessA, 2, lacks), func(e *Entry) { e.State, e.Level = "not-dispatched", "" })}, []string{DisagreesState}},
		"marker, same bare state":    {[]Entry{with(answer(sessA, 1), func(e *Entry) { e.State, e.Level = "not-dispatched", "" }), with(step(sessA, 2, lacks), func(e *Entry) { e.State, e.Level, e.JudgedByMarker = "not-dispatched", "", true })}, nil},
		"grant not read":             {[]Entry{answer(sessA, 1, "merge-pr"), with(step(sessA, 2), func(e *Entry) { e.State, e.Level = "", "" })}, nil},
		"grant couldn't be read":     {[]Entry{answer(sessA, 1, "merge-pr"), with(step(sessA, 2), func(e *Entry) { e.State, e.Level, e.Failure = "", "", "bind" })}, nil},
		"unknown answer passed over": {[]Entry{answer(sessA, 1), {Time: at(2), Session: sessA, Instance: "inst", Kind: KindAnswer, State: StateUnknown}, step(sessA, 3, held)}, []string{DisagreesAuthority}},
		"other instance passed over": {[]Entry{answer(sessA, 1, "merge-pr"), with(answer(sessA, 2), func(e *Entry) { e.Instance = "other" }), step(sessA, 3, held)}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			dir := recordDir(t)
			mustAppend(t, dir, tc.entries...)
			var got []string
			for _, e := range mustRead(t, dir, sessA).Entries {
				if e.Kind == KindStep {
					got = e.Disagrees
				} else if e.Disagrees != nil {
					t.Error("an answer is marked")
				}
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("disagrees = %v, want %v", got, tc.want)
			}
		})
	}
}

// age makes path look last written that long before now.
func age(t *testing.T, path string, d time.Duration) {
	t.Helper()
	tv := unix.NsecToTimeval(time.Now().Add(-d).UnixNano())
	if err := unix.Lutimes(path, []unix.Timeval{tv, tv}); err != nil {
		t.Fatal(err)
	}
}

func TestRemoveExpired(t *testing.T) {
	dir := recordDir(t)
	mustAppend(t, dir, step(sessA, 1), step(sessB, 1), step(sessC, 1))
	old := Keep + time.Hour
	stays := []string{file(dir, sessB)}
	age(t, file(dir, sessB), Keep-time.Hour)
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	link, folder := file(dir, strings.Replace(sessA, "0", "1", 1)), file(dir, strings.Replace(sessA, "0", "2", 1))
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	stays = append(stays, link, folder, outside)
	for _, name := range []string{"notes.txt", sessA, sessA + ".jsonl.2", sessA + ".jsonl.1.1", strings.ToUpper("abcdef00"+sessA[8:]) + ".jsonl", "x" + sessA + ".jsonl"} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		stays = append(stays, p)
	}
	for _, p := range stays[1:] {
		age(t, p, old)
	}
	goes := []string{file(dir, sessA), file(dir, sessC), file(dir, sessC) + ".1"}
	if err := os.WriteFile(goes[2], nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, p := range goes {
		age(t, p, old)
	}
	if err := removeExpired(dir, time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, p := range stays {
		if !exists(p) {
			t.Errorf("%s went", p)
		}
	}
	for _, p := range goes {
		if exists(p) {
			t.Errorf("%s stayed", p)
		}
	}

	// Once a day: the next expired file waits for tomorrow.
	age(t, file(dir, sessB), old)
	if err := removeExpired(dir, time.Now()); err != nil {
		t.Fatal(err)
	}
	if !exists(file(dir, sessB)) {
		t.Error("removed twice in one day")
	}
	if err := removeExpired(dir, time.Now().Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if exists(file(dir, sessB)) {
		t.Error("the next day removed nothing")
	}
}

// The ages here are fixed, not taken from Keep: a record is there a day after
// its session ended and for the 14 days the guides name, and then goes.
func TestRecordOutlivesItsSession(t *testing.T) {
	const day = 24 * time.Hour
	for _, tc := range []struct {
		age  time.Duration
		want int
	}{{25 * time.Hour, 1}, {14*day - time.Hour, 1}, {14*day + time.Hour, 0}} {
		dir := recordDir(t)
		mustAppend(t, dir, step(sessA, 1))
		age(t, file(dir, sessA), tc.age)
		AppendWithin(10*time.Second, dir, step(sessB, 1))
		got := 0
		for _, e := range mustRead(t, dir, sessA).Entries {
			if e.Session == sessA {
				got++
			}
		}
		if got != tc.want {
			t.Errorf("%s after its last entry: %d entries, want %d", tc.age, got, tc.want)
		}
	}
}

// A session still writing keeps its set-aside file however old that is. The
// two go together once the newer one is old too.
func TestSetAsideFileStaysWithItsSession(t *testing.T) {
	dir := recordDir(t)
	mustAppend(t, dir, step(sessA, 1))
	aside := file(dir, sessA) + oldSuffix
	if err := os.Rename(file(dir, sessA), aside); err != nil {
		t.Fatal(err)
	}
	mustAppend(t, dir, step(sessA, 2))
	age(t, aside, Keep+time.Hour)
	if err := removeExpired(dir, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := len(mustRead(t, dir, sessA).Entries); got != 2 {
		t.Errorf("%d entries, want both files' while the session writes", got)
	}
	age(t, file(dir, sessA), Keep+time.Hour)
	if err := removeExpired(dir, time.Now().Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if exists(aside) || exists(file(dir, sessA)) {
		t.Error("a file stayed after both were old")
	}
}

// A removal that took as many files as one may goes on at the next write, not
// the next day.
func TestCappedRemovalGoesOn(t *testing.T) {
	dir := recordDir(t)
	mustAppend(t, dir, step(sessB, 1))
	for i := range maxRemove + 1 {
		p := file(dir, fmt.Sprintf("%08x%s", i, sessA[8:]))
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		age(t, p, Keep+time.Hour)
	}
	for _, want := range []int{1, 0} {
		if err := removeExpired(dir, time.Now()); err != nil {
			t.Fatal(err)
		}
		left, err := filepath.Glob(filepath.Join(dir, "*"+sessA[8:]+".jsonl"))
		if err != nil || len(left) != want {
			t.Fatalf("%d expired files left (%v), want %d", len(left), err, want)
		}
	}
}

// An answer of a version this niwa doesn't know may have changed what the
// session holds, so the step after it isn't compared with an older answer.
func TestUnknownVersionForgetsTheAnswer(t *testing.T) {
	dir := recordDir(t)
	mustAppend(t, dir, answer(sessA, 1), step(sessA, 3, Need{"merge-pr", true}))
	raw, err := os.ReadFile(file(dir, sessA))
	if err != nil {
		t.Fatal(err)
	}
	newer, err := json.Marshal(answer(sessA, 2, "merge-pr"))
	if err != nil {
		t.Fatal(err)
	}
	line := strings.Replace(string(newer), `"v":0`, `"v":2`, 1) + "\n"
	if err := os.WriteFile(file(dir, sessA), append(raw, line...), 0o600); err != nil {
		t.Fatal(err)
	}
	e := mustRead(t, dir, sessA).Entries
	if len(e) != 3 || e[1].V != 2 || e[2].Kind != KindStep || e[2].Disagrees != nil {
		t.Errorf("entries %+v, want the step last and unmarked", e)
	}
}

func TestRemovalRunsAfterAWrite(t *testing.T) {
	dir := recordDir(t)
	mustAppend(t, dir, step(sessB, 1))
	age(t, file(dir, sessB), Keep+time.Hour)
	AppendWithin(10*time.Second, dir, step(sessA, 1))
	if exists(file(dir, sessB)) || !exists(file(dir, sessA)) {
		t.Error("a write didn't remove the expired file and keep its own")
	}
}

func TestLinkedFolderIsNeverEmptied(t *testing.T) {
	real, dir := t.TempDir(), recordDir(t)
	p := filepath.Join(real, sessA+".jsonl")
	if err := os.WriteFile(p, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	age(t, p, Keep+time.Hour)
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, dir); err != nil {
		t.Fatal(err)
	}
	if removeExpired(dir, time.Now()) == nil || !exists(p) {
		t.Error("removed through a linked folder")
	}
}

// A session that writes while the removal is under way keeps its file, and a
// writer that opened the file before it went lands in the new one.
func TestRemovalAndAWriter(t *testing.T) {
	setup := func(t *testing.T) string {
		dir := recordDir(t)
		mustAppend(t, dir, step(sessA, 1))
		age(t, file(dir, sessA), Keep+time.Hour)
		t.Cleanup(func() { beforeRemove = nil })
		return dir
	}
	t.Run("written just before", func(t *testing.T) {
		dir := setup(t)
		beforeRemove = func(string) { mustAppend(t, dir, step(sessA, 2)) }
		if err := removeExpired(dir, time.Now()); err != nil {
			t.Fatal(err)
		}
		if r := mustRead(t, dir, sessA); len(r.Entries) != 2 {
			t.Errorf("%d entries, want 2", len(r.Entries))
		}
	})
	t.Run("being written", func(t *testing.T) {
		dir := setup(t)
		f, _ := os.Open(file(dir, sessA))
		defer f.Close()
		if err := unix.Flock(int(f.Fd()), unix.LOCK_EX); err != nil {
			t.Fatal(err)
		}
		if err := removeExpired(dir, time.Now()); err != nil {
			t.Fatal(err)
		}
		if !exists(file(dir, sessA)) {
			t.Error("removed a file whose lock was held")
		}
	})
	t.Run("opened before", func(t *testing.T) {
		dir := setup(t)
		d, err := openDir(dir, false)
		if err != nil {
			t.Fatal(err)
		}
		defer unix.Close(d)
		name, _ := fileName(sessA)
		f, st, err := openFile(d, name, unix.O_WRONLY|unix.O_APPEND)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := removeExpired(dir, time.Now()); err != nil {
			t.Fatal(err)
		}
		if exists(file(dir, sessA)) {
			t.Fatal("the expired file stayed")
		}
		done, err := appendLocked(d, f, name, st, []byte("\nx\n"), time.Now().Add(lockWait))
		if done || err != nil {
			t.Errorf("wrote to a removed file: done %v, err %v", done, err)
		}
		mustAppend(t, dir, step(sessA, 2))
		if r := mustRead(t, dir, sessA); len(r.Entries) != 1 {
			t.Errorf("%d entries, want 1", len(r.Entries))
		}
	})
	t.Run("cut off", func(t *testing.T) {
		dir := setup(t)
		beforeRemove = func(string) { panic("the process ended here") }
		func() {
			defer func() { _ = recover() }()
			_ = removeExpired(dir, time.Now())
		}()
		if exists(filepath.Join(dir, removedFile)) {
			t.Error("a removal cut off left its mark")
		}
		beforeRemove = nil
		if err := removeExpired(dir, time.Now()); err != nil || exists(file(dir, sessA)) {
			t.Errorf("the next removal didn't finish it: %v", err)
		}
	})
}
