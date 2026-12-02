package observe

import (
	"github.com/tsukumogami/niwa/internal/observe/runner"
	"github.com/tsukumogami/niwa/internal/observe/sources"
)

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
	// ReasonNoLiveProcess: the row has no live process and isn't done. The
	// stop classes that tell such rows apart need sources the watcher
	// doesn't read yet.
	ReasonNoLiveProcess = "no-live-process"
	// ReasonTreeBusy: the row has no live process, but a live process still
	// has its working directory in the session's instance (a test run the
	// worker started, say), so the session isn't over.
	ReasonTreeBusy = "tree-busy"
	// ReasonTreeUnreadable: the row is done with no live process, and
	// whether any process still runs in the instance couldn't be read.
	ReasonTreeUnreadable = "tree-unreadable"
	// ReasonTranscriptUnreadable: the row is done with a quiet tree, and the
	// session's transcript couldn't be read.
	ReasonTranscriptUnreadable = "transcript-unreadable"
	// ReasonNoCleanTurnEnd: the row is done with a quiet tree, and the
	// transcript's last turn didn't end cleanly.
	ReasonNoCleanTurnEnd = "no-clean-turn-end"
	// ReasonDoneQuietTree: finished. The row is done with no live process,
	// the transcript's last turn ended cleanly and no process runs in the
	// instance.
	ReasonDoneQuietTree = "done-quiet-tree"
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
	// Tree is removal's verdict on the processes in the session's instance,
	// read only for a row with no live process.
	Tree Tree
	// TurnEnd is how the transcript's last turn ended, read only for a done
	// row with no live process and a quiet tree.
	TurnEnd sources.TurnEnd
}

// Tree is removal's verdict on whether any live process has its working
// directory in a session's instance.
type Tree string

const (
	// TreeUnread is the zero value: nobody read the tree.
	TreeUnread Tree = ""
	// TreeQuiet: the process listing was read and no process is in the
	// instance.
	TreeQuiet Tree = "quiet"
	// TreeBusy: a live process has its working directory in the instance.
	TreeBusy Tree = "busy"
	// TreeUnreadable: the process listing couldn't be read.
	TreeUnreadable Tree = "unreadable"
)

// Sources are the source values that decided a reading, kept in the record so
// a person can check the class against them. They are the row's own scalar
// fields and the two verdicts read beside it, never free text: the decoder
// keeps a string field only when it is a short word (runner.Row's Unusable
// marks a row it dropped one from), so a worker can't grow a session line past
// what the record reader accepts.
type Sources struct {
	ID         string          `json:"id,omitempty"`
	PID        int             `json:"pid,omitempty"`
	Status     string          `json:"status,omitempty"`
	State      string          `json:"state,omitempty"`
	WaitingFor string          `json:"waitingFor,omitempty"`
	Tree       Tree            `json:"tree,omitempty"`
	TurnEnd    sources.TurnEnd `json:"turnEnd,omitempty"`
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

// stateDone is the job state the listing reports once a session's task is
// over.
const stateDone = "done"

// NeedsTree reports whether a pass has to read the tree for row: a row with
// no live process, the one Classify reads a tree for.
func NeedsTree(row runner.Row) bool {
	return !row.Unusable && (row.PID <= 0 || row.Status == "")
}

// NeedsTurnEnd reports whether a pass has to read the transcript for row,
// given its tree: a done row with no live process and a quiet tree, the one
// Classify reads a turn end for.
func NeedsTurnEnd(row runner.Row, tree Tree) bool {
	return NeedsTree(row) && done(row) && tree == TreeQuiet
}

func done(row runner.Row) bool {
	return row.State == stateDone && row.PID == 0 && row.Status == ""
}

// Classify reads one session's snapshot. It is pure: the same snapshot gives
// the same reading, and it reads nothing else.
//
// It calls a session working only when its one row has a live process the
// runner reports busy, and finished only when its row is done with no live
// process, the transcript's last turn ended cleanly and removal's verdict
// on the instance's tree is quiet. A row with no live process whose tree is
// busy is can't tell, tree-busy, whatever else it says. Everything else is
// can't tell, with the reason that stopped it: an unreadable listing, no row
// or more than one row, a row with no live process that isn't done, a tree or
// transcript that couldn't be read, a turn that didn't end cleanly, an idle or
// waiting row, or a status it doesn't know.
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
	if NeedsTree(row) {
		src.Tree = s.Tree
		if NeedsTurnEnd(row, s.Tree) {
			src.TurnEnd = s.TurnEnd
		}
	}
	switch {
	case row.Unusable:
		return cantTell(ReasonUnusableField, src)
	case row.PID > 0 && row.Status == statusBusy:
		return reading(ClassWorking, ReasonBusyLivePID, src)
	case NeedsTree(row):
		return stopped(row, src)
	case row.Status == statusIdle || row.Status == statusWaiting:
		return cantTell(ReasonNotClassifiedYet, src)
	default:
		return cantTell(ReasonUnknownStatus, src)
	}
}

// stopped classifies a row with no live process from the tree and turn end
// recorded in src.
func stopped(row runner.Row, src Sources) Reading {
	switch {
	case src.Tree == TreeBusy:
		return cantTell(ReasonTreeBusy, src)
	case !done(row):
		return cantTell(ReasonNoLiveProcess, src)
	case src.Tree != TreeQuiet:
		return cantTell(ReasonTreeUnreadable, src)
	case src.TurnEnd == sources.TurnEndClean:
		return reading(ClassFinished, ReasonDoneQuietTree, src)
	case src.TurnEnd == sources.TurnEndNotClean:
		return cantTell(ReasonNoCleanTurnEnd, src)
	default:
		return cantTell(ReasonTranscriptUnreadable, src)
	}
}

func reading(c Class, reason string, src Sources) Reading {
	return Reading{Class: c, Reason: reason, Would: c.Would(), Sources: src}
}

func cantTell(reason string, src Sources) Reading {
	return reading(ClassCantTell, reason, src)
}
