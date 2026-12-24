package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The four stopped Claude units of the session removal keep: each is a
// stopped dispatched unit whose launch record records no mode, carrying one
// fact or none, set before the pass marks it over. The facts are written to
// disk and read by the real readers, so the order the plan settles (facts
// first, then the mark) is the one under test: a fact set before the mark
// leaves the mark valid, and the hold check, not the mark's void rule,
// decides.
//
// Each kept unit has exactly one keeping check, the hold its fact gives, and
// the acting pass, the verdict-only preview and niwa list --json's kept_by
// carry it with the same evidence, review date and due flag. The unit with
// no fact is removed on its mark: a session whose launch record records no
// mode (set by not-recorded) isn't kept for it.
func TestPassMarked_TheFourStoppedClaudeUnits(t *testing.T) {
	held := "held by session " + passSessionID + ": "
	at := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)

	cases := []struct {
		name string
		// set writes the fact and returns the evidence and review date its
		// hold carries, or "" for a unit with no fact.
		set func(t *testing.T, f markedPass) (evidence string, review time.Time)
	}{
		{
			name: "made interactive by a person",
			set: func(t *testing.T, f markedPass) (string, time.Time) {
				if _, err := workspace.UpdateSessionState(context.Background(), f.root, passSessionID, "test", func(st *workspace.SessionState) error {
					st.Mode = &workspace.ModeFact{Value: "interactive", SetBy: workspace.ModeSetByPerson, Via: workspace.ModeViaOutside, SetAt: at}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
				review := at.Add(removal.KeepReview)
				return held + "mode interactive, set by person, unverified; look again " + review.Format(time.RFC3339), review
			},
		},
		{
			name: "holding a wait record",
			set: func(t *testing.T, f markedPass) (string, time.Time) {
				h, err := workspace.WriteHold(f.root, passSessionID, "needs the release token")
				if err != nil {
					t.Fatal(err)
				}
				review := h.SetAt.Add(removal.KeepReview).UTC()
				return held + `waiting on a person: "needs the release token"; look again ` + review.Format(time.RFC3339), review
			},
		},
		{
			name: "typed in by a person within the window",
			set: func(t *testing.T, f markedPass) (string, time.Time) {
				path := sessionattach.TranscriptPath(f.home, f.inst, passSessionID)
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				body := transcriptTurn(at.Add(-10*time.Minute).Format(time.RFC3339Nano), "human", "do the task") +
					transcriptTurn(at.Format(time.RFC3339Nano), "human", "carry on")
				if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
				// Claude Code last wrote the transcript at the turn.
				if err := os.Chtimes(path, at, at); err != nil {
					t.Fatal(err)
				}
				review := at.Add(removal.ActivityWindow)
				return held + "a person was active at " + at.Format(time.RFC3339) + "; look again " + review.Format(time.RFC3339), review
			},
		},
		{
			name: "with no facts",
			set:  func(*testing.T, markedPass) (string, time.Time) { return "", time.Time{} },
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newMarkedPass(t, 0, true)
			evidence, review := tc.set(t, f)

			res := f.run(t)
			if f.overAsked() != 1 {
				t.Fatalf("the over command ran %d times; want once", f.overAsked())
			}
			if evidence == "" {
				if res.Reaped != 1 || len(*f.removed) != 1 {
					t.Fatalf("reaped %d, removed %v; want the unit removed on its mark\nstderr:\n%s", res.Reaped, *f.removed, f.stderr.String())
				}
				if _, err := os.Lstat(f.inst); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("the instance is still there: %v", err)
				}
				if o := f.outcome(t, res); o.Kind != removalpass.OutcomeReapedOnMark {
					t.Fatalf("outcome %+v; want reaped on its mark", o)
				}
				return
			}

			// The pass: kept by the one hold, the mark still valid.
			f.kept(t, res, "niwa: kept test-ws-pass: held: hold check: "+evidence+"\n")
			if st := f.mark(); st.Kind != removal.MarkValid {
				t.Fatalf("mark = %s %q; want the fact, set before it, to leave it valid", st.Kind, st.Reason)
			}
			if len(res.Kept) != 1 {
				t.Fatalf("kept %+v; want the one hold", res.Kept)
			}
			want := removal.Check{Name: removal.CheckHold, Evidence: evidence, Review: review}
			if got := res.Kept[0].Check; got.Name != want.Name || got.Evidence != want.Evidence || !got.Review.Equal(want.Review) || got.Due {
				t.Fatalf("the pass kept by %+v; want %+v, not due", got, want)
			}

			// The preview: the same one check.
			raw, errOut, err := runReapCommand(t, f.root, "--verdict-only", "--json", filepath.Base(f.inst))
			if err != nil {
				t.Fatalf("verdict-only --json: %v\n%s", err, errOut)
			}
			doc := decodeVerdictsStrictly(t, strings.NewReader(raw))
			if len(doc.Units) != 1 || doc.Units[0].Verdict != removal.Keep.String() || !doc.Units[0].Reached {
				t.Fatalf("preview %+v; want the unit kept", doc.Units)
			}
			checks := doc.Units[0].Checks
			if len(checks) != 1 || checks[0].Check != string(removal.CheckHold) || checks[0].Evidence != evidence ||
				checks[0].Review != review.Format(time.RFC3339) || checks[0].Due {
				t.Fatalf("preview checks %+v; want one hold %q, review %s, not due", checks, evidence, review.Format(time.RFC3339))
			}

			// The listing: the same one keep.
			unit, ok := overFixture{root: f.root, inst: f.inst}.listedUnit(t)
			if !ok {
				t.Fatal("niwa list --json carries no unit object")
			}
			kb, _ := unit["kept_by"].([]any)
			if len(kb) != 1 {
				t.Fatalf("kept_by %v; want the one hold", unit["kept_by"])
			}
			k, _ := kb[0].(map[string]any)
			if k["check"] != string(removal.CheckHold) || k["evidence"] != evidence || k["review"] != review.Format(time.RFC3339) || k["due"] != false {
				t.Fatalf("kept_by[0] = %v; want the preview's hold", k)
			}
			if unit["state"] != removal.UnitRetired {
				t.Fatalf("unit state %v; want %s", unit["state"], removal.UnitRetired)
			}
		})
	}
}
