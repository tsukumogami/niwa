package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/activity"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// What can happen in a session, one letter each. In a failure's name a dot
// before a letter says the step came long after the one before it.
const (
	seqWake       = 'W' // niwa's prompt arrives, with its entry and the resume hook's
	seqWakeNoHook = 'w' // niwa's prompt arrives, with its entry alone
	seqLost       = 'N' // both entries, and the prompt never arrives
	seqLostNoHook = 'n' // niwa's entry alone, and the prompt never arrives
	seqResume     = 'R' // a person resumes the session by hand
	seqType       = 'T' // a person types
	seqAnswer     = 'A' // a person answers a permission prompt
	seqEscape     = 'E' // a person cuts the turn off

	seqSteps = "WwNnRTAE"

	seqNear = 35 * time.Second // three of these are inside niwa's two minutes
	seqFar  = 45 * time.Minute
)

// seqRun is one sequence: what niwa's files hold after it, and what the
// generator knows and niwa may not.
type seqRun struct {
	name       string
	at         time.Time // the last step
	transcript string
	ledger     []workspace.LedgerEntry
	open       bool      // a turn is under way
	person     time.Time // the last turn or answer that is certainly a person's
	doubtful   time.Time // the last turn in niwa's two minutes, whoever typed it
}

// prompt adds a turn that starts at at, niwa's or a person's: Claude Code
// labels both the same.
func (r *seqRun) prompt(at time.Time) {
	r.transcript += labelledTurn(at, "human")
	r.open = true
}

func (r *seqRun) entry(kind string, at time.Time) {
	r.ledger = append(slices.Clip(r.ledger), workspace.LedgerEntry{At: at.UTC(), Kind: kind})
}

// claimable reports whether an entry's two minutes hold at.
func (r *seqRun) claimable(at time.Time) bool {
	return slices.ContainsFunc(r.ledger, func(e workspace.LedgerEntry) bool {
		return !at.Before(e.At) && at.Sub(e.At) <= activity.ClaimWindow
	})
}

// then is r with one more step, gap after the last.
func (r seqRun) then(step rune, gap time.Duration) seqRun {
	if gap == seqFar {
		r.name += "."
	}
	r.name += string(step)
	r.at = r.at.Add(gap)
	switch step {
	case seqWake, seqWakeNoHook, seqLost, seqLostNoHook:
		r.entry(workspace.LedgerKindObserve, r.at)
		if step == seqWake || step == seqLost {
			r.entry(workspace.LedgerKindOutsideResume, r.at.Add(2*time.Second))
		}
		r.at = r.at.Add(3 * time.Second)
		r.open = false
		if step == seqWake || step == seqWakeNoHook {
			r.prompt(r.at)
			r.doubtful = r.at
		}
	case seqResume:
		r.entry(workspace.LedgerKindOutsideResume, r.at)
		r.open = false
	case seqType:
		r.prompt(r.at)
		if r.claimable(r.at) {
			r.doubtful = r.at
		} else {
			r.person = r.at
		}
	case seqAnswer:
		r.transcript += personAnswerLine(r.at)
		r.person = r.at
	case seqEscape:
		r.transcript += userLine(r.at, `[{"type":"text","text":"[Request interrupted by user]"}]`)
		r.open = false
	}
	return r
}

// eachSequence calls visit with r and every sequence that adds up to n steps.
// An answer and an Escape need a turn under way, and when an Escape comes
// changes nothing niwa reads.
func eachSequence(r seqRun, n int, visit func(seqRun)) {
	visit(r)
	if n == 0 {
		return
	}
	for _, step := range seqSteps {
		if (step == seqAnswer || step == seqEscape) && !r.open {
			continue
		}
		eachSequence(r.then(step, seqNear), n-1, visit)
		if step != seqEscape {
			eachSequence(r.then(step, seqFar), n-1, visit)
		}
	}
}

// Of every sequence of up to three steps after the session's first turn, and
// after a turn in doubt that follows it, the time that passed since a turn in
// doubt changes the answer only where a turn or an answer that is certainly a
// person's came after it, and after every turn niwa's entries claim, and is 30
// minutes old. Everywhere else a doubt keeps the session left alone, as it does while
// a wake is owed, when no time ends it.
func TestADoubtEndsOnlyAfterAPersonsTurn(t *testing.T) {
	f := newModeFixture(t, "auto")
	setConfigDir(t, false)
	start := time.Now().UTC().Truncate(time.Second).Add(-60 * time.Hour)
	// The hook's entry makes the state file one that can hold such entries.
	if err := workspace.AppendOutsideResume(t.Context(), f.root, modeTestSession, "test", start, nil); err != nil {
		t.Fatal(err)
	}
	state, err := workspace.ReadSessionState(f.root, modeTestSession)
	if err != nil {
		t.Fatal(err)
	}
	m := observe.Marker{SessionID: modeTestSession, WorkspaceRoot: f.root, Instance: filepath.Join(f.root, "inst-mode")}
	first := seqRun{at: start}
	first.prompt(start)

	sequences, ended := 0, 0
	visit := func(r seqRun) {
		sequences++
		f.writeTranscript(t, r.transcript)
		state.Ledger = r.ledger
		data, err := json.Marshal(state)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f.statePath(), data, 0o600); err != nil {
			t.Fatal(err)
		}
		c, ok := observedCandidate(m)
		if !ok {
			t.Fatal("niwa's records don't name the session")
		}
		for _, since := range []time.Duration{observe.PersonWindow - 5*time.Second, observe.PersonWindow + 5*time.Second, 24*time.Hour + time.Minute} {
			now := r.at.Add(since)
			got, why := decideDialog(observedFacts(c, m, now, false), now)
			kept, keptWhy := decideDialog(observedFacts(c, m, now, true), now)
			if why == observe.WhyModeUnreadable {
				t.Fatalf("%q: the session's state can't be read", r.name)
			}
			if got != observe.DecisionAct || kept == observe.DecisionAct {
				continue
			}
			ended++
			if r.person.IsZero() || now.Sub(r.person) < observe.PersonWindow || r.person.Before(r.doubtful) {
				t.Errorf("%q, %v after the last step: %s, %s, want %s, %s", r.name, since, got, why, kept, keptWhy)
			}
		}
	}
	eachSequence(first, 3, visit)
	eachSequence(first.then(seqWake, seqNear).then(seqType, seqNear), 3, visit)
	if ended == 0 {
		t.Errorf("no doubt ended in %d sequences", sequences)
	}
	t.Logf("%d sequences, a doubt ended %d times", sequences, ended)
}
