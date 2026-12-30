package activity

import (
	"testing"
	"time"
)

// The time of the turn in doubt: the latest one no entry claimed, or a claimed
// one after it that is in doubt with it.
func TestLatestDoubt(t *testing.T) {
	sent := ago(time.Hour)
	at := func(after time.Duration) time.Time { return sent.Add(after) }
	entries := func(after ...time.Duration) []Entry {
		times := make([]time.Time, len(after))
		for i, d := range after {
			times[i] = at(d)
		}
		return ProgramEntries(times...)
	}
	const later = 10 * time.Minute
	pair := typedAt(at(5*time.Second)) + typedAt(at(20*time.Second))
	for name, tc := range map[string]struct {
		content string
		ledger  []Entry
		want    time.Time
	}{
		"two turns in one window": {
			typedAt(at(5*time.Second)) + typedAt(at(90*time.Second)),
			entries(0), at(90 * time.Second),
		},
		"written out of order": {
			typedAt(at(90*time.Second)) + typedAt(at(5*time.Second)),
			entries(0), at(90 * time.Second),
		},
		"a claimed turn later in the same window": {
			pair + typedAt(at(55*time.Second)),
			entries(0, 50*time.Second), at(55 * time.Second),
		},
		"a doubt that runs on through a second window": {
			pair + typedAt(at(100*time.Second)) + typedAt(at(200*time.Second)),
			entries(0, 90*time.Second, 95*time.Second), at(200 * time.Second),
		},
		"a claimed turn that is in no doubt": {
			pair + typedAt(at(later+5*time.Second)),
			entries(0, later), at(20 * time.Second),
		},
		"a claimed turn close by that is in no doubt": {
			pair + typedAt(at(135*time.Second)),
			entries(0, 130*time.Second), at(20 * time.Second),
		},
		"a later doubt whose turns are all claimed": {
			pair + typedAt(at(later+5*time.Second)) + typedAt(at(later+30*time.Second)),
			entries(0, later, later+20*time.Second), at(20 * time.Second),
		},
		"an answer older than the doubt": {
			typedAt(at(5*time.Second)) + answeredAt(at(30*time.Second)) + typedAt(at(90*time.Second)),
			entries(0), at(90 * time.Second),
		},
	} {
		t.Run(name, func(t *testing.T) {
			res := scanWritten(t, typedAt(ago(5*time.Hour))+tc.content, readNow)
			a := Resolve(res, readNow, tc.ledger...)
			if a.State != StateUnknown || a.Reason != ReasonAmbiguousClaim {
				t.Fatalf("activity = %+v, want an ambiguous claim", a)
			}
			if got := LatestDoubt(res, a, readNow, tc.ledger...); !got.Equal(tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
			if got := LatestDoubt(res, a, readNow.Add(24*time.Hour), tc.ledger...); !got.Equal(tc.want) {
				t.Errorf("a day later: got %v, want %v", got, tc.want)
			}
		})
	}
}

// Without a readable state file there is no ledger, and the caller answers
// ambiguous-claim itself. The latest turn is the one in doubt; the opening
// turn, and one dated ahead of the read, never are.
func TestLatestDoubtWithoutALedger(t *testing.T) {
	unread := Activity{State: StateUnknown, Reason: ReasonAmbiguousClaim}
	opened, turn := typedAt(ago(5*time.Hour)), ago(20*time.Minute)
	for name, tc := range map[string]struct {
		content string
		want    time.Time
	}{
		"the latest of two turns": {opened + typedAt(ago(time.Hour)) + typedAt(turn), turn},
		"with one dated ahead":    {opened + typedAt(turn) + typedAt(readNow.Add(time.Hour)), turn},
		"only the opening turn":   {opened, time.Time{}},
	} {
		res := scanWritten(t, tc.content, readNow)
		if got := LatestDoubt(res, unread, readNow); !got.Equal(tc.want) {
			t.Errorf("%s: got %v, want %v", name, got, tc.want)
		}
	}
}

// Any activity but an ambiguous claim has no turn in doubt, whatever sits
// earlier in the transcript.
func TestLatestDoubtOnlyForAnAmbiguousClaim(t *testing.T) {
	sent := ago(time.Hour)
	pair := typedAt(ago(5*time.Hour)) + typedAt(sent.Add(5*time.Second)) + typedAt(sent.Add(time.Minute))
	ledger := ProgramEntries(sent)
	for name, content := range map[string]string{
		"a turn after the window":    pair + typedAt(ago(30*time.Minute)),
		"an answer after the window": pair + answeredAt(ago(30*time.Minute)),
	} {
		res := scanWritten(t, content, readNow)
		a := Resolve(res, readNow, ledger...)
		if a.State != StateAt {
			t.Fatalf("%s: activity = %+v, want a known time", name, a)
		}
		if got := LatestDoubt(res, a, readNow, ledger...); !got.IsZero() {
			t.Errorf("%s: got %v, want none", name, got)
		}
	}
	res := scanWritten(t, pair, readNow)
	for _, a := range []Activity{{State: StateNone}, {State: StateUnknown, Reason: ReasonBeyondRead}} {
		if got := LatestDoubt(res, a, readNow, ledger...); !got.IsZero() {
			t.Errorf("%+v: got %v, want none", a, got)
		}
	}
}

// The unattributed turn in doubt counts at the last turn from it on that is in
// doubt too or that niwa's entry claims, and one that is in no doubt has no such
// time.
func TestLatestUnattributedDoubt(t *testing.T) {
	sent := ago(time.Hour)
	turns := typedAt(ago(5*time.Hour)) + typedAt(sent.Add(5*time.Second)) + typedAt(sent.Add(90*time.Second))
	resumed := Entry{At: sent.Add(time.Second), OutsideResume: true}
	for name, tc := range map[string]struct {
		content string
		later   []Entry
		want    time.Time
	}{
		"two turns in the wake's window":        {turns, nil, sent.Add(90 * time.Second)},
		"a later turn that nothing claims":      {turns + typedAt(ago(10*time.Minute)), nil, sent.Add(90 * time.Second)},
		"a later turn that niwa's entry claims": {turns + typedAt(ago(10*time.Minute)), ProgramEntries(ago(11 * time.Minute)), ago(10 * time.Minute)},
		"one turn alone":                        {typedAt(ago(5*time.Hour)) + typedAt(sent.Add(5*time.Second)), nil, time.Time{}},
	} {
		t.Run(name, func(t *testing.T) {
			res := scanWritten(t, tc.content, readNow)
			ledger := append(append(ProgramEntries(sent), resumed), tc.later...)
			if got := LatestUnattributedDoubt(res, Unattributed(res, readNow, ledger...), readNow, ledger...); !got.Equal(tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}
