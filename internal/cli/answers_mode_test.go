package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The mode command, [session.answers.mode], with final_say is asked before
// niwa's own mode row; it carries niwa's own record and a person's activity, and may answer with
// a basis and a holder. These tests run it through the observer's real pass
// (answerFixture) and against a real dispatched session's records
// (modeFixture).

// modeAnswerScript answers mode with the fields given, echoing the request's
// session and call, and keeps the request in .niwa/answers/last-mode.json.
func modeAnswerScript(fields string) string {
	return `req=$(cat)
printf '%s\n' "$req" > .niwa/answers/last-mode.json
echo "$NIWA_QUESTION" >> .niwa/answers/asked
call=$(printf '%s' "$req" | sed -n 's/.*"call_id":"\([^"]*\)".*/\1/p')
printf '{"schema":"niwa.session.answer/v1","question":"mode","session_id":"%s","call_id":"%s",` + fields + `}\n' "$NIWA_SESSION_ID" "$call"
`
}

// A configured mode command is asked first and its answer, with its basis and
// holder, decides and is shown on the decision line and kept in the
// session's state, where niwa's facts view shows it with the command as its
// source. An answer that leaves both fields out is just as valid.
func TestModeAnswerBasisAndHolderAreShownAndKept(t *testing.T) {
	f := newAnswerFixture(t, "")
	cmd := f.script(t, "mode.sh", modeAnswerScript(`"answer":"interactive","basis":"lease","holder":"desk-app"`))
	f.writeConfig(t, modeFinalSay(cmd))
	wantLine(t, f.pass(t), map[string]any{
		"decision": "leave", "reason": "interactive", "question": "mode", "command": cmd,
		"basis": "lease", "holder": "desk-app", "answers": "[mode=interactive]",
	})
	n := f.state(t).ModeAnswer
	if n == nil || n.Answer != "interactive" || n.Basis != "lease" || n.Holder != "desk-app" || n.Command != cmd || n.At.IsZero() || n.CantTell != "" {
		t.Fatalf("kept answer %+v", n)
	}
	a := sessionlist.ModeAnswered(f.home, true, answerTestSession)
	if a == nil || a.Answer != "interactive" || a.Basis != "lease" || a.Holder != "desk-app" || a.Source != cmd {
		t.Fatalf("facts view's answer %+v", a)
	}
	if line := modeAnsweredLine(a); !strings.HasPrefix(line, `interactive (basis lease, holder desk-app), by "`+cmd+`" at `) {
		t.Errorf("text line %q", line)
	}
	if sessionlist.ModeAnswered(f.home, false, answerTestSession) != nil {
		t.Error("a workspace with no mode command shows a kept answer")
	}

	// No basis or holder is a valid answer too.
	f.script(t, "mode.sh", modeAnswerScript(`"answer":"auto","since":"2020-01-01T00:00:00Z"`))
	wantLine(t, f.pass(t), map[string]any{"decision": "would-act", "reason": "nobody-there", "answers": "[mode=auto]"}, "basis", "holder")
	if n := f.state(t).ModeAnswer; n == nil || n.Answer != "auto" || n.Basis != "" || n.Holder != "" {
		t.Errorf("kept answer %+v", n)
	}
}

// A mode command that can't answer leaves the session alone: the line is
// cant-tell, names the session, the question and the command, nothing acts,
// the dialog stays standing in the kept state and the can't tell is kept as
// the session's last answer. A basis or holder outside the label characters
// is an answer niwa can't read.
func TestModeAnswerCantTellLeavesTheSession(t *testing.T) {
	cases := []struct {
		name, script, reason, detail string
		budget                       time.Duration
	}{
		{"non-zero exit", "cat >/dev/null\necho 'koto: no anchor' >&2\nexit 3\n", "answer-failed", "koto: no anchor", 0},
		{"unparseable", "cat >/dev/null\necho 'not json'\n", "answer-unreadable", "the answer is not a JSON object", 0},
		{"bad holder", modeAnswerScript(`"answer":"interactive","basis":"lease","holder":"two words"`), "answer-unreadable", "a mode answer's basis or holder", 0},
		{"undecided", modeAnswerScript(`"answer":"undecided"`), "answer-undecided", "", 0},
		{"past the budget", modeAnswerScript(`"answer":"auto"`), "answer-timeout", removalpass.DetailBudgetSpent, time.Millisecond},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.budget > 0 {
				prev := answerPassBudget
				answerPassBudget = c.budget
				t.Cleanup(func() { answerPassBudget = prev })
			}
			f := newAnswerFixture(t, "")
			cmd := f.script(t, "mode.sh", c.script)
			f.writeConfig(t, modeFinalSay(cmd))
			before := f.state(t)
			line := f.pass(t)
			wantLine(t, line, map[string]any{"session": answerTestSession, "decision": "cant-tell", "reason": c.reason, "question": "mode", "command": cmd, "attempts": 0})
			if d, _ := line["detail"].(string); !strings.Contains(d, c.detail) {
				t.Errorf("detail %q, want it to hold %q", d, c.detail)
			}
			st := f.state(t)
			if st.Class != before.Class || !st.FirstSeen.Equal(before.FirstSeen) || st.Attempts != 0 || !st.InFlight.IsZero() {
				t.Errorf("the dialog's kept state moved: %+v", st)
			}
			if n := st.ModeAnswer; n == nil || string(n.CantTell) != c.reason || n.Answer != "" {
				t.Errorf("kept answer %+v; want can't tell %s", n, c.reason)
			}
		})
	}
}

// A no-record answer reads interactive for a dialog: the session is left.
func TestModeAnswerNoRecordReadsInteractiveForADialog(t *testing.T) {
	f := newAnswerFixture(t, "")
	cmd := f.script(t, "mode.sh", modeAnswerScript(`"answer":"interactive","basis":"no-record"`))
	f.writeConfig(t, modeFinalSay(cmd))
	wantLine(t, f.pass(t), map[string]any{"decision": "leave", "reason": "interactive", "basis": "no-record"})
}

// An act asks the mode command again before its stop and its wake; one that
// can't answer refuses the act with its can't tell word and the command.
func TestActModeRefusesWhenTheCommandCantAnswer(t *testing.T) {
	f := newAnswerFixture(t, "")
	cmd := f.script(t, "mode.sh", "cat >/dev/null\nexit 1\n")
	f.writeConfig(t, modeFinalSay(cmd))
	m := observe.Marker{SessionID: answerTestSession, DispatchID: "d-answer-test", WorkspaceRoot: f.root, Instance: f.inst}
	_, err := actMode(newActAnswerGate(f.home, false), m, observe.UnstickRequest{Class: f.class, CallID: answerTestCall}, f.now())
	var hr *retaskHookRefusal
	if !errors.As(err, &hr) || hr.Reason != string(observe.WhyAnswerFailed) || !hr.Answer || hr.Question != observe.QuestionMode || hr.Command != cmd {
		t.Fatalf("refusal %+v (%v)", hr, err)
	}

	// No mode command: nothing is asked and nothing refuses.
	f.writeConfig(t, "")
	if a, err := actMode(newActAnswerGate(f.home, false), m, observe.UnstickRequest{Class: f.class}, f.now()); err != nil || a.Configured {
		t.Fatalf("no command: %+v, %v", a, err)
	}
}

// modeRequestDoc is the part of a mode request these tests read.
type modeRequestDoc struct {
	Question string
	Dialog   *struct {
		Kind   string `json:"kind"`
		CallID string `json:"call_id"`
	} `json:"dialog"`
	Record *struct {
		Mode   string `json:"mode"`
		Origin string `json:"origin"`
		SetBy  string `json:"set_by"`
		SetAt  string `json:"set_at"`
		Label  string `json:"label"`
	} `json:"record"`
	RecordUnreadable bool `json:"record_unreadable"`
	Activity         *struct {
		At    string `json:"at"`
		Label string `json:"label"`
	} `json:"activity"`
}

// The mode request carries niwa's own mode record and the latest person
// activity. A session dispatched --interactive sends its dispatch mode as a
// launch record: origin launch, set by whoever dispatched, at the dispatch
// time, labelled dispatch.
func TestModeRequestCarriesTheDispatchModeAndActivity(t *testing.T) {
	f := newModeFixture(t, "interactive")
	rec, err := workspace.ReadLaunchRecordStrict(f.root, modeTestDispatch)
	if err != nil {
		t.Fatal(err)
	}
	rec.Attribution = &attribution.Attribution{Kind: attribution.Person, Evidence: "controlling terminal, no agent ancestor"}
	if err := workspace.WriteLaunchRecord(f.root, rec); err != nil {
		t.Fatal(err)
	}
	typed := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	f.writeTranscript(t, transcriptTurn(typed.Add(-time.Hour).Format(time.RFC3339Nano), "human", "the dispatch prompt")+
		transcriptTurn(typed.Format(time.RFC3339Nano), "human", "a person's reply"))
	probeWriteFile(t, filepath.Join(f.root, config.ConfigDir, config.ConfigFile), "[workspace]\nname = \"ws\"\n\n"+
		answersTable("mode", ".niwa/mode.sh"))
	probeWriteFile(t, filepath.Join(f.root, ".niwa", "answers", ".keep"), "")
	script := filepath.Join(f.root, ".niwa", "mode.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\n"+modeAnswerScript(`"answer":"interactive","basis":"lease","holder":"dispatch"`)), 0o755); err != nil {
		t.Fatal(err)
	}

	m := observe.Marker{SessionID: modeTestSession, DispatchID: modeTestDispatch, WorkspaceRoot: f.root, Instance: filepath.Join(f.root, "inst-mode")}
	d := observe.Dialog{Kind: observe.DialogPermission, CallID: "toolu_01x", FirstSeen: typed}
	a := newAnswerGate(enginebase.HomeDir(), removalpass.AnswerActBudget).SessionMode(m, &d, time.Now())
	if !a.Configured || a.Fail != "" || a.Mode != "interactive" || a.Basis != "lease" || a.Holder != "dispatch" {
		t.Fatalf("answer %+v", a)
	}
	var req modeRequestDoc
	data, err := os.ReadFile(filepath.Join(f.root, ".niwa", "answers", "last-mode.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &req); err != nil {
		t.Fatalf("%v: %s", err, data)
	}
	if req.Question != "mode" || req.Dialog == nil || req.Dialog.Kind != "permission" || req.Dialog.CallID != "toolu_01x" {
		t.Errorf("request %s", data)
	}
	if r := req.Record; r == nil || r.Mode != "interactive" || r.Origin != "launch" || r.SetBy != "person" ||
		r.SetAt != modeTestWrittenAt.UTC().Format(time.RFC3339) || r.Label != "dispatch" || req.RecordUnreadable {
		t.Errorf("record in %s", data)
	}
	if act := req.Activity; act == nil || act.At != typed.Format(time.RFC3339) || act.Label != "transcript" {
		t.Errorf("activity in %s", data)
	}
}

// A prompt niwa delivered into the session is never reported as a person's
// activity: the ledger that tells niwa's prompts from a person's claims it,
// and so does every kind of delivery niwa records. A turn niwa can't
// attribute (one a resume carried) isn't reported either.
func TestModeRequestNeverReportsADeliveredPrompt(t *testing.T) {
	for _, kind := range []string{workspace.LedgerKindRetask, workspace.LedgerKindResume, workspace.LedgerKindObserve, "outside-resume"} {
		t.Run(kind, func(t *testing.T) {
			f := newModeFixture(t, "auto")
			delivered := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
			f.writeTranscript(t, transcriptTurn(delivered.Add(-time.Hour).Format(time.RFC3339Nano), "human", "the dispatch prompt")+
				transcriptTurn(delivered.Format(time.RFC3339Nano), "human", "niwa's own prompt"))
			m := observe.Marker{SessionID: modeTestSession, WorkspaceRoot: f.root}
			// Before niwa's entry claims it, the same turn reads as a
			// person's and is reported.
			if _, act := modeOwnFacts(m, time.Now()); removalpass.ModeActivityFor(act) == nil {
				t.Fatalf("an unclaimed turn wasn't reported (read %+v)", act)
			}
			var err error
			if kind == "outside-resume" {
				err = workspace.AppendOutsideResume(t.Context(), f.root, modeTestSession, "test", delivered.Add(-3*time.Second), nil)
			} else {
				err = workspace.AppendSessionLedger(t.Context(), f.root, modeTestSession, "test", kind, delivered.Add(-3*time.Second))
			}
			if err != nil {
				t.Fatal(err)
			}
			own, act := modeOwnFacts(m, time.Now())
			if got := removalpass.ModeActivityFor(act); got != nil {
				t.Fatalf("a delivered prompt was reported as activity %+v (read %+v)", got, act)
			}
			if r, unreadable := removalpass.ModeRecordFor(own); r == nil || unreadable || r.Origin != "launch" || r.Mode != "auto" {
				t.Errorf("record %+v, unreadable %v", r, unreadable)
			}
		})
	}
}

// niwa's own record reaches the request as its origin says: a dispatch mode
// as launch (setter unknown when niwa couldn't place the dispatcher), a later
// change as hand, nothing when niwa recorded no mode, and an unreadable
// record as unreadable.
func TestModeRecordForEachOrigin(t *testing.T) {
	at := "2026-12-17T20:00:00Z"
	agent := &attribution.Attribution{Kind: attribution.Agent, Session: "s1", Evidence: "caller key"}
	cases := map[string]struct {
		fact       clidoc.ModeFact
		want       string
		unreadable bool
	}{
		"dispatch by an agent":   {clidoc.ModeFact{Value: "interactive", SetBy: clidoc.ModeSetByDispatch, SetAt: at, Attribution: agent}, "interactive launch agent dispatch", false},
		"dispatch, caller unset": {clidoc.ModeFact{Value: "auto", SetBy: clidoc.ModeSetByDispatch, SetAt: at}, "auto launch unknown dispatch", false},
		"a person's change":      {clidoc.ModeFact{Value: "interactive", SetBy: "person", SetAt: at}, "interactive hand person mode-set", false},
		"an agent's change":      {clidoc.ModeFact{Value: "auto", SetBy: "agent", SetAt: at, Attribution: agent}, "auto hand agent mode-set", false},
		"not recorded":           {sessionlist.LaunchModeFact(nil), "", false},
		"unreadable":             {clidoc.ModeFact{Unreadable: true}, "", true},
	}
	for name, c := range cases {
		r, unreadable := removalpass.ModeRecordFor(c.fact)
		got := ""
		if r != nil {
			got = fmt.Sprintf("%s %s %s %s", r.Mode, r.Origin, r.SetBy, r.Label)
			if r.SetAt != at {
				t.Errorf("%s: set_at %q", name, r.SetAt)
			}
		}
		if got != c.want || unreadable != c.unreadable {
			t.Errorf("%s: %q unreadable %v; want %q %v", name, got, unreadable, c.want, c.unreadable)
		}
	}
}

// An own-record answer defers to niwa: for that session in that pass niwa's
// own mode row decides, in both directions, exactly as with no mode command.
// No can't tell is written; the line still names the command and carries
// mode=own-record, and the kept answer shows it. Only mode takes the word.
func TestModeAnswerOwnRecordDefersToNiwasRecord(t *testing.T) {
	f := newAnswerFixture(t, "")
	cmd := f.script(t, "word.sh", wordScript)
	f.writeConfig(t, modeFinalSay(cmd)+answersTable("leave_standing", cmd))
	f.setWord(t, "mode", "own-record")
	f.setWord(t, "leave-standing", "go")

	// niwa's own record says auto: the table goes on to leave-standing.
	f.facts.Mode.Value = observe.ModeAuto
	wantLine(t, f.pass(t), map[string]any{"decision": "would-act", "reason": "nobody-there", "answers": "[mode=own-record leave-standing=go]"})
	if got := f.asked(t); fmt.Sprint(got) != "[mode leave-standing]" {
		t.Errorf("asked %v, want mode then leave-standing", got)
	}

	// niwa's own record says interactive: niwa's row leaves the session.
	f.facts.Mode.Value = observe.ModeInteractive
	wantLine(t, f.pass(t), map[string]any{"decision": "leave", "reason": "interactive", "question": "mode", "command": cmd, "answers": "[mode=own-record]"})
	n := f.state(t).ModeAnswer
	if n == nil || n.Answer != observe.ModeOwnRecord || n.CantTell != "" || n.Command != cmd {
		t.Fatalf("kept answer %+v; want own-record from the command, no can't tell", n)
	}
	if a := sessionlist.ModeAnswered(f.home, true, answerTestSession); a == nil || a.Answer != "own-record" || a.Source != cmd || a.CantTell != "" {
		t.Errorf("facts view's answer %+v", a)
	}

	// Another question doesn't take the word.
	f.facts.Mode.Value = observe.ModeAuto
	f.setWord(t, "leave-standing", "own-record")
	wantLine(t, f.pass(t), map[string]any{"reason": "answer-unreadable", "question": "leave-standing"})
}

// A niwa mode record a person set by hand to interactive leaves the dialog
// standing whatever the mode command answers: auto with basis record, then
// with basis no-record, reads interactive. For a dialog the command can only
// hold a session back, so it isn't even asked about a session niwa's own
// interactive row leaves.
func TestModeAnswerLeavesAHandSetInteractiveDialogStanding(t *testing.T) {
	f := newAnswerFixture(t, "")
	f.facts.Mode.Value = observe.ModeInteractive
	prev := modeOwnFacts
	modeOwnFacts = func(observe.Marker, time.Time) (clidoc.ModeFact, clidoc.Activity) {
		return clidoc.ModeFact{Value: observe.ModeInteractive, SetBy: clidoc.ModeSetByPerson, SetAt: "2026-12-12T01:00:00Z"}, clidoc.Activity{}
	}
	t.Cleanup(func() { modeOwnFacts = prev })
	for _, basis := range []string{"record", "no-record"} {
		cmd := f.script(t, "mode.sh", modeAnswerScript(`"answer":"auto","basis":"`+basis+`"`))
		f.writeConfig(t, answersTable("mode", cmd))
		wantLine(t, f.pass(t), map[string]any{"decision": "leave", "reason": "interactive"}, "answers", "question")
		if _, err := os.Stat(filepath.Join(f.root, ".niwa", "answers", "asked")); err == nil {
			t.Errorf("basis %s: the mode command was asked about a session niwa leaves", basis)
		}
	}
}

// ownModeFacts makes niwa's own mode record, as the mode request carries it,
// fact for the rest of the test.
func ownModeFacts(t *testing.T, fact clidoc.ModeFact) {
	t.Helper()
	prev := modeOwnFacts
	modeOwnFacts = func(observe.Marker, time.Time) (clidoc.ModeFact, clidoc.Activity) { return fact, clidoc.Activity{} }
	t.Cleanup(func() { modeOwnFacts = prev })
}

// Under final_say an answer never overrides a niwa mode record a person or
// agent set by hand, in either direction, unless its own basis is hand. A
// hand-set interactive record with the command answering auto (basis record,
// then basis no-record) still reads interactive and leaves the dialog
// standing, with mode_source niwa; an auto answer whose basis is hand wins.
func TestModeAnswerFinalSayNeverOverridesAHandSetRecord(t *testing.T) {
	f := newAnswerFixture(t, "")
	cmd := f.script(t, "word.sh", wordScript)
	f.writeConfig(t, modeFinalSay(cmd)+answersTable("leave_standing", cmd))
	f.setWord(t, "leave-standing", "go")
	f.facts.Mode.Value = observe.ModeInteractive
	ownModeFacts(t, clidoc.ModeFact{Value: observe.ModeInteractive, SetBy: clidoc.ModeSetByPerson, SetAt: "2026-12-12T01:00:00Z"})

	f.setWord(t, "mode", "auto")
	for _, basis := range []string{"record", "no-record"} {
		f.setExtra(t, "mode", oldSince+`,"basis":"`+basis+`"`)
		wantLine(t, f.pass(t), map[string]any{"decision": "leave", "reason": "interactive", "answers": "[mode=auto]", "basis": basis, "mode_source": "niwa"}, "question", "command")
		if got := f.asked(t); fmt.Sprint(got) != "[mode]" {
			t.Errorf("basis %s: asked %v, want mode alone", basis, got)
		}
	}

	// The command's backend says a person set auto by hand: it wins.
	f.setExtra(t, "mode", oldSince+`,"basis":"hand"`)
	wantLine(t, f.pass(t), map[string]any{"decision": "would-act", "reason": "nobody-there", "answers": "[mode=auto leave-standing=go]", "basis": "hand", "mode_source": "workspace"})

	// The other direction: a hand-set auto stands against an interactive
	// answer whose basis isn't hand.
	f.facts.Mode.Value = observe.ModeAuto
	ownModeFacts(t, clidoc.ModeFact{Value: observe.ModeAuto, SetBy: clidoc.ModeSetByPerson, SetAt: "2020-01-01T00:00:00Z"})
	f.setWord(t, "mode", "interactive")
	f.setExtra(t, "mode", `,"basis":"no-record"`)
	wantLine(t, f.pass(t), map[string]any{"decision": "would-act", "reason": "nobody-there", "answers": "[mode=interactive leave-standing=go]", "mode_source": "niwa"})
}

// Under final_say an auto answer must say since when; one that doesn't, or
// whose since isn't an RFC 3339 time, is an answer niwa can't read.
func TestModeAnswerFinalSayAutoNeedsSince(t *testing.T) {
	f := newAnswerFixture(t, "")
	cmd := f.script(t, "word.sh", wordScript)
	f.writeConfig(t, modeFinalSay(cmd))
	f.setWord(t, "mode", "auto")
	for extra, detail := range map[string]string{
		"":                   "gives no since",
		`,"since":"tuesday"`: "since isn't an RFC 3339 time",
	} {
		f.setExtra(t, "mode", extra)
		line := f.pass(t)
		wantLine(t, line, map[string]any{"decision": "cant-tell", "reason": "answer-unreadable", "question": "mode", "command": cmd}, "mode_source")
		if d, _ := line["detail"].(string); !strings.Contains(d, detail) {
			t.Errorf("detail %q, want it to hold %q", d, detail)
		}
	}

	// Without final_say since isn't needed.
	f.writeConfig(t, answersTable("mode", cmd))
	f.setExtra(t, "mode", "")
	wantLine(t, f.pass(t), map[string]any{"decision": "would-act", "reason": "nobody-there"})
}

// Under final_say the dialog wait counts from the later of the dialog's
// first sighting and when the mode last turned auto: the answer's since (a
// future one reads as now), or niwa's own record's time where niwa's record
// decides. The time is kept as the session's auto_since.
func TestModeAnswerFinalSayWaitCountsFromAutoSince(t *testing.T) {
	f := newAnswerFixture(t, "")
	cmd := f.script(t, "word.sh", wordScript)
	f.writeConfig(t, modeFinalSay(cmd))
	f.setWord(t, "mode", "auto")

	// The dialog has stood past the wait, but the lease lapsed 5 minutes
	// ago.
	lapsed := f.now().Add(-5 * time.Minute)
	f.setExtra(t, "mode", `,"since":"`+lapsed.Format(time.RFC3339)+`","basis":"lease-lapsed"`)
	// The line names the command that made the session auto, though the
	// row it stopped at is a later one.
	wantLine(t, f.pass(t), map[string]any{"decision": "leave", "reason": "too-soon", "mode_source": "workspace", "question": "mode", "command": cmd, "answers": "[mode=auto]"})
	if st := f.state(t); !st.AutoSince.Equal(lapsed) {
		t.Errorf("auto_since %v, want %v", st.AutoSince, lapsed)
	}

	// A since in the future reads as now.
	f.setExtra(t, "mode", `,"since":"2030-01-01T00:00:00Z"`)
	passAt := f.now()
	wantLine(t, f.pass(t), map[string]any{"decision": "leave", "reason": "too-soon"})
	if st := f.state(t); !st.AutoSince.Equal(passAt) {
		t.Errorf("auto_since %v, want the pass's now %v", st.AutoSince, passAt)
	}

	// Long enough ago: the wait counts from the dialog again.
	f.setExtra(t, "mode", `,"since":"`+f.now().Add(-time.Hour).Format(time.RFC3339)+`"`)
	wantLine(t, f.pass(t), map[string]any{"decision": "would-act", "reason": "nobody-there", "question": "mode", "command": cmd})

	// own-record: niwa's own record decides, and its time counts.
	f.setWord(t, "mode", "own-record")
	f.setExtra(t, "mode", "")
	ownModeFacts(t, clidoc.ModeFact{Value: observe.ModeAuto, SetBy: clidoc.ModeSetByPerson, SetAt: f.now().Add(-3 * time.Minute).Format(time.RFC3339)})
	wantLine(t, f.pass(t), map[string]any{"decision": "leave", "reason": "too-soon", "mode_source": "niwa"})

	// Without final_say nothing moves the wait.
	f.writeConfig(t, answersTable("mode", cmd))
	f.setWord(t, "mode", "auto")
	f.setExtra(t, "mode", `,"since":"`+lapsed.Format(time.RFC3339)+`"`)
	wantLine(t, f.pass(t), map[string]any{"decision": "would-act", "reason": "nobody-there"}, "mode_source")
}

// An act's re-check under final_say refuses with mode-changed when the
// fresh answer says the mode turned auto later than the decision read.
func TestActModeRefusesWhenTheModeTurnedAutoLater(t *testing.T) {
	f := newAnswerFixture(t, "")
	cmd := f.script(t, "word.sh", wordScript)
	f.writeConfig(t, modeFinalSay(cmd))
	f.setWord(t, "mode", "auto")
	decided := f.now().Add(-time.Hour)
	f.setAutoSince(t, decided)
	m := observe.Marker{SessionID: answerTestSession, DispatchID: "d-answer-test", WorkspaceRoot: f.root, Instance: f.inst}

	f.setExtra(t, "mode", `,"since":"`+decided.Format(time.RFC3339)+`"`)
	if _, err := actMode(newActAnswerGate(f.home, false), m, observe.UnstickRequest{Class: f.class, CallID: answerTestCall}, f.now()); err != nil {
		t.Fatalf("the same since refused: %v", err)
	}

	f.setExtra(t, "mode", `,"since":"`+f.now().Add(-time.Minute).Format(time.RFC3339)+`"`)
	_, err := actMode(newActAnswerGate(f.home, false), m, observe.UnstickRequest{Class: f.class, CallID: answerTestCall}, f.now())
	var hr *retaskHookRefusal
	if !errors.As(err, &hr) || hr.Reason != string(observe.WhyModeChanged) || hr.Question != observe.QuestionMode || hr.Command != cmd {
		t.Fatalf("refusal %+v (%v)", hr, err)
	}
}

// Under final_say a mode an agent set gets no protection from the answer:
// an agent-set auto with the command answering interactive, basis activity,
// reads interactive and leaves the dialog standing, with mode_source
// workspace.
func TestModeAnswerFinalSayOverridesAnAgentSetRecord(t *testing.T) {
	f := newAnswerFixture(t, "")
	cmd := f.script(t, "word.sh", wordScript)
	f.writeConfig(t, modeFinalSay(cmd)+answersTable("leave_standing", cmd))
	f.setWord(t, "leave-standing", "go")
	ownModeFacts(t, clidoc.ModeFact{Value: observe.ModeAuto, SetBy: clidoc.ModeSetByAgent, SetAt: "2020-01-01T00:00:00Z",
		Attribution: &attribution.Attribution{Kind: attribution.Agent, Session: "0b000000-0000-4000-8000-00000000000b", Evidence: "agent ancestor"}})
	f.setWord(t, "mode", "interactive")
	f.setExtra(t, "mode", `,"basis":"activity"`)
	wantLine(t, f.pass(t), map[string]any{"decision": "leave", "reason": "interactive", "question": "mode", "command": cmd, "answers": "[mode=interactive]", "basis": "activity", "mode_source": "workspace"})
}

// Without final_say a mode command that fails or runs past its time records
// the answer gate's failure words as a can't tell: nothing acts, no attempt
// is counted and the dialog stays standing.
func TestModeAnswerFailureWithoutFinalSayCantTell(t *testing.T) {
	cases := []struct {
		name, script, reason string
		budget               time.Duration
	}{
		{"non-zero exit", "cat >/dev/null\necho 'koto: no anchor' >&2\nexit 3\n", "answer-failed", 0},
		{"past the budget", modeAnswerScript(`"answer":"auto"`), "answer-timeout", time.Millisecond},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.budget > 0 {
				prev := answerPassBudget
				answerPassBudget = c.budget
				t.Cleanup(func() { answerPassBudget = prev })
			}
			f := newAnswerFixture(t, "")
			cmd := f.script(t, "mode.sh", c.script)
			f.writeConfig(t, answersTable("mode", cmd))
			before := f.state(t)
			wantLine(t, f.pass(t), map[string]any{"session": answerTestSession, "decision": "cant-tell", "reason": c.reason, "question": "mode", "command": cmd, "attempts": 0})
			st := f.state(t)
			if st.Class != before.Class || !st.FirstSeen.Equal(before.FirstSeen) || st.Attempts != 0 || !st.InFlight.IsZero() {
				t.Errorf("the dialog's kept state moved: %+v", st)
			}
		})
	}
}

// Without final_say a mode answer's since is never read: one that isn't an
// RFC 3339 time, or isn't a string at all, is ignored as before.
func TestModeAnswerMalformedSinceWithoutFinalSayIsIgnored(t *testing.T) {
	f := newAnswerFixture(t, "")
	cmd := f.script(t, "word.sh", wordScript)
	f.writeConfig(t, answersTable("mode", cmd))
	f.setWord(t, "mode", "auto")
	for _, extra := range []string{`,"since":"tuesday"`, `,"since":42`} {
		f.setExtra(t, "mode", extra)
		wantLine(t, f.pass(t), map[string]any{"decision": "would-act", "reason": "nobody-there", "answers": "[mode=auto]"}, "mode_source")
	}
}

// Under final_say, where niwa's own auto record decides and its set time
// won't parse, the dialog wait can't be counted: the pass can't tell rather
// than count from no time at all.
func TestModeAnswerFinalSayUnparseableSetAtCantTell(t *testing.T) {
	f := newAnswerFixture(t, "")
	cmd := f.script(t, "word.sh", wordScript)
	f.writeConfig(t, modeFinalSay(cmd))
	f.setWord(t, "mode", "own-record")
	ownModeFacts(t, clidoc.ModeFact{Value: observe.ModeAuto, SetBy: clidoc.ModeSetByPerson, SetAt: "not a time"})
	line := f.pass(t)
	wantLine(t, line, map[string]any{"decision": "cant-tell", "reason": "mode-unreadable", "question": "mode", "command": cmd}, "mode_source")
	if st := f.state(t); st.Attempts != 0 || !st.InFlight.IsZero() || !st.AutoSince.IsZero() {
		t.Errorf("kept state %+v, want nothing acted and no auto_since", st)
	}
}

// Under final_say since is read on an auto answer only: an interactive
// answer with a malformed since still leaves the session as interactive.
func TestModeAnswerFinalSayIgnoresSinceOnInteractive(t *testing.T) {
	f := newAnswerFixture(t, "")
	cmd := f.script(t, "word.sh", wordScript)
	f.writeConfig(t, modeFinalSay(cmd))
	f.setWord(t, "mode", "interactive")
	for _, extra := range []string{`,"since":"tuesday"`, `,"since":42`} {
		f.setExtra(t, "mode", extra)
		wantLine(t, f.pass(t), map[string]any{"decision": "leave", "reason": "interactive", "mode_source": "workspace"})
	}
}

// Under final_say, where niwa's own auto record decides and it's a launch
// record written without a time (an older dispatch's), the dialog wait
// counts from the dialog's first sighting alone.
func TestModeAnswerFinalSayEmptySetAtCountsFromFirstSeen(t *testing.T) {
	f := newAnswerFixture(t, "")
	cmd := f.script(t, "word.sh", wordScript)
	f.writeConfig(t, modeFinalSay(cmd))
	f.setWord(t, "mode", "own-record")
	ownModeFacts(t, clidoc.ModeFact{Value: observe.ModeAuto, SetBy: clidoc.ModeSetByDispatch})
	wantLine(t, f.pass(t), map[string]any{"decision": "would-act", "reason": "nobody-there", "mode_source": "niwa"})
	if st := f.state(t); !st.AutoSince.IsZero() {
		t.Errorf("auto_since %v, want none", st.AutoSince)
	}
}
