package observe

import (
	"context"
	"fmt"
	"slices"
	"time"
)

// The orphan path decides, for a dispatched worker a pass classes as a turn
// that ended with nothing waiting on a person (ClassTurnEndedIdle), whether
// the session it sent a question up to is gone and nothing above it is left
// to own the question. Its strongest result is would-act / orphaned: the
// observer records what it would tell the worker and tells it nothing. No
// function here sends, wakes or stops a session, and nothing in the pass
// calls ReturnDelivery; the acting path implements it when it returns.
//
// Three facts have to hold, read in this order, each only when the one
// before it holds:
//
//  1. niwa's own record: the worker's parent, from its dispatch lineage, has
//     had no job entry for at least OrphanWait (Config.Parent);
//  2. the workspace's question-owner command, the [session.answers]
//     contract's fourth question, answers that the worker's open questions
//     are owned by nobody (Config.Owner);
//  3. niwa's own record again: no session above the parent still has a job
//     entry, or couldn't be read (Config.Ancestors).
//
// With no question-owner command configured, as in a workspace without
// koto, niwa holds no record of a question and leaves every worker alone.

// OrphanWait is how long the parent's job entry has to be absent before the
// parent counts as gone for good: five passes at the default interval, the
// same wait a dialog gets.
const OrphanWait = 10 * time.Minute

// Presence is what a session's job entry says about whether the session
// still exists. Package cli maps the job store's reading onto it.
type Presence int

const (
	// PresenceUnknown is an entry that couldn't be read, or a jobs root that
	// couldn't be listed or doesn't exist.
	PresenceUnknown Presence = iota
	// PresencePresent is an entry that reads and names the session.
	PresencePresent
	// PresenceAbsent is a jobs root that was listed and holds no entry for
	// the session.
	PresenceAbsent
)

// ParentFacts is what niwa's record says about a worker's parent. OK false
// means the worker's lineage couldn't be read. SessionID is "" when the
// lineage names no parent niwa can check: no link, a link whose source isn't
// observed or keyed, or a parent that isn't a Claude session. Presence is the
// parent's job entry.
type ParentFacts struct {
	OK        bool
	SessionID string
	Presence  Presence
}

// AncestorFacts is the walk of niwa's lineage above a worker's parent. Live
// names the first session above it whose job entry is present; Unknown the
// first that couldn't be read or isn't a Claude session, or "walk" when the
// walk itself couldn't finish. Both empty means every session above the
// parent is gone, or there is none.
type AncestorFacts struct {
	Live    string
	Unknown string
}

// AncestorWalk is the Unknown an AncestorFacts carries when the walk couldn't
// finish: a lineage that couldn't be read, a cycle, or too many levels.
const AncestorWalk = "walk"

// The question-owner command's answer words.
const (
	OwnerOrphaned  = "orphaned"
	OwnerOwned     = "owned"
	OwnerNone      = "none"
	OwnerUndecided = "undecided"
)

// OwnerAnswer is what the workspace's question-owner command said about a
// worker's open questions. Answer is the word for a run that answered.
// Identities are the questions whose owner line has ended, for orphaned, and
// Owners the sessions koto would reach, for owned. Fail is the contract's
// reason word for a run that settled nothing (answer-failed, answer-timeout,
// answer-undecided, answer-unreadable, answers-config-unreadable) or
// question-owner-unconfigured, and Command and Detail say which command and
// why. Answers are the question=word pairs read.
type OwnerAnswer struct {
	Answer     string
	Identities []string
	Owners     []string
	Fail       DecisionReason
	Command    string
	Detail     string
	Answers    []string
}

// The orphan path's reason words.
const (
	WhyLineageUnreadable         DecisionReason = "lineage-unreadable"
	WhyParentUnknown             DecisionReason = "parent-unknown"
	WhyParentLive                DecisionReason = "parent-live"
	WhyParentCantTell            DecisionReason = "parent-cant-tell"
	WhyParentGoneWaiting         DecisionReason = "parent-gone-waiting"
	WhyQuestionOwnerUnconfigured DecisionReason = "question-owner-unconfigured"
	WhyNoOpenQuestion            DecisionReason = "no-open-question"
	WhyOwnerLive                 DecisionReason = "owner-live"
	WhyAncestorLive              DecisionReason = "ancestor-live"
	WhyAncestorCantTell          DecisionReason = "ancestor-cant-tell"
	WhyOrphaned                  DecisionReason = "orphaned"
	WhyStateUnreadable           DecisionReason = "state-unreadable"
)

// OrphanReturnMessage is the one message the orphan path would send a
// worker. Nothing in it is filled in per worker, so no text a workspace
// command returned can reach the worker.
const OrphanReturnMessage = "This turn was started by niwa, not by a person. " +
	"The session you sent your question to is gone, and no session above it is left to own the question. " +
	"The decision is yours again. " +
	"Read the question back from where you recorded it. " +
	"Decide it within your own authority and carry on, or record it as open to a person and ask it. " +
	"Nothing was answered, approved or withdrawn on your behalf."

// MessageOrphanReturn is OrphanReturnMessage's name, which a decision line
// and a ReturnRequest carry in place of its text.
const MessageOrphanReturn = "orphan-return"

// ReturnMessage is the text of the message named name. Any name but a
// message niwa defines is refused, so a delivery can only send niwa's own
// fixed words.
func ReturnMessage(name string) (string, error) {
	if name == MessageOrphanReturn {
		return OrphanReturnMessage, nil
	}
	return "", fmt.Errorf("%q names no message niwa sends", name)
}

// ReturnRequest is what the observer would hand a delivery for a worker it
// decided would-act / orphaned: the parent that's gone, when its job entry
// was first seen absent, the questions the workspace's command named, and
// the message's name. A would-send line is rendered from it.
type ReturnRequest struct {
	Parent     string
	GoneSince  time.Time
	Identities []string
	Message    string
}

// ReturnResult is what a delivery reports: whether the message reached the
// worker, and the word that says how it went (retask's state word, or a
// refusal word).
type ReturnResult struct {
	Delivered bool
	Outcome   string
}

// ReturnDelivery delivers a ReturnRequest to m's session. Nothing implements
// or calls it yet: the observer records only. The acting path implements it
// when it returns, together with the gates sending needs (the act's limits,
// the person-activity window, the authority check, a re-read of every fact
// just before the send) and the record of what was told.
type ReturnDelivery interface {
	DeliverReturn(ctx context.Context, m Marker, req ReturnRequest) ReturnResult
}

// OrphanNote is what a worker's kept state remembers of the orphan path: the
// last decision written for it, with its reason, parent and identities, and
// when the parent's job entry was first seen absent.
type OrphanNote struct {
	Decision   Decision       `json:"decision"`
	Reason     DecisionReason `json:"reason"`
	Parent     string         `json:"parent,omitempty"`
	GoneSince  time.Time      `json:"parent_gone_since,omitzero"`
	Identities []string       `json:"identities,omitempty"`
}

// OrphanInput is what DecideOrphan reads. Parent is niwa's record of the
// worker's parent, and Kept the worker's note (nil when it has none). Owner
// asks the workspace's question-owner command about the parent; nil reads as
// question-owner-unconfigured. Ancestors walks niwa's lineage above the
// parent; nil reads as a walk that couldn't finish. Neither is called unless
// every fact before it holds.
type OrphanInput struct {
	Parent    ParentFacts
	Kept      *OrphanNote
	Now       time.Time
	Owner     func(parent string, goneSince time.Time) OwnerAnswer
	Ancestors func(parent string) AncestorFacts
}

// OrphanResult is DecideOrphan's result: the decision and reason, the parent
// and when it was first seen gone, and what the line names. Request is set
// only for would-act / orphaned. Asked says the question-owner command was
// consulted, and Question, Command and Detail name its run when it settled
// nothing.
type OrphanResult struct {
	Decision   Decision
	Reason     DecisionReason
	Parent     string
	GoneSince  time.Time
	Identities []string
	Owners     []string
	Ancestor   string
	Asked      bool
	Question   string
	Command    string
	Detail     string
	Answers    []string
	Request    *ReturnRequest
}

// DecideOrphan decides about one idle worker. It changes nothing; the
// functions it calls only read.
func DecideOrphan(in OrphanInput) OrphanResult {
	var goneSince time.Time
	if in.Kept != nil && in.Kept.Parent == in.Parent.SessionID {
		goneSince = in.Kept.GoneSince
	}
	r := OrphanResult{Parent: in.Parent.SessionID}
	switch {
	case !in.Parent.OK:
		r.Decision, r.Reason, r.Parent = DecisionCantTell, WhyLineageUnreadable, ""
		if in.Kept != nil {
			r.Parent, r.GoneSince = in.Kept.Parent, in.Kept.GoneSince
		}
		return r
	case in.Parent.SessionID == "":
		r.Decision, r.Reason = DecisionLeave, WhyParentUnknown
		return r
	}
	switch in.Parent.Presence {
	case PresencePresent:
		r.Decision, r.Reason = DecisionLeave, WhyParentLive
		return r
	case PresenceAbsent:
		if goneSince.IsZero() || goneSince.After(in.Now) {
			goneSince = in.Now
		}
		r.GoneSince = goneSince
		if in.Now.Sub(goneSince) < OrphanWait {
			r.Decision, r.Reason = DecisionLeave, WhyParentGoneWaiting
			return r
		}
	default:
		r.Decision, r.Reason, r.GoneSince = DecisionCantTell, WhyParentCantTell, goneSince
		return r
	}

	if in.Owner == nil {
		r.Decision, r.Reason = DecisionLeave, WhyQuestionOwnerUnconfigured
		return r
	}
	a := in.Owner(r.Parent, goneSince)
	r.Asked, r.Answers = true, a.Answers
	if a.Fail != "" {
		r.Decision, r.Reason = refusalDecision(a.Fail), a.Fail
		if a.Fail != WhyQuestionOwnerUnconfigured {
			r.Question, r.Command, r.Detail = QuestionOwner, a.Command, a.Detail
		}
		return r
	}
	switch a.Answer {
	case OwnerNone:
		r.Decision, r.Reason = DecisionLeave, WhyNoOpenQuestion
		return r
	case OwnerOwned:
		r.Decision, r.Reason, r.Owners = DecisionLeave, WhyOwnerLive, slices.Clone(a.Owners)
		return r
	case OwnerOrphaned:
	default:
		r.Decision, r.Reason = DecisionCantTell, WhyAnswerUnreadable
		r.Question, r.Command, r.Detail = QuestionOwner, a.Command, fmt.Sprintf("%q is not an answer %s takes", a.Answer, QuestionOwner)
		return r
	}

	walk := AncestorFacts{Unknown: AncestorWalk}
	if in.Ancestors != nil {
		walk = in.Ancestors(r.Parent)
	}
	switch {
	case walk.Live != "":
		r.Decision, r.Reason, r.Ancestor = DecisionLeave, WhyAncestorLive, walk.Live
		return r
	case walk.Unknown != "":
		r.Decision, r.Reason, r.Ancestor = DecisionCantTell, WhyAncestorCantTell, walk.Unknown
		return r
	}
	req := ReturnRequest{Parent: r.Parent, GoneSince: goneSince, Identities: slices.Clone(a.Identities), Message: MessageOrphanReturn}
	r.Decision, r.Reason, r.Identities, r.Request = DecisionWouldAct, WhyOrphaned, req.Identities, &req
	return r
}

// quiet reports whether a result is an idle worker's normal state, which
// writes no line and keeps no note: a parent still there, or none niwa can
// check.
func (r OrphanResult) quiet() bool {
	return r.Reason == WhyParentLive || r.Reason == WhyParentUnknown
}

// note is the note a result leaves, nil for a quiet one.
func (r OrphanResult) note() *OrphanNote {
	if r.quiet() {
		return nil
	}
	return &OrphanNote{Decision: r.Decision, Reason: r.Reason, Parent: r.Parent, GoneSince: r.GoneSince.UTC(), Identities: slices.Clone(r.Identities)}
}

// changedFrom reports whether a result differs from the kept note in what a
// line says: its decision, reason, parent or identities. No note reads as a
// quiet result.
func (r OrphanResult) changedFrom(kept *OrphanNote) bool {
	if kept == nil {
		return !r.quiet()
	}
	return r.Decision != kept.Decision || r.Reason != kept.Reason || r.Parent != kept.Parent || !slices.Equal(r.Identities, kept.Identities)
}

// line is the decision line a result writes.
func (r OrphanResult) line(m Marker, attempts int, now time.Time) DecisionLine {
	l := DecisionLine{
		T:          now,
		Kind:       kindDecision,
		Session:    m.SessionID,
		Class:      ClassTurnEndedIdle,
		Decision:   r.Decision,
		Reason:     r.Reason,
		Attempts:   attempts,
		Parent:     r.Parent,
		Owners:     r.Owners,
		Ancestor:   r.Ancestor,
		Question:   r.Question,
		Command:    r.Command,
		Detail:     r.Detail,
		Answers:    r.Answers,
		Identities: r.Identities,
	}
	if r.Request != nil {
		l.Parent, l.Message, l.Identities = r.Request.Parent, r.Request.Message, r.Request.Identities
	}
	return l
}
