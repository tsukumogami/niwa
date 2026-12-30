package cli

import (
	"strconv"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
)

// modeOwnFacts reads niwa's own mode fact and activity for m's session as of
// now, for a mode request. The activity holds only turns niwa found: an entry
// that may be a person's (countPossible) holds the session and isn't in it. A
// session niwa can't resolve sends its record as unreadable and no activity. A
// variable so a test can supply them.
var modeOwnFacts = func(m observe.Marker, now time.Time) (clidoc.ModeFact, clidoc.Activity) {
	c, ok := observedCandidate(m)
	if !ok {
		return clidoc.ModeFact{Unreadable: true}, clidoc.Activity{}
	}
	person, unattributed, _ := observedActivity(c, m, now, wakeOwed(m))
	return sessionlist.ModeFact(c.WorkspaceRoot, c), sessionlist.ActivityDoc(person, unattributed)
}

// mode is Config.Mode: the pass's gate asks a mode command with final_say
// on the pass's budget, once for each session the pass decides about on a
// dialog.
func (a *observerAnswers) mode(m observe.Marker, d observe.Dialog, now time.Time) observe.ModeAnswer {
	if a.gate == nil {
		a.gate = a.newGate()
	}
	return a.gate.FinalSayMode(m, &d, now)
}

// actMode asks the hook's gate the mode question about m's session, with its
// dialog's first-seen time read from the gate's home's unstick store, where
// the mode command has final_say. A workspace with no such command reads no
// state and answers not Configured, and its mode command, if any, is asked by
// the answer gate. A command that couldn't answer returns the refusal that
// stops the act, and so does an answer saying the mode turned auto later
// than the pass that decided the act read (mode-changed).
func actMode(g *removalpass.AnswerGate, m observe.Marker, req observe.UnstickRequest, now time.Time) (observe.ModeAnswer, error) {
	if l := g.Load(m.WorkspaceRoot); l.Err != nil || !l.Cfg.Mode.Configured() || !l.Cfg.Mode.FinalSay {
		return observe.ModeAnswer{}, nil
	}
	st, err := observe.ReadUnstickState(g.Home, m.SessionID)
	if err != nil {
		return observe.ModeAnswer{}, &retaskHookRefusal{Reason: string(observe.WhyAttemptsUnreadable), Detail: "the session's kept state couldn't be read for the workspace's mode command"}
	}
	d := observe.DialogFor(req.Class, req.CallID, st.FirstSeen)
	a := g.FinalSayMode(m, &d, now)
	if a.Fail != "" {
		return a, &retaskHookRefusal{Reason: string(a.Fail), Detail: a.Detail, Answer: true, Question: observe.QuestionMode, Command: a.Command}
	}
	if a.AutoSince.After(st.AutoSince) {
		return a, &retaskHookRefusal{Reason: string(observe.WhyModeChanged), Detail: "the session turned auto at " + a.AutoSince.Format(time.RFC3339) + ", after the decision", Answer: true, Question: observe.QuestionMode, Command: a.Command}
	}
	return a, nil
}

// modeAnsweredLine says what a kept mode answer is, for a line of text.
func modeAnsweredLine(a *clidoc.ModeAnswered) string {
	line := a.Answer
	if a.CantTell != "" {
		line = "can't tell (" + a.CantTell
		if a.Detail != "" {
			line += ": " + a.Detail
		}
		line += ")"
	} else {
		var notes []string
		if a.Basis != "" {
			notes = append(notes, "basis "+a.Basis)
		}
		if a.Holder != "" {
			notes = append(notes, "holder "+a.Holder)
		}
		if len(notes) > 0 {
			line += " (" + strings.Join(notes, ", ") + ")"
		}
	}
	return line + ", by " + strconv.Quote(a.Source) + " at " + a.At
}
