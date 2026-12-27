package activity

import (
	"testing"
	"time"
)

func TestPersonTyped(t *testing.T) {
	base := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	now := base.Add(3 * time.Hour)
	typed := time.Hour + 5*time.Minute
	cases := []struct {
		name   string
		res    Result
		ledger []time.Time
		want   bool
	}{
		{
			name: "the latest turn is a person's, unclaimed",
			res:  ledgerResult(base, time.Hour, typed),
			want: true,
		},
		{
			name:   "a retask 3s before the latest turn claims it",
			res:    ledgerResult(base, typed),
			ledger: []time.Time{base.Add(typed - 3*time.Second)},
			want:   false,
		},
		{
			name:   "a second human turn in the entry's window makes it ambiguous",
			res:    ledgerResult(base, typed, typed+20*time.Second),
			ledger: []time.Time{base.Add(typed - 3*time.Second)},
			want:   false,
		},
		{
			name:   "an entry whose window passed claims nothing later",
			res:    ledgerResult(base, time.Hour+3*time.Second, typed),
			ledger: []time.Time{base.Add(time.Hour)},
			want:   true,
		},
		{
			name: "the opening turn alone is the dispatch prompt",
			res:  ledgerResult(base),
			want: false,
		},
		{
			name: "no turn at all",
			res:  Result{Whole: true},
			want: false,
		},
		{
			name: "a read that didn't reach the start",
			res: Result{Turns: []Turn{
				{At: base, Human: true, Readable: true},
				{At: base.Add(typed), Human: true, Readable: true},
			}},
			want: false,
		},
		{
			name: "a self-wake after the person's turn is the latest",
			res: Result{Whole: true, Turns: append(ledgerResult(base, typed).Turns,
				Turn{At: base.Add(typed + time.Minute), Readable: true})},
			want: false,
		},
		{
			name: "an unreadable line after the person's turn is the latest",
			res: Result{Whole: true, Turns: append(ledgerResult(base, typed).Turns,
				Turn{})},
			want: false,
		},
		{
			name: "a latest turn dated past the slack",
			res:  ledgerResult(base, now.Sub(base)+2*FutureSlack),
			want: false,
		},
		{
			name: "an earlier line dated after the latest turn",
			res: Result{Whole: true, Turns: []Turn{
				{At: base, Human: true, Readable: true},
				{At: base.Add(2 * time.Hour), Readable: true},
				{At: base.Add(typed), Human: true, Readable: true},
			}},
			want: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := PersonTyped(tc.res, now, ProgramEntries(tc.ledger...)...); got != tc.want {
				t.Errorf("PersonTyped = %v, want %v", got, tc.want)
			}
		})
	}
}

// A dispatch prompt can't be told from a person's first message by its label,
// so Resolve counts it too when an entry with no label came before it, a command
// run locally included. That is the side Resolve errs on, since leaving the turn
// out would miss a person. PersonTyped errs on the other.
func TestDispatchPromptAfterALocalCommandCounts(t *testing.T) {
	at := ago(time.Hour)
	prompt := line(stamp(at), "human", "human", "the prompt niwa dispatch gave the session")
	res := scanWritten(t, localCommand(at.Add(-time.Second), "")+prompt, readNow)
	if a := Resolve(res, readNow); a.State != StateAt || !a.At.Equal(at) {
		t.Errorf("activity = %+v, want the prompt at %v", a, at)
	}
	if PersonTyped(res, readNow) {
		t.Error("the prompt read as typed by a person")
	}
}
