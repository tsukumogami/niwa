package observe

import (
	"time"

	"github.com/tsukumogami/niwa/internal/observe/runner"
	"github.com/tsukumogami/niwa/internal/observe/sources"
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
	// Tree is removal's reading for the session: its verdict on the
	// session, its tree verdict on the instance, and whether the row's pid
	// is a live process. It is read for a session with no row and for a
	// row with no live process.
	Tree TreeReading
	// TurnEnd is how the transcript's last turn ended, read for a row with
	// no live process and a quiet tree, and for a live row. For a live row
	// only an error line counts: any other value, an unreadable transcript
	// included, leaves the row to the listing and the job state.
	TurnEnd sources.TurnEnd
	// TurnError is what the error line says, when TurnEnd is one.
	TurnError sources.TurnError
	// Daemon is the daemon log's last word on the row's job, read for a row
	// with no live process and a quiet tree.
	Daemon sources.DaemonEvent
	// Ask is whether the job state holds a question open, read for every
	// session with a live row. It decides an idle row's class and, for any
	// live row, sets the waiting-on-a-person flag.
	Ask sources.Ask
	// Job is whether the job state says the runner holds the session for a
	// person, read for every session with a live row.
	Job sources.JobBlock
	// Growth is whether the session's transcript grew since the last
	// recorded pass, read for every session with a live row.
	Growth Growth
	// Pending is whether the transcript's last turn holds a tool call with
	// no result yet, read for a session with a live row waiting on a
	// permission prompt.
	Pending Pending
	// Record is what Claude Code's per-process status record for the row's
	// process says, read for a session with a live row waiting on a
	// permission prompt. It decides the prompt where the transcript can't
	// (promptVerdict).
	Record sources.StatusRecord
	// Relaunched is set when the bytes the session's transcript gained since
	// the pass the watcher last recorded hold the runner's note that it
	// restarted the session after its process exited unexpectedly, and the
	// last recorded reading of the session isn't already process died. It
	// is read for a session with a live row whose transcript grew, and false
	// when the note wasn't found or couldn't be read.
	Relaunched bool
	// SeenLive is set when a pass this watcher recorded saw the session with
	// a live row, and no recorded pass since read a settle of its job in the
	// daemon log or a stop other than process died. A session the runner is
	// still launching (claimed, no pid yet) or relaunching after a stop
	// someone made has none, so a row with no process is read as a death
	// only once the session is known to have run since its last settle.
	SeenLive bool
	// Rebooted is set when a reboot explains a row with no live process: the
	// daemon log last claimed the row's job before the machine started, and
	// the record's last line on the session from before that start, a
	// listing-unreadable one passed over, shows it with a live process. It is
	// read for a row with no live process, a quiet tree and a job the daemon
	// log still counts as running, and is false when any part of it couldn't
	// be read.
	Rebooted bool
}

// Growth is how a session's transcript size compares with the size the
// watcher holds for it from its last recorded pass.
type Growth string

const (
	// GrowthUnread is the zero value: nobody read the size.
	GrowthUnread Growth = ""
	// GrowthGrew: the transcript is larger than at the last recorded pass.
	GrowthGrew Growth = "grew"
	// GrowthSame: the transcript is no larger than at the last recorded
	// pass.
	GrowthSame Growth = "same"
	// GrowthFirst: the size was read, but the watcher holds no earlier size
	// for the session to compare it with.
	GrowthFirst Growth = "first"
	// GrowthUnreadable: the transcript's size couldn't be read.
	GrowthUnreadable Growth = "unreadable"
)

// Pending is whether the transcript's last main-chain turn holds a tool call
// no result has answered yet (sources.ReadPendingCalls).
type Pending string

const (
	// PendingUnread is the zero value: nobody read the transcript's calls.
	PendingUnread Pending = ""
	// PendingYes: at least one call of the last turn has no result.
	PendingYes Pending = "yes"
	// PendingNo: every call of the last turn has its result, or it made
	// none.
	PendingNo Pending = "no"
	// PendingUnreadable: the transcript couldn't be read, or the part read
	// doesn't reach back far enough to tell.
	PendingUnreadable Pending = "unreadable"
)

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

// Liveness is removal's verdict on a session (removal.ReadLiveness, the
// reading reap decides by), carried to the watcher in the value its Trees
// hook returns.
type Liveness string

const (
	// LivenessUnread is the zero value: nobody read the verdict.
	LivenessUnread Liveness = ""
	// LivenessGone: removal proved the session finished with.
	LivenessGone Liveness = "gone"
	// LivenessLive: removal found the session still there.
	LivenessLive Liveness = "live"
	// LivenessUnreadable: removal reached no verdict.
	LivenessUnreadable Liveness = "unreadable"
)

// Process is whether a row's pid is a live process, read from the same one
// process listing the pass takes for the trees.
type Process string

const (
	// ProcessUnread is the zero value: nobody looked, or the row has no pid.
	ProcessUnread Process = ""
	// ProcessLive: a process with the row's pid is in the listing.
	ProcessLive Process = "live"
	// ProcessGone: the listing was read and no process has the row's pid.
	ProcessGone Process = "gone"
	// ProcessUnreadable: the process listing couldn't be read.
	ProcessUnreadable Process = "unreadable"
)

// TreeReading is the one reading per session the Trees hook returns, all of
// it from one removal.ReadLiveness call and the pass's one process listing.
//
// InstanceGone is set when the session's instance directory doesn't exist,
// read apart from the process listing, so it holds when the listing failed.
// ListFailure is the kind of fault that made the process listing unreadable
// (runner.FaultMissing, runner.FaultDenied or runner.FaultFailed), empty
// when the listing was read.
type TreeReading struct {
	Tree         Tree
	Liveness     Liveness
	Process      Process
	InstanceGone bool
	ListFailure  string
}

// Sources are the source values that decided a reading, kept in the record so
// a person can check the class against them. They are the row's own scalar
// fields and the verdicts read beside it, never free text: the decoder keeps
// a string field only when it is a short word (runner.Row's Unusable marks a
// row it dropped one from), and every other field is one of a fixed set of
// words, so a worker can't grow a session line past what the record reader
// accepts.
type Sources struct {
	ID         string              `json:"id,omitempty"`
	PID        int                 `json:"pid,omitempty"`
	Status     string              `json:"status,omitempty"`
	State      string              `json:"state,omitempty"`
	WaitingFor string              `json:"waitingFor,omitempty"`
	Liveness   Liveness            `json:"liveness,omitempty"`
	Tree       Tree                `json:"tree,omitempty"`
	Process    Process             `json:"process,omitempty"`
	Daemon     sources.DaemonEvent `json:"daemon,omitempty"`
	// TurnEnd is Snapshot.TurnEnd. A live row keeps it only for an error
	// line, so an ordinary turn on a live session adds no line to the record.
	TurnEnd sources.TurnEnd `json:"turnEnd,omitempty"`
	// ErrorKind, ErrorAt, LimitType and LimitResets are Snapshot.TurnError:
	// the runner's word for the error the turn ended on and the error line's
	// own time, and for a usage limit which limit it was and when it resets,
	// each left out when the transcript doesn't give it.
	ErrorKind   string           `json:"errorKind,omitempty"`
	ErrorAt     time.Time        `json:"errorAt,omitzero"`
	LimitType   string           `json:"limitType,omitempty"`
	LimitResets time.Time        `json:"limitResets,omitzero"`
	Ask         sources.Ask      `json:"ask,omitempty"`
	JobBlock    sources.JobBlock `json:"job_block,omitempty"`
	// Record is Snapshot.Record, kept for a live row waiting on a
	// permission prompt.
	Record sources.StatusRecord `json:"record,omitempty"`
	// Transcript is the transcript's own can't tell reason on a reading the
	// status record decided (ReasonRecordPermission), and empty on every
	// other reading. The decision path reads it (DecidesFromRecordAlone).
	Transcript string `json:"transcript,omitempty"`
	// Relaunched is set when the reading is process died because the
	// runner relaunched the session (Snapshot.Relaunched).
	Relaunched bool `json:"relaunched,omitempty"`
	// SeenLive is Snapshot.SeenLive, kept for a row with no live process.
	SeenLive bool `json:"seenLive,omitempty"`
	// Rebooted is Snapshot.Rebooted, set on a reading it decided.
	Rebooted bool `json:"rebooted,omitempty"`
	// InstanceGone is set when the tree was unreadable but the instance
	// directory doesn't exist and the session has no live row, so the tree
	// was read as quiet (readsQuiet).
	InstanceGone bool `json:"instanceGone,omitempty"`
}

// Reading is one session's class at one pass, with why and what acting work
// would have done about it. WaitingOnPerson is the design's Decision 5 rule,
// decided from the row, the job state and, for a permission prompt, the
// transcript and the status record: the row waits on a permission prompt the
// transcript or, where the transcript can't tell, the status record confirms
// (promptVerdict), or the job state holds the session blocked or needing a
// person's answer.
type Reading struct {
	Class           Class
	Reason          string
	Would           Would
	Sources         Sources
	WaitingOnPerson bool
}

// The status values the listing reports while a process lives.
const (
	statusBusy    = "busy"
	statusIdle    = "idle"
	statusWaiting = "waiting"
)

// The job states the listing reports for a session with no live process.
const (
	stateDone    = "done"
	stateStopped = "stopped"
	// stateWorking is the job state the listing gives a job the runner
	// hasn't settled.
	stateWorking = "working"
)

// The waitingFor values that name a dialog. Any other value on a waiting row
// is can't tell.
var (
	permissionWaits = map[string]bool{waitingPermissionPrompt: true, "sandbox request": true}
	questionWaits   = map[string]bool{"input needed": true, "dialog open": true, "goal proposal": true}
)

// waitingPermissionPrompt is the waitingFor value the waiting-on-a-person
// rule names.
const waitingPermissionPrompt = "permission prompt"

// waitsOnPerson is the waiting-on-a-person rule for one live row and its
// session's snapshot: the job state holds a question open (needsAsk), a block
// record or a stated need, or the row waits on a question dialog, or on a
// permission prompt promptVerdict confirms. A permission prompt row sets the
// flag only when promptVerdict reads it waiting on the prompt, from the
// transcript or the status record, so a session working through a tool call,
// or one neither source decides, isn't flagged on the listing's word alone. A job state whose state or tempo only
// reads blocked sets nothing.
func waitsOnPerson(row runner.Row, s Snapshot) bool {
	switch {
	case s.Ask == sources.AskAsked, s.Job.Waits():
		return true
	case questionWaits[row.WaitingFor]:
		return true
	case row.WaitingFor == waitingPermissionPrompt:
		class, _ := promptVerdict(s)
		return class == ClassPermissionPrompt
	}
	return false
}

// anyWaitsOnPerson is the rule over all of a session's rows: any usable row
// with a live process that waits on a person sets the flag, however many
// rows the session has.
func anyWaitsOnPerson(rows []runner.Row, s Snapshot) bool {
	for _, row := range rows {
		if !row.Unusable && live(row) && waitsOnPerson(row, s) {
			return true
		}
	}
	return false
}

// promptVerdict is the PRD's R1 table for a live row whose waitingFor is a
// permission prompt, read from the transcript's growth since the last
// recorded pass and its pending tool calls, with Claude Code's per-process
// status record deciding where the transcript can't.
//
// The transcript's own verdicts stand: a transcript that didn't grow is a
// real prompt, pending call or not, and one that grew with a call pending is
// the session working through that call. Where it can't tell (a transcript
// that couldn't be read, a session with no earlier size to compare with, or
// one that grew with nothing pending and so disagrees with the listing), a
// status record that reads waiting on a permission prompt, the same reading
// bunki marks a task Waiting from, is a real prompt. The record holds that
// reading for as long as the prompt stands, so the first pass over a prompt
// records it without waiting for a second size to compare. Any other record
// reading leaves the transcript's can't tell.
func promptVerdict(s Snapshot) (Class, string) {
	class, reason := transcriptVerdict(s)
	if class == ClassCantTell && s.Record == sources.StatusRecordPermission {
		return ClassPermissionPrompt, ReasonRecordPermission
	}
	return class, reason
}

// DecidesFromRecordAlone reports whether r is a permission prompt the status
// record decided over a transcript that contradicts the listing
// (listing-transcript-disagree) or couldn't be read (transcript-unreadable).
// Such a reading is recorded as waiting on a person, but nothing is decided
// from it: the decision path treats it as can't tell, as it did before the
// record was read, and never as a dialog it could act on. Only a record that
// stood in for a missing earlier size (no-earlier-transcript-size, the first
// pass over a session) enters the decision table.
func DecidesFromRecordAlone(r Reading) bool {
	return r.Reason == ReasonRecordPermission && r.Sources.Transcript != ReasonNoEarlierSize
}

// DecidedClass is the class everything past the record treats r as: the
// decision path, the orphan path and the alerts. It is r's own class except
// for the readings that name a stop those paths don't act on. A live idle
// session whose last turn ended on an error is still, to them, a turn that
// ended, asked or idle by its job state; and one a reboot stopped is still
// can't tell, which leaves its kept state and any open alert as they are. So
// the record can say what stopped a session without anything being woken,
// moved, alerted or cleared because of it.
func DecidedClass(r Reading) Class {
	switch r.Reason {
	case ReasonIdleRateLimitLine, ReasonIdleRequestErrorLine:
		class, _ := idleVerdict(r.Sources.Ask)
		return class
	case ReasonStoppedByReboot:
		return ClassCantTell
	}
	return r.Class
}

// idleVerdict reads a live idle row from its job state alone.
func idleVerdict(ask sources.Ask) (Class, string) {
	switch ask {
	case sources.AskAsked:
		return ClassTurnEndedAsked, ReasonIdleAsked
	case sources.AskNone:
		return ClassTurnEndedIdle, ReasonIdleNotAsked
	case sources.AskNoEntry:
		return ClassCantTell, ReasonNoJobEntry
	default:
		return ClassCantTell, ReasonJobStateUnreadable
	}
}

// transcriptVerdict is promptVerdict's reading of the transcript alone. A
// transcript that couldn't be read, then a session with no earlier size to
// compare with, are can't tell whatever else holds.
func transcriptVerdict(s Snapshot) (Class, string) {
	switch {
	case s.Growth == GrowthUnreadable || s.Growth == GrowthUnread,
		s.Pending == PendingUnreadable || s.Pending == PendingUnread:
		return ClassCantTell, ReasonTranscriptUnreadable
	case s.Growth == GrowthFirst:
		return ClassCantTell, ReasonNoEarlierSize
	case s.Growth == GrowthSame:
		return ClassPermissionPrompt, ReasonWaitingPermission
	case s.Pending == PendingYes:
		return ClassWorking, ReasonPromptCallRunning
	default:
		return ClassCantTell, ReasonListingTranscriptDisagree
	}
}

// live reports whether row has a live process: a pid and a status.
func live(row runner.Row) bool {
	return row.PID > 0 && row.Status != ""
}

// NeedsTree reports whether a pass has to ask the Trees hook about a session
// with rows: when it has no row, or one usable row with no live process.
func NeedsTree(rows []runner.Row) bool {
	switch len(rows) {
	case 0:
		return true
	case 1:
		return !rows[0].Unusable && !live(rows[0])
	default:
		return false
	}
}

// NeedsStopSources reports whether a pass has to read the transcript and the
// daemon log for a session, given its rows and removal's reading: one row
// with no live process and a tree that reads quiet, the row Classify reads
// them for.
func NeedsStopSources(rows []runner.Row, tree TreeReading) bool {
	return len(rows) == 1 && NeedsTree(rows) && readsQuiet(rows, tree)
}

// readsQuiet reports whether a session's tree reads quiet: the listing found
// no process in the instance, or the listing couldn't be read while the
// instance directory doesn't exist and the session has no live row. No
// process can have its working directory in a directory that is gone, so a
// gone instance needs no listing to be quiet. A live row still says the
// session runs, and keeps an unreadable tree unreadable.
func readsQuiet(rows []runner.Row, tree TreeReading) bool {
	switch {
	case tree.Tree == TreeQuiet:
		return true
	case tree.Tree != TreeUnreadable || !tree.InstanceGone:
		return false
	}
	for _, row := range rows {
		if live(row) {
			return false
		}
	}
	return true
}

// treeQuiet is readsQuiet over the sources a reading recorded: Classify sets
// InstanceGone in them only where readsQuiet held for a gone instance.
func treeQuiet(src Sources) bool {
	return src.Tree == TreeQuiet || (src.Tree == TreeUnreadable && src.InstanceGone)
}

// NeedsJob reports whether a pass has to read the job state for a watched
// session: any usable row with a live process, for the waiting-on-a-person
// flag every live row carries, one row or several.
func NeedsJob(rows []runner.Row) bool {
	for _, row := range rows {
		if !row.Unusable && live(row) {
			return true
		}
	}
	return false
}

// NeedsSize reports whether a pass has to read a watched session's
// transcript size: any usable row with a live process, whatever it waits
// for, so the first pass after a session reaches a permission prompt has an
// earlier size to compare with.
func NeedsSize(rows []runner.Row) bool {
	return NeedsJob(rows)
}

// waitsOnQuestion reports whether any usable row with a live process waits
// on a question dialog.
func waitsOnQuestion(rows []runner.Row) bool {
	for _, row := range rows {
		if !row.Unusable && live(row) && questionWaits[row.WaitingFor] {
			return true
		}
	}
	return false
}

// NeedsPending reports whether a pass has to read the transcript's pending
// tool calls for a watched session: any usable row with a live process that
// waits on a permission prompt.
func NeedsPending(rows []runner.Row) bool {
	for _, row := range rows {
		if !row.Unusable && live(row) && row.WaitingFor == waitingPermissionPrompt {
			return true
		}
	}
	return false
}

// Classify reads one session's snapshot. It is pure: the same snapshot gives
// the same reading, and it reads nothing else.
//
// It gives a class only when the sources it needs were read and agree, and
// can't tell otherwise, with a reason naming what fell short (reasons.go).
// An unreadable listing, more than one row, or a row the decoder dropped a
// field from decide alone. A session with no row is gone only on removal's
// gone verdict and a quiet tree. A row with a live process is read from its
// status and waitingFor, an idle one from the error its transcript ends on
// or else the job state's needsAsk, and a permission prompt is checked
// against the transcript (promptVerdict). A
// row with no live process needs a quiet tree and is read from the daemon
// log, the transcript's last turn and the row's state, in the order
// stopped gives. A tree is quiet when the process listing found no process
// in the instance, or when the listing couldn't be read but the instance
// directory is gone and the session has no live row (readsQuiet).
//
// A live row's reading also carries the waiting-on-a-person flag and the job
// state's hold and open question it was read from, and so does a session
// with more than one row, from any of its usable live rows. The flag never
// changes the class: a row the listing settled keeps its class whatever the
// job state says, and an unreadable job state sets no flag.
func Classify(s Snapshot) Reading {
	if s.ListingUnreadable {
		return cantTell(ReasonListingUnreadable, Sources{})
	}
	switch len(s.Rows) {
	case 0:
		return noRow(s)
	case 1:
	default:
		// More than one row decides the class alone, but not the flag:
		// any of the rows waiting on a person sets it.
		r := cantTell(ReasonDuplicateRows, Sources{JobBlock: s.Job, Ask: s.Ask})
		r.WaitingOnPerson = anyWaitsOnPerson(s.Rows, s)
		return r
	}
	row := s.Rows[0]
	src := Sources{ID: row.ID, PID: row.PID, Status: row.Status, State: row.State, WaitingFor: row.WaitingFor}
	switch {
	case row.Unusable:
		return cantTell(ReasonUnusableField, src)
	case live(row):
		src.JobBlock, src.Ask = s.Job, s.Ask
		switch s.TurnEnd {
		case sources.TurnEndRateLimit, sources.TurnEndRequestError, sources.TurnEndUnknownError:
			src.keepTurn(s)
		}
		var r Reading
		if s.Relaunched {
			// The process this row names is the one the runner started
			// after the last one died: the stop since the last recorded
			// pass is a process that died. The next pass reads the
			// relaunched session afresh.
			src.Relaunched = true
			r = reading(ClassProcessDied, ReasonRunnerRelaunched, src)
		} else {
			r = running(row, s, src)
		}
		r.WaitingOnPerson = waitsOnPerson(row, s)
		return r
	default:
		src.Tree, src.Process, src.SeenLive = s.Tree.Tree, s.Tree.Process, s.SeenLive
		src.InstanceGone = src.Tree == TreeUnreadable && readsQuiet(s.Rows, s.Tree)
		if treeQuiet(src) {
			src.Daemon = s.Daemon
			src.keepTurn(s)
		}
		return stopped(row, s, src)
	}
}

// keepTurn records how s's last turn ended and what its error line says.
func (src *Sources) keepTurn(s Snapshot) {
	src.TurnEnd = s.TurnEnd
	src.ErrorKind, src.ErrorAt = s.TurnError.Kind, s.TurnError.At
	src.LimitType, src.LimitResets = s.TurnError.LimitType, s.TurnError.LimitResets
}

// noRow classifies a session the listing holds no row for, from removal's
// verdict and tree.
func noRow(s Snapshot) Reading {
	src := Sources{Liveness: s.Tree.Liveness, Tree: s.Tree.Tree}
	src.InstanceGone = src.Tree == TreeUnreadable && readsQuiet(nil, s.Tree)
	switch {
	case src.Liveness == LivenessLive:
		return cantTell(ReasonNoRowLive, src)
	case src.Liveness != LivenessGone:
		return cantTell(ReasonLivenessUnreadable, src)
	case src.Tree == TreeBusy:
		return cantTell(ReasonTreeBusy, src)
	case !treeQuiet(src):
		return cantTell(ReasonTreeUnreadable, src)
	case src.InstanceGone:
		return reading(ClassGone, ReasonInstanceGone, src)
	default:
		return reading(ClassGone, ReasonRemovalGone, src)
	}
}

// running classifies a row with a live process.
func running(row runner.Row, s Snapshot, src Sources) Reading {
	switch row.Status {
	case statusBusy:
		return reading(ClassWorking, ReasonBusyLivePID, src)
	case statusWaiting:
		switch {
		case row.WaitingFor == waitingPermissionPrompt:
			src.Record = s.Record
			class, reason := promptVerdict(s)
			if reason == ReasonRecordPermission {
				_, src.Transcript = transcriptVerdict(s)
			}
			return reading(class, reason, src)
		case permissionWaits[row.WaitingFor]:
			return reading(ClassPermissionPrompt, ReasonWaitingPermission, src)
		case questionWaits[row.WaitingFor]:
			return reading(ClassQuestionDialog, ReasonWaitingQuestion, src)
		default:
			return cantTell(ReasonUnknownWaitingFor, src)
		}
	case statusIdle:
		if row.WaitingFor != "" {
			return cantTell(ReasonIdleWaitingFor, src)
		}
		// A turn that ended on an error the runner wrote didn't end waiting
		// on someone: the error is what stopped it, whatever the job state
		// holds from before. An error of a kind the reader doesn't know
		// decides nothing here.
		switch src.TurnEnd {
		case sources.TurnEndRateLimit:
			return reading(ClassUsageLimit, ReasonIdleRateLimitLine, src)
		case sources.TurnEndRequestError:
			return reading(ClassFailedRequest, ReasonIdleRequestErrorLine, src)
		}
		class, reason := idleVerdict(s.Ask)
		return reading(class, reason, src)
	default:
		return cantTell(ReasonUnknownStatus, src)
	}
}

// stopped classifies a row with no live process from the sources recorded in
// src. The tree comes first: a busy tree means the work goes on whatever
// the row says. Then the sources that can contradict the row (a pid still
// live, a daemon log still counting the job as running or retiring, a settle
// or error kind nobody knows), then the decisive evidence from the strongest
// down: a crash, a pid gone, an error line, a retire, the row's state. The
// last three need the transcript read: one that wasn't could end on an error
// line, so nothing past the error lines is decided without it.
//
// The daemon settles a job killed whenever it kills the job's process, which
// it does to a job that ended its task cleanly and to one a usage limit
// stopped, not only to one stopped on purpose. So a kill decides only for a
// stopped row with no error line, after the transcript and the row's state
// have had their say.
//
// A job the daemon log still counts as running is a death when a reboot
// explains it (Snapshot.Rebooted) and this watcher never saw the session live,
// whatever the row's state says: the runner and the daemon went down with the
// machine, so neither settled it.
func stopped(row runner.Row, s Snapshot, src Sources) Reading {
	switch {
	case src.Tree == TreeBusy:
		return cantTell(ReasonTreeBusy, src)
	case !treeQuiet(src):
		return cantTell(ReasonTreeUnreadable, src)
	case row.Status != "":
		return cantTell(ReasonStatusNoPID, src)
	}
	if row.PID > 0 {
		switch src.Process {
		case ProcessLive:
			return cantTell(ReasonPIDLive, src)
		case ProcessGone:
		default:
			return cantTell(ReasonProcessUnreadable, src)
		}
	}
	switch src.Daemon {
	case sources.DaemonUnreadable:
		return cantTell(ReasonDaemonLogUnreadable, src)
	case sources.DaemonRunning:
		if row.PID <= 0 && row.State == stateWorking && src.SeenLive {
			// The runner still holds the job working, with no process
			// for it and none in its instance, nothing settled it, and
			// the session ran since its last settle: its process died
			// mid-run, and the runner writes no settle for that whether
			// it relaunches the session or not. Without the live
			// sighting the same row is a launch that has no process yet.
			return reading(ClassProcessDied, ReasonWorkingNoProcess, src)
		}
		if s.Rebooted && !src.SeenLive {
			// A session this watcher saw live ran after the machine
			// started, so an earlier claim says nothing of its end.
			src.Rebooted = true
			return reading(ClassProcessDied, ReasonStoppedByReboot, src)
		}
		return cantTell(ReasonDaemonRunning, src)
	case sources.DaemonRetiring:
		return cantTell(ReasonDaemonRetiring, src)
	case sources.DaemonUnknownSettle:
		return cantTell(ReasonUnknownSettle, src)
	case sources.DaemonCrashed:
		return reading(ClassProcessDied, ReasonSettledCrashed, src)
	}
	if row.PID > 0 {
		return reading(ClassProcessDied, ReasonPIDGone, src)
	}
	switch src.TurnEnd {
	case sources.TurnEndRateLimit:
		return reading(ClassUsageLimit, ReasonRateLimitLine, src)
	case sources.TurnEndRequestError:
		return reading(ClassFailedRequest, ReasonRequestErrorLine, src)
	case sources.TurnEndUnknownError:
		return cantTell(ReasonUnknownErrorLine, src)
	case sources.TurnEndClean, sources.TurnEndNotClean:
	default:
		// A transcript that wasn't read could end on an error line, and
		// every class below is decided on there being none.
		return cantTell(ReasonTranscriptUnreadable, src)
	}
	if src.Daemon == sources.DaemonRetired {
		return reading(ClassRetired, ReasonRetiredThenDone, src)
	}
	switch row.State {
	case stateDone:
		if src.TurnEnd == sources.TurnEndClean {
			return reading(ClassFinished, ReasonDoneQuietTree, src)
		}
		return cantTell(ReasonNoCleanTurnEnd, src)
	case stateStopped:
		if src.Daemon == sources.DaemonKilled {
			return reading(ClassStoppedOnPurpose, ReasonStoppedKilled, src)
		}
	}
	return cantTell(ReasonNoLiveProcess, src)
}

func reading(c Class, reason string, src Sources) Reading {
	return Reading{Class: c, Reason: reason, Would: c.Would(), Sources: src}
}

func cantTell(reason string, src Sources) Reading {
	return reading(ClassCantTell, reason, src)
}
