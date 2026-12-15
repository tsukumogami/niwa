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
