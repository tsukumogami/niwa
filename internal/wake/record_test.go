package wake

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
)

func testRecord(instance string) Record {
	at := time.Date(2026, 12, 18, 10, 6, 0, 0, time.UTC)
	return Record{
		SessionID: "sess-1", WaitID: "w-1", RunningSessionID: "run-1",
		Instance: instance, State: StateClaimed, Met: []string{"time"}, ClaimedAt: &at,
	}
}

func TestRecordRoundTrip(t *testing.T) {
	home := t.TempDir()
	if _, err := ReadRecord(home, "sess-1"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("read of no record = %v, want not exist", err)
	}
	r := testRecord("/w/inst")
	if err := WriteRecord(home, HeldInstanceLock("/w/inst"), r); err != nil {
		t.Fatal(err)
	}
	got, err := ReadRecord(home, "sess-1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Schema != RecordSchema || got.State != StateClaimed || got.WaitID != "w-1" || got.Since() == nil {
		t.Fatalf("record = %+v", got)
	}
	path, _ := RecordPath(home, "sess-1")
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("record mode = %v, want 0600", fi.Mode().Perm())
	}
	if err := RemoveRecord(home, HeldInstanceLock("/w/inst"), "sess-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadRecord(home, "sess-1"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("read after remove = %v, want not exist", err)
	}
}

// The wake count and the time it began round-trip, an older record with
// neither reads as no wakes, and AddWake sets the start only on the first.
func TestRecordWakeCount(t *testing.T) {
	home := t.TempDir()
	r := testRecord("/w/inst")
	first := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	r.AddWake(first)
	r.AddWake(first.Add(time.Hour))
	if r.Wakes != 2 || r.WakesSince == nil || !r.WakesSince.Equal(first) {
		t.Fatalf("after two wakes: %d since %v", r.Wakes, r.WakesSince)
	}
	quiet := first.Add(15 * time.Minute)
	r.QuietUntil = &quiet
	if err := WriteRecord(home, HeldInstanceLock("/w/inst"), r); err != nil {
		t.Fatal(err)
	}
	got, err := ReadRecord(home, "sess-1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Wakes != 2 || !got.WakesSince.Equal(first) || !got.QuietUntil.Equal(quiet) {
		t.Fatalf("read back %+v", got)
	}
	path, _ := RecordPath(home, "sess-1")
	old := `{"schema":"niwa.wake.record/v1","session_id":"sess-1","wait_id":"w-1","running_session_id":"run-1","instance":"/w/inst","state":"delivered"}`
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = ReadRecord(home, "sess-1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Wakes != 0 || got.WakesSince != nil || got.QuietUntil != nil {
		t.Fatalf("an older record reads %+v", got)
	}
}

func TestWriteRecordNeedsItsInstanceLock(t *testing.T) {
	home := t.TempDir()
	for name, lock := range map[string]InstanceLock{
		"no lock":          {},
		"another instance": HeldInstanceLock("/w/other"),
	} {
		t.Run(name, func(t *testing.T) {
			if err := WriteRecord(home, lock, testRecord("/w/inst")); err == nil {
				t.Fatal("a record was written without its instance's lock")
			}
			if _, err := os.Stat(SessionsDir(home)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("the sessions directory exists after a refused write: %v", err)
			}
		})
	}
}

func TestRecordPathRefusesBadIDs(t *testing.T) {
	for _, id := range []string{"", "../x", "a/b", "-x", "a.json"} {
		if _, err := RecordPath(t.TempDir(), id); err == nil {
			t.Errorf("RecordPath(%q) was allowed", id)
		}
	}
}

func TestReadRecordRefusesSymlink(t *testing.T) {
	home := t.TempDir()
	if err := WriteRecord(home, HeldInstanceLock("/w/inst"), testRecord("/w/inst")); err != nil {
		t.Fatal(err)
	}
	path, _ := RecordPath(home, "sess-1")
	other := filepath.Join(home, "elsewhere.json")
	if err := os.Rename(path, other); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, path); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadRecord(home, "sess-1"); err == nil || errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a symlinked record read as %v", err)
	}
}

func TestReadRecordRefusesAnotherSession(t *testing.T) {
	home := t.TempDir()
	if err := WriteRecord(home, HeldInstanceLock("/w/inst"), testRecord("/w/inst")); err != nil {
		t.Fatal(err)
	}
	from, _ := RecordPath(home, "sess-1")
	to, _ := RecordPath(home, "sess-2")
	if err := os.Rename(from, to); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadRecord(home, "sess-2"); err == nil {
		t.Fatal("a record naming another session was read")
	}
}

func TestWoken(t *testing.T) {
	for state, want := range map[string]bool{
		StateClaimed: true, StateDelivered: true, StateSentUnconfirmed: true, StateSpent: true,
		StateHeld: false, "refused": false, "": false,
	} {
		if Woken(state) != want {
			t.Errorf("Woken(%q) = %v, want %v", state, !want, want)
		}
	}
}

func TestSettled(t *testing.T) {
	for state, want := range map[string]bool{
		StateDelivered: true, StateSentUnconfirmed: true, StateSpent: true,
		StateClaimed: false, StateHeld: false, "": false,
	} {
		if Settled(state) != want {
			t.Errorf("Settled(%q) = %v, want %v", state, !want, want)
		}
	}
}

func TestSince(t *testing.T) {
	held := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	claimed := held.Add(time.Minute)
	settled := claimed.Add(time.Minute)
	for _, c := range []struct {
		r    Record
		want *time.Time
	}{
		{Record{}, nil},
		{Record{HeldSince: &held}, &held},
		{Record{HeldSince: &held, ClaimedAt: &claimed}, &claimed},
		{Record{ClaimedAt: &claimed, SettledAt: &settled}, &settled},
	} {
		got := c.r.Since()
		if (got == nil) != (c.want == nil) || got != nil && !got.Equal(*c.want) {
			t.Errorf("Since(%+v) = %v, want %v", c.r, got, c.want)
		}
	}
}

func TestAppendLogChangedSkipsTheSameRefusal(t *testing.T) {
	home := t.TempDir()
	e := Entry{Event: EventRefused, SessionID: "sess-1", WaitID: "w-3f9a1c2b7d4e", Reason: "running"}
	steps := []struct {
		e     Entry
		wrote bool
	}{
		{e, true},
		{e, false},
		// Another session's line doesn't count as sess-1's last.
		{Entry{Event: EventRefused, SessionID: "sess-2", WaitID: "w-3f9a1c2b7d4e", Reason: "running"}, true},
		{e, false},
		{Entry{Event: EventRefused, SessionID: "sess-1", WaitID: "w-3f9a1c2b7d4e", Reason: "not-met"}, true},
		{e, true},
		{Entry{Event: EventRefused, SessionID: "sess-1", WaitID: "w-000000000000", Reason: "running"}, true},
		{Entry{Event: EventHeld, SessionID: "sess-1", WaitID: "w-000000000000", Reason: "switch-off"}, true},
		{Entry{Event: EventHeld, SessionID: "sess-1", WaitID: "w-000000000000", Reason: "switch-off"}, false},
	}
	for i, s := range steps {
		wrote, err := AppendLogChanged(home, s.e)
		if err != nil {
			t.Fatal(err)
		}
		if wrote != s.wrote {
			t.Fatalf("step %d: wrote = %v, want %v", i, wrote, s.wrote)
		}
	}
	lines, err := ReadLog(home)
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 6 {
		t.Fatalf("the log holds %d lines, want 6", len(lines))
	}
}

func person() attribution.Attribution {
	return attribution.Attribution{Kind: attribution.Person, Evidence: "test"}
}

func TestSwitch(t *testing.T) {
	home := t.TempDir()
	if _, err := ReadSwitch(home); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a new host's switch reads %v, want not exist", err)
	}
	now := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	if _, err := TurnOn(home, OnBy{User: "u", Attribution: person()}, func() error { return errors.New("no") }, now); err == nil {
		t.Fatal("TurnOn went on after the confirmation failed")
	}
	if _, err := TurnOn(home, OnBy{User: "u", Attribution: attribution.Attribution{Kind: attribution.Agent}}, nil, now); err == nil {
		t.Fatal("TurnOn went on for an agent")
	}
	if _, err := TurnOn(home, OnBy{Attribution: person()}, nil, now); err == nil {
		t.Fatal("TurnOn went on naming no user")
	}
	if _, err := ReadSwitch(home); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a refused TurnOn left a switch: %v", err)
	}
	if _, err := TurnOn(home, OnBy{User: "u", Attribution: person()}, func() error { return nil }, now); err != nil {
		t.Fatal(err)
	}
	s, err := ReadSwitch(home)
	if err != nil {
		t.Fatal(err)
	}
	if !s.OnAt.Equal(now) || s.OnBy.User != "u" {
		t.Fatalf("switch = %+v", s)
	}
	if err := TurnOff(home); err != nil {
		t.Fatal(err)
	}
	if err := TurnOff(home); err != nil {
		t.Fatalf("a second TurnOff: %v", err)
	}
	if _, err := ReadSwitch(home); err == nil {
		t.Fatal("the switch reads on after TurnOff")
	}
}

func TestLog(t *testing.T) {
	home := t.TempDir()
	if got, err := ReadLog(home); err != nil || len(got) != 0 {
		t.Fatalf("an empty log reads %v, %v", got, err)
	}
	at := time.Date(2026, 12, 18, 10, 6, 0, 0, time.UTC)
	for _, ev := range []string{EventDelivered, EventRefused} {
		if err := AppendLog(home, Entry{At: at, Event: ev, WaitID: "w-1", SessionID: "sess-1"}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := ReadLog(home)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Event != EventDelivered || got[1].Event != EventRefused || got[0].Schema != LogSchema {
		t.Fatalf("log = %+v", got)
	}
}
