package activity

import (
	"testing"
	"time"
)

// The tests in this file cover outside-resume ledger entries: the pairing
// rule, the unattributed fact and its checkpoint.

var resumeBase = time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)

// at is resumeBase plus d.
func at(d time.Duration) time.Time { return resumeBase.Add(d) }

// humanTurn is a readable human-labelled turn at t.
func humanTurn(t time.Time) Turn { return Turn{At: t, Human: true, Readable: true} }

// outside is an outside-resume entry at t.
func outside(t time.Time) Entry { return Entry{At: t, OutsideResume: true} }

// program is a program's entry at t.
func program(t time.Time) Entry { return Entry{At: t} }

// openedTranscript is a whole read whose opening turn (the dispatch prompt)
// is at resumeBase, followed by turns.
func openedTranscript(turns ...Turn) Result {
	return Result{Turns: append([]Turn{humanTurn(resumeBase)}, turns...), Whole: true}
}

// A resumed turn an agent starts, with nothing of niwa's before it, reads
// unattributed and not as a person's.
func TestOutsideResumeAloneClaimsUnattributed(t *testing.T) {
	turn := at(time.Hour + 4*time.Second)
	res := openedTranscript(humanTurn(turn))
	ledger := []Entry{outside(at(time.Hour))}
	now := at(2 * time.Hour)

	if got := Resolve(res, now, ledger...); got != (Activity{State: StateNone}) {
		t.Errorf("Resolve = %+v, want none: the resumed turn isn't a person's", got)
	}
	if got := Unattributed(res, now, ledger...); got.State != StateAt || !got.At.Equal(turn) {
		t.Errorf("Unattributed = %+v, want at %s", got, turn)
	}
	if PersonTyped(res, now, ledger...) {
		t.Error("PersonTyped is true on a turn an outside-resume entry claimed")
	}
	// Without the entry the same turn reads as a person's, as before.
	if got := Resolve(res, now); got.State != StateAt || !got.At.Equal(turn) {
		t.Errorf("Resolve with no ledger = %+v, want the turn as a person's", got)
	}
}

// niwa's own relaunches (retask, watch continuation, observer wake, resume)
// all relaunch through a resume, so the hook's entry follows niwa's within
// seconds. The pair claims one turn, unattributed, and never reads
// ambiguous-claim.
func TestNiwaRelaunchWithHookClaimsOneTurn(t *testing.T) {
	for _, kind := range []string{"retask", "watch-continue", "observe", "resume"} {
		t.Run(kind, func(t *testing.T) {
			turn := at(time.Hour + 4*time.Second)
			res := openedTranscript(humanTurn(turn))
			ledger := []Entry{program(at(time.Hour)), outside(at(time.Hour + 2*time.Second))}
			now := at(2 * time.Hour)

			got := Resolve(res, now, ledger...)
			if got != (Activity{State: StateNone}) {
				t.Errorf("Resolve = %+v, want none (no ambiguous-claim)", got)
			}
			if u := Unattributed(res, now, ledger...); u.State != StateAt || !u.At.Equal(turn) {
				t.Errorf("Unattributed = %+v, want the relaunch's turn", u)
			}
			// A person typing later, outside the window, still reads as a
			// person's: the pair claimed one turn, not two.
			typed := at(time.Hour + 10*time.Minute)
			res = openedTranscript(humanTurn(turn), humanTurn(typed))
			if got := Resolve(res, now, ledger...); got.State != StateAt || !got.At.Equal(typed) {
				t.Errorf("Resolve with a later typed turn = %+v, want the typed turn", got)
			}
			if !PersonTyped(res, now, ledger...) {
				t.Error("PersonTyped is false on the later typed turn")
			}
		})
	}
}

// A niwa entry whose turn never landed, followed within its window by a
// person's resume: the turn reads unattributed, which holds, rather than
// niwa's.
func TestPairedEntryWhoseTurnNeverLanded(t *testing.T) {
	turn := at(time.Hour + 90*time.Second)
	res := openedTranscript(humanTurn(turn))
	ledger := []Entry{program(at(time.Hour)), outside(at(time.Hour + 80*time.Second))}
	now := at(2 * time.Hour)
	if got := Resolve(res, now, ledger...); got != (Activity{State: StateNone}) {
		t.Errorf("Resolve = %+v, want none", got)
	}
	if u := Unattributed(res, now, ledger...); u.State != StateAt || !u.At.Equal(turn) {
		t.Errorf("Unattributed = %+v, want the turn", u)
	}
}

// notAPersons fails t when the latest turn, last, reads as a person's: the
// person fact must not be at last, and PersonTyped must be false when last
// is the only turn after the dispatch prompt that nothing else covers.
func notAPersons(t *testing.T, res Result, now time.Time, last time.Time, ledger []Entry) {
	t.Helper()
	if got := Resolve(res, now, ledger...); got.State == StateAt {
		t.Errorf("Resolve = %+v, want no person's turn", got)
	}
	if PersonTyped(res, now, ledger...) {
		t.Error("PersonTyped is true")
	}
	if u := Unattributed(res, now, ledger...); u.State == StateAt && !u.At.Equal(last) {
		t.Errorf("Unattributed = %+v, want the latest turn %s or unknown", u, last)
	}
}

// Hook entries 100s apart, each inside the window of the one before it, never
// pair with each other: pairs don't chain, so each claims its own turn and
// the third resume's turn, outside the first entry's window, reads
// unattributed, not as a person's.
func TestOutsideResumeChainNeverPairs(t *testing.T) {
	var turns []Turn
	var ledger []Entry
	var last time.Time
	for i := 0; i < 3; i++ {
		e := at(time.Hour + time.Duration(i)*100*time.Second)
		last = e.Add(3 * time.Second)
		ledger = append(ledger, outside(e))
		turns = append(turns, humanTurn(last))
	}
	res := openedTranscript(turns...)
	now := at(2 * time.Hour)
	notAPersons(t, res, now, last, ledger)
	// The third turn alone, with all three entries: still never a person's.
	only := openedTranscript(humanTurn(last))
	if got := Resolve(only, now, ledger...); got != (Activity{State: StateNone}) {
		t.Errorf("Resolve on the third turn alone = %+v, want none", got)
	}
	if u := Unattributed(only, now, ledger...); u.State != StateAt || !u.At.Equal(last) {
		t.Errorf("Unattributed on the third turn alone = %+v, want at %s", u, last)
	}
}

// An agent that runs the hook over and over, then a real resume whose own
// hook entry follows: the resumed turn reads unattributed, never as a
// person's, and a turn a person types well after reads as theirs.
func TestOutsideResumeDeliberateRepeat(t *testing.T) {
	var ledger []Entry
	for i := 0; i < 10; i++ {
		ledger = append(ledger, outside(at(time.Hour+time.Duration(i)*6*time.Second)))
	}
	ledger = append(ledger, outside(at(time.Hour+60*time.Second)))
	resumed := at(time.Hour + 62*time.Second)
	res := openedTranscript(humanTurn(resumed))
	now := at(2 * time.Hour)
	if got := Resolve(res, now, ledger...); got != (Activity{State: StateNone}) {
		t.Errorf("Resolve = %+v, want none", got)
	}
	if u := Unattributed(res, now, ledger...); u.State != StateAt || !u.At.Equal(resumed) {
		t.Errorf("Unattributed = %+v, want at %s", u, resumed)
	}
	typed := at(time.Hour + 30*time.Minute)
	res = openedTranscript(humanTurn(resumed), humanTurn(typed))
	if got := Resolve(res, now, ledger...); got.State != StateAt || !got.At.Equal(typed) {
		t.Errorf("Resolve after a person types = %+v, want at %s", got, typed)
	}
}

// Two niwa relaunches close together, each with its hook's entry: each hook
// entry pairs with its own relaunch, in order or interleaved, so both turns
// are unattributed, neither is a person's, and the two pairs claim two turns,
// not more.
func TestTwoNiwaRelaunchesCloseTogether(t *testing.T) {
	first := at(time.Hour + 4*time.Second)
	second := at(time.Hour + 34*time.Second)
	typed := at(time.Hour + 20*time.Minute)
	for name, ledger := range map[string][]Entry{
		"in order":    {program(at(time.Hour)), outside(at(time.Hour + 2*time.Second)), program(at(time.Hour + 30*time.Second)), outside(at(time.Hour + 32*time.Second))},
		"interleaved": {program(at(time.Hour)), program(at(time.Hour + time.Second)), outside(at(time.Hour + 2*time.Second)), outside(at(time.Hour + 3*time.Second))},
	} {
		t.Run(name, func(t *testing.T) {
			second := second
			if name == "interleaved" {
				second = at(time.Hour + 5*time.Second)
			}
			now := at(2 * time.Hour)
			turns := []candidate{{at: first, index: 1}, {at: second, index: 2}}
			claimed, _, unattributed := claim(turns, ledger)
			for i := range turns {
				if !claimed[i] || !unattributed[i] {
					t.Errorf("turn %d claimed %v unattributed %v, want both", i, claimed[i], unattributed[i])
				}
			}
			notAPersons(t, openedTranscript(humanTurn(first), humanTurn(second)), now, second, ledger)
			res := openedTranscript(humanTurn(first), humanTurn(second), humanTurn(typed))
			if got := Resolve(res, now, ledger...); got.State != StateAt || !got.At.Equal(typed) {
				t.Errorf("Resolve after a person types = %+v, want at %s", got, typed)
			}
		})
	}
}

// Spent never marks the entry a turn's reading rests on: the genuine resume's
// entry, followed by a flood of hook entries, stays, while expired flood
// entries that claim nothing are spent. Entries still inside their window and
// niwa's own entries are never spent, nor is a flood entry that has taken
// over a claim no other entry would make.
func TestSpentKeepsTheEntriesTurnsRestOn(t *testing.T) {
	resume := at(time.Hour)
	turn := resume.Add(3 * time.Second)
	ledger := []Entry{program(at(30 * time.Minute)), outside(resume)}
	for i := 1; i <= 40; i++ {
		ledger = append(ledger, outside(resume.Add(time.Duration(i)*6*time.Second)))
	}
	now := resume.Add(40*6*time.Second + time.Second)
	res := openedTranscript(humanTurn(turn))
	spent := Spent(res, now, ledger)
	for i, e := range ledger {
		young := !e.At.Before(now.Add(-ClaimWindow))
		switch {
		case i < 2 && spent[i]:
			t.Errorf("entry %d at %s is spent, want kept", i, e.At)
		case i >= 2 && young && spent[i]:
			t.Errorf("entry %d at %s is spent inside its window", i, e.At)
		case i >= 2 && !young && !spent[i]:
			t.Errorf("entry %d at %s is kept, want spent: it claims nothing", i, e.At)
		}
	}
	var kept []Entry
	for i, e := range ledger {
		if !spent[i] {
			kept = append(kept, e)
		}
	}
	if u := Unattributed(res, now, kept...); u.State != StateAt || !u.At.Equal(turn) {
		t.Errorf("Unattributed over the kept entries = %+v, want at %s", u, turn)
	}
	if got := Resolve(res, now, kept...); got != (Activity{State: StateNone}) {
		t.Errorf("Resolve over the kept entries = %+v, want none", got)
	}
}

// An EvictedThrough entry stands for hook entries the ledger dropped without
// proof: every turn no other entry claims, up to its time plus ClaimWindow,
// reads unattributed, never as a person's, while a turn past that, or one a
// niwa entry claims, reads as before. It is never itself spent.
func TestEvictedThroughReadsUnattributed(t *testing.T) {
	evicted := at(time.Hour)
	early := at(10 * time.Minute)
	edge := evicted.Add(ClaimWindow)
	typed := evicted.Add(ClaimWindow + time.Second)
	res := openedTranscript(humanTurn(early), humanTurn(edge), humanTurn(typed))
	ledger := []Entry{{At: evicted, EvictedThrough: true}}
	now := at(3 * time.Hour)

	if got := Resolve(res, now, ledger...); got.State != StateAt || !got.At.Equal(typed) {
		t.Errorf("Resolve = %+v, want the turn past the window as a person's", got)
	}
	if u := Unattributed(res, now, ledger...); u.State != StateAt || !u.At.Equal(edge) {
		t.Errorf("Unattributed = %+v, want the turn at the window's end", u)
	}
	inside := openedTranscript(humanTurn(early), humanTurn(edge))
	if got := Resolve(inside, now, ledger...); got != (Activity{State: StateNone}) {
		t.Errorf("Resolve with no turn past the window = %+v, want none", got)
	}
	if PersonTyped(inside, now, ledger...) {
		t.Error("PersonTyped is true on a turn up to the evicted time")
	}
	// A niwa entry's turn stays niwa's, not unattributed.
	withNiwa := append([]Entry{program(edge.Add(-time.Second))}, ledger...)
	if u := Unattributed(openedTranscript(humanTurn(edge)), now, withNiwa...); u != (Activity{State: StateNone}) {
		t.Errorf("Unattributed with niwa's turn = %+v, want none", u)
	}
	if s := Spent(inside, now, ledger); s[0] {
		t.Error("Spent marked the EvictedThrough entry")
	}
}

// An outside-resume entry past the earlier entry's window pairs with
// nothing: each claims its own turn, and only the resume's is unattributed.
func TestOutsideResumePastTheWindowClaimsItsOwn(t *testing.T) {
	first := at(time.Hour + 3*time.Second)
	second := at(time.Hour + 10*time.Minute + 3*time.Second)
	res := openedTranscript(humanTurn(first), humanTurn(second))
	ledger := []Entry{program(at(time.Hour)), outside(at(time.Hour + 10*time.Minute))}
	now := at(2 * time.Hour)
	if got := Resolve(res, now, ledger...); got != (Activity{State: StateNone}) {
		t.Errorf("Resolve = %+v, want none", got)
	}
	if u := Unattributed(res, now, ledger...); u.State != StateAt || !u.At.Equal(second) {
		t.Errorf("Unattributed = %+v, want the second turn", u)
	}
	// The first turn alone is niwa's and holds nothing.
	if u := Unattributed(openedTranscript(humanTurn(first)), now, ledger...); u != (Activity{State: StateNone}) {
		t.Errorf("Unattributed with only niwa's turn = %+v, want none", u)
	}
}

// Two turns in the window of an unattributed claim: the person fact reads
// ambiguous-claim as before, and so does the unattributed fact.
func TestUnattributedAmbiguousWindow(t *testing.T) {
	res := openedTranscript(humanTurn(at(time.Hour+3*time.Second)), humanTurn(at(time.Hour+30*time.Second)))
	ledger := []Entry{outside(at(time.Hour))}
	now := at(2 * time.Hour)
	want := Activity{State: StateUnknown, Reason: ReasonAmbiguousClaim}
	if got := Resolve(res, now, ledger...); got != want {
		t.Errorf("Resolve = %+v, want %+v", got, want)
	}
	if got := Unattributed(res, now, ledger...); got != want {
		t.Errorf("Unattributed = %+v, want %+v", got, want)
	}
}

// A tail read with no unattributed turn in it can't say none; the
// checkpoint settles it when the tail reaches back to it.
func TestUnattributedBeyondReadAndCheckpoint(t *testing.T) {
	res := Result{Turns: []Turn{humanTurn(at(time.Hour))}, Size: 1000, Start: 400}
	now := at(2 * time.Hour)
	got := Unattributed(res, now)
	if got != (Activity{State: StateUnknown, Reason: ReasonBeyondRead}) {
		t.Fatalf("Unattributed = %+v, want unknown beyond-read", got)
	}
	saved := at(30 * time.Minute)
	if a := ApplyUnattributedCheckpoint(got, res, &Checkpoint{LastUnattributedAt: &saved, ScannedSize: 500}); a.State != StateAt || !a.At.Equal(saved) {
		t.Errorf("with a checkpoint in the tail = %+v, want at %s", a, saved)
	}
	if a := ApplyUnattributedCheckpoint(got, res, &Checkpoint{ScannedSize: 500}); a != (Activity{State: StateNone}) {
		t.Errorf("with a checkpoint holding none = %+v, want none", a)
	}
	if a := ApplyUnattributedCheckpoint(got, res, &Checkpoint{LastUnattributedAt: &saved, ScannedSize: 300}); a != got {
		t.Errorf("with a checkpoint before the tail = %+v, want it unchanged", a)
	}
	// A time found in the tail isn't replaced.
	found := Activity{State: StateAt, At: now}
	if a := ApplyUnattributedCheckpoint(found, res, &Checkpoint{LastUnattributedAt: &saved, ScannedSize: 500}); a != found {
		t.Errorf("a found time = %+v, want it unchanged", a)
	}
}
