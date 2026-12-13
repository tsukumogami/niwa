package observe

import (
	"context"
	"time"
)

// Alerting tells a person, over the route `niwa observe alert set` keeps,
// that a session the runner's listing shows waits on a permission prompt or
// a question dialog. It only ever tells: an alert carries no link and no
// action, and nothing here approves, answers or acts on a session.

// Alert is one message for the route. Title and Body are already cleaned and
// cut (alert_text.go); Kind says which message of a wait it is.
type Alert struct {
	Title string
	Body  string
	Kind  AlertKind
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
)

const (
	// AlertSendBudget is the most the send step adds to a pass, all sends
	// together.
	AlertSendBudget = 10 * time.Second
	// AlertSendMax is the most one send may take of what is left.
	AlertSendMax = 5 * time.Second
)

// AlertState is what the watcher keeps about one session's open wait: its
// identity (the class and, for a readable permission prompt, the pending
// call's id) and the times and counts of what was accepted. It holds nothing
// the session wrote.
type AlertState struct {
	Class  Class  `json:"class"`
	CallID string `json:"call_id,omitempty"`
	// FirstAlert is when the route accepted the wait's first alert; zero
	// while none was accepted.
	FirstAlert time.Time `json:"first_alert,omitzero"`
}

// alertDue is one send the planner found due.
type alertDue struct {
	session string
	kind    AlertKind
	class   Class
	callID  string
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

// planAlerts works out the sends due at now from the pass's entries and the
// kept state, and the state to keep. It is pure. A session on a wait class
// with no state kept for that wait, or whose first alert wasn't accepted, is
// owed a first alert.
func planAlerts(entries []alertEntry, kept map[string]AlertState, now time.Time) ([]alertDue, map[string]AlertState) {
	next := make(map[string]AlertState, len(kept))
	for id, st := range kept {
		next[id] = st
	}
	var due []alertDue
	for _, e := range entries {
		if !waitClass(e.class) {
			continue
		}
		st, ok := next[e.session]
		if !ok || st.Class != e.class || st.CallID != e.callID {
			st = AlertState{Class: e.class, CallID: e.callID}
			next[e.session] = st
		}
		if st.FirstAlert.IsZero() {
			due = append(due, alertDue{session: e.session, kind: AlertFirst, class: e.class, callID: e.callID})
		}
	}
	return due, next
}

// sendAlerts plans the pass's alerts and sends those due, under one
// AlertSendBudget for all of them and at most AlertSendMax each. An accepted
// send moves the kept state; one that isn't stays due for the next pass.
func (w *Watcher) sendAlerts(ctx context.Context, entries []passEntry, readings []Reading, readable bool, now time.Time) {
	if !readable {
		return
	}
	in := make([]alertEntry, len(entries))
	byID := make(map[string]int, len(entries))
	for i, e := range entries {
		in[i] = alertEntry{session: e.m.SessionID, class: readings[i].Class, callID: e.callID}
		byID[e.m.SessionID] = i
	}
	due, next := planAlerts(in, w.alerts, now)
	if len(due) == 0 {
		w.alerts = next
		return
	}
	// The route says whether text goes out. A route that can't be read
	// withholds it; its sends then come back credential-missing anyway.
	route, err := ReadAlertRoute(w.cfg.Home)
	withhold := err != nil || route.WithholdText
	ctx, cancel := context.WithTimeout(ctx, AlertSendBudget)
	defer cancel()
	for _, d := range due {
		if ctx.Err() != nil {
			break
		}
		var e passEntry
		if i, ok := byID[d.session]; ok {
			e = entries[i]
		}
		a := alertText(d, e, w.cfg.Host, withhold)
		sendCtx, cancelSend := context.WithTimeout(ctx, AlertSendMax)
		fault := w.cfg.Send(sendCtx, a)
		cancelSend()
		if fault != FaultNone {
			continue
		}
		st := next[d.session]
		if d.kind == AlertFirst {
			st.FirstAlert = now
		}
		next[d.session] = st
	}
	w.alerts = next
}
