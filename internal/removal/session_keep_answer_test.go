package removal

import (
	"context"
	"strings"
	"testing"
	"time"
)

// A workspace's mode command answers for a session's mode in the one mode
// keep check. These tests hold each answer to what it keeps, through
// Evaluate, so the keep reaches the rule's listing the way a pass prints it.

const answerSession = "01a40000-0000-7000-8000-00000000a115"

// answerUnit is an otherwise empty unit whose one session's mode is answered
// by a, with niwa's own record set to own.
func answerUnit(t *testing.T, own SessionMode, a *ModeAnswer) Unit {
	own.Answer = a
	return Unit{InstancePath: t.TempDir(), Liveness: LivenessGone, Sessions: []SessionFacts{{ID: answerSession, Mode: own}}}
}

// evaluateAt runs the rule over u at now.
func evaluateAt(u Unit, now time.Time) Verdict {
	return Evaluate(context.Background(), u, Policy{Processes: &Listing{}, Now: now})
}

// A command that can't answer keeps the unit: the keep says can't tell and
// names the session and the command, it is a check that couldn't run, and it
// carries a date to look again, AnswerReview after the ask, not due before.
func TestModeAnswerCantTellKeepsWithALookAgainDate(t *testing.T) {
	at := time.Date(2026, 12, 17, 20, 0, 0, 0, time.UTC)
	u := answerUnit(t, SessionMode{Value: "auto", SetBy: "dispatch", SetAt: at.Add(-time.Hour)},
		&ModeAnswer{Command: ".niwa/mode.sh", CantTell: "mode-answer-failed: koto exited 3", At: at})
	v := evaluateAt(u, at)
	first, _ := v.First()
	if v.Kind != Keep || len(v.Checks) != 1 || first.Name != CheckHold {
		t.Fatalf("verdict %s %+v; want one hold check", v.Kind, v.Checks)
	}
	for _, want := range []string{"can't tell", answerSession, `".niwa/mode.sh"`, "mode-answer-failed"} {
		if !strings.Contains(first.Evidence, want) {
			t.Errorf("evidence %q doesn't say %q", first.Evidence, want)
		}
	}
	if first.Class != KeepCouldNotCheck {
		t.Errorf("class %v; want could-not-check", first.Class)
	}
	if want := at.Add(AnswerReview); !first.Review.Equal(want) || first.Due || !strings.Contains(first.Evidence, "look again "+want.Format(time.RFC3339)) {
		t.Errorf("review %v due %v (%q); want %v, not due", first.Review, first.Due, first.Evidence, want)
	}
	if v := evaluateAt(u, at.Add(AnswerReview+time.Minute)); !v.Checks[0].Due {
		t.Errorf("past the look-again date: %+v; want due", v.Checks[0])
	}
}

// A live lease keeps the unit, naming its holder and the command, with a look
// again date AnswerReview after the ask.
func TestModeAnswerLiveLeaseKeeps(t *testing.T) {
	at := time.Date(2026, 12, 17, 20, 0, 0, 0, time.UTC)
	v := evaluateAt(answerUnit(t, SessionMode{Value: "interactive", SetBy: "dispatch", SetAt: at},
		&ModeAnswer{Mode: "interactive", Basis: "lease", Holder: "dispatch", Command: ".niwa/mode.sh", At: at}), at)
	first, _ := v.First()
	if v.Kind != Keep || len(v.Checks) != 1 {
		t.Fatalf("verdict %s %+v; want one keep", v.Kind, v.Checks)
	}
	want := "held by session " + answerSession + `: mode interactive, answered by the mode command ".niwa/mode.sh" (a live lease held by dispatch); look again ` + at.Add(AnswerReview).Format(time.RFC3339)
	if first.Evidence != want || first.Class != KeepHeld {
		t.Errorf("keep %+v;\nwant evidence %q, held", first, want)
	}
}

// A missing mode (no-record) alone keeps nothing, even though it reads
// interactive for a dialog; nor does a dispatch lease that has lapsed, which
// the command answers from the record that remains (auto) even while niwa's
// own launch record says interactive; nor any auto answer.
func TestModeAnswerThatDoesNotKeep(t *testing.T) {
	at := time.Date(2026, 12, 17, 20, 0, 0, 0, time.UTC)
	dispatchInteractive := SessionMode{Value: "interactive", SetBy: "dispatch", SetAt: at.Add(-time.Hour)}
	cases := map[string]Unit{
		"no-record": answerUnit(t, SessionMode{Value: "interactive", SetBy: "not-recorded"},
			&ModeAnswer{Mode: "interactive", Basis: "no-record", Command: "c", At: at}),
		"no-record beside niwa's interactive": answerUnit(t, dispatchInteractive,
			&ModeAnswer{Mode: "interactive", Basis: "no-record", Command: "c", At: at}),
		"lapsed dispatch lease": answerUnit(t, dispatchInteractive,
			&ModeAnswer{Mode: "auto", Basis: "record", Holder: "dispatch", Command: "c", At: at}),
		"auto": answerUnit(t, SessionMode{Value: "auto", SetBy: "dispatch", SetAt: at},
			&ModeAnswer{Mode: "auto", Command: "c", At: at}),
		"answered over an unreadable record": answerUnit(t, SessionMode{Unreadable: true},
			&ModeAnswer{Mode: "auto", Basis: "record", Command: "c", At: at}),
	}
	for name, u := range cases {
		if v := evaluateAt(u, at); v.Kind != Reap {
			t.Errorf("%s: verdict %s %+v; want reap", name, v.Kind, v.Checks)
		}
	}
}

// Every other basis goes through the keep rule for the mode answered: an
// interactive answer keeps for KeepReview, whatever niwa's own record says.
func TestModeAnswerOtherBasisKeepsAsInteractive(t *testing.T) {
	at := time.Date(2026, 12, 17, 20, 0, 0, 0, time.UTC)
	for basis, wantPart := range map[string]string{
		"hand":     "(basis hand, holder ops)",
		"activity": "(basis activity, holder ops)",
		"":         `answered by the mode command "c"; look again`,
	} {
		v := evaluateAt(answerUnit(t, SessionMode{Value: "auto", SetBy: "dispatch", SetAt: at},
			&ModeAnswer{Mode: "interactive", Basis: basis, Holder: map[bool]string{true: "ops"}[basis != ""], Command: "c", At: at}), at)
		first, _ := v.First()
		if v.Kind != Keep || len(v.Checks) != 1 || !strings.Contains(first.Evidence, wantPart) {
			t.Fatalf("basis %q: verdict %s %+v; want one keep saying %q", basis, v.Kind, v.Checks, wantPart)
		}
		if want := at.Add(KeepReview); !first.Review.Equal(want) || first.Due {
			t.Errorf("basis %q: review %v due %v; want %v", basis, first.Review, first.Due, want)
		}
	}
}
