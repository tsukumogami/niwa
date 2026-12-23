// Package wake holds the wake pass's own parts: the reader of a session's koto
// wait, the per-session wake record, the host switch, the wake log and the
// turn a wake sends. None of it reads koto or runs a command: the waits
// document reaches it through the workspace's [session.answers.waits]
// command, which niwa's answers runner runs.
package wake

import (
	"bytes"
	"encoding/json"
	"io"
	"regexp"
	"time"
)

// MaxWaitsDocument bounds the waits document a command prints. A larger one
// can't be told.
const MaxWaitsDocument = 64 << 10

// AnswerKind is what a waits read says about a session.
type AnswerKind int

const (
	// CantTell is a read that settles nothing. It is never read as no wait.
	CantTell AnswerKind = iota
	// NoWait is a session with no wait in effect: none was recorded, or the
	// last one ended.
	NoWait
	// InEffect is a session with a wait in effect that niwa can trust.
	InEffect
)

// Item is one item of a wait in effect, as niwa reads it. Met is true only
// when the read says the item came true: koto's own met for the kinds it
// decides (time, need, session). Every other kind reads as not met here. A
// checks item is decided by the wake pass, which reads the pull request on
// the forge, never here: ReadWaits leaves it not met, so a reader that never
// goes to the forge (the removal keep) never counts one as met.
type Item struct {
	Kind     string
	At       string   // a time item's RFC 3339 time
	Needs    []string // a need item's need identities
	Sessions []string // a session item's session names
	Ref      string   // a checks item's pull request URL, as printed
	Checks   []string // a checks item's check names, as printed
	Task     string   // a task item's label, as printed
	Met      bool
	// Done is koto's met for a task item: true only when the document says
	// so. A task item never counts as met for a wake, but one not done keeps
	// a live session from being stopped, since the stop would end the task.
	Done bool
	// Pull is a checks item's pull request, set only by the wake pass once
	// it has validated Ref; zero otherwise. The turn names a checks item
	// from Pull alone.
	Pull PullCoords
}

// PullCoords are a pull request's validated coordinates.
type PullCoords struct {
	Owner  string
	Repo   string
	Number int
}

// Answer is a waits read.
type Answer struct {
	Kind AnswerKind
	// Reason says why a read can't be told; empty otherwise.
	Reason string
	// WaitID is the wait's id, set for a wait in effect.
	WaitID string
	// Items are the wait's items, set for a wait in effect.
	Items []Item
	// RecordedAt is the wait's recorded_at as the document gives it, set for
	// a wait in effect; empty when the key is missing or not a string. The
	// removal keep dates a wait with no time item from it.
	RecordedAt string
}

// MetItems are the items of a that came true.
func (a Answer) MetItems() []Item {
	var out []Item
	for _, it := range a.Items {
		if it.Met {
			out = append(out, it)
		}
	}
	return out
}

// The activity hook words a wait in effect must carry to be trusted.
const (
	activitySeen = "seen"
	activityHost = "host"
	// hostEnder is the program whose host-recorded wait niwa trusts: one it
	// recorded itself.
	hostEnder = "niwa"
)

// waitIDPattern is the shape of a wait id niwa carries into a record, a
// log line and a turn: koto's ids are w-<hex>.
var waitIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// ValidWaitID reports whether id may name a wait in a record, a log line or a
// turn.
func ValidWaitID(id string) bool { return waitIDPattern.MatchString(id) }

// waitsDoc is the part of koto's wait show v1 document niwa reads. Raw fields
// tell a null from a missing key and from a value of the wrong kind.
type waitsDoc struct {
	V       json.RawMessage `json:"v"`
	Error   json.RawMessage `json:"error"`
	Session json.RawMessage `json:"session"`
	Wait    json.RawMessage `json:"wait"`
}

// anchorPrefix starts the name of the koto anchor niwa opens for a review
// session: anchor-<the session's id>.
const anchorPrefix = "anchor-"

type waitDoc struct {
	ID             *string         `json:"id"`
	RecordedAt     json.RawMessage `json:"recorded_at"`
	HarnessSession json.RawMessage `json:"harness_session"`
	ActivityHook   *string         `json:"activity_hook"`
	EndedBy        *string         `json:"ended_by"`
	EndedAt        json.RawMessage `json:"ended_at"`
	Items          []itemDoc       `json:"items"`
}

type itemDoc struct {
	Kind     string   `json:"kind"`
	At       string   `json:"at"`
	Needs    []string `json:"needs"`
	Sessions []string `json:"sessions"`
	// Task is raw for the same reason as Ref and Checks.
	Task json.RawMessage `json:"task"`
	// Ref and Checks are raw so a value of the wrong kind leaves the item
	// unknown to the wake pass rather than failing the whole read.
	Ref    json.RawMessage `json:"ref"`
	Checks json.RawMessage `json:"checks"`
	Met    json.RawMessage `json:"met"`
}

// checksFields are a checks item's ref and check names, or empty ones when
// either has the wrong kind.
func checksFields(it itemDoc) (string, []string) {
	var ref string
	if json.Unmarshal(it.Ref, &ref) != nil {
		ref = ""
	}
	var names []string
	if json.Unmarshal(it.Checks, &names) != nil {
		names = nil
	}
	return ref, names
}

// ReadWaits reads koto's wait show v1 document, as the workspace's waits
// command printed it, for the session it was asked about. It returns:
//
//   - NoWait when the document's wait is null, or the wait has ended_at set;
//   - InEffect when ended_at is null, harness_session is sessionID, the id
//     is a usable wait id, and activity_hook is seen, or host with ended_by
//     niwa; or when harness_session is null, the document's session is
//     exactly anchor-<sessionID> (a review's own anchor), activity_hook is
//     host and ended_by is niwa;
//   - CantTell, with the reason, for anything else: a document over
//     MaxWaitsDocument or not exactly one JSON object, an error object, a v
//     other than 1, a wait naming another session, a missing id, or a hook
//     word niwa doesn't trust.
//
// A time, need or session item is met when koto's met is true; every other
// kind, and a met of "unknown", reads as not met. A checks item's ref and
// checks are copied as printed, and the item is never met here, whatever its
// met says: the wake pass decides it from the forge.
func ReadWaits(doc []byte, sessionID string) Answer {
	cant := func(why string) Answer { return Answer{Kind: CantTell, Reason: why} }
	if len(doc) > MaxWaitsDocument {
		return cant("the waits document is over 64 KiB")
	}
	dec := json.NewDecoder(bytes.NewReader(doc))
	var raw json.RawMessage
	if err := dec.Decode(&raw); err != nil {
		return cant("the waits document is not a JSON object")
	}
	if _, err := dec.Token(); err != io.EOF {
		return cant("the waits document is more than one JSON value")
	}
	var d waitsDoc
	if len(bytes.TrimSpace(raw)) == 0 || raw[0] != '{' || json.Unmarshal(raw, &d) != nil {
		return cant("the waits document is not a JSON object")
	}
	if len(d.Error) > 0 && string(d.Error) != "null" {
		return cant("the waits command reported an error")
	}
	if string(bytes.TrimSpace(d.V)) != "1" {
		return cant("the waits document's v is not 1")
	}
	if len(d.Wait) == 0 {
		return cant("the waits document has no wait key")
	}
	if string(d.Wait) == "null" {
		return Answer{Kind: NoWait}
	}
	var w waitDoc
	if err := json.Unmarshal(d.Wait, &w); err != nil {
		return cant("the waits document's wait doesn't parse")
	}
	if len(w.EndedAt) > 0 && string(w.EndedAt) != "null" {
		return Answer{Kind: NoWait}
	}
	// A wait niwa recorded on a review's own anchor names no harness session:
	// the anchor stands for it. It is trusted only as niwa records it, with
	// the host hook, ended by niwa, on exactly anchor-<sessionID>.
	anchored := false
	switch hs := bytes.TrimSpace(w.HarnessSession); {
	case string(hs) == "null":
		var name string
		if sessionID == "" || json.Unmarshal(d.Session, &name) != nil || name != anchorPrefix+sessionID {
			return cant("the wait names another session")
		}
		anchored = true
	default:
		var name string
		if len(hs) == 0 || json.Unmarshal(hs, &name) != nil || name != sessionID {
			return cant("the wait names another session")
		}
	}
	if w.ID == nil || !ValidWaitID(*w.ID) {
		return cant("the wait has no usable id")
	}
	hook := ""
	if w.ActivityHook != nil {
		hook = *w.ActivityHook
	}
	switch {
	case anchored && (hook != activityHost || w.EndedBy == nil || *w.EndedBy != hostEnder):
		return cant("a wait on the session's anchor isn't one niwa recorded")
	case hook == activitySeen:
	case hook == activityHost && w.EndedBy != nil && *w.EndedBy == hostEnder:
	case hook == activityHost:
		return cant("the wait is ended by another host program")
	default:
		return cant("the wait's activity hook is not seen")
	}
	a := Answer{Kind: InEffect, WaitID: *w.ID}
	// A recorded_at of the wrong kind is left empty rather than failing the
	// read: only the removal keep's date reads it, and an empty one is due.
	var recorded string
	if json.Unmarshal(w.RecordedAt, &recorded) == nil {
		a.RecordedAt = recorded
	}
	for _, it := range w.Items {
		item := Item{Kind: it.Kind, At: it.At, Needs: it.Needs, Sessions: it.Sessions}
		if it.Kind == "checks" {
			item.Ref, item.Checks = checksFields(it)
		}
		switch it.Kind {
		case "time", "need", "session":
			item.Met = string(bytes.TrimSpace(it.Met)) == "true"
		case "task":
			if json.Unmarshal(it.Task, &item.Task) != nil {
				item.Task = ""
			}
			item.Done = string(bytes.TrimSpace(it.Met)) == "true"
		}
		if item.Kind == "time" && item.Met {
			if _, err := time.Parse(time.RFC3339, it.At); err != nil {
				// A met time item whose time doesn't parse can't be shown;
				// it still came true, so it stays met and the turn counts it.
				item.At = ""
			}
		}
		a.Items = append(a.Items, item)
	}
	return a
}
