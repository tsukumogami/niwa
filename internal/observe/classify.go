package observe

import "github.com/tsukumogami/niwa/internal/observe/runner"

// The reasons a reading gives. A can't tell reading always carries one, so a
// person reading the record can see which source fell short.
const (
	// ReasonBusyLivePID: the row has a live process and the runner reports it
	// busy.
	ReasonBusyLivePID = "busy-live-pid"
	// ReasonListingUnreadable: the listing couldn't be read or decoded this
	// pass, so no session can be classified from it.
	ReasonListingUnreadable = "listing-unreadable"
	// ReasonNoRow: the listing holds no row for the session.
	ReasonNoRow = "no-row"
	// ReasonDuplicateRows: the listing holds more than one row for the
	// session, so the watcher can't tell which one is the session.
	ReasonDuplicateRows = "duplicate-rows"
	// ReasonNoLiveProcess: the row has no live process. The stop classes
	// that tell such rows apart need sources the watcher doesn't read yet.
	ReasonNoLiveProcess = "no-live-process"
	// ReasonNotClassifiedYet: the row is idle or waiting, which the dialog
	// and turn-ended classes cover once the watcher reads what tells them
	// apart.
	ReasonNotClassifiedYet = "not-classified-yet"
	// ReasonUnknownStatus: the row's status is a value the watcher doesn't
	// know.
	ReasonUnknownStatus = "unknown-status"
	// ReasonUnusableField: the row carried a value too long or odd to be one
	// the watcher knows, and the decoder dropped it.
	ReasonUnusableField = "unusable-field"
)

// Snapshot is everything Classify reads for one session: the decoded source
// values only, so a captured snapshot replays without a runner.
type Snapshot struct {
	// Session is the watched session's full id.
	Session string
	// ListingUnreadable is set when the pass couldn't read or decode the
	// listing. Rows is then meaningless.
	ListingUnreadable bool
	// Rows are the listing's rows whose session id is Session.
	Rows []runner.Row
}

// Sources are the source values that decided a reading, kept in the record so
// a person can check the class against them. They are the row's own scalar
// fields, never free text: the decoder keeps a string field only when it is
// a short word (runner.Row's Unusable names one it dropped), so a worker
// can't grow a session line past what the record reader accepts.
type Sources struct {
	ID         string `json:"id,omitempty"`
	PID        int    `json:"pid,omitempty"`
	Status     string `json:"status,omitempty"`
	State      string `json:"state,omitempty"`
	WaitingFor string `json:"waitingFor,omitempty"`
}

// Reading is one session's class at one pass, with why and what acting work
// would have done about it.
type Reading struct {
	Class   Class
	Reason  string
	Would   Would
	Sources Sources
}

// The status values the listing reports while a process lives.
const (
	statusBusy    = "busy"
	statusIdle    = "idle"
	statusWaiting = "waiting"
)

// Classify reads one session's snapshot. It is pure: the same snapshot gives
// the same reading, and it reads nothing else.
//
// From the listing alone it calls a session working only when its one row has
// a live process the runner reports busy. Everything else is can't tell, with
// the reason that stopped it: an unreadable listing, no row or more than one
// row, a row with no live process, an idle or waiting row, or a status it
// doesn't know. It never gives a stop class from the listing alone.
func Classify(s Snapshot) Reading {
	if s.ListingUnreadable {
		return cantTell(ReasonListingUnreadable, Sources{})
	}
	switch len(s.Rows) {
	case 0:
		return cantTell(ReasonNoRow, Sources{})
	case 1:
	default:
		return cantTell(ReasonDuplicateRows, Sources{})
	}
	row := s.Rows[0]
	src := Sources{ID: row.ID, PID: row.PID, Status: row.Status, State: row.State, WaitingFor: row.WaitingFor}
	switch {
	case row.Unusable != "":
		return cantTell(ReasonUnusableField, src)
	case row.PID > 0 && row.Status == statusBusy:
		return reading(ClassWorking, ReasonBusyLivePID, src)
	case row.PID <= 0 || row.Status == "":
		return cantTell(ReasonNoLiveProcess, src)
	case row.Status == statusIdle || row.Status == statusWaiting:
		return cantTell(ReasonNotClassifiedYet, src)
	default:
		return cantTell(ReasonUnknownStatus, src)
	}
}

func reading(c Class, reason string, src Sources) Reading {
	return Reading{Class: c, Reason: reason, Would: c.Would(), Sources: src}
}

func cantTell(reason string, src Sources) Reading {
	return reading(ClassCantTell, reason, src)
}
