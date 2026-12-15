package activity

import (
	"testing"
	"time"
)

// ledgerResult is a whole read whose opening turn is at base and whose other
// human-labelled turns are at the offsets given from base.
func ledgerResult(base time.Time, offsets ...time.Duration) Result {
	res := Result{Whole: true, Turns: []Turn{{At: base, Human: true, Readable: true}}}
	for _, d := range offsets {
		res.Turns = append(res.Turns, Turn{At: base.Add(d), Human: true, Readable: true})
	}
	return res
}

func TestResolveLedgerClaims(t *testing.T) {
	base := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	wake := base.Add(time.Hour)
	now := base.Add(3 * time.Hour)
	cases := []struct {
		name   string
		res    Result
		ledger []time.Time
		want   Activity
	}{
		{
			name:   "the wake's turn 3s later is claimed",
			res:    ledgerResult(base, time.Hour+3*time.Second),
			ledger: []time.Time{wake},
			want:   Activity{State: StateNone},
		},
		{
			name:   "a turn at the entry's own second is claimed",
			res:    ledgerResult(base, time.Hour),
			ledger: []time.Time{wake},
			want:   Activity{State: StateNone},
		},
		{
			name:   "a turn at the window's end is claimed",
			res:    ledgerResult(base, time.Hour+ClaimWindow),
			ledger: []time.Time{wake},
			want:   Activity{State: StateNone},
		},
		{
			name:   "a person's turn 5 minutes after the wake reads as at",
			res:    ledgerResult(base, time.Hour+3*time.Second, time.Hour+5*time.Minute),
			ledger: []time.Time{wake},
			want:   Activity{State: StateAt, At: wake.Add(5 * time.Minute)},
		},
		{
			name:   "a second turn 20s after the claimed one is ambiguous",
			res:    ledgerResult(base, time.Hour+3*time.Second, time.Hour+23*time.Second),
			ledger: []time.Time{wake},
			want:   Activity{State: StateUnknown, Reason: ReasonAmbiguousClaim},
		},
		{
			name:   "a later person's turn outside the window outranks the ambiguity",
			res:    ledgerResult(base, time.Hour+3*time.Second, time.Hour+23*time.Second, time.Hour+10*time.Minute),
			ledger: []time.Time{wake},
			want:   Activity{State: StateAt, At: wake.Add(10 * time.Minute)},
		},
		{
			name:   "a person's turn before the delivery is unaffected",
			res:    ledgerResult(base, time.Hour-time.Minute, time.Hour+3*time.Second),
			ledger: []time.Time{wake},
			want:   Activity{State: StateAt, At: wake.Add(-time.Minute)},
		},
		{
			name:   "an entry whose window passed empty claims nothing later",
			res:    ledgerResult(base, time.Hour+3*time.Minute),
			ledger: []time.Time{wake},
			want:   Activity{State: StateAt, At: wake.Add(3 * time.Minute)},
		},
		{
			name:   "one turn per entry: two wakes claim two turns",
			res:    ledgerResult(base, time.Hour+2*time.Second, time.Hour+32*time.Second),
			ledger: []time.Time{wake, wake.Add(30 * time.Second)},
			want:   Activity{State: StateNone},
		},
		{
			name:   "the ledger's order doesn't matter",
			res:    ledgerResult(base, time.Hour+2*time.Second, time.Hour+32*time.Second),
			ledger: []time.Time{wake.Add(30 * time.Second), wake},
			want:   Activity{State: StateNone},
		},
		{
			name:   "an entry never claims the opening turn",
			res:    ledgerResult(base),
			ledger: []time.Time{base.Add(-time.Second)},
			want:   Activity{State: StateNone},
		},
		{
			name: "no ledger reads as before",
			res:  ledgerResult(base, time.Hour+3*time.Second),
			want: Activity{State: StateAt, At: wake.Add(3 * time.Second)},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Resolve(c.res, now, ProgramEntries(c.ledger...)...); got != c.want {
				t.Errorf("Resolve = %+v, want %+v", got, c.want)
			}
		})
	}
}

// A tail read with every turn claimed still can't say none.
func TestResolveLedgerBeyondRead(t *testing.T) {
	wake := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	res := Result{Turns: []Turn{{At: wake.Add(4 * time.Second), Human: true, Readable: true}}}
	got := Resolve(res, wake.Add(time.Hour), ProgramEntries(wake)...)
	if want := (Activity{State: StateUnknown, Reason: ReasonBeyondRead}); got != want {
		t.Errorf("Resolve = %+v, want %+v", got, want)
	}
}
