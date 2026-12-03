package observe

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
)

// writeDay writes a day file under home's record with the given lines.
func writeDay(t *testing.T, home, day string, lines ...string) string {
	t.Helper()
	dir := hostdir.ObserverRecordDir(home)
	if err := hostdir.EnsurePrivateDir(dir); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, day+".jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "")), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func sessionJSON(session, t string, class Class) string {
	return fmt.Sprintf(`{"t":%q,"kind":"session","session":%q,"workspace":"/w","instance":"i","watched":true,"waiting_on_person":false,"sources":{},"class":%q,"state":"s","reason":"r","would":"leave alone"}`+"\n", t, session, class)
}

// passJSON is a pass line at t listing the unchanged sessions' short ids.
func passJSON(t string, unchanged ...string) string {
	quoted := make([]string, len(unchanged))
	for i, u := range unchanged {
		quoted[i] = fmt.Sprintf("%q", u)
	}
	return fmt.Sprintf(`{"t":%q,"kind":"pass","pid":1,"runner":"v","runner_path":"/bin/claude","counts":{},"unchanged":[%s]}`+"\n", t, strings.Join(quoted, ","))
}

// aDay is a day file with a stop for session, then many pass lines.
func aDay(session, day string, passes int) []string {
	lines := []string{
		sessionJSON(session, day+"T00:00:00Z", ClassWorking),
		sessionJSON(session, day+"T00:02:00Z", ClassFinished),
	}
	for i := 0; i < passes; i++ {
		lines = append(lines, passJSON(fmt.Sprintf("%sT01:%02d:%02dZ", day, i/60%60, i%60), shortID(session)))
	}
	return lines
}

func TestPruneDeletesDayFilesPastThirtyDays(t *testing.T) {
	home := testHome(t)
	now := time.Date(2026, 12, 31, 15, 0, 0, 0, time.UTC)
	old := writeDay(t, home, "2026-11-30", aDay(sessA, "2026-11-30", 1)...)
	kept := writeDay(t, home, "2026-12-01", aDay(sessA, "2026-12-01", 1)...)
	leftover := filepath.Join(hostdir.ObserverRecordDir(home), compactPrefix+"123")
	if err := os.WriteFile(leftover, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Prune(hostdir.ObserverRecordDir(home), now, DefaultRecordBound, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a day file 31 days old was kept")
	}
	if _, err := os.Stat(kept); err != nil {
		t.Fatal("a day file 30 days old was deleted")
	}
	if _, err := os.Stat(leftover); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a compaction's leftover was kept")
	}
}

func TestPruneCompactsTheOldestDaysUnderTheBound(t *testing.T) {
	home := testHome(t)
	dir := hostdir.ObserverRecordDir(home)
	now := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	days := []string{"2026-11-20", "2026-11-21", "2026-11-22"}
	for _, d := range days {
		writeDay(t, home, d, aDay(sessA, d, 200)...)
	}
	// The oldest day ends on a session line a killed watcher left torn.
	torn, err := os.OpenFile(filepath.Join(dir, days[0]+".jsonl"), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := torn.WriteString(strings.TrimSuffix(sessionJSON(sessA, days[0]+"T09:00:00Z", ClassGone), "}\n")); err != nil {
		t.Fatal(err)
	}
	torn.Close()
	if err := os.WriteFile(filepath.Join(dir, correctionsFile), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stopsBefore := readStops(t, home)
	size, _ := dirSize(dir)
	dayBytes := size / 3
	// A bound one day's pass lines short of the size: only the oldest day is
	// compacted.
	bound := size - dayBytes/2
	if err := Prune(dir, now, bound, nil); err != nil {
		t.Fatal(err)
	}
	first, _ := os.ReadFile(filepath.Join(dir, days[0]+".jsonl"))
	if want := sessionJSON(sessA, days[0]+"T00:00:00Z", ClassWorking) + sessionJSON(sessA, days[0]+"T00:02:00Z", ClassFinished); string(first) != want {
		t.Fatalf("the oldest day after compaction = %q", first)
	}
	second, _ := os.ReadFile(filepath.Join(dir, days[1]+".jsonl"))
	if !strings.Contains(string(second), `"kind":"pass"`) {
		t.Fatal("a newer day was compacted while the record was within its bound")
	}
	if after, _ := dirSize(dir); after > bound {
		t.Fatalf("the record holds %d bytes, over its bound of %d", after, bound)
	}
	if got := readStops(t, home); fmt.Sprint(got) != fmt.Sprint(stopsBefore) {
		t.Fatalf("compaction changed the stops: %v, was %v", got, stopsBefore)
	}
	if c, _ := os.ReadFile(filepath.Join(dir, correctionsFile)); string(c) != "{}\n" {
		t.Fatal("the corrections file was touched")
	}

	// A bound under every day compacts them all and says it is still over.
	var log bytes.Buffer
	if err := Prune(dir, now, 10, &log); err != nil {
		t.Fatal(err)
	}
	for _, d := range days {
		data, _ := os.ReadFile(filepath.Join(dir, d+".jsonl"))
		if strings.Contains(string(data), `"kind":"pass"`) {
			t.Fatalf("%s still holds pass lines", d)
		}
	}
	if !strings.Contains(log.String(), "over its bound") {
		t.Fatalf("log = %q", log.String())
	}
}

func readStops(t *testing.T, home string) []Stop {
	t.Helper()
	lines, err := readHostRecord(home)
	if err != nil {
		t.Fatal(err)
	}
	return stopsOf(lines)
}

func TestPruneLeavesADayWhoseCopyFailsAsItWas(t *testing.T) {
	home := testHome(t)
	dir := hostdir.ObserverRecordDir(home)
	path := writeDay(t, home, "2026-11-20", aDay(sessA, "2026-11-20", 50)...)
	before, _ := os.ReadFile(path)
	createTemp = func(string, string) (*os.File, error) { return nil, errors.New("disk full") }
	t.Cleanup(func() { createTemp = os.CreateTemp })
	var log bytes.Buffer
	if err := Prune(dir, time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC), 10, &log); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) {
		t.Fatal("a day whose temporary copy failed was changed")
	}
	if !strings.Contains(log.String(), "left as it was") || !strings.Contains(log.String(), "disk full") {
		t.Fatalf("log = %q", log.String())
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), compactPrefix) {
			t.Fatalf("a temporary copy was left: %s", e.Name())
		}
	}
}

func TestPruneRefusesARecordOthersCanReach(t *testing.T) {
	home := testHome(t)
	dir := hostdir.ObserverRecordDir(home)
	writeDay(t, home, "2026-11-20", aDay(sessA, "2026-11-20", 1)...)
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Prune(dir, time.Now(), 10, nil); err == nil {
		t.Fatal("pruned a record directory others can read")
	}
	if err := Prune(filepath.Join(t.TempDir(), "none"), time.Now(), 10, nil); err != nil {
		t.Fatalf("a missing record: %v", err)
	}
}

// TestWatcherPrunesOncePerDay holds the watcher to one prune when it starts
// and one on the first pass of each new UTC day.
func TestWatcherPrunesOncePerDay(t *testing.T) {
	home := testHome(t)
	clock := time.Date(2026, 12, 3, 23, 58, 0, 0, time.UTC)
	w := NewWatcher(Config{Home: home, Reader: &fakeReader{}, Now: func() time.Time { return clock }}, "v")
	old := func() string { return writeDay(t, home, "2026-10-01", aDay(sessA, "2026-10-01", 1)...) }
	gone := func(p string) bool { _, err := os.Stat(p); return errors.Is(err, os.ErrNotExist) }

	p := old()
	w.prune()
	if !gone(p) {
		t.Fatal("the first prune kept an old day")
	}
	p = old()
	clock = clock.Add(time.Minute)
	w.prune()
	if gone(p) {
		t.Fatal("a second prune ran the same day")
	}
	clock = clock.Add(2 * time.Minute)
	w.prune()
	if !gone(p) {
		t.Fatal("the first pass of a new day didn't prune")
	}
}
