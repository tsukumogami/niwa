package removal

import (
	"sort"
	"strconv"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
)

// The keeps the hold check derives from what a unit's sessions record: a
// session a person or a recorded choice made interactive, one that holds a
// wait record, and one a person typed in recently are in use, so the unit
// stays. A record that can't be read keeps too, so a read fault never lets a
// unit go. The facts are read by the caller and arrive on Unit.Sessions;
// every rule about which of them keep, and until when, is here.

const (
	// KeepReview is how long after a mode or a wait record was set a keep
	// for it is shown due, so a person looks at it again. Past it the keep
	// still keeps.
	KeepReview = 14 * 24 * time.Hour
	// ActivityWindow is how long after a person's last turn in a session
	// that turn keeps the unit. The keep ends with the window, so a dated
	// activity keep is never shown due; one with a time it can't trust (see
	// activityKeeps and datedKeep) has no date and is due at once.
	ActivityWindow = 72 * time.Hour
	// AnswerReview is how long after a workspace's mode command answered
	// for a session (or couldn't) a keep that answer gave is looked at
	// again. The answer is asked afresh at every removal, so the date only
	// says when the reading that kept the unit is stale.
	AnswerReview = time.Hour
	// futureSlack is how far past Now a recorded time may sit before it is
	// read as untrustworthy rather than as clock skew.
	futureSlack = 5 * time.Minute
)

// The mode words a session's facts carry, as niwa records them.
const (
	modeInteractive      = "interactive"
	modeSetByNotRecorded = "not-recorded"
	modeSetByPerson      = "person"
	modeSetByAgent       = "agent"
)

// SessionFacts is what the caller read about one session mapped to a unit.
type SessionFacts struct {
	// ID is the session id.
	ID string
	// Deleted is true when the session was deleted: a Claude Code session
	// whose job entry is plainly gone. A deleted session's facts never keep,
	// but for OwedWake. The caller must never set it for Codex, whose deletion
	// niwa can't tell from idleness; this package trusts the flag as given.
	Deleted bool
	// Mode is the session's current mode.
	Mode SessionMode
	// Wait is the session's wait record.
	Wait SessionWait
	// Activity is when a person last typed in the session or answered one of
	// its prompts. Zero when there was none or it isn't known.
	Activity time.Time
	// UnattributedActivity is when the session's last unattributed turn was:
	// a human-labelled turn a resume started, which niwa can't tell from a
	// person's. It keeps the unit and voids a mark exactly as Activity does.
	// Zero when there was none or it isn't known.
	UnattributedActivity time.Time
	// UncountedActivity is the latest time a person may have been active in
	// an entry niwa can't count: one that can't be read, that has no usable
	// time, that a ledger entry claimed too long after niwa sent its prompt, or
	// that records a slash command or a compaction a person may have asked
	// for. It keeps the unit and voids a mark as UnattributedActivity
	// does. Zero when there is no such entry newer than Activity.
	UncountedActivity time.Time
	// UnattributedUnreadable is true when the last unattributed turn sits
	// among turns niwa can't tell apart (ambiguous-claim): a resume followed
	// closely by another human-labelled turn. Before the resume was claimed
	// that later turn read as a person's and kept the unit, so this keeps,
	// with no date. An unattributed turn unknown for any other reason keeps
	// nothing, as the person's activity doesn't.
	UnattributedUnreadable bool
	// Apart is what the four activity facts above are without the turns the
	// caller proved an identified agent session sent, nil when it proved none.
	// Only the keep goes by it: the turns still happened, so they void a mark
	// and count as the session's latest as before.
	Apart *ActivityFacts
	// KotoWait is what the workspace's waits command said about the
	// session's koto wait. The zero value is no wait, or none asked.
	KotoWait KotoWait
	// OwedWake is the wake niwa owes the session, which it stopped in the
	// middle of its work. It keeps a deleted session's unit too: the work is
	// unfinished either way.
	OwedWake OwedWake
}

// OwedWakeState is what the session watcher's records and the transcript say
// about a session niwa stopped.
type OwedWakeState int

const (
	// OwedWakeNone is a session niwa didn't stop, or one that had a turn
	// since. It keeps nothing.
	OwedWakeNone OwedWakeState = iota
	// OwedWakePending is a session niwa still means to wake.
	OwedWakePending
	// OwedWakeDropped is one niwa gave up on waking.
	OwedWakeDropped
	// OwedWakeCantTell is a reading that settled nothing. It keeps the unit,
	// so a read fault never lets one go.
	OwedWakeCantTell
)

// OwedWake is a wake niwa owes a session as the removal keep reads it.
type OwedWake struct {
	State OwedWakeState
	// StoppedAt is when niwa stopped the session, for a pending or a dropped
	// wake.
	StoppedAt time.Time
	// Reason says why it can't be told. For a pending or a dropped wake it
	// stands in for the usual words, when they claim more than the mark shows or
	// something a person can repair may show that the wake is over.
	Reason string
	// Repair is whether Reason names something a person can repair, after which
	// the next look can tell.
	Repair bool
}

// KotoWaitState is what a waits read said about a session.
type KotoWaitState int

const (
	// KotoWaitNone is no wait in effect, or a workspace that configures no
	// waits command, so nothing was asked. It keeps nothing.
	KotoWaitNone KotoWaitState = iota
	// KotoWaitInEffect is a wait in effect: it keeps the unit whatever its
	// items say.
	KotoWaitInEffect
	// KotoWaitCantTell is a read that settled nothing. It keeps the unit,
	// so a read fault never lets one go.
	KotoWaitCantTell
)

// KotoWait is a session's koto wait as the removal keep reads it. The caller
// asked the workspace's waits command; the dates are parsed here by the
// caller so a keep is judged only on times.
type KotoWait struct {
	State KotoWaitState
	// WaitID is the wait's id, for a wait in effect.
	WaitID string
	// HasTime is true when the wait has a time item. TimeAt is the earliest
	// time item's time that parsed, and TimeBad is true when any time item's
	// time didn't parse. Either way the wait's date then comes from its time
	// items: a TimeBad wait has no date and is due at once, whatever TimeAt
	// holds, since the item that didn't parse may be the earliest.
	HasTime bool
	TimeAt  time.Time
	TimeBad bool
	// RecordedAt is when koto recorded the wait, zero when it's missing or
	// didn't parse. A wait with no time item is dated from it.
	RecordedAt time.Time
	// Reason says why a read can't be told; AskedAt is when it was asked.
	Reason  string
	AskedAt time.Time
}

// LatestActivity is the latest of the session's person activity, its last
// unattributed turn and its last uncounted entry: the time a mark is voided
// after. Zero when none is known.
func (s SessionFacts) LatestActivity() time.Time {
	latest := s.LatestTurn()
	if s.UncountedActivity.After(latest) {
		latest = s.UncountedActivity
	}
	return latest
}

// LatestTurn is the later of the session's person activity and its last
// unattributed turn: the time a keep record's hold ends after. The uncounted
// entry is left out, since its time is only the latest it may have been
// written. That is the cautious one for keeping a unit or voiding a mark, but
// here it would end protection somebody asked for on a doubt.
func (s SessionFacts) LatestTurn() time.Time {
	if s.UnattributedActivity.After(s.Activity) {
		return s.UnattributedActivity
	}
	return s.Activity
}

// SessionMode is a session's current mode: its value, who set it and when.
type SessionMode struct {
	// Value is "interactive" or "auto".
	Value string
	// SetBy is "dispatch", "person", "agent" or "not-recorded".
	SetBy string
	// SetAt is when it was set: for "dispatch", the launch record's write
	// time. Zero when it isn't known.
	SetAt time.Time
	// Attribution is who set it, as niwa placed them; nil when the record
	// holds none. A person's mode with none was recorded before niwa placed
	// callers: it keeps as a person's, and its line says "unverified".
	Attribution *attribution.Attribution
	// Unreadable is true when the record that holds the mode is there but
	// can't be read. Value is then empty.
	Unreadable bool
	// Answer is what the workspace's mode command said about the session,
	// nil when the workspace configures none. When it is set, it is the
	// session's mode and niwa's own record above keeps nothing, unless it
	// is ModeOwnRecord, which leaves niwa's record to decide.
	Answer *ModeAnswer
}

// ModeAnswer is a workspace mode command's answer about a session, asked
// when the removal read the session's facts.
type ModeAnswer struct {
	// Mode is "interactive", "auto" or ModeOwnRecord; empty when CantTell
	// is set.
	Mode string
	// Basis is why the command answered so, empty when it gave none.
	// "lease" (someone holds the session) and "no-record" (the command's
	// backend holds no record) are read here; any other basis keeps as the
	// mode answered does.
	Basis string
	// Holder names who holds the session, empty when the answer gave none.
	Holder string
	// Command is the command, as a line names it.
	Command string
	// CantTell says why the command couldn't answer: a reason word, then
	// its detail. Empty when it answered.
	CantTell string
	// At is when it was asked.
	At time.Time
}

// The mode answer's bases this package reads.
const (
	modeBasisHand     = "hand"
	modeBasisLease    = "lease"
	modeBasisActivity = "activity"
	modeBasisNoRecord = "no-record"
)

// ModeOwnRecord is the answer a mode command gives to defer to niwa: the
// keep check then reads niwa's own record, as if no command answered.
const ModeOwnRecord = "own-record"

// SessionWait is a session's wait record: a session waiting on a person.
type SessionWait struct {
	// Present is true when the session holds a readable wait record.
	Present bool
	// Reason is the record's reason, scrubbed as niwa's readers scrub it.
	Reason string
	// SetAt is when the record was set. Zero when it isn't known.
	SetAt time.Time
	// Unreadable is true when a wait record is there but can't be read.
	Unreadable bool
	// Refused, with Unreadable, is the launch store's refusal when niwa
	// won't read the directory the record would be in: it names the
	// directory and how to clear it.
	Refused string
}

// ActivityFacts is a session's four activity facts, under the names and with
// the meanings they have on SessionFacts.
type ActivityFacts struct {
	Activity               time.Time
	UnattributedActivity   time.Time
	UncountedActivity      time.Time
	UnattributedUnreadable bool
}

// SessionKeeps is the hold checks sessions' facts give at now, the same ones
// the rule's hold check adds for them. The pass's re-read before removal uses
// it to see a fact set after the rule read the facts.
func SessionKeeps(sessions []SessionFacts, now time.Time) []Check {
	keeps := sessionKeeps(Unit{Sessions: sessions}, Policy{Now: now})
	for i := range keeps {
		keeps[i].Name = CheckHold
	}
	return keeps
}

// sessionKeeps is the unit's keeps from its sessions' facts, by session id,
// and for each session in the order owed wake, mode, wait, activity,
// unattributed turn, uncounted entry, unreadable unattributed turn, unreadable
// records. A session niwa stopped and still owes a wake, or gave up on waking,
// keeps the unit, and so does one niwa can't tell that about, deleted or not.
// Beyond that a deleted session keeps nothing. A session whose mode is
// interactive keeps the unit, unless nobody recorded the choice (set by
// "not-recorded"); so does one holding a wait record, one a person was active
// in within ActivityWindow, one with an unattributed turn within it, one with
// an entry niwa can't count that may be a person's within it, one whose
// unattributed turn can't be told apart from the turns around it, and one
// whose mode or wait record can't be read. When the workspace configures a
// mode command, its answer (SessionMode.Answer) takes the place of niwa's own
// mode record in the same mode check (see answerKeep), and niwa's record isn't
// read for it, with three exceptions. An own-record answer defers: niwa's own
// record decides, as with no command. A record set by hand stands against any
// answer whose basis isn't hand, when a person set it (handSet). And a record
// niwa can't read still keeps unless the answer has a real basis (hand, lease
// or activity). The activity keeps go by the facts without an agent's own
// turns when the caller has them (Apart).
func sessionKeeps(u Unit, p Policy) []Check {
	sessions := append([]SessionFacts(nil), u.Sessions...)
	sort.SliceStable(sessions, func(i, j int) bool { return sessions[i].ID < sessions[j].ID })
	var keeps []Check
	for _, s := range sessions {
		held := "held by session " + s.ID + ": "
		// A fact that can't be read found nothing, so its keep doesn't
		// say "held by".
		unread := "session " + s.ID + ": "
		switch w := s.OwedWake; w.State {
		case OwedWakePending:
			why := "niwa stopped it and still owes it a wake"
			if w.Reason != "" {
				why = w.Reason
			}
			keeps = append(keeps, datedKeep(held+why, w.StoppedAt, KeepReview, p.Now))
		case OwedWakeDropped:
			why := "niwa stopped it in the middle of its work and gave up on waking it"
			if w.Reason != "" {
				why = w.Reason
			}
			keeps = append(keeps, datedKeep(held+why, w.StoppedAt, KeepReview, p.Now))
		case OwedWakeCantTell:
			keeps = append(keeps, undatedKeep(unread+w.Reason))
		}
		if s.Deleted {
			continue
		}
		answer := s.Mode.Answer
		if answer != nil && answer.Mode == ModeOwnRecord {
			// The command deferred: niwa's own record decides, exactly as
			// with no command configured.
			answer = nil
		}
		if answer != nil && answer.CantTell == "" && handSet(s.Mode) && answer.Basis != modeBasisHand {
			// A mode set by hand stands against any answer but one that
			// says a later hand set it (basis hand).
			answer = nil
		}
		if a := answer; a != nil {
			// A workspace's mode command answers for the session: its
			// answer is the mode, in place of niwa's own record.
			if k, ok := answerKeep(s.ID, a, p.Now); ok {
				keeps = append(keeps, k)
			}
		} else if m := s.Mode; m.Value == modeInteractive && m.SetBy != modeSetByNotRecorded {
			keeps = append(keeps, datedKeep(held+"mode interactive, "+modeSetter(m), m.SetAt, KeepReview, p.Now))
		}
		if w := s.Wait; w.Present {
			keeps = append(keeps, datedKeep(held+"waiting on a person: "+strconv.Quote(w.Reason), w.SetAt, KeepReview, p.Now))
		}
		if a := s.Apart; a != nil {
			s.Activity, s.UnattributedActivity = a.Activity, a.UnattributedActivity
			s.UncountedActivity, s.UnattributedUnreadable = a.UncountedActivity, a.UnattributedUnreadable
		}
		if a := s.Activity; activityKeeps(a, p.Now) {
			keeps = append(keeps, datedKeep(held+"a person was active at "+a.UTC().Format(time.RFC3339), a, ActivityWindow, p.Now))
		}
		if a := s.UnattributedActivity; activityKeeps(a, p.Now) {
			keeps = append(keeps, datedKeep(held+"an unattributed turn at "+a.UTC().Format(time.RFC3339), a, ActivityWindow, p.Now))
		}
		// A turn the two lines above date, or the undated keep below covers,
		// isn't said twice.
		if a := s.UncountedActivity; !s.UnattributedUnreadable && a.After(s.Activity) && a.After(s.UnattributedActivity) && activityKeeps(a, p.Now) {
			keeps = append(keeps, datedKeep(held+"an entry niwa can't count may be a person's, written by "+a.UTC().Format(time.RFC3339), a, ActivityWindow, p.Now))
		}
		if s.UnattributedUnreadable {
			keeps = append(keeps, undatedKeep(unread+"its unattributed turn can't be read"))
		}
		// A read fault never lets a unit go: only an answer with a real
		// basis of its own stands in for a record niwa can't read.
		if s.Mode.Unreadable && !realBasis(answer) {
			keeps = append(keeps, undatedKeep(unread+"its mode record can't be read"))
		}
		switch {
		case s.Wait.Unreadable && s.Wait.Refused != "":
			keeps = append(keeps, undatedKeep(unread+"its wait record can't be read: "+s.Wait.Refused))
		case s.Wait.Unreadable:
			keeps = append(keeps, undatedKeep(unread+"its wait record can't be read"))
		}
		if k, ok := kotoWaitKeep(s.ID, s.KotoWait, p.WaitKeep, p.Now); ok {
			keeps = append(keeps, k)
		}
	}
	return keeps
}

// kotoWaitKeep is the keep a session's koto wait gives, ok false when it
// gives none. A wait in effect keeps whatever its items say, so the wake
// pass has an instance to send the turn into. Its date is fixed by the wait,
// never by the time of the reap, so the keep comes due: the earliest time
// item's time when the wait has one, and otherwise the wait's recorded time
// plus keep (KeepReview when keep is zero). A date that can't be read gives
// none, and the keep is due at once. A read that settled nothing keeps as
// could not check, looked at again AnswerReview after the ask, as the mode
// command's can't-tell keep is.
func kotoWaitKeep(id string, w KotoWait, keep time.Duration, now time.Time) (Check, bool) {
	switch w.State {
	case KotoWaitInEffect:
		evidence := "held by session " + id + ": waits on koto (" + w.WaitID + ")"
		if w.HasTime {
			if w.TimeBad {
				return fixedKeep(evidence, time.Time{}, now), true
			}
			return fixedKeep(evidence, w.TimeAt, now), true
		}
		if keep <= 0 {
			keep = KeepReview
		}
		return datedKeep(evidence, w.RecordedAt, keep, now), true
	case KotoWaitCantTell:
		c := datedKeep("session "+id+": its koto wait can't be read ("+w.Reason+")", w.AskedAt, AnswerReview, now)
		c.Class = KeepCouldNotCheck
		return c, true
	}
	return Check{}, false
}

// fixedKeep is a held keep looked at again at review itself, a date a fact
// fixed ahead of time (a koto wait's time item), so a review in the future
// is trusted, unlike datedKeep's set time. A zero review, or a zero now,
// gives no date and the keep is due at once. The evidence says the same in
// words, as datedKeep's does.
func fixedKeep(evidence string, review, now time.Time) Check {
	c := Check{Class: KeepHeld, Evidence: evidence}
	if review.IsZero() || now.IsZero() {
		c.Due = true
		c.Evidence += "; no date to look again, due"
		return c
	}
	c.Review = review.UTC()
	c.Due = now.After(c.Review)
	c.Evidence += "; look again " + c.Review.Format(time.RFC3339)
	if c.Due {
		c.Evidence += ", due"
	}
	return c
}

// answerKeep is the mode keep a workspace mode command's answer gives, ok
// false when it gives none. A command that couldn't answer keeps, since
// niwa can't tell the session's mode, dated AnswerReview after the ask. An
// interactive answer keeps, except one whose basis is no-record alone: the
// command's backend holds no record, which reads interactive for a dialog but
// isn't a reason to keep a unit. A live lease keeps until AnswerReview after
// the ask; a lease that has lapsed isn't answered as a lease, so it keeps
// nothing on its own. Every other basis keeps as niwa's own interactive mode
// does, for KeepReview. An auto answer keeps nothing.
func answerKeep(id string, a *ModeAnswer, now time.Time) (Check, bool) {
	source := "the mode command " + strconv.Quote(a.Command)
	if a.CantTell != "" {
		c := datedKeep("session "+id+": can't tell its mode: "+source+" couldn't answer ("+a.CantTell+")", a.At, AnswerReview, now)
		c.Class = KeepCouldNotCheck
		return c, true
	}
	if a.Mode != modeInteractive {
		return Check{}, false
	}
	held := "held by session " + id + ": mode interactive, answered by " + source
	switch a.Basis {
	case modeBasisNoRecord:
		return Check{}, false
	case modeBasisLease:
		ev := held + " (a live lease"
		if a.Holder != "" {
			ev += " held by " + a.Holder
		}
		return datedKeep(ev+")", a.At, AnswerReview, now), true
	case "":
		return datedKeep(held, a.At, KeepReview, now), true
	}
	ev := held + " (basis " + a.Basis
	if a.Holder != "" {
		ev += ", holder " + a.Holder
	}
	return datedKeep(ev+")", a.At, KeepReview, now), true
}

// modeSetter says who set a mode, for a keep line: the agent session an
// agent's attribution names, and "unverified" on a person's mode recorded
// without an attribution.
func modeSetter(m SessionMode) string {
	switch a := m.Attribution; {
	case m.SetBy == modeSetByAgent && a != nil && a.Identified():
		return "set by agent " + a.Session
	case m.SetBy == modeSetByPerson && a == nil:
		return "set by person, unverified"
	}
	return "set by " + m.SetBy
}

// activityKeeps reports whether a person's activity at a keeps the unit at
// now: while now is within ActivityWindow of it. A time more than
// futureSlack past now keeps (datedKeep then gives it no date), so a
// future-dated time is put in front of a person rather than trusted, and with
// a zero now every activity keeps, since it would keep at some time.
func activityKeeps(a, now time.Time) bool {
	if a.IsZero() {
		return false
	}
	return now.IsZero() || !now.After(a.Add(ActivityWindow))
}

// undatedKeep is a keep whose fact couldn't be read: there is no date to look
// again, so it is due at once.
func undatedKeep(evidence string) Check {
	return Check{Class: KeepCouldNotCheck, Evidence: evidence + "; no date to look again, due", Due: true}
}

// datedKeep is a keep whose fact was recorded at set, looked at again span
// later. A set time that is zero, or more than futureSlack past now, can't
// come from niwa's own writers, so it gives no date and the keep is due at
// once, as is every keep when now is zero. The evidence says the same in
// words.
func datedKeep(evidence string, set time.Time, span time.Duration, now time.Time) Check {
	c := Check{Class: KeepHeld, Evidence: evidence}
	if set.IsZero() || now.IsZero() || set.After(now.Add(futureSlack)) {
		c.Due = true
		c.Evidence += "; no date to look again, due"
		return c
	}
	c.Review = set.Add(span).UTC()
	c.Due = now.After(c.Review)
	c.Evidence += "; look again " + c.Review.Format(time.RFC3339)
	if c.Due {
		c.Evidence += ", due"
	}
	return c
}

// handSet reports whether niwa's own mode record was set by a person's hand
// (niwa mode set, set_by person), the only record a command answer can't
// override. A set an agent made, by its setter or by its attribution, isn't
// protected: an agent that switches itself to auto still reads interactive
// while the command's backend says someone's there. A person's set with no
// attribution (unverified) keeps the protection, the safer choice.
func handSet(m SessionMode) bool {
	if m.Unreadable || m.Value == "" || m.SetBy != modeSetByPerson {
		return false
	}
	return m.Attribution == nil || m.Attribution.Kind != attribution.Agent
}

// realBasis reports whether a is an answer with a basis of its own: a hand
// set, a live lease or a person's activity in the command's backend. Only
// such an answer stands in for a mode record niwa can't read.
func realBasis(a *ModeAnswer) bool {
	if a == nil || a.CantTell != "" {
		return false
	}
	switch a.Basis {
	case modeBasisHand, modeBasisLease, modeBasisActivity:
		return true
	}
	return false
}
