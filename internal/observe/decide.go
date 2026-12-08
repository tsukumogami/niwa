package observe

import "time"

// The observer decides, for every dispatched session a pass classes as
// standing on a dialog, whether the dialog should be got moving, and records
// the decision with its reason word on a decision line. The decision is a
// pure function of the session's facts, its kept state and the clock; it
// changes nothing. No acting function exists in this build, so the table's
// last row is always would-act, never act.

// Decision is what the observer decided for a session standing on a dialog.
type Decision string

// The decision words.
const (
	// DecisionLeave leaves the dialog standing for a reason the table names.
	DecisionLeave Decision = "leave"
	// DecisionCantTell leaves the dialog standing because a fact couldn't be
	// read; the observer decides again on the next pass.
	DecisionCantTell Decision = "cant-tell"
	// DecisionAct gets the session moving. Only a host that can act reaches
	// it; this build can't.
	DecisionAct Decision = "act"
	// DecisionWouldAct is where the observer would have acted, on a host
	// where acting is off.
	DecisionWouldAct Decision = "would-act"
)

// DecisionReason is the reason word a decision line carries.
type DecisionReason string

// The reason words the table gives, in its order. An unreadable fact names
// the first fact that couldn't be read, in the order mode, wait record,
// attempt count, person activity, dialog age.
const (
	WhyModeUnreadable     DecisionReason = "mode-unreadable"
	WhyHoldUnreadable     DecisionReason = "hold-unreadable"
	WhyAttemptsUnreadable DecisionReason = "attempts-unreadable"
	WhyActivityUnreadable DecisionReason = "activity-unreadable"
	WhyAgeUnknown         DecisionReason = "age-unknown"
	WhyInteractive        DecisionReason = "interactive"
	WhyHeld               DecisionReason = "held"
	WhyPersonActive       DecisionReason = "person-active"
	WhyTooSoon            DecisionReason = "too-soon"
	WhyNobodyThere        DecisionReason = "nobody-there"
)

// The modes a session's facts give.
const (
	ModeInteractive = "interactive"
	ModeAuto        = "auto"
)

const (
	// DialogWait is how long a dialog stands before the observer would get
	// it moving.
	DialogWait = 10 * time.Minute
	// PersonWindow is how recent a person's activity leaves a session alone.
	PersonWindow = 30 * time.Minute
)

// Fact is one fact about a session. OK false means it couldn't be read.
type Fact[T any] struct {
	Value T
	OK    bool
}

// SessionFacts are the facts the session-facts document gives for a session:
// its mode, whether it holds a wait record, and when a person was last active
// in it (the zero time, read, means no person has been). Package cli supplies
// them; the observer reads nothing of the kind itself.
type SessionFacts struct {
	Mode               Fact[string]
	Wait               Fact[bool]
	LastPersonActivity Fact[time.Time]
}

// DecideInput is everything a decision reads. FirstSeen is when the observer
// first classed the session as standing on this dialog, from its kept state;
// StateOK false means that state couldn't be read. QuestionPending says a
// question tool is among the calls pending with a permission prompt. CanAct
// is true only on a host that can act; nothing in this build sets it.
type DecideInput struct {
	Class           Class
	Facts           SessionFacts
	StateOK         bool
	FirstSeen       time.Time
	QuestionPending bool
	Now             time.Time
	CanAct          bool
}

// Decide runs the decision table in its order and returns the first row that
// applies.
func Decide(in DecideInput) (Decision, DecisionReason) {
	switch {
	case !in.Facts.Mode.OK:
		return DecisionCantTell, WhyModeUnreadable
	case !in.Facts.Wait.OK:
		return DecisionCantTell, WhyHoldUnreadable
	case !in.StateOK:
		return DecisionCantTell, WhyAttemptsUnreadable
	case !in.Facts.LastPersonActivity.OK:
		return DecisionCantTell, WhyActivityUnreadable
	case in.FirstSeen.IsZero():
		return DecisionCantTell, WhyAgeUnknown
	}
	if in.Facts.Mode.Value != ModeAuto {
		return DecisionLeave, WhyInteractive
	}
	if in.Facts.Wait.Value && (in.Class == ClassQuestionDialog || in.QuestionPending) {
		return DecisionLeave, WhyHeld
	}
	if at := in.Facts.LastPersonActivity.Value; !at.IsZero() && in.Now.Sub(at) < PersonWindow {
		return DecisionLeave, WhyPersonActive
	}
	if in.Now.Sub(in.FirstSeen) < DialogWait {
		return DecisionLeave, WhyTooSoon
	}
	if in.CanAct {
		return DecisionAct, WhyNobodyThere
	}
	return DecisionWouldAct, WhyNobodyThere
}

// standingOnDialog reports whether a class is one the observer decides for.
func standingOnDialog(c Class) bool {
	return c == ClassPermissionPrompt || c == ClassQuestionDialog
}
