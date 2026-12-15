package cli

import (
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/activity"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// resumedTranscript writes the dispatch prompt two hours back and a
// human-labelled turn at the returned time, an hour back, with the resumed
// hook's outside-resume entry a few seconds before that turn.
func (f *modeFixture) resumedTranscript(t *testing.T) time.Time {
	t.Helper()
	turn := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	f.writeTranscript(t,
		transcriptTurn(turn.Add(-time.Hour).Format(time.RFC3339Nano), "human", "the dispatch prompt "+inSessionMarker)+
			transcriptTurn(turn.Format(time.RFC3339Nano), "human", "carry on "+inSessionMarker))
	if err := workspace.AppendOutsideResume(t.Context(), f.root, modeTestSession, "test", turn.Add(-3*time.Second), nil); err != nil {
		t.Fatal(err)
	}
	return turn
}

// A turn a resume carried, with nothing else claiming it, reads unattributed
// rather than as a person's: the person's activity stays none,
// last_unattributed_at reports the turn, and a mode change the session's
// agent then makes is the agent's.
func TestResumedTurnReadsUnattributed(t *testing.T) {
	f := newModeFixture(t, "auto")
	turn := f.resumedTranscript(t)
	doc, raw := f.facts(t, modeTestSession)
	want := clidoc.Activity{State: clidoc.ActivityNone, LastUnattributedAt: turn.Format(time.RFC3339)}
	if doc.Activity != want {
		t.Errorf("activity = %+v, want %+v", doc.Activity, want)
	}
	if string(raw["activity"]) == "" {
		t.Fatal("the document has no activity object")
	}
	f.inSession(t)
	f.assertAgentTurn(t)
}

// A session with no outside-resume entry and room left in its ledger has no
// unattributed turn, whatever its transcript holds.
func TestNoOutsideResumeNoUnattributed(t *testing.T) {
	f := newModeFixture(t, "auto")
	typed := f.typedTranscript(t)
	doc, _ := f.facts(t, modeTestSession)
	want := clidoc.Activity{State: clidoc.ActivityAt, At: typed.Format(time.RFC3339)}
	if doc.Activity != want {
		t.Errorf("activity = %+v, want %+v", doc.Activity, want)
	}
}

// The activity checkpoint a writing command saves keeps the unattributed
// turn's time, so the sessions document still reports it once the turn has
// left the transcript's tail, until the transcript grows past the
// checkpoint by more than the read.
func TestUnattributedSurvivesInTheCheckpoint(t *testing.T) {
	f := newModeFixture(t, "auto")
	turn := f.resumedTranscript(t)
	if _, err := f.set(t, "interactive", "--session", modeTestSession); err != nil {
		t.Fatal(err)
	}
	st, err := workspace.ReadSessionState(f.root, modeTestSession)
	if err != nil {
		t.Fatal(err)
	}
	if cp := st.Checkpoint; cp == nil || cp.LastUnattributedAt == nil || !cp.LastUnattributedAt.Equal(turn) || cp.LastPersonAt != nil {
		t.Fatalf("checkpoint %+v, want the unattributed turn's time and no person's", st.Checkpoint)
	}

	f.appendTranscript(t, transcriptFiller(int(activity.MaxRead)-64<<10))
	want := clidoc.Activity{State: clidoc.ActivityNone, LastUnattributedAt: turn.Format(time.RFC3339)}
	if doc, _ := f.facts(t, modeTestSession); doc.Activity != want {
		t.Errorf("activity = %+v, want %+v from the checkpoint", doc.Activity, want)
	}

	// A second refresh, whose scan no longer reaches the turn, keeps it.
	if _, err := f.set(t, "auto", "--session", modeTestSession); err != nil {
		t.Fatal(err)
	}
	if st, _ = workspace.ReadSessionState(f.root, modeTestSession); st.Checkpoint == nil || st.Checkpoint.LastUnattributedAt == nil || !st.Checkpoint.LastUnattributedAt.Equal(turn) {
		t.Fatalf("refreshed checkpoint %+v, want the unattributed turn's time kept", st.Checkpoint)
	}

	f.appendTranscript(t, transcriptFiller(int(activity.MaxRead)+64<<10))
	doc, _ := f.facts(t, modeTestSession)
	if doc.Activity.LastUnattributedAt != "" || doc.Activity.UnattributedReason != clidoc.ActivityReasonBeyondRead {
		t.Errorf("activity = %+v, want the unattributed turn unknown beyond-read", doc.Activity)
	}
}

// An agent that runs the hook itself just before a real resume can't make
// that resume's turn read as a person's. A resume nobody in niwa started:
// the resume's own hook entry is skipped, since it follows the agent's within
// OutsideResumeSpacing, but the agent's earlier entry claims the same next
// turn, unattributed. A niwa resume: niwa's entry sits between the two, so the
// resume's hook entry is kept and pairs with it, and the resumed turn reads
// unattributed there too. Either way a person typing later reads as theirs.
func TestHookRunBeforeARealResumeKeepsItUnattributed(t *testing.T) {
	for name, viaNiwa := range map[string]bool{"outside niwa": false, "niwa resume": true} {
		t.Run(name, func(t *testing.T) {
			f := newModeFixture(t, "auto")
			turn := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
			early := turn.Add(-4 * time.Second)
			resumed := turn.Add(-2 * time.Second)
			if err := workspace.AppendOutsideResume(t.Context(), f.root, modeTestSession, "agent", early, nil); err != nil {
				t.Fatal(err)
			}
			if viaNiwa {
				f.appendLedger(t, workspace.LedgerKindResume, early.Add(time.Second))
			}
			if err := workspace.AppendOutsideResume(t.Context(), f.root, modeTestSession, "test", resumed, nil); err != nil {
				t.Fatal(err)
			}
			st, err := workspace.ReadSessionState(f.root, modeTestSession)
			if err != nil {
				t.Fatal(err)
			}
			if want := map[bool]int{false: 1, true: 3}[viaNiwa]; len(st.Ledger) != want {
				t.Fatalf("ledger = %+v, want %d entries", st.Ledger, want)
			}

			f.writeTranscript(t,
				transcriptTurn(turn.Add(-time.Hour).Format(time.RFC3339Nano), "human", "go")+
					transcriptTurn(turn.Format(time.RFC3339Nano), "human", "the resumed turn"))
			doc, _ := f.facts(t, modeTestSession)
			want := clidoc.Activity{State: clidoc.ActivityNone, LastUnattributedAt: turn.Format(time.RFC3339)}
			if doc.Activity != want {
				t.Errorf("activity = %+v, want %+v", doc.Activity, want)
			}

			typed := turn.Add(20 * time.Minute)
			f.appendTranscript(t, transcriptTurn(typed.Format(time.RFC3339Nano), "human", "a person types"))
			doc, _ = f.facts(t, modeTestSession)
			want = clidoc.Activity{State: clidoc.ActivityAt, At: typed.Format(time.RFC3339), LastUnattributedAt: turn.Format(time.RFC3339)}
			if doc.Activity != want {
				t.Errorf("activity after a person types = %+v, want %+v", doc.Activity, want)
			}
		})
	}
}

// niwa's own relaunch, whose ledger entry the resumed hook's follows within
// the claim window, claims its one turn: the person's activity never reads
// ambiguous-claim, and a person typing afterwards still reads as theirs.
func TestNiwaRelaunchWithTheHookClaimsOneTurn(t *testing.T) {
	for _, kind := range []string{
		workspace.LedgerKindRetask,
		workspace.LedgerKindWatchContinue,
		workspace.LedgerKindObserve,
		workspace.LedgerKindResume,
	} {
		t.Run(kind, func(t *testing.T) {
			f := newModeFixture(t, "auto")
			turn := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
			f.writeTranscript(t,
				transcriptTurn(turn.Add(-time.Hour).Format(time.RFC3339Nano), "human", "go")+
					transcriptTurn(turn.Format(time.RFC3339Nano), "human", "the relaunch's message"))
			f.appendLedger(t, kind, turn.Add(-10*time.Second))
			if err := workspace.AppendOutsideResume(t.Context(), f.root, modeTestSession, "test", turn.Add(-5*time.Second), nil); err != nil {
				t.Fatal(err)
			}
			doc, _ := f.facts(t, modeTestSession)
			if doc.Activity.State != clidoc.ActivityNone || doc.Activity.Reason == clidoc.ActivityReasonAmbiguousClaim {
				t.Errorf("activity = %+v, want none, never ambiguous-claim", doc.Activity)
			}
			if doc.Activity.UnattributedReason == clidoc.ActivityReasonAmbiguousClaim {
				t.Errorf("activity = %+v, the unattributed turn reads ambiguous-claim", doc.Activity)
			}

			typed := turn.Add(10 * time.Minute)
			f.appendTranscript(t, transcriptTurn(typed.Format(time.RFC3339Nano), "human", "a person's turn"))
			doc, _ = f.facts(t, modeTestSession)
			if want := (clidoc.Activity{State: clidoc.ActivityAt, At: typed.Format(time.RFC3339), LastUnattributedAt: turn.Format(time.RFC3339)}); doc.Activity != want {
				t.Errorf("activity = %+v, want %+v", doc.Activity, want)
			}
		})
	}
}
