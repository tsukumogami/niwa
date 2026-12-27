package sessionlist

import (
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/activity"
	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// An identified agent's retask is told apart by its ledger entry, its record
// and its text together. Each other case differs in one of them.
func TestActivityApartFromRetasks(t *testing.T) {
	const session = "c3333333-3333-4333-8333-333333333333"
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	sentAt := now.Add(-time.Hour)
	turnAt := sentAt.Add(4 * time.Second)
	agent := attribution.Attribution{Kind: attribution.Agent, Session: session, Evidence: "its caller key"}

	type unit struct {
		res   activity.Result
		st    workspace.SessionState
		turns []workspace.RetaskTurn
	}
	fresh := func() unit {
		return unit{
			res: activity.Result{Whole: true,
				Turns: []activity.Turn{
					{At: now.Add(-100 * time.Hour), Human: true, Readable: true, Text: activity.TextDigest("do it")},
					{At: turnAt, Human: true, Readable: true, Text: activity.TextDigest("go on")},
				},
				Possible: []activity.Possible{{At: now.Add(-100 * time.Hour), Turn: 0}, {At: turnAt, Turn: 1}},
			},
			st: workspace.SessionState{Ledger: []workspace.LedgerEntry{
				{At: sentAt, Kind: workspace.LedgerKindRetask},
				{At: sentAt.Add(2 * time.Second), Kind: workspace.LedgerKindOutsideResume},
			}},
			turns: []workspace.RetaskTurn{{At: sentAt, By: agent, TextSHA256: activity.TextDigest("go on")}},
		}
	}

	// partly is fresh with a read that found no person's turn and doesn't
	// begin at the transcript's start, which is when a checkpoint applies.
	partly := func() unit {
		u := fresh()
		u.res.Whole = false
		u.res.Turns[0].Human = false
		u.res.Possible = u.res.Possible[1:]
		return u
	}

	for name, c := range map[string]struct {
		change func(*unit)
		ok     bool
	}{
		"an agent's retask": {func(*unit) {}, true},
		"a person's retask": {func(u *unit) {
			u.turns[0].By = attribution.Attribution{Kind: attribution.Person, Evidence: "a terminal"}
		}, false},
		"a caller not placed": {func(u *unit) {
			u.turns[0].By = attribution.Attribution{Kind: attribution.Unknown, Evidence: "no terminal"}
		}, false},
		"an agent with no key":           {func(u *unit) { u.turns[0].By.Session = "" }, false},
		"another text":                   {func(u *unit) { u.turns[0].TextSHA256 = activity.TextDigest("go on.") }, false},
		"no record":                      {func(u *unit) { u.turns = nil }, false},
		"a record of no entry":           {func(u *unit) { u.turns[0].At = sentAt.Add(-time.Nanosecond) }, false},
		"an entry of niwa resume":        {func(u *unit) { u.st.Ledger[0].Kind = workspace.LedgerKindResume }, false},
		"an entry of a watch":            {func(u *unit) { u.st.Ledger[0].Kind = workspace.LedgerKindWatchContinue }, false},
		"an entry of the observer":       {func(u *unit) { u.st.Ledger[0].Kind = workspace.LedgerKindObserve }, false},
		"an entry another writer signed": {func(u *unit) { u.st.Ledger[0].By = &workspace.LedgerActor{Watcher: "w"} }, false},
	} {
		t.Run(name, func(t *testing.T) {
			u := fresh()
			c.change(&u)
			person, unattributed, ok := ActivityApartFromRetasks(u.res, now, now.Add(-72*time.Hour), u.st, u.turns)
			if ok != c.ok {
				t.Fatalf("ok %v, want %v", ok, c.ok)
			}
			if ok && (person.State != activity.StateNone || !person.MaybeAt.IsZero() || unattributed.State != activity.StateNone) {
				t.Errorf("person %+v, unattributed %+v; want nothing apart from it", person, unattributed)
			}
		})
	}

	t.Run("a checkpoint that knows the turn", func(t *testing.T) {
		u := partly()
		u.st.Checkpoint = &workspace.Checkpoint{LastUnattributedAt: &turnAt, At: now}
		_, unattributed, ok := ActivityApartFromRetasks(u.res, now, now.Add(-72*time.Hour), u.st, u.turns)
		if !ok || unattributed.State != activity.StateNone {
			t.Errorf("unattributed %+v, ok %v; want none", unattributed, ok)
		}
		if u.st.Checkpoint.LastUnattributedAt == nil {
			t.Error("the caller's checkpoint changed")
		}
	})
	t.Run("a checkpoint that knows another turn", func(t *testing.T) {
		u := partly()
		other := now.Add(-time.Minute)
		u.st.Checkpoint = &workspace.Checkpoint{LastUnattributedAt: &other, At: now}
		if _, unattributed, _ := ActivityApartFromRetasks(u.res, now, now.Add(-72*time.Hour), u.st, u.turns); !unattributed.At.Equal(other) {
			t.Errorf("unattributed %+v, want the checkpoint's %s", unattributed, other)
		}
	})
	t.Run("a checkpoint that knows a person's turn", func(t *testing.T) {
		u := partly()
		typed := now.Add(-time.Minute)
		u.st.Checkpoint = &workspace.Checkpoint{LastPersonAt: &typed, At: now}
		if person, _, _ := ActivityApartFromRetasks(u.res, now, now.Add(-72*time.Hour), u.st, u.turns); !person.At.Equal(typed) {
			t.Errorf("person %+v, want the checkpoint's %s", person, typed)
		}
	})
}
