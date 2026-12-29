package observe

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/observe/sources"
)

// Only a turn after the stop ends a mark. Neither the word for the drop, nor
// the mark's age, nor a transcript that couldn't be read does.
func TestWakeStanding(t *testing.T) {
	unread := errors.New("unreadable")
	for name, c := range map[string]struct {
		after  sources.TurnAfter
		err    error
		mark   WakeStanding
		flight WakeStanding
	}{
		"no line since":            {sources.NoLineAfter, nil, WakeCounts, WakeCantTell},
		"a turn since":             {sources.TurnRanAfter, nil, WakeOver, WakeOver},
		"unsettled":                {sources.TurnAfterUnknown, nil, WakeCantTell, WakeCantTell},
		"a turn cut off since":     {sources.TurnCutAfter, nil, WakeCantTell, WakeCantTell},
		"one interrupted since":    {sources.TurnInterruptedAfter, nil, WakeCantTell, WakeCantTell},
		"an unreadable transcript": {sources.TurnRanAfter, unread, WakeCantTell, WakeCantTell},
	} {
		t.Run(name, func(t *testing.T) {
			for _, d := range []DroppedWake{
				{Why: "too-old"},
				{Why: "a-word-nobody-wrote-yet"},
				{Why: "", StoppedAt: time.Unix(0, 0), DroppedAt: time.Unix(1, 0)},
			} {
				if got := d.Standing(c.after, c.err); got != c.mark {
					t.Errorf("a dropped wake %+v: %v, want %v", d, got, c.mark)
				}
			}
			if got := (PendingWake{}).Standing(c.after, c.err); got != c.mark {
				t.Errorf("an owed wake: %v, want %v", got, c.mark)
			}
			if got := InFlightStanding(c.after, c.err); got != c.flight {
				t.Errorf("an act in flight: %v, want %v", got, c.flight)
			}
		})
	}
}

// The mark is stored under the names its readers and writers agreed on, with
// its times in UTC, and a state without one holds no member for it.
func TestDroppedWakeIsStored(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Dir(UnstickDir(home)), 0o700); err != nil {
		t.Fatal(err)
	}
	const id = "session-1"
	at := time.Date(2026, 3, 4, 12, 0, 0, 0, time.FixedZone("", 3600))
	write := func(st UnstickState) string {
		t.Helper()
		if err := WriteUnstickState(home, id, st); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(UnstickDir(home), id+".json"))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	if got := write(UnstickState{Updated: at}); strings.Contains(got, "dropped_wake") {
		t.Errorf("a state with no dropped wake says %s", got)
	}
	mark := DroppedWake{StoppedAt: at, TurnID: "turn-1", DroppedAt: at.Add(24 * time.Hour), Why: "too-old"}
	const want = `"dropped_wake":{"stopped_at":"2026-03-04T11:00:00Z","turn_id":"turn-1","dropped_at":"2026-03-05T11:00:00Z","why":"too-old"}`
	if got := write(UnstickState{DroppedWake: &mark, Updated: at}); !strings.Contains(got, want) {
		t.Errorf("stored %s, want it to hold %s", got, want)
	}
	st, err := ReadUnstickState(home, id)
	if err != nil {
		t.Fatal(err)
	}
	if d := st.DroppedWake; d == nil || !d.StoppedAt.Equal(at) || d.TurnID != "turn-1" || d.Why != "too-old" {
		t.Errorf("read back %+v", d)
	}
}
