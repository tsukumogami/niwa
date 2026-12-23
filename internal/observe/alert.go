package observe

import (
	"context"
	"fmt"
	"sort"
	"time"
)

// Alerting tells a person, over the route `niwa observe alert set` keeps,
// that a session the runner's listing shows waits on a permission prompt or
// a question dialog. It only ever tells: an alert carries no link and no
// action, and nothing here approves, answers or acts on a session.
//
// A wait is one session's stand on one prompt or dialog: its class and, for
// a permission prompt whose pending call was read, the call's id. A wait
// gets one first alert, a repeat at 15, 30 and 45 minutes from that alert
// while it lasts, and one cleared message when it ends, sent only when its
// first alert went out. Each open wait's state lives in the alert store
// (alert_store.go), so a restarted watcher picks it up where it was.

// Alert is one message for the route. Title and Body are already cleaned and
// cut (alert_text.go); Kind says which message of a wait it is.
type Alert struct {
	Title string
	Body  string
	Kind  AlertKind
	// Withheld says the alert was built with no session text. The sender
	// reads the route again and refuses an alert that isn't withheld when
	// the route now withholds text, so text built under an older route
	// never goes out under one that says to withhold it.
	Withheld bool
}

// AlertKind is which message of a wait an alert is.
type AlertKind string

const (
	AlertFirst   AlertKind = "first"
	AlertRepeat  AlertKind = "repeat"
	AlertCleared AlertKind = "cleared"
	AlertTest    AlertKind = "test"
)

// Fault is how a send went: "" when the route accepted it, or one of the
// four kinds a failed send is reduced to before anything is logged, so no
// error text (which can hold the topic URL) ever reaches the log.
type Fault string

const (
	FaultNone              Fault = ""
	FaultUnreachable       Fault = "unreachable"
	FaultRefused           Fault = "refused"
	FaultTimedOut          Fault = "timed-out"
	FaultCredentialMissing Fault = "credential-missing"
	// FaultRouteChanged is an alert built with session text refused because
	// the route now withholds it. It stays due and is built again, withheld,
	// on the next pass.
	FaultRouteChanged Fault = "route-changed"
)

const (
	// AlertSendBudget is the most the send step adds to a pass, all sends
	// together.
	AlertSendBudget = 10 * time.Second
	// AlertSendMax is the most one send may take of what is left.
	AlertSendMax = 5 * time.Second
	// AlertRepeatEvery is the time between a wait's repeats, counted from its
	// first accepted alert.
	AlertRepeatEvery = 15 * time.Minute
	// AlertRepeats is how many repeats a wait gets at most.
	AlertRepeats = 3
)

// AlertState is what the watcher keeps about one session's wait: its
// identity, when its first alert was accepted, how many repeats were, and
// whether a cleared message is owed. It holds nothing the session wrote.
type AlertState struct {
	Schema string `json:"schema"`
	Class  Class  `json:"class"`
	CallID string `json:"call_id,omitempty"`
	// FirstAlert is when the route accepted the wait's first alert; zero
	// while none was accepted.
	FirstAlert time.Time `json:"first_alert,omitzero"`
	Repeats    int       `json:"repeats,omitempty"`
	// ClearOwed says the wait ended after its first alert went out, and the
	// cleared message hasn't been accepted yet.
	ClearOwed bool `json:"clear_owed,omitempty"`
}

// alertDue is one send the planner found due.
type alertDue struct {
	session string
	kind    AlertKind
	class   Class
	callID  string
	// repeats is the repeat count an accepted repeat moves the state to.
	repeats int
}

// alertEntry is what the planner reads of one session in a pass.
type alertEntry struct {
	session string
	class   Class
	callID  string
}

// waitClass reports whether class is one a person is alerted about.
func waitClass(class Class) bool {
	return class == ClassPermissionPrompt || class == ClassQuestionDialog
}

// sameWait reports whether a pass's reading continues the kept wait st: the
// same class, and the same pending call unless either side couldn't read
// the call's id.
func sameWait(st AlertState, class Class, callID string) bool {
	if st.Class != class {
		return false
	}
	return st.CallID == "" || callID == "" || st.CallID == callID
}

// planAlerts works out the sends due at now from a pass whose listing was
// readable, and the state to keep. It is pure.
//
// For each entry:
//   - can't tell holds the wait as it is: it doesn't say the wait ended, and
//     a repeat that falls due meanwhile waits for a pass that sees the wait;
//   - a wait class continuing the kept wait owes a first alert until one is
//     accepted, then a repeat once each AlertRepeatEvery has passed since it,
//     at most AlertRepeats, and one repeat however many fell due at once;
//   - a wait class that is a different wait (a new class, or a new pending
//     call) starts a new wait in place of the kept one, with no cleared
//     message for the one it replaces;
//   - any other class ends the kept wait.
//
// A kept session the pass didn't read at all has ended its wait too. An
// ended wait whose first alert went out owes a cleared message; one whose
// didn't is dropped. Sends are ordered cleared, first, repeat.
func planAlerts(entries []alertEntry, kept map[string]AlertState, now time.Time) ([]alertDue, map[string]AlertState) {
	next := make(map[string]AlertState, len(kept))
	for id, st := range kept {
		next[id] = st
	}
	end := func(id string) {
		st, ok := next[id]
		switch {
		case !ok || st.ClearOwed:
		case st.FirstAlert.IsZero():
			delete(next, id)
		default:
			st.ClearOwed = true
			next[id] = st
		}
	}
	seen := make(map[string]bool, len(entries))
	var firsts, repeats []alertDue
	for _, e := range entries {
		seen[e.session] = true
		switch {
		case e.class == ClassCantTell:
			continue
		case !waitClass(e.class):
			end(e.session)
			continue
		}
		st, ok := next[e.session]
		if !ok || st.ClearOwed || !sameWait(st, e.class, e.callID) {
			st = AlertState{Schema: AlertStateSchema, Class: e.class, CallID: e.callID}
		} else if st.CallID == "" {
			st.CallID = e.callID
		}
		next[e.session] = st
		d := alertDue{session: e.session, class: st.Class, callID: st.CallID}
		if st.FirstAlert.IsZero() {
			d.kind = AlertFirst
			firsts = append(firsts, d)
			continue
		}
		slots := int(now.Sub(st.FirstAlert) / AlertRepeatEvery)
		if slots > AlertRepeats {
			slots = AlertRepeats
		}
		if slots > st.Repeats {
			d.kind, d.repeats = AlertRepeat, slots
			repeats = append(repeats, d)
		}
	}
	for id := range kept {
		if !seen[id] {
			end(id)
		}
	}
	var clears []alertDue
	for id, st := range next {
		if st.ClearOwed {
			clears = append(clears, alertDue{session: id, kind: AlertCleared, class: st.Class, callID: st.CallID})
		}
	}
	sort.Slice(clears, func(i, j int) bool { return clears[i].session < clears[j].session })
	due := append(clears, firsts...)
	return append(due, repeats...), next
}

// accept moves st for an accepted send d at now. It reports false when the
// state is to be dropped.
func accept(st AlertState, d alertDue, now time.Time) (AlertState, bool) {
	switch d.kind {
	case AlertFirst:
		st.FirstAlert = now
	case AlertRepeat:
		st.Repeats = d.repeats
	case AlertCleared:
		return st, false
	}
	return st, true
}

// sendAlerts plans the pass's alerts and sends those due, under one
// AlertSendBudget for all of them and at most AlertSendMax each. An accepted
// send moves the kept state; one that isn't stays due for the next pass. A
// pass whose listing couldn't be read changes nothing: it can't tell a wait
// that ended from one it didn't see. Each accepted send's state is written
// before the next send; the rest of what the plan changed is written after
// the last.
func (w *Watcher) sendAlerts(ctx context.Context, entries []passEntry, readings []Reading, readable bool, now time.Time) {
	if !readable {
		return
	}
	if !w.alertsLoaded {
		kept, bad := ReadAlertStates(w.cfg.Home)
		for _, err := range bad {
			w.reportFault("alert", "store", fmt.Sprintf("an alert state couldn't be read: %v", err))
		}
		w.alerts, w.alertsLoaded = kept, true
	}
	in := make([]alertEntry, len(entries))
	byID := make(map[string]int, len(entries))
	for i, e := range entries {
		in[i] = alertEntry{session: e.m.SessionID, class: DecidedClass(readings[i]), callID: e.callID}
		byID[e.m.SessionID] = i
	}
	due, next := planAlerts(in, w.alerts, now)
	if len(due) > 0 {
		// The route says whether text goes out. A route that can't be read
		// withholds it; its sends then come back credential-missing anyway.
		route, err := ReadAlertRoute(w.cfg.Home)
		withhold := err != nil || route.WithholdText
		budget, each := w.alertBudget, w.alertSendMax
		if budget == 0 {
			budget, each = AlertSendBudget, AlertSendMax
		}
		ctx, cancel := context.WithTimeout(ctx, budget)
		defer cancel()
		for _, d := range due {
			if ctx.Err() != nil {
				break
			}
			var e passEntry
			if i, ok := byID[d.session]; ok {
				e = entries[i]
			}
			e.pending = &w.pending
			a := alertText(d, e, w.cfg.Host, withhold)
			sendCtx, cancelSend := context.WithTimeout(ctx, each)
			fault := w.cfg.Send(sendCtx, a)
			cancelSend()
			if fault != FaultNone {
				// The kind only: a send's own error can carry the topic
				// URL, so none reaches the log.
				w.reportFault("alert", string(fault), fmt.Sprintf("an alert couldn't be sent: %s; it is sent again on a later pass", fault))
				if fault != FaultRefused {
					// The route itself is down: the sends after this one
					// would meet the same fault, so they wait for the next
					// pass.
					break
				}
				continue
			}
			st, keep := accept(next[d.session], d, now)
			if keep {
				next[d.session] = st
			} else {
				delete(next, d.session)
			}
			// Kept before the next send, so a watcher killed mid-step
			// never sends an accepted alert again.
			w.storeAlert(d.session, st, keep)
		}
	}
	w.storeAlerts(next)
}

// storeAlert writes the state of one session whose send was just accepted,
// or removes it when the wait is over, and keeps that as stored.
func (w *Watcher) storeAlert(id string, st AlertState, keep bool) {
	if !keep {
		if err := RemoveAlertState(w.cfg.Home, id); err != nil {
			w.reportFault("alert", "store", fmt.Sprintf("an alert state couldn't be removed: %v", err))
		}
		delete(w.alerts, id)
		return
	}
	if err := WriteAlertState(w.cfg.Home, id, st); err != nil {
		w.reportFault("alert", "store", fmt.Sprintf("an alert state couldn't be written: %v", err))
	}
	if w.alerts == nil {
		w.alerts = map[string]AlertState{}
	}
	w.alerts[id] = st
}

// storeAlerts writes every state that changed from the kept one and removes
// every one that went, then keeps next. A state that can't be written or
// removed is reported once, and stays as the pass left it in memory.
func (w *Watcher) storeAlerts(next map[string]AlertState) {
	for id, st := range next {
		if old, ok := w.alerts[id]; ok && old == st {
			continue
		}
		if err := WriteAlertState(w.cfg.Home, id, st); err != nil {
			w.reportFault("alert", "store", fmt.Sprintf("an alert state couldn't be written: %v", err))
		}
	}
	for id := range w.alerts {
		if _, ok := next[id]; ok {
			continue
		}
		if err := RemoveAlertState(w.cfg.Home, id); err != nil {
			w.reportFault("alert", "store", fmt.Sprintf("an alert state couldn't be removed: %v", err))
		}
	}
	w.alerts = next
}
