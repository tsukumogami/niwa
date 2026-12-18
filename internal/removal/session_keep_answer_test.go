package removal

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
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
		&ModeAnswer{Command: ".niwa/mode.sh", CantTell: "answer-failed: koto exited 3", At: at})
	v := evaluateAt(u, at)
	first, _ := v.First()
	if v.Kind != Keep || len(v.Checks) != 1 || first.Name != CheckHold {
		t.Fatalf("verdict %s %+v; want one hold check", v.Kind, v.Checks)
	}
	for _, want := range []string{"can't tell", answerSession, `".niwa/mode.sh"`, "answer-failed"} {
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
// interactive for a dialog; nor does an auto answer from the record that
// remains while niwa's own launch record says interactive. The lease lives
// in the command's backend, not in niwa, so a dispatch lease that has lapsed
// reaches niwa only as such an answer (auto, basis record). Nor does any
// auto answer.
func TestModeAnswerThatDoesNotKeep(t *testing.T) {
	at := time.Date(2026, 12, 17, 20, 0, 0, 0, time.UTC)
	dispatchInteractive := SessionMode{Value: "interactive", SetBy: "dispatch", SetAt: at.Add(-time.Hour)}
	cases := map[string]Unit{
		"no-record": answerUnit(t, SessionMode{Value: "interactive", SetBy: "not-recorded"},
			&ModeAnswer{Mode: "interactive", Basis: "no-record", Command: "c", At: at}),
		"no-record beside niwa's interactive": answerUnit(t, dispatchInteractive,
			&ModeAnswer{Mode: "interactive", Basis: "no-record", Command: "c", At: at}),
		"auto from the record over a dispatch interactive (a lapsed lease)": answerUnit(t, dispatchInteractive,
			&ModeAnswer{Mode: "auto", Basis: "record", Holder: "dispatch", Command: "c", At: at}),
		"auto": answerUnit(t, SessionMode{Value: "auto", SetBy: "dispatch", SetAt: at},
			&ModeAnswer{Mode: "auto", Command: "c", At: at}),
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

// An own-record answer defers to niwa's own record: the keep is exactly the
// one that record gives with no command, and no could-not-check keep is
// added. An interactive record keeps with its usual reason; auto keeps
// nothing.
func TestModeAnswerOwnRecordKeepsAsNiwasRecord(t *testing.T) {
	at := time.Date(2026, 12, 17, 20, 0, 0, 0, time.UTC)
	ownRecord := &ModeAnswer{Mode: ModeOwnRecord, Command: "c", At: at}
	for _, own := range []SessionMode{
		{Value: "interactive", SetBy: "dispatch", SetAt: at.Add(-time.Hour)},
		{Value: "auto", SetBy: "dispatch", SetAt: at.Add(-time.Hour)},
		{Value: "interactive", SetBy: "person", SetAt: at.Add(-time.Hour)},
		{Value: "interactive", SetBy: "not-recorded"},
		{Unreadable: true},
	} {
		want := evaluateAt(answerUnit(t, own, nil), at)
		got := evaluateAt(answerUnit(t, own, ownRecord), at)
		if got.Kind != want.Kind || fmt.Sprint(got.Checks) != fmt.Sprint(want.Checks) {
			t.Errorf("%+v: own-record gave %s %+v; niwa's own record gives %s %+v", own, got.Kind, got.Checks, want.Kind, want.Checks)
		}
		for _, c := range got.Checks {
			if strings.Contains(c.Evidence, "can't tell") {
				t.Errorf("%+v: own-record gave a can't tell keep %q", own, c.Evidence)
			}
		}
	}
	v := evaluateAt(answerUnit(t, SessionMode{Value: "interactive", SetBy: "dispatch", SetAt: at}, ownRecord), at)
	if first, _ := v.First(); v.Kind != Keep || !strings.Contains(first.Evidence, "mode interactive, set by dispatch") {
		t.Errorf("own-record over a dispatch interactive: %s %+v; want niwa's usual keep", v.Kind, v.Checks)
	}
}

// A mode record niwa can't read still keeps the unit, with its unreadable
// reason, unless the answer has a real basis of its own (hand, lease or
// activity): a read fault never lets a unit go.
func TestModeAnswerUnreadableRecordKeepsWithoutARealBasis(t *testing.T) {
	at := time.Date(2026, 12, 17, 20, 0, 0, 0, time.UTC)
	unreadable := SessionMode{Unreadable: true}
	for name, a := range map[string]*ModeAnswer{
		"no-record":  {Mode: "interactive", Basis: "no-record", Command: "c", At: at},
		"no basis":   {Mode: "auto", Command: "c", At: at},
		"own-record": {Mode: ModeOwnRecord, Command: "c", At: at},
		"record":     {Mode: "auto", Basis: "record", Command: "c", At: at},
		"can't tell": {Command: "c", CantTell: "answer-failed: exited with status 3", At: at},
	} {
		v := evaluateAt(answerUnit(t, unreadable, a), at)
		found := false
		for _, c := range v.Checks {
			found = found || strings.Contains(c.Evidence, "session "+answerSession+": its mode record can't be read")
		}
		if v.Kind != Keep || !found {
			t.Errorf("%s: verdict %s %+v; want the unreadable record's keep", name, v.Kind, v.Checks)
		}
	}
	// An answer with a real basis stands in for the record.
	if v := evaluateAt(answerUnit(t, unreadable, &ModeAnswer{Mode: "auto", Basis: "hand", Command: "c", At: at}), at); v.Kind != Reap {
		t.Errorf("auto, basis hand, over an unreadable record: %s %+v; want reap", v.Kind, v.Checks)
	}
}

// A mode a person set by hand (attributed to a person, or unverified) stands
// against an answer whose basis isn't hand, in either direction: an auto answer from the record, or with
// no-record, doesn't drop a hand-set interactive. An answer whose basis is
// hand (a later hand set in the backend) wins.
func TestModeAnswerNeverOverridesAHandSetRecord(t *testing.T) {
	at := time.Date(2026, 12, 17, 20, 0, 0, 0, time.UTC)
	for by, who := range map[string]*attribution.Attribution{
		"person":             {Kind: attribution.Person, Evidence: "controlling terminal"},
		"person, unverified": nil,
	} {
		hand := SessionMode{Value: "interactive", SetBy: "person", SetAt: at.Add(-time.Hour), Attribution: who}
		want := evaluateAt(answerUnit(t, hand, nil), at)
		if want.Kind != Keep {
			t.Fatalf("%s's interactive with no command: %s; want keep", by, want.Kind)
		}
		for _, basis := range []string{"record", "no-record", ""} {
			v := evaluateAt(answerUnit(t, hand, &ModeAnswer{Mode: "auto", Basis: basis, Command: "c", At: at}), at)
			if v.Kind != Keep || fmt.Sprint(v.Checks) != fmt.Sprint(want.Checks) {
				t.Errorf("%s's interactive, auto basis %q: %s %+v; want its usual keep %+v", by, basis, v.Kind, v.Checks, want.Checks)
			}
		}
		if v := evaluateAt(answerUnit(t, hand, &ModeAnswer{Mode: "auto", Basis: "hand", Command: "c", At: at}), at); v.Kind != Reap {
			t.Errorf("%s's interactive, auto basis hand: %s %+v; want reap", by, v.Kind, v.Checks)
		}
		// The other direction: a hand-set auto isn't kept by an
		// interactive answer whose basis isn't hand.
		handAuto := SessionMode{Value: "auto", SetBy: "person", SetAt: at.Add(-time.Hour), Attribution: who}
		if v := evaluateAt(answerUnit(t, handAuto, &ModeAnswer{Mode: "interactive", Basis: "record", Command: "c", At: at}), at); v.Kind != Reap {
			t.Errorf("%s's auto, interactive basis record: %s %+v; want reap", by, v.Kind, v.Checks)
		}
	}
}

// A mode an agent set with niwa mode set gets no protection from the
// command's answer: an agent that switched itself to auto still reads
// interactive while the command's backend says someone's there. An
// agent-set auto with an interactive answer, basis activity, keeps the unit,
// whether the agent shows by its setter or only by its attribution.
func TestModeAnswerOverridesAnAgentSetRecord(t *testing.T) {
	at := time.Date(2026, 12, 17, 20, 0, 0, 0, time.UTC)
	agent := &attribution.Attribution{Kind: attribution.Agent, Session: "0b000000-0000-4000-8000-00000000000b", Evidence: "agent ancestor"}
	for name, m := range map[string]SessionMode{
		"set_by agent":           {Value: "auto", SetBy: "agent", SetAt: at.Add(-time.Hour), Attribution: agent},
		"attributed to an agent": {Value: "auto", SetBy: "person", SetAt: at.Add(-time.Hour), Attribution: agent},
	} {
		if v := evaluateAt(answerUnit(t, m, nil), at); v.Kind != Reap {
			t.Fatalf("%s: auto with no command: %s; want reap", name, v.Kind)
		}
		if v := evaluateAt(answerUnit(t, m, &ModeAnswer{Mode: "interactive", Basis: "activity", Command: "c", At: at}), at); v.Kind != Keep {
			t.Errorf("%s: auto, interactive basis activity: %s %+v; want keep", name, v.Kind, v.Checks)
		}
	}
}
