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
}

// applyAnswer applies a pass verdict's hold changes to the session's state.
func (st *UnstickState) applyAnswer(v AnswerVerdict) {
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
