package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/observe"
)

// askBringBack asks f's workspace's mode command about a stop the way a new
// pass would.
func (f *answerFixture) askBringBack(finalSay bool) observe.ModeAnswer {
	a := &observerAnswers{home: f.home}
	m := observe.Marker{SessionID: answerTestSession, DispatchID: "d-answer-test", WorkspaceRoot: f.root, Instance: f.inst}
	return a.bringBackMode(m, finalSay, f.now())
}

// A mode command is asked about a stop with a null dialog, and only the
// question its table answers: before the decision with final_say, after it
// without.
func TestBringBackModeAsksTheCommandWithNoDialog(t *testing.T) {
	for _, final := range []bool{true, false} {
		f := newAnswerFixture(t, "")
		cmd := f.script(t, "mode.sh", modeAnswerScript(`"answer":"auto"`+oldSince))
		table := answersTable("mode", cmd)
		if final {
			table = modeFinalSay(cmd)
		}
		f.writeConfig(t, table)
		if a := f.askBringBack(!final); a.Configured {
			t.Errorf("final_say %v answered the other question: %+v", final, a)
		}
		asked := filepath.Join(f.root, ".niwa", "answers", "last-mode.json")
		if _, err := os.Stat(asked); !os.IsNotExist(err) {
			t.Fatalf("final_say %v ran the command for the other question (%v)", final, err)
		}
		if a := f.askBringBack(final); !a.Configured || a.FinalSay != final || a.Mode != observe.ModeAuto || a.Fail != "" || a.Command != cmd {
			t.Errorf("final_say %v answered %+v", final, a)
		}
		data, err := os.ReadFile(asked)
		if err != nil {
			t.Fatal(err)
		}
		var req map[string]any
		if err := json.Unmarshal(data, &req); err != nil {
			t.Fatalf("%v: %s", err, data)
		}
		if d, there := req["dialog"]; !there || d != nil || req["question"] != "mode" || req["session_id"] != answerTestSession {
			t.Errorf("final_say %v sent %s, want the mode question with a null dialog", final, data)
		}
	}
}

// A command that can't answer about a stop gives the word it gives about a
// dialog.
func TestBringBackModeNamesWhyNobodyAnswered(t *testing.T) {
	for name, tc := range map[string]struct {
		script string
		want   observe.DecisionReason
		budget time.Duration
	}{
		"a failure":              {"cat >/dev/null\nexit 3\n", observe.WhyAnswerFailed, 0},
		"no JSON":                {"cat >/dev/null\necho no\n", observe.WhyAnswerUnreadable, 0},
		"undecided":              {modeAnswerScript(`"answer":"undecided"`), observe.WhyAnswerUndecided, 0},
		"the pass's time was up": {modeAnswerScript(`"answer":"auto"` + oldSince), observe.WhyAnswerTimeout, time.Nanosecond},
	} {
		for _, final := range []bool{true, false} {
			t.Run(name, func(t *testing.T) {
				if tc.budget > 0 {
					prev := answerPassBudget
					answerPassBudget = tc.budget
					t.Cleanup(func() { answerPassBudget = prev })
				}
				f := newAnswerFixture(t, "")
				cmd := f.script(t, "mode.sh", tc.script)
				table := answersTable("mode", cmd)
				if final {
					table = modeFinalSay(cmd)
				}
				f.writeConfig(t, table)
				if a := f.askBringBack(final); !a.Configured || a.Fail != tc.want || a.Mode != "" {
					t.Errorf("final_say %v: %+v, want %s", final, a, tc.want)
				}
			})
		}
	}
}

// A workspace with no mode command answers neither question. One whose
// configuration can't be read may have one, which keeps a session down only
// where a command without final_say is asked.
func TestBringBackModeWithNoCommandToAsk(t *testing.T) {
	f := newAnswerFixture(t, "")
	for _, final := range []bool{true, false} {
		if a := f.askBringBack(final); a.Configured {
			t.Errorf("no command, final_say %v: %+v", final, a)
		}
	}
	f.writeConfig(t, "[session.answers.mode\n")
	if a := f.askBringBack(true); a.Configured {
		t.Errorf("an unreadable configuration answered before the decision: %+v", a)
	}
	if a := f.askBringBack(false); !a.Configured || a.Fail != observe.WhyAnswersConfigUnreadable {
		t.Errorf("an unreadable configuration after the decision: %+v", a)
	}
}
