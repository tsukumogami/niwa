package observe

import "time"

// A workspace can point four of the observer's questions about a session at
// its own commands: mode, leave-standing, reason-gone and question-owner.
// Package cli runs the first three (Config.Answers) and question-owner
// (Config.Owner); this file holds what the watcher and the kept state
// know of them. An answer can only turn an act into a leave, or release a
// hold a command set earlier, so the table's own rows keep their meaning.

// The questions' names, as requests, answers and decision lines name them.
const (
	QuestionMode          = "mode"
	QuestionLeaveStanding = "leave-standing"
	QuestionReasonGone    = "reason-gone"
	// QuestionOwner asks, about an idle worker whose parent is gone for
	// good, whether its open questions are owned by anyone now (orphan.go).
	QuestionOwner = "question-owner"
	// QuestionNeeds asks for the open needs of a session standing on a
	// dialog (needs.go). Its answer is a list niwa matches itself, not an
	// answer word.
	QuestionNeeds = "needs"
	// QuestionWaits asks for a session's koto wait, koto's wait show v1
	// document (internal/wake.ReadWaits). The wake pass asks it, not the
	// observer.
	QuestionWaits = "waits"
)

// The dialog kinds a request names.
const (
	DialogPermission = "permission"
	DialogQuestion   = "question"
)

// Dialog is the dialog a session stands on, as a request names it: its kind,
// the pending call's id ("" when it couldn't be read) and when the observer
// first saw it.
type Dialog struct {
	Kind      string
	CallID    string
	FirstSeen time.Time
}

// DialogFor is the Dialog of a session standing on class's dialog.
func DialogFor(class Class, callID string, firstSeen time.Time) Dialog {
	kind := DialogPermission
	if class == ClassQuestionDialog {
		kind = DialogQuestion
	}
	return Dialog{Kind: kind, CallID: callID, FirstSeen: firstSeen}
}

// AnswerHold is a leave a leave-standing command gave for one dialog's call,
// kept until a command says its reason has gone, the dialog changes, or
// neither command is configured any more.
type AnswerHold struct {
	Question string    `json:"question"`
	Command  string    `json:"command"`
	Reason   string    `json:"reason"`
	CallID   string    `json:"call_id,omitempty"`
	Set      time.Time `json:"set"`
}

// AnswerRelease is the dialog whose hold a gone answer dropped: its call id,
// or its class and first-seen time when the call id couldn't be read. While
// it stands, leave-standing isn't asked again about that dialog.
type AnswerRelease struct {
	CallID    string    `json:"call_id,omitempty"`
	Class     Class     `json:"class,omitempty"`
	FirstSeen time.Time `json:"first_seen,omitzero"`
}

// AnswerVerdict is the answer gate's verdict on a session. Leave false
// carries on; Leave true doesn't act, and the decision is the one Reason's
// row gives (leave, or cant-tell for an unreadable answer or
// configuration). Question, Command and Detail name the answer that left.
// SetHold records a new hold and DropHold drops the kept one; Release also
// records the dialog as released, which a gone answer does and a removed
// command doesn't. Answers are the question=word pairs consulted.
type AnswerVerdict struct {
	Leave    bool
	Reason   DecisionReason
	Question string
	Command  string
	Detail   string
	SetHold  *AnswerHold
	DropHold bool
	Release  bool
	Answers  []string
	// Mode is the mode command's answer as the session's kept state
	// records it, nil when the gate didn't ask the mode question (no mode
	// command, or one with final_say, asked before the table instead).
	Mode *ModeNote
	// Skipped says the command wasn't started, because the time left
	// couldn't fit it. Reason is then answer-timeout.
	Skipped bool
}

// applyAnswer applies a pass verdict's hold changes to the session's state.
func (st *UnstickState) applyAnswer(v AnswerVerdict) {
	if v.Mode != nil {
		st.ModeAnswer = v.Mode
	}
	if v.DropHold {
		st.AnswerHold = nil
		if v.Release {
			st.AnswerReleased = &AnswerRelease{CallID: st.CallID}
			if st.CallID == "" {
				st.AnswerReleased.Class, st.AnswerReleased.FirstSeen = st.Class, st.FirstSeen
			}
		}
	}
	if v.SetHold != nil {
		h := *v.SetHold
		st.AnswerHold = &h
	}
}

// clearAnswers drops the dialog's call id, its hold and its release, as a
// session leaving its dialog does.
func (st *UnstickState) clearAnswers() {
	st.CallID, st.AnswerHold, st.AnswerReleased = "", nil, nil
}

// ModeAnswer is what a workspace's mode command said about a session.
// Configured false means the session's workspace configures no mode command,
// and niwa's own record stands exactly as before. The removal rule reads the
// answer as the session's mode (package removal). For a dialog, a mode table
// without final_say is asked by the answer gate after the table, and can only
// hold the session back. With FinalSay the command is asked before niwa's own
// mode row, and its answer is the session's mode in both directions:
// interactive leaves the session, auto lets the table go on even where niwa's
// own record says interactive. With Fail set the command couldn't answer (a
// non-zero exit, an answer that can't be read, a run past its time, or
// undecided), and Fail is the reason: under FinalSay the decision is
// cant-tell and the session is left as it is. Skipped says the command wasn't
// started at all, because the time left couldn't fit it; Fail is set then too.
//
// Basis and Holder are the answer's optional fields: why it answered so, and
// who holds the session. Answers are the question=word pairs read. HandKept
// says niwa's own record was set by hand and the answer, whose basis isn't
// hand, gives way to it. AutoSince is when the session's mode last turned
// auto, under FinalSay only: the answer's since, or niwa's own record's time
// when niwa's record decides; zero when the mode isn't auto.
type ModeAnswer struct {
	Configured bool
	FinalSay   bool
	Mode       string
	Basis      string
	Holder     string
	Command    string
	Fail       DecisionReason
	Skipped    bool
	Detail     string
	Answers    []string
	HandKept   bool
	AutoSince  time.Time
}

// The bases a mode answer can give that niwa reads itself. Any other basis is
// shown and goes through the rules for the mode answered.
const (
	// ModeBasisLease is an interactive answer a live lease gives: someone
	// holds the session (Holder names them).
	ModeBasisLease = "lease"
	// ModeBasisNoRecord is an interactive answer given only because the
	// command's backend holds no record of the session's mode: it reads
	// interactive for a dialog, but on its own keeps nothing.
	ModeBasisNoRecord = "no-record"
)

// ModeOwnRecord is the mode answer that defers to niwa: the command's
// backend isn't there, so niwa's own mode record decides for the session in
// this pass, exactly as with no mode command configured. It's no can't tell.
// Only the mode question takes it.
const ModeOwnRecord = "own-record"

// ModeBasisHand is the basis of an answer given because a person or agent set
// the mode by hand in the command's backend. Only such an answer overrides a
// niwa mode record set by hand.
const ModeBasisHand = "hand"

// The mode sources a decision line names under final_say (DecisionLine
// ModeSource): the workspace's mode command decided the mode, or niwa's own
// record did (own-record, or a record set by hand the answer gave way to).
const (
	ModeSourceWorkspace = "workspace"
	ModeSourceNiwa      = "niwa"
)

// Decides reports whether the answer is the session's mode: a mode command
// answered interactive or auto. An answer that deferred (own-record), gave way
// to a record set by hand (HandKept) or couldn't be given doesn't, and neither
// does no command.
func (a ModeAnswer) Decides() bool {
	return a.Configured && a.Fail == "" && a.Mode != ModeOwnRecord && !a.HandKept
}

// Note is the answer as the session's kept state records it, at at.
func (a ModeAnswer) Note(at time.Time) *ModeNote {
	return &ModeNote{
		At: at.UTC(), Command: a.Command, Answer: a.Mode, Basis: a.Basis, Holder: a.Holder,
		CantTell: a.Fail, Detail: a.Detail,
	}
}

// ModeNote is the last answer a workspace's mode command gave about a
// session, kept in its state so niwa's view of the session can show it: the
// answer, its basis and holder, the command as its source, and when it was
// asked; or, with CantTell set, why it couldn't answer.
type ModeNote struct {
	At       time.Time      `json:"at"`
	Command  string         `json:"command,omitempty"`
	Answer   string         `json:"answer,omitempty"`
	Basis    string         `json:"basis,omitempty"`
	Holder   string         `json:"holder,omitempty"`
	CantTell DecisionReason `json:"cant_tell,omitempty"`
	Detail   string         `json:"detail,omitempty"`
}
