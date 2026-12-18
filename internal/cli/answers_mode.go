package cli

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/removal"
)

// The mode question: [session.answers.mode]. The removal rule's keep check
// reads its answer as the session's mode. For the observer's dialog handling
// it is asked by the answer gate after the table and can only hold a session
// back, unless the table sets final_say: then it is asked before niwa's own
// mode row (the pass and an act's re-checks) and its answer is the mode. With no mode command configured nothing here runs, and niwa's own
// record decides as it always has.
//
// The request carries niwa's own mode record and the latest person activity
// niwa read, so a command backed by another store can apply them before it
// answers. The activity is the person's alone: it is read with the
// session-state ledger, so a prompt niwa delivered (dispatch's first prompt,
// a retask, a continuation, a resume with a prompt, a wake) is never reported,
// and neither is a turn niwa can't attribute.

// The labels the mode request gives niwa's own record and activity.
const (
	modeLabelDispatch   = "dispatch"
	modeLabelModeSet    = "mode-set"
	modeLabelTranscript = "transcript"
)

// The origins of niwa's own mode record, as the mode request names them: the
// mode a session was launched with, or one set afterwards.
const (
	modeOriginLaunch = "launch"
	modeOriginHand   = "hand"
)

// maxModeWord bounds a mode answer's basis and holder.
const maxModeWord = 64

// modeRequest is the mode question's request. Dialog is the dialog the
// session stands on, null when the removal rule asks. Hold is always null.
// Record is niwa's own mode record, null when niwa holds none;
// RecordUnreadable says niwa's record is there but couldn't be read. Activity
// is when a person was last active, null when niwa read none.
type modeRequest struct {
	Schema           string               `json:"schema"`
	Question         string               `json:"question"`
	SessionID        string               `json:"session_id"`
	DispatchID       string               `json:"dispatch_id"`
	WorkspaceRoot    string               `json:"workspace_root"`
	Instance         string               `json:"instance"`
	Dialog           *answerRequestDialog `json:"dialog"`
	Hold             *answerRequestHold   `json:"hold"`
	Record           *modeRequestRecord   `json:"record"`
	RecordUnreadable bool                 `json:"record_unreadable,omitempty"`
	Activity         *modeRequestActivity `json:"activity"`
}

// modeRequestRecord is niwa's own mode record: the mode, its origin (launch
// for the dispatch mode, hand for a later change), who set it (person, agent,
// or unknown when niwa couldn't place the dispatcher), when, and a label.
type modeRequestRecord struct {
	Mode   string `json:"mode"`
	Origin string `json:"origin"`
	SetBy  string `json:"set_by"`
	SetAt  string `json:"set_at"`
	Label  string `json:"label"`
}

// modeRequestActivity is when a person was last active in the session.
type modeRequestActivity struct {
	At    string `json:"at"`
	Label string `json:"label"`
}

// modeRecordFor is the request's record for niwa's own mode fact f: nil when
// niwa recorded none or it can't be read, with unreadable true for the latter.
func modeRecordFor(f clidoc.ModeFact) (rec *modeRequestRecord, unreadable bool) {
	switch {
	case f.Unreadable:
		return nil, true
	case f.Value == "" || f.SetBy == clidoc.ModeSetByNotRecorded:
		return nil, false
	case f.SetBy == clidoc.ModeSetByDispatch:
		by := string(attribution.Unknown)
		if a := f.Attribution; a != nil && (a.Kind == attribution.Person || a.Kind == attribution.Agent) {
			by = string(a.Kind)
		}
		return &modeRequestRecord{Mode: f.Value, Origin: modeOriginLaunch, SetBy: by, SetAt: f.SetAt, Label: modeLabelDispatch}, false
	}
	return &modeRequestRecord{Mode: f.Value, Origin: modeOriginHand, SetBy: f.SetBy, SetAt: f.SetAt, Label: modeLabelModeSet}, false
}

// modeActivityFor is the request's activity for a: the person's last activity
// when niwa read one, nil otherwise. The last unattributed turn is never
// reported: niwa can't tell it was a person's.
func modeActivityFor(a clidoc.Activity) *modeRequestActivity {
	if a.State != clidoc.ActivityAt || a.At == "" {
		return nil
	}
	return &modeRequestActivity{At: a.At, Label: modeLabelTranscript}
}

// modeLabel reports whether a mode answer's basis or holder is left out (nil)
// or, when given, 1 to 64 characters from A-Z a-z 0-9 . _ : -. A given empty
// value isn't one.
func modeLabel(p *string) bool {
	if p == nil {
		return true
	}
	s := *p
	if s == "" || len(s) > maxModeWord {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '_', r == ':', r == '-':
		default:
			return false
		}
	}
	return true
}

// modeFailReason is the mode question's reason word for a run that settled
// nothing: the gate's leave words become the mode's can't tell words, since a
// mode command that can't answer leaves niwa unable to tell the mode. The
// cant-tell words (an unreadable answer) stay as they are.
func modeFailReason(why observe.DecisionReason) observe.DecisionReason {
	switch why {
	case observe.WhyAnswerFailed:
		return observe.WhyModeAnswerFailed
	case observe.WhyAnswerTimeout:
		return observe.WhyModeAnswerTimeout
	case observe.WhyAnswerUndecided:
		return observe.WhyModeAnswerUndecided
	}
	return why
}

// mode asks m's workspace's mode command about its session, standing on d
// (nil for the removal rule), and returns its answer. own reads niwa's own
// mode fact and activity for the request; it is called only when a command
// is configured. A workspace with no mode command answers not Configured:
// niwa's own record stands. One whose configuration can't be read may
// configure one, so niwa can't tell: the answer is a can't tell
// (answers-config-unreadable), which a removal keeps as could-not-check.
func (g *answerGate) mode(m observe.Marker, d *observe.Dialog, own func() (clidoc.ModeFact, clidoc.Activity)) observe.ModeAnswer {
	a, _ := g.modeVerdict(m, d, time.Now(), own)
	return a
}

// modeVerdict is mode as of now, with the verdict the run left: on a run
// that settled nothing it holds the leave that says why, as any question's
// does, and the answer's Fail is the same word.
//
// Under final_say it also applies niwa's own record: an answer whose basis
// isn't hand gives way to a record a person or agent set by hand (HandKept),
// an auto answer must give since, and AutoSince is when the mode last turned
// auto (the answer's since, a future one read as now, or the time on niwa's
// own record when niwa's record decides).
func (g *answerGate) modeVerdict(m observe.Marker, d *observe.Dialog, now time.Time, own func() (clidoc.ModeFact, clidoc.Activity)) (observe.ModeAnswer, observe.AnswerVerdict) {
	var v observe.AnswerVerdict
	l := g.load(m.WorkspaceRoot)
	if l.err != nil {
		return observe.ModeAnswer{Configured: true, Fail: observe.WhyAnswersConfigUnreadable, Detail: scrubGateText(l.err.Error(), maxAnswerReason)}, v
	}
	if !l.cfg.Mode.Configured() {
		return observe.ModeAnswer{}, v
	}
	c := l.cfg.Mode
	fact, act := own()
	callID := ""
	if d != nil {
		callID = d.CallID
	}
	a, ok := g.runRequest(&v, m, observe.QuestionMode, c, func(req answerRequest) any {
		mr := modeRequest{
			Schema: req.Schema, Question: req.Question, SessionID: req.SessionID,
			DispatchID: req.DispatchID, WorkspaceRoot: req.WorkspaceRoot, Instance: req.Instance,
			Activity: modeActivityFor(act),
		}
		if d != nil {
			mr.Dialog = &answerRequestDialog{Kind: d.Kind, CallID: d.CallID, FirstSeen: d.FirstSeen.UTC()}
		}
		mr.Record, mr.RecordUnreadable = modeRecordFor(fact)
		return mr
	}, callID)
	out := observe.ModeAnswer{Configured: true, FinalSay: c.FinalSay, Command: answerCommandName(c), Answers: v.Answers}
	if !ok {
		out.Fail, out.Detail = v.Reason, v.Detail
		return out, v
	}
	out.Mode, out.Basis, out.Holder = a.Answer, deref(a.Basis), deref(a.Holder)
	// final_say governs dialogs only: the removal rule (d nil) reads the
	// answer the same with or without it, and without it since is never
	// read, so an answer reads byte for byte as before.
	if !c.FinalSay || d == nil {
		return out, v
	}
	// since is read on an auto answer only: nothing else needs it, so an
	// interactive answer that gives a malformed one isn't refused for it.
	givesSince := len(a.Since) > 0 && string(a.Since) != "null"
	if out.Mode == observe.ModeAuto && !givesSince {
		out.Fail, out.Detail = observe.WhyAnswerUnreadable, "an auto answer gives no since, which a mode command with final_say must"
		return out, v
	}
	var since time.Time
	if out.Mode == observe.ModeAuto {
		var s string
		err := json.Unmarshal(a.Since, &s)
		at, perr := time.Parse(time.RFC3339, s)
		if err != nil || perr != nil {
			out.Fail, out.Detail = observe.WhyAnswerUnreadable, "a mode answer's since isn't an RFC 3339 time"
			return out, v
		}
		since = at
	}
	if out.Mode != observe.ModeOwnRecord && handSetFact(fact) && out.Basis != observe.ModeBasisHand {
		out.HandKept = true
	}
	switch {
	case out.Decides() && out.Mode == observe.ModeAuto:
		out.AutoSince = notAfter(since, now)
	case !out.Decides() && !fact.Unreadable && fact.Value == observe.ModeAuto:
		// niwa's own record decides an auto mode: its time starts the
		// wait. A time that won't parse leaves the wait unknown, so niwa
		// can't tell rather than count from nothing.
		// A launch record written without a time (an older dispatch's)
		// gives none: the wait counts from the dialog's first sighting.
		if fact.SetAt == "" {
			break
		}
		at, err := time.Parse(time.RFC3339, fact.SetAt)
		if err != nil {
			out.Fail, out.Detail = observe.WhyModeUnreadable, "niwa's mode record holds a set time that doesn't parse, so the dialog wait can't be counted"
			return out, v
		}
		out.AutoSince = notAfter(at, now)
	}
	return out, v
}

// notAfter is at, or now when at is later: a time in the future reads as now.
func notAfter(at, now time.Time) time.Time {
	if at.After(now) {
		return now.UTC()
	}
	return at.UTC()
}

// handSetFact reports whether niwa's own mode record was set by a person's
// hand after launch (niwa mode set, set_by person), the only record a
// command answer can't override. A set an agent made, by its setter or its
// attribution, isn't protected; a person's set with no attribution
// (unverified) is, the safer choice. The removal rule applies the same
// rule (removal.handSet).
func handSetFact(f clidoc.ModeFact) bool {
	if f.Unreadable || f.Value == "" || f.SetBy != clidoc.ModeSetByPerson {
		return false
	}
	return f.Attribution == nil || f.Attribution.Kind != attribution.Agent
}

// modeOwnFacts reads niwa's own mode fact and activity for m's session as of
// now, for a mode request. A session niwa can't resolve sends its record as
// unreadable and no activity. A variable so a test can supply them.
var modeOwnFacts = func(m observe.Marker, now time.Time) (clidoc.ModeFact, clidoc.Activity) {
	c, err := resolveDispatchedSession(m.WorkspaceRoot, verbObserve, m.SessionID)
	if err != nil || c.SessionID != m.SessionID {
		return clidoc.ModeFact{Unreadable: true}, clidoc.Activity{}
	}
	return sessionModeFact(c.WorkspaceRoot, c), sessionActivity(c, now)
}

// sessionMode asks the gate's mode command about m's session standing on d,
// with niwa's own facts read as of now.
func (g *answerGate) sessionMode(m observe.Marker, d *observe.Dialog, now time.Time) observe.ModeAnswer {
	a, _ := g.modeVerdict(m, d, now, func() (clidoc.ModeFact, clidoc.Activity) { return modeOwnFacts(m, now) })
	return a
}

// finalSayMode is a mode answer as the observer's dialog handling asks it
// before niwa's own mode row: only a mode command with final_say is asked
// there, and its failures are can't tells (modeFailReason). A workspace whose
// mode command has no final_say, or whose configuration can't be read,
// answers not Configured, so the answer gate asks after the table, as
// before.
func (g *answerGate) finalSayMode(m observe.Marker, d *observe.Dialog, now time.Time) observe.ModeAnswer {
	if l := g.load(m.WorkspaceRoot); l.err != nil || !l.cfg.Mode.Configured() || !l.cfg.Mode.FinalSay {
		return observe.ModeAnswer{}
	}
	a := g.sessionMode(m, d, now)
	a.Fail = modeFailReason(a.Fail)
	return a
}

// mode is Config.Mode: the pass's gate asks a mode command with final_say
// on the pass's budget, once for each session the pass decides about on a
// dialog.
func (a *observerAnswers) mode(m observe.Marker, d observe.Dialog, now time.Time) observe.ModeAnswer {
	if a.gate == nil {
		a.gate = newAnswerGate(a.home, answerPassBudget)
	}
	return a.gate.finalSayMode(m, &d, now)
}

// actMode asks the hook's gate the mode question about m's session, with its
// dialog's first-seen time read from the gate's home's unstick store, where
// the mode command has final_say. A workspace with no such command reads no
// state and answers not Configured, and its mode command, if any, is asked by
// the answer gate. A command that couldn't answer returns the refusal that
// stops the act, and so does an answer saying the mode turned auto later
// than the pass that decided the act read (mode-changed).
func actMode(g *answerGate, m observe.Marker, req observe.UnstickRequest, now time.Time) (observe.ModeAnswer, error) {
	if l := g.load(m.WorkspaceRoot); l.err != nil || !l.cfg.Mode.Configured() || !l.cfg.Mode.FinalSay {
		return observe.ModeAnswer{}, nil
	}
	st, err := observe.ReadUnstickState(g.home, m.SessionID)
	if err != nil {
		return observe.ModeAnswer{}, &retaskHookRefusal{Reason: string(observe.WhyAttemptsUnreadable), Detail: "the session's kept state couldn't be read for the workspace's mode command"}
	}
	d := observe.DialogFor(req.Class, req.CallID, st.FirstSeen)
	a := g.finalSayMode(m, &d, now)
	if a.Fail != "" {
		return a, &retaskHookRefusal{Reason: string(a.Fail), Detail: a.Detail, Answer: true, Question: observe.QuestionMode, Command: a.Command}
	}
	if a.AutoSince.After(st.AutoSince) {
		return a, &retaskHookRefusal{Reason: string(observe.WhyModeChanged), Detail: "the session turned auto at " + a.AutoSince.Format(time.RFC3339) + ", after the decision", Answer: true, Question: observe.QuestionMode, Command: a.Command}
	}
	return a, nil
}

// removalModeAnswer is the removal rule's form of a mode answer, asked at at:
// nil when no mode command is configured.
func removalModeAnswer(a observe.ModeAnswer, at time.Time) *removal.ModeAnswer {
	if !a.Configured {
		return nil
	}
	out := &removal.ModeAnswer{Mode: a.Mode, Basis: a.Basis, Holder: a.Holder, Command: a.Command, At: at}
	if a.Fail != "" {
		out.Mode = ""
		out.CantTell = string(a.Fail)
		if a.Detail != "" {
			out.CantTell += ": " + a.Detail
		}
	}
	return out
}

// workspaceModeCommand reports whether the workspace at root configures a
// mode command. A configuration that can't be read configures none, as the
// gate reads it.
func workspaceModeCommand(root string) bool {
	cfg, err := loadWorkspaceConfig(root)
	return err == nil && cfg.Session.Answers.Mode.Configured()
}

// modeAnswered is the last answer the workspace's mode command gave about
// sessionID, as the observer kept it under home: nil when configured is false
// (the workspace has no mode command) or no answer is kept.
func modeAnswered(home string, configured bool, sessionID string) *clidoc.ModeAnswered {
	if !configured {
		return nil
	}
	st, err := observe.ReadUnstickState(home, sessionID)
	if err != nil || st.ModeAnswer == nil {
		return nil
	}
	n := st.ModeAnswer
	return &clidoc.ModeAnswered{
		Answer: n.Answer, Basis: n.Basis, Holder: n.Holder, Source: n.Command,
		At: n.At.UTC().Format(time.RFC3339), CantTell: string(n.CantTell), Detail: n.Detail,
	}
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

// deref is *p, or "" when p is nil.
func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
