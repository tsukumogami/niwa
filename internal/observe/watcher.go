// Package observe is the session watcher: the pass loop, the classifier and
// the record. It observes the sessions niwa dispatched and records what it
// sees. On a host a person armed, it also gets a session standing on a dialog
// with nobody there moving again, and on no other.
//
// That holds by construction rather than by care. The package imports no
// code that launches, stops, resumes, retasks, destroys or attaches to a
// session (import_test.go fails the build otherwise); its only access to the
// runner is runner.Reader, whose exec wrapper runs nothing but the listing and
// the version query; its would-have actions are values with no code behind
// them; and its one route to acting is the Config.Unstick function package cli
// supplies, which the actor (actor.go) calls only on an armed host.
package observe

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe/runner"
	"github.com/tsukumogami/niwa/internal/observe/sources"
)

const (
	// DefaultInterval is the time between passes. It keeps a stop's first
	// reading within the five minutes the record has to meet, and the record
	// within its size bound.
	DefaultInterval = 120 * time.Second

	// DefaultLockWait is how long a starting watcher waits for the lifetime
	// lock before deciding another watcher holds it and exiting.
	DefaultLockWait = 5 * time.Second

	// DefaultActDrain is how long a watcher told to stop waits for an act
	// it is in the middle of before it stops it unfinished. A retask's stop
	// and wake fit in it with room to spare.
	DefaultActDrain = 5 * time.Minute

	// DefaultFillInTimeout bounds the start-up fill-in: its one listing and
	// the workspace reads behind it.
	DefaultFillInTimeout = 20 * time.Second
)

// Config is what a watcher runs with. Every field a test needs to replace is
// here, so a test runs passes against a fake runner, a fake clock and a
// temporary home.
type Config struct {
	// Home is the home directory whose ~/.niwa/observer the watcher keeps.
	Home string
	// Host is the name of the host the watcher runs on, which every act's
	// record names beside the watcher's pid and start. Package cli supplies
	// it from os.Hostname; empty names no host.
	Host string
	// Reader is the runner as the watcher found it at start.
	Reader runner.Reader
	// RunnerPath is the resolved runner binary at start, for the pass line.
	RunnerPath string
	// Resolve finds the runner again, for each pass: the reader the pass's
	// calls go to and the binary it runs. The runner upgrades itself while
	// a watcher runs, and its updater removes the version the watcher found
	// at start, so a watcher that kept Reader for its lifetime would read
	// an old runner's listing and then none. A pass that finds a different
	// binary than the last one reads its version again, so runner and
	// runner_path on each pass line name the binary that pass used. A
	// failure is the pass's listing failure. Nil keeps Reader and
	// RunnerPath for the watcher's lifetime.
	Resolve func() (runner.Reader, string, error)
	// PID is the watcher's process id, for the pass line and the lock's
	// holder line.
	PID int
	// NiwaVersion is the niwa version the watcher runs, kept in the version
	// file (replace.go) while it holds the lock so a newer niwa can tell it
	// is older. Empty writes no file.
	NiwaVersion string
	// Now is the clock; time.Now when nil.
	Now func() time.Time
	// Interval is the time between passes; DefaultInterval when zero.
	Interval time.Duration
	// LockWait is how long to wait for the lifetime lock; DefaultLockWait
	// when zero.
	LockWait time.Duration
	// ActDrain is how long a watcher whose context ended waits for the act
	// it is in the middle of; DefaultActDrain when zero.
	ActDrain time.Duration
	// Log receives what the watcher has to say about itself (a marker it
	// skipped, a pass it couldn't record); io.Discard when nil.
	Log io.Writer
	// CurrentID reads which id m's session runs under now and which one
	// niwa's records name it by. A pass asks it about every marker before it
	// reads the listing, and moves the marker, with everything kept for the
	// session, to a new id it is certain of (followIDs). It asks again about a
	// session the listing then has no row for, since the id can change in
	// between. Package cli supplies it, since neither niwa's records nor the
	// tie between two ids is the watcher's to read. Nil, or an answer that
	// isn't certain, moves nothing.
	CurrentID func(m Marker) CurrentIDs
	// InstanceRetaken reports whether the instance at m's path belongs to
	// another dispatch by now: m's own was removed and one made in its place.
	// It is true only when the instance's own record was read and names
	// another. A pass asks it about a finished or gone session it would
	// otherwise keep watching (keepsWatching). Package cli supplies it. Nil
	// answers false.
	InstanceRetaken func(m Marker) bool
	// OtherInstance reports whether an instance niwa's records name for m's
	// session is there, for a session that was put in another instance than
	// the one m names. A pass asks it only when m's own is gone or retaken
	// and the session's state holds something open or can't be read
	// (keepsWatching). An error means niwa can't tell, which keeps the
	// session. Package cli supplies it. Nil answers false.
	OtherInstance func(m Marker) (bool, error)
	// Trees reads removal's reading for every session in a pass that needs
	// one (no row, or a row with no live process), in one call, so the pass
	// takes at most one process listing however many sessions have stopped.
	// Each answer is one removal.ReadLiveness reading: the verdict on the
	// session, the tree verdict on its instance, and whether the row's pid
	// is in that same listing. It answers by session id; a session it leaves
	// out, or a part of an answer left unread, is unreadable. The watcher
	// never calls removal itself: package cli supplies this, through
	// removal's exported reading. Nil reads every answer as unreadable.
	Trees func(ctx context.Context, queries []TreeQuery) map[string]TreeReading
	// Transcript gives the path of a session's transcript, or "" when it has
	// none niwa can name. Nil gives "" for every session.
	Transcript func(m Marker) string
	// JobsDir is the runner's jobs directory, where each job's state.json
	// says whether the session holds a question open. Empty reads every job
	// state as unreadable.
	JobsDir string
	// SessionsDir is the runner's per-process status record directory,
	// <harness home>/sessions, where <pid>.json says whether a live process
	// waits on a permission prompt, since when, and whether a terminal is
	// attached. It is read only for a live row the listing shows at a
	// permission prompt, a sandbox request or a question dialog. Empty reads
	// every record as unreadable.
	SessionsDir string
	// ProcessStart is when the process pid started, zero when that can't be
	// told. A pass asks it about a session at a dialog, whose look reads the
	// subagents' transcripts. Package cli supplies it. Nil tells no start, so
	// every open call such a transcript holds counts.
	ProcessStart func(pid int) time.Time
	// DaemonLog is the runner's daemon log, which says how each job last
	// settled. Empty means the runner keeps none, the same as a log that
	// doesn't exist: no job has an event.
	DaemonLog string
	// BootTime is when the machine last started. A pass asks it only about a
	// session with no live process whose job the daemon log still counts as
	// running. Package cli supplies it, through removal's reading. Nil, or an
	// error, explains no stop by a reboot.
	BootTime func() (time.Time, error)
	// RecordBound is the most the record directory may hold;
	// DefaultRecordBound when zero.
	RecordBound int64
	// OwnDispatchID is the dispatch id a marker lacks, or "" to leave the
	// marker as it is: it has one, or none can be told for it. Run asks it
	// once about every marker, before FillIn, and writes the id into the
	// marker, so that niwa's records of the dispatch can be found when the
	// session's id changes. Package cli supplies it, since the records are not
	// the watcher's to read. Nil leaves every marker as it is.
	OwnDispatchID func(m Marker) string
	// FillIn finds the live dispatched sessions that have no marker, such as
	// those dispatched before the watcher took over, given one runner
	// listing. Run calls it once, before its first pass, and writes a marker
	// for each session it returns that has none yet; each error it returns
	// is logged once. Package cli supplies it, since reading workspaces is
	// not the watcher's to do. Nil fills in nothing and reads no listing.
	FillIn func(ctx context.Context, listing runner.Listing) ([]Marker, []error)
	// FillInTimeout bounds the start-up listing and FillIn's reads;
	// DefaultFillInTimeout when zero.
	FillInTimeout time.Duration
	// Facts reads a session's facts (its mode, wait record and last person
	// activity) from the session-facts document as of now, the pass's time,
	// and adds to the activity what the document doesn't carry: an entry
	// that may be a person's, and an id the session left (Marker.IDLeftAt).
	// It is asked for a session a pass classes as standing on a dialog and
	// for one it owes a wake. A stopped or stalled session is read with it
	// only when BringBackFacts is nil. Package cli supplies it, since those
	// records aren't the watcher's to read. Nil reads every fact as
	// unreadable, so every decision made from it is cant-tell.
	Facts func(m Marker, now time.Time) SessionFacts
	// BringBackFacts is Facts for the decision about a stopped or stalled
	// session. Package cli's gives the same facts by the same rule as its
	// Facts; it differs only in that a pass may keep a transcript's scan for
	// the next one. Nil asks Facts.
	BringBackFacts func(m Marker, now time.Time) SessionFacts
	// PromptOwner reads whether a PermissionRequest hook among the plugin
	// directories m's session was dispatched with owns its dialogs, or that
	// this couldn't be read. A pass reads it for a session it classes as
	// standing on a permission prompt or a question dialog. Package cli
	// supplies it, since launch records aren't the watcher's to read. Nil, as
	// in the observer's own tests, reads every session as having no owner.
	PromptOwner func(m Marker) PromptOwner
	// StopStanding reads whether a niwa stop of m's session still stands at
	// now: WhyStoppedOnPurpose, WhyReleaseUnknown or WhyStopNoteUnreadable, or
	// "" when none does. The pass asks it about a session it owes a wake, and
	// about one the table would get moving. Package cli supplies it: it is the
	// check the acting function makes again under the session's lock. Nil
	// reads no stop, which leaves that check to the acting function alone.
	StopStanding func(m Marker, now time.Time) DecisionReason
	// StopFacts reads what the bring-back decision needs to know about a
	// stopped or stalled session that isn't the watcher's to read: its stop
	// note, its unit's over mark and the wake pass's record, as of now. It
	// changes none of them. Package cli supplies it. Nil reads every one as
	// unreadable, so every such session is left alone.
	StopFacts func(m Marker, now time.Time) StopFacts
	// Holder reads whether another program has m's session open or is
	// driving it. The pass asks it last, only about a session every other row
	// of the bring-back table lets through. Nothing supplies it yet; nil
	// reads as unreadable.
	Holder func(m Marker) Holder
	// Unstick is the acting function: it gets m's session moving through
	// retask, as the observer, and reports what came of it. It is the
	// watcher's only route to retask. A decision can be act only when it is
	// set and the host is armed, and the actor that calls it starts only
	// then. Package cli supplies it. Nil, as in the observer's own tests,
	// leaves the table's last row at would-act and starts no actor.
	Unstick func(ctx context.Context, m Marker, req UnstickRequest) UnstickResult
	// WakeLedgered reports whether m's session's delivery ledger holds an
	// observe entry dated from from to to; ok is false when the ledger can't
	// be read. The pass asks it about every delivered wake, and turns acting
	// off on the host when no entry is found. Package cli supplies it. Nil
	// reads as a ledger that can't be read.
	WakeLedgered func(m Marker, from, to time.Time) (found, ok bool)
	// Send delivers one alert over the host's alert route and reports how it
	// went, reduced to a Fault. Package cli supplies it, reading the route
	// file at each send. Nil turns alerting off: a route file then changes
	// nothing a pass reads or does.
	Send func(ctx context.Context, a Alert) Fault
	// Answers is the answer gate: it asks the commands m's workspace
	// configures under [session.answers] about a session standing on d, with
	// its kept state st, and returns its verdict (answers.go). The pass calls
	// it only when the table's result is act or would-act with
	// nobody-there, so it can only turn an act into a leave. It never writes
	// the state; the pass applies the verdict's hold changes to the state it
	// writes anyway. Package cli supplies it. Nil asks nothing.
	Answers func(m Marker, d Dialog, st UnstickState, now time.Time) AnswerVerdict
	// Unasked is the verdict that stands in for the workspace's commands when
	// the pass starts none of them: about a dialog or an owed wake while acting
	// is off, and about a stop with no BringBackMode. The pass calls it only
	// when the result is would-act. It leaves with mode-not-asked when m's
	// workspace configures a command that would have been asked, only the mode
	// command with modeOnly set, and with answers-config-unreadable when that
	// can't be told. It reads the configuration alone: it starts nothing and
	// resolves no secret. Package cli supplies it. Nil leaves would-act.
	Unasked func(m Marker, modeOnly bool) AnswerVerdict
	// Mode asks the mode command m's workspace configures under
	// [session.answers.mode] with final_say about a session standing on d,
	// before the table's own mode row, and returns its answer (ModeAnswer). The
	// pass calls it once per session it decides about on a dialog, unless
	// another owner holds the dialog, and once per session it owes a wake,
	// with the kind of the dialog the stop ended, no call, and no first-seen
	// time unless the act's outcome was lost, to a restart or a failed state
	// write, and the state still holds the dialog's. A configured answer is
	// the session's mode, and one that couldn't be given is a can't tell.
	// Package cli supplies it. Nil, or an answer that isn't Configured, leaves
	// niwa's own mode as it is.
	Mode func(m Marker, d Dialog, now time.Time) ModeAnswer
	// BringBackMode asks the same command about a stopped or stalled session,
	// which stands on no dialog. With finalSay set it asks only a command that
	// has final_say, whose answer is the session's mode; without, only one
	// that doesn't, whose interactive answer holds the session back. An answer
	// that isn't Configured is the other kind of command, or none. Nil asks
	// nothing, on an armed host too, and package cli leaves it nil while
	// nothing brings a session back.
	BringBackMode func(m Marker, finalSay bool, now time.Time) ModeAnswer
	// NeedsConnected reports whether m's workspace configures a needs read
	// ([session.answers.needs]), without running it; a configuration that
	// can't be read configures none, as for the mode command with final_say.
	// Needs runs it and returns what it gave (needs.go). The pass asks it once
	// per session it decides about on a dialog, only once the session's mode
	// reads auto, and matches the dialog's pending question-tool calls against
	// it. Package cli supplies both. Nil, or a read that isn't Configured,
	// leaves niwa's own wait record deciding, as before.
	NeedsConnected func(m Marker) bool
	Needs          func(m Marker, now time.Time) Needs
	// PassBegin and PassEnd bracket every pass's decisions, so the answer
	// gate can reset its per-pass budget and configuration cache. PassBegin
	// returns the sessions whose asks the last pass skipped for want of
	// time; the pass decides them first, in that order. Nil for either does
	// nothing.
	PassBegin func(now time.Time) []string
	PassEnd   func()
	// Parent, Owner and Ancestors are the orphan path's facts about a
	// worker a pass classes as idle (orphan.go). Parent reads niwa's lineage
	// for the worker's parent and the parent's job entry, and is read for
	// every idle worker; nil reads as no parent niwa can check, which writes
	// nothing. Owner asks the worker's workspace's question-owner command,
	// only once the parent is gone for good, on the pass's answer budget and
	// after every dialog's decision; nil reads as no command configured.
	// Ancestors walks niwa's lineage above the parent, only on orphaned; nil
	// reads as a walk that couldn't finish. Package cli supplies all three.
	// None of them acts, and nothing the orphan path decides starts an act.
	Parent    func(m Marker) ParentFacts
	Owner     func(m Marker, parent string, goneSince, now time.Time) OwnerAnswer
	Ancestors func(m Marker, parent string) AncestorFacts
}

// CurrentIDs is what Config.CurrentID gives about one session. Running is the
// id the runner has it under and Recorded the one niwa's records name; they
// are the same for a session that was never continued. Certain says both were
// read and tied to each other. An answer that isn't certain still gives
// Running when the runner names another id for the session that niwa couldn't
// tie to it, so the pass doesn't take the session for gone. Where it has no
// Running, a Recorded other than the marker's is the id niwa's records have
// moved to, and the pass looks for the session under that one.
type CurrentIDs struct {
	Running  string
	Recorded string
	Certain  bool
}

// TreeQuery names one session whose reading a pass needs, the instance it ran
// in, and its row's pid (zero when it has no row or the row has no pid).
// Session is the id niwa's records name, which removal looks a session up by.
type TreeQuery struct {
	Session  string
	Instance string
	PID      int
}

func (c Config) withDefaults() Config {
	if c.Now == nil {
		c.Now = time.Now
	}
	if c.Interval <= 0 {
		c.Interval = DefaultInterval
	}
	if c.LockWait <= 0 {
		c.LockWait = DefaultLockWait
	}
	if c.ActDrain <= 0 {
		c.ActDrain = DefaultActDrain
	}
	if c.Log == nil {
		c.Log = io.Discard
	}
	if c.RecordBound <= 0 {
		c.RecordBound = DefaultRecordBound
	}
	if c.FillInTimeout <= 0 {
		c.FillInTimeout = DefaultFillInTimeout
	}
	return c
}

// Watcher runs passes. It remembers each watched session's last recorded
// reading, so a pass writes a session line only when that changes. It also
// keeps each watched session's transcript size as of its last recorded
// pass, which a permission-prompt row's growth is read against.
type Watcher struct {
	cfg     Config
	version string
	// reader and runnerPath are the runner the last pass used, which
	// Config.Resolve replaces as it finds the runner again; version is
	// that binary's version line.
	reader     runner.Reader
	runnerPath string
	// unreadableSince and unreadablePasses count the passes in a row whose
	// session listing couldn't be read, from the first of them; the
	// unreadable file (ListingUnreadable) is written once there are
	// ListingUnreadablePasses of them, and goes with the first readable
	// pass.
	unreadableSince  time.Time
	unreadablePasses int
	last             map[string]Reading
	// pending reads the transcripts' pending calls and remembers each answer
	// while the file is unchanged. A pass reads a waiting session's more than
	// once, and the session may wait for days.
	pending sources.PendingReader
	sizes   map[string]int64
	// seenLive holds each watched session a recorded pass saw with a live
	// row since its job's last settle (Snapshot.SeenLive). Like sizes, it
	// moves only once a pass is recorded.
	seenLive map[string]bool
	// liveAtBoot holds the sessions the record last showed live before the
	// machine started, read from it once, the first time a pass needs it
	// (rebooted); nil until then.
	liveAtBoot map[string]bool
	reported   map[string]bool
	// sessionReported holds reportSession's messages by session, pruned to
	// the sessions the last recorded pass read, so it never outgrows them.
	sessionReported map[string]map[string]bool
	// orphanUnreadable holds the idle workers whose kept state the orphan
	// path couldn't read and has said so, once per run.
	orphanUnreadable map[string]bool
	// stopUnkept holds the last bring-back decision for each stopped or
	// stalled session whose kept state can't be read, so its line is written
	// once per run rather than on every pass (keepStop).
	stopUnkept map[string]BringBackState
	// stopDoubts holds the turn in doubt on the last line written about each
	// session's stop or stall, "" for none. It isn't in the kept state, so
	// after a start the watcher writes the line of a session whose activity
	// it can't tell once more (sameDoubt).
	stopDoubts map[string]Doubt
	// markLooks holds, for each session with a mark, the transcript the mark
	// was last held against (lookAtMark).
	markLooks map[string]markLook
	// faults holds each kind of listing fault already logged, keyed by the
	// listing and the kind, so each is logged once per lifetime.
	faults    map[string]bool
	prunedDay string
	// actor is the acting goroutine, nil until a pass on an armed host with
	// an acting function starts it.
	actor *actor
	// actCancel ends the actor's context. The actor runs apart from the
	// watcher's own context, so a watcher told to stop doesn't cut an act
	// off: finishActs waits for it, and only then, or once ActDrain runs
	// out, calls this.
	actCancel context.CancelFunc
	// ledgerLatch is set when a delivered wake found no observe entry in its
	// ledger and stays set until the armed marker is removed: a pass that
	// can't remove it keeps acting off and tries again on the next pass. The
	// latch file beside the marker (LedgerLatchPath) carries it across a
	// restart.
	ledgerLatch bool
	// canActNow is the last pass's canAct. An act checks it, with the armed
	// marker, before it starts, before its stop and before its wake, so an
	// act queued before acting was turned off never stops or wakes anyone.
	// It is stored false before the watcher removes the marker itself, never
	// after, so no check finds it true with the marker gone.
	canActNow atomic.Bool
	// started is when the watcher started (its first pass), which with the
	// host and the pid names it in the record of every act it takes.
	started time.Time
	// armedBy is who armed the host, as the pass that last found it armed
	// read the marker.
	armedBy ArmedBy
	// alerts is each open wait's alert state, as the last send step left it.
	alerts map[string]AlertState
	// alertsLoaded says alerts was read from the alert store, which the
	// first alerting pass does.
	alertsLoaded bool
	// alertBudget and alertSendMax replace AlertSendBudget and AlertSendMax
	// when set, so a test can time the send step in less than ten seconds.
	alertBudget, alertSendMax time.Duration
}

// disarmHost removes the armed marker for the watcher. It is a variable so a
// test can fail the removal, or look at the watcher just before it.
var disarmHost = Disarm

// disarm turns acting off for the host: the cached flag first, then the
// marker, so an act that checks between the two is refused.
func (w *Watcher) disarm() error {
	w.canActNow.Store(false)
	return disarmHost(w.cfg.Home)
}

// actorRecord names this watcher and who armed the host, for an act's record.
func (w *Watcher) actorRecord() Actor {
	return Actor{Host: w.cfg.Host, PID: w.cfg.PID, Started: w.started, ArmedBy: w.armedBy}
}

// stillArmed reports whether an act may still go ahead: the last pass could
// act and the armed marker still reads as armed.
func (w *Watcher) stillArmed() bool {
	if !w.canActNow.Load() {
		return false
	}
	_, err := ReadArmed(w.cfg.Home)
	return err == nil
}

// NewWatcher returns a watcher that has recorded nothing yet, so its first
// pass writes a line for every watched session. version is the runner
// version every pass line carries.
func NewWatcher(cfg Config, version string) *Watcher {
	return &Watcher{
		cfg:        cfg.withDefaults(),
		version:    version,
		reader:     cfg.Reader,
		runnerPath: cfg.RunnerPath,
		last:       map[string]Reading{},
		sizes:      map[string]int64{},
		seenLive:   map[string]bool{},
		reported:   map[string]bool{},
		faults:     map[string]bool{},
		alerts:     map[string]AlertState{},
	}
}

// prune keeps the record within its bound once per UTC day: the first call,
// right after the watcher takes the lock, and the first call of each new day
// after that. A prune that fails is reported and not tried again that day.
func (w *Watcher) prune() {
	now := w.cfg.Now().UTC()
	day := now.Format(dayLayout)
	if day == w.prunedDay {
		return
	}
	w.prunedDay = day
	if err := Prune(hostdir.ObserverRecordDir(w.cfg.Home), now, w.cfg.RecordBound, w.cfg.Log); err != nil {
		fmt.Fprintf(w.cfg.Log, "niwa observe: the record couldn't be pruned: %v\n", err)
	}
}

// Pass reads the markers, reads the listing once however many sessions are
// watched, reads removal's reading for the sessions with no row or no live
// process in one call, reads the transcripts of those with a row and a quiet
// tree and the daemon log once for all of them, reads the job state of idle
// rows, classifies each watched session, and appends the session lines of
// those whose reading changed followed by one pass line. Once that write
// lands, the markers of the sessions it recorded finished or gone are
// removed, so the next pass no longer watches them. A marker that can't be
// used is skipped and reported to the log once. With no markers the listing
// isn't read and the pass line records no sessions.
//
// The job state and the transcript's size are read for every watched session
// with a live row, and each reading carries the waiting-on-a-person flag. A
// session with a live row at a permission prompt also has its transcript's
// pending tool calls read, and Classify checks the prompt against them and
// the size's growth since the last recorded pass. The sizes, like the
// readings, move only once the pass is recorded. With no alert route only
// sessions with a marker are read: the listing's rows for any other session,
// one niwa didn't dispatch, are passed over and never recorded. On a host
// with a route (and a Send function), every live session the listing shows
// with no marker is read too, through the same classifier, and recorded with
// watched false; it is never decided about, never acted on, never counted in
// the pass line's counts, and its marker-only stores are never touched. Once
// the pass is recorded, the send step (alert.go) tells a person about the
// sessions waiting on one.
func (w *Watcher) Pass(ctx context.Context) error {
	w.pending.Sweep()
	markers, bad := ReadMarkers(hostdir.ObserverWatchedDir(w.cfg.Home))
	for _, err := range bad {
		if msg := err.Error(); !w.reported[msg] {
			w.reported[msg] = true
			fmt.Fprintf(w.cfg.Log, "niwa observe: %s\n", msg)
		}
	}
	// The acts that ended since the last pass are drained before anything
	// else, so a session whose act just ended can move to a new id in this
	// pass, and every decision reads the state they left. Their lines go on
	// the record below, before the decisions.
	settled, ledgerMissing := w.settleActs()
	ids := w.followIDs(markers)
	markers = ids.markers

	// A configured route has the pass read every live session the listing
	// shows, so it reads the listing even with no marker.
	alerting := w.cfg.Send != nil && AlertRouteConfigured(w.cfg.Home)

	var listing runner.Listing
	var listErr error
	read := len(markers) > 0 || alerting
	if read {
		w.resolveRunner(ctx)
		listing, listErr = w.reader.List(ctx)
		if listErr != nil {
			w.reportFault("session", runner.FaultKind(listErr), fmt.Sprintf("the session listing couldn't be read: %v", listErr))
		}
	}
	if read && listErr == nil {
		w.changedSince(&ids, listing)
	}
	entries := passEntries(markers, listing, ids.other, alerting && listErr == nil)

	now := w.cfg.Now().UTC()
	if w.started.IsZero() {
		w.started = now
	}
	if read {
		w.noteListing(now, listErr)
	}
	pass := PassLine{
		T:          now,
		Kind:       kindPass,
		PID:        w.cfg.PID,
		Runner:     w.version,
		RunnerPath: w.runnerPath,
		Counts:     map[string]int{},
		Unchanged:  []string{},
		Unreadable: listErr != nil,
	}
	snaps := make([]Snapshot, len(entries))
	questions := make([]bool, len(entries))
	callIDs := make([]string, len(entries))
	// What the decision about a stop or a stall is made from, filled in as
	// each source is read.
	seen := make([]stopReading, len(entries))
	var queries []TreeQuery
	// The sizes the next pass compares with: each still-read session's size
	// from the last recorded pass, replaced by the size this pass read. A
	// session no longer read has none, so a marker written again, or an
	// undispatched session seen again, starts with no earlier size.
	nextSizes := make(map[string]int64, len(entries))
	for _, e := range entries {
		if size, ok := w.sizes[e.m.SessionID]; ok {
			nextSizes[e.m.SessionID] = size
		}
	}
	for i := range entries {
		e := &entries[i]
		m := e.m
		snaps[i] = Snapshot{Session: m.SessionID, ListingUnreadable: listErr != nil}
		if e.watched {
			snaps[i].SeenLive = w.seenLive[m.SessionID]
		}
		if listErr != nil {
			continue
		}
		rows := listing.Matching(m.SessionID)
		snaps[i].Rows = rows
		if ids.unplaced(m, rows) {
			// Nothing read under this id says the session is gone. With no
			// verdict asked for, it classes as can't tell.
			continue
		}
		switch {
		case NeedsTree(rows):
			// Only a marker entry gets here: an unwatched entry is made
			// only for a session with a live row.
			q := TreeQuery{Session: ids.askedAs(m), Instance: m.Instance}
			if len(rows) == 1 {
				q.PID = rows[0].PID
			}
			queries = append(queries, q)
		case NeedsJob(rows):
			// One read gives both the hold and the open question, and
			// both are used for every live row.
			seen[i].Record = w.readJob(m, ids.certain[m.SessionID])
			snaps[i].Ask, snaps[i].Job = seen[i].Record.Ask, seen[i].Record.Block
			if NeedsSize(rows) {
				path, err := w.entryTranscriptPath(*e)
				if err == nil {
					e.transcript = path
				}
				if err == nil {
					snaps[i].TurnEnd, snaps[i].TurnError = w.readTurn(m, path)
				}
				prev := nextSizes[m.SessionID]
				snaps[i].Growth = w.readGrowth(m, path, err, nextSizes)
				if snaps[i].Growth == GrowthGrew && relaunchUnread(w.last[m.SessionID]) {
					snaps[i].Relaunched = w.readRelaunch(m, path, prev)
				}
				if NeedsPending(rows) {
					snaps[i].Pending, questions[i], callIDs[i] = w.readPending(m, path, err)
					snaps[i].Record = w.readStatusRecord(m, rows)
					e.callID = alertCallID(callIDs[i])
				} else if e.watched && waitsOnQuestion(rows) {
					callIDs[i] = w.readQuestionCall(path, err)
				}
			}
		}
	}
	trees := w.readTrees(ctx, queries)
	jobs := map[string]bool{}
	for i, e := range entries {
		m := e.m
		if snaps[i].ListingUnreadable || !NeedsTree(snaps[i].Rows) {
			continue
		}
		snaps[i].Tree = answered(trees[ids.askedAs(m)], snaps[i].Rows)
		if kind := snaps[i].Tree.ListFailure; kind != "" {
			w.reportFault("process", kind, fmt.Sprintf("the process listing couldn't be read (%s)", kind))
		}
		if NeedsStopSources(snaps[i].Rows, snaps[i].Tree) {
			snaps[i].TurnEnd = sources.TurnEndUnreadable
			// The class of a session with no process doesn't depend on its
			// job state, so only its stop's decision gets this.
			seen[i].Record = w.readJob(m, ids.certain[m.SessionID])
			if w.cfg.Transcript != nil {
				if path := w.cfg.Transcript(m); path != "" {
					snaps[i].TurnEnd, snaps[i].TurnError = w.readTurn(m, path)
				}
			}
			if id := snaps[i].Rows[0].ID; id != "" {
				jobs[id] = true
			}
		}
	}
	daemonJobs, daemonErr := w.readDaemonJobs(jobs)
	for i := range entries {
		if snaps[i].ListingUnreadable || !NeedsStopSources(snaps[i].Rows, snaps[i].Tree) {
			continue
		}
		if daemonErr != nil {
			snaps[i].Daemon = sources.DaemonUnreadable
			seen[i].Job.Event = sources.DaemonUnreadable
			continue
		}
		job := daemonJobs[snaps[i].Rows[0].ID]
		seen[i].Job = job
		snaps[i].Daemon = job.Event
		if job.Event == sources.DaemonRunning {
			snaps[i].Rebooted = w.rebooted(entries[i].m.SessionID, job.Claimed, markers)
		}
	}

	var values []any
	var finished []Marker
	next := make(map[string]Reading, len(entries))
	nextSeen := make(map[string]bool, len(entries))
	readings := make([]Reading, len(entries))
	for i, e := range entries {
		m := e.m
		r := Classify(snaps[i])
		readings[i] = r
		seen[i].Reading, seen[i].TurnEnd, seen[i].Now = r, snaps[i].TurnEnd, now
		next[m.SessionID] = r
		if e.watched {
			if seenLiveAfter(snaps[i], r) {
				nextSeen[m.SessionID] = true
			}
			if r.Class == ClassFinished || r.Class == ClassGone {
				finished = append(finished, m)
			}
			// The counts stay the dispatched sessions' alone, so a host
			// with a route reports the same figures as one without.
			pass.Counts[string(r.Class)]++
		}
		// The first line under a new id is written whatever it reads, since
		// it is what ties the two ids together on the record.
		if prev, ok := w.last[m.SessionID]; ok && prev == r && m.PreviousID == "" {
			pass.Unchanged = append(pass.Unchanged, shortID(m.SessionID))
			continue
		}
		line := sessionLine(now, m.SessionID, m.WorkspaceRoot, m.Instance, r)
		line.Watched = e.watched
		line.PreviousSession = m.PreviousID
		values = append(values, line)
	}
	// A delivered wake the ledger doesn't show turns acting off on the host,
	// and acting stays off, pass after pass, until the marker is gone.
	values = append(values, settled...)
	if ledgerMissing {
		w.ledgerLatch = true
		// The latch file is set before the marker goes, so a watcher that
		// restarts after a disarm that fails still finds acting off.
		if err := writeLedgerLatch(w.cfg.Home, now); err != nil {
			w.reportOnce(fmt.Sprintf("%v; acting stays off for this watcher", err))
		}
	}
	latched := w.ledgerLatch
	if onFile, err := ledgerLatched(w.cfg.Home); onFile {
		if err != nil {
			w.reportOnce(fmt.Sprintf("%v; acting stays off", err))
		}
		latched = true
	}
	if latched {
		if err := w.disarm(); err != nil {
			w.reportOnce(fmt.Sprintf("a delivered wake has no observe entry in its ledger, but acting couldn't be turned off: %v; acting stays off", err))
		} else if err := clearLedgerLatch(w.cfg.Home); err != nil {
			w.reportOnce(fmt.Sprintf("acting is off, but %v; acting stays off", err))
		} else {
			w.ledgerLatch = false
			values = append(values, DecisionLine{T: now, Kind: kindDecision, Decision: DecisionLeave, Reason: WhyDisarmed, Condition: ConditionLedgerMissing})
		}
	}
	// Whether the host is armed is read once a pass, before any decision,
	// and the line of a daily re-check that turns acting off comes first.
	armed, disarmed := w.readArmed(now)
	if disarmed != nil {
		values = append(values, *disarmed)
	}
	canAct := armed && !latched && w.cfg.Unstick != nil
	w.canActNow.Store(canAct)
	if canAct && w.actor == nil {
		actCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		w.actCancel = cancel
		w.actor = startActor(actCtx, w.cfg.Unstick, w.cfg.Now)
	}
	// The host's act history is read once a pass, and only when a session
	// stands on a dialog, is owed a wake, or is stopped or stalled.
	var host *hostHistory
	var first []string
	if w.cfg.PassBegin != nil {
		first = slices.Clone(w.cfg.PassBegin(now))
		for i, id := range first {
			if to, ok := ids.moved[id]; ok {
				first[i] = to
			}
		}
	}
	if w.cfg.PassEnd != nil {
		defer w.cfg.PassEnd()
	}
	// Only a session niwa dispatched is ever decided about, so nothing the
	// watcher does can reach a session it doesn't watch. The markers' entries
	// come first, in marker order, so a marker's index is its entry's.
	var idle []Marker
	// decided holds the sessions that have had their one decision this pass.
	decided := map[string]bool{}
	for _, i := range decideOrder(markers, first) {
		m := markers[i]
		r := next[m.SessionID]
		// Decided as before the record named what an error or a reboot
		// stopped (DecidedClass): those readings change nothing here.
		class := DecidedClass(r)
		endedFree := class.State() == StateIdle && !r.WaitingOnPerson
		// The look comes before anything is decided: a prompt nothing is
		// decided about yet can still get its first alert this pass.
		var prompt PromptLook
		switch {
		case class == ClassPermissionPrompt:
			prompt = ReadPrompt(w.promptSources(m, snaps[i].Rows, ids.certain[m.SessionID]))
		case class == ClassQuestionDialog:
			prompt = ReadQuestion(w.promptSources(m, snaps[i].Rows, ids.certain[m.SessionID]))
		}
		entries[i].leftToPerson = prompt.Refusal == WhySubagentBesideCall
		if DecidesFromRecordAlone(r) {
			// Recorded as waiting on a person, but decided like the
			// transcript's can't tell: no table, no kept state touched.
			// The line says why nothing was decided.
			if !w.actor.holds(m.SessionID) {
				values = append(values, DecisionLine{T: now, Kind: kindDecision, Session: m.SessionID, Class: r.Class, Decision: DecisionCantTell, Reason: WhyTranscriptUndecided})
			}
			continue
		}
		lines, wakeWaits := w.decide(m, class, endedFree, questions[i], callIDs[i], prompt, &host, canAct, now)
		for _, d := range lines {
			values = append(values, d)
		}
		if wakeWaits {
			decided[m.SessionID] = true
		}
		if class == ClassTurnEndedIdle {
			idle = append(idle, m)
		}
	}
	// Idle workers are decided after every dialog, so a crowd of them can't
	// spend the answer budget a dialog's commands need.
	for _, m := range idle {
		if l := w.decideOrphan(m, now); l != nil {
			values = append(values, *l)
		}
	}
	// Stops and stalls are decided from the reading as Classify gave it, once
	// the dialogs' own state is written. A session that already has a line
	// this pass, such as one whose owed wake was just decided, has had its
	// one decision, and so has one whose owed wake waits after a refusal,
	// which has no line.
	for _, v := range values {
		if l, ok := v.(DecisionLine); ok && l.Session != "" {
			decided[l.Session] = true
		}
	}
	stops := make([]stopDecision, 0, len(markers))
	for _, i := range decideOrder(markers, first) {
		m := markers[i]
		d := w.decideStop(m, seen[i], decided[m.SessionID], &host)
		if d.line != nil {
			values = append(values, *d.line)
		}
		stops = append(stops, d)
	}
	values = append(values, pass)

	data, err := encodeLines(values...)
	if err != nil {
		return err
	}
	// One write per pass, session lines first, so a pass's lines stay
	// together and a reader never sees its pass line before them.
	if err := appendRecord(hostdir.ObserverRecordDir(w.cfg.Home), now, data); err != nil {
		return err
	}
	// Only a recorded pass moves the baseline: after a failed write the next
	// pass writes these sessions' lines again.
	w.last = next
	for id := range w.sessionReported {
		if _, ok := next[id]; !ok {
			delete(w.sessionReported, id)
		}
	}
	w.sizes = nextSizes
	w.seenLive = nextSeen
	for _, d := range stops {
		w.keepStop(d, now)
	}
	// A finished or gone session's marker goes only once that line is on
	// the record, so the record never loses a session it stopped watching.
	// A marker that can't be removed is reported, and the next pass reads
	// the session again. It does so too for a marker niwa resume wrote since
	// this pass read it: the session is back, and what the watcher keeps of it
	// stays with it.
	//
	// One whose work an act cut off, as far as its state says, keeps both
	// while an instance of it is there (keepsWatching), and the watcher with
	// them.
	//
	// The marker goes first, so a session niwa resume brings back before that
	// keeps its state. A watcher killed between the two leaves the state alone,
	// which the next one's start clears (clearUnmarkedStates).
	finished = slices.DeleteFunc(finished, w.keepsWatching)
	for _, m := range finished {
		id := m.SessionID
		gone, err := removeReadMarker(hostdir.ObserverWatchedDir(w.cfg.Home), m)
		if err != nil {
			fmt.Fprintf(w.cfg.Log, "niwa observe: %v\n", err)
		}
		if !gone {
			continue
		}
		delete(w.last, id)
		delete(w.sizes, id)
		delete(w.seenLive, id)
		delete(w.orphanUnreadable, id)
		delete(w.stopUnkept, id)
		delete(w.stopDoubts, id)
		delete(w.markLooks, id)
		afterMarkerRemoved()
		if err := RemoveUnstickState(w.cfg.Home, id); err != nil {
			w.reportOnce(err.Error())
		}
	}
	// The new id's first line is on the record, so the marker needn't name
	// the old one any more, unless the move still has something left to do.
	// A marker that can't be written keeps it, and the next pass writes such
	// a line again.
	for _, m := range markers {
		if m.PreviousID == "" || ids.unfinished[m.SessionID] || slices.Contains(finished, m) {
			continue
		}
		if err := forgetPreviousID(hostdir.ObserverWatchedDir(w.cfg.Home), m); err != nil {
			w.reportOnce(err.Error())
		}
	}
	// Alerts go out only once the pass is on the record, under their own
	// time budget, so a route that hangs never holds a reading back.
	if alerting {
		w.sendAlerts(ctx, entries, readings, listErr == nil, now)
	}
	return nil
}

// followed is what followIDs made of a pass's markers.
type followed struct {
	// markers are the pass's markers, each under the id its session is
	// watched by from here on, sorted by it.
	markers []Marker
	// moved gives the new id of each session this pass moved.
	moved map[string]string
	// unfinished holds the new ids whose move still has something to do.
	unfinished map[string]bool
	// behind holds each session that runs, or may run, under another id than
	// its marker's, where the pass couldn't move it; other holds those ids.
	behind, other map[string]bool
	// rerecorded gives the recorded id CurrentID last answered for each session
	// with no row that wasn't left behind, "" where it gave none.
	rerecorded map[string]string
	// certain holds the ids CurrentID was certain about this pass, each the
	// one its session is watched by.
	certain map[string]bool
}

// leaveBehind notes that m's session stays under its id this pass, though the
// runner has it under running.
func (f *followed) leaveBehind(m Marker, running string) {
	f.behind[m.SessionID] = true
	f.other[running] = true
}

// unplaced reports whether m's session was left behind and the listing has no
// row for it under its marker's id.
func (f *followed) unplaced(m Marker, rows []runner.Row) bool {
	return len(rows) == 0 && f.behind[m.SessionID]
}

// askedAs is the id removal is asked about m's session by: the one niwa's
// records name.
func (f *followed) askedAs(m Marker) string {
	if id := f.rerecorded[m.SessionID]; id != "" {
		return id
	}
	return m.Recorded()
}

// followIDs moves every marker whose session the runner has continued under a
// new id to that id, with the kept state, the alert state and what the watcher
// remembers of the session. It first finishes the moves a crash or a failed
// write cut short, but for one whose session has an act under its old id.
//
// Nothing moves while the session has an act queued, running or not settled,
// while the line of an earlier move isn't on the record yet, when the ids
// aren't certain, or when a marker that isn't this dispatch's is under the new
// id. Such a session is left behind: watched as before, and not called gone
// for having no row under its old id. An answer with no running id moves
// nothing either; changedSince says what becomes of a session without a row
// then. When the marker under the new id is the same dispatch's, the two become
// one, and what the older one kept stands.
func (w *Watcher) followIDs(markers []Marker) followed {
	f := followed{moved: map[string]string{}, unfinished: map[string]bool{}, behind: map[string]bool{}, other: map[string]bool{}, rerecorded: map[string]string{}, certain: map[string]bool{}}
	byID := make(map[string]Marker, len(markers))
	for _, m := range markers {
		byID[m.SessionID] = m
	}
	for _, m := range markers {
		old, ok := byID[m.PreviousID]
		if !ok || !m.sameDispatch(old) {
			continue
		}
		if w.actor.holds(old.SessionID) {
			// The act writes its outcome under the old id, so the state and
			// the marker stay there until it is settled.
			delete(byID, m.SessionID)
			f.leaveBehind(old, m.SessionID)
			continue
		}
		w.finishMove(&f, byID, old, m)
	}
	for _, seen := range markers {
		m, ok := byID[seen.SessionID]
		if !ok || w.cfg.CurrentID == nil || f.behind[m.SessionID] {
			continue
		}
		ids := w.cfg.CurrentID(m)
		f.certain[m.SessionID] = ids.Certain && ids.Running == m.SessionID
		switch {
		case ids.Running != "" && ids.Running != m.SessionID:
			w.move(&f, byID, m, ids)
		case ids.Certain && ids.Recorded != m.Recorded():
			// Only the id niwa's records use changed.
			m = m.withRecorded(ids.Recorded).replacing(m, w.cfg.Now())
			if err := WriteMarker(hostdir.ObserverWatchedDir(w.cfg.Home), m); err != nil {
				w.reportOnce(err.Error())
			}
			byID[m.SessionID] = m
		}
	}
	for _, m := range byID {
		f.markers = append(f.markers, m)
	}
	sort.Slice(f.markers, func(i, j int) bool { return f.markers[i].SessionID < f.markers[j].SessionID })
	return f
}

// changedSince looks again at every marked session listing has no row for: one
// continued after followIDs asked about it is left behind rather than taken
// for gone, and the next pass moves it.
//
// So is one whose running id can't be read while niwa's records name a new id
// the listing has a row for. When the listing has none, removal is asked about
// that new id instead of the marker's, so the session is gone only when nothing
// is left of it under the id niwa has it by. With no new id at all there is
// nothing else to look for, and it is judged as any other without a row.
func (w *Watcher) changedSince(f *followed, listing runner.Listing) {
	if w.cfg.CurrentID == nil {
		return
	}
	for _, m := range f.markers {
		if !f.unplaced(m, nil) && len(listing.Matching(m.SessionID)) == 0 {
			ids := w.cfg.CurrentID(m)
			switch {
			case ids.Running != "" && ids.Running != m.SessionID:
				f.leaveBehind(m, ids.Running)
			case ids.Recorded != "" && ids.Recorded != m.Recorded() && len(listing.Matching(ids.Recorded)) > 0:
				f.leaveBehind(m, ids.Recorded)
			default:
				f.rerecorded[m.SessionID] = ids.Recorded
			}
		}
	}
}

// move moves m's session to ids.Running, or leaves it behind. The new marker
// is written first, naming the old id, so a watcher that ends anywhere after
// that finds the rest of the move in it. It also says when the session left an
// id the new marker doesn't name (Marker.IDLeftAt).
func (w *Watcher) move(f *followed, byID map[string]Marker, m Marker, ids CurrentIDs) {
	to := ids.Running
	if !ids.Certain || m.PreviousID != "" || w.actor.holds(m.SessionID) || w.actor.holds(to) {
		f.leaveBehind(m, to)
		return
	}
	dir := hostdir.ObserverWatchedDir(w.cfg.Home)
	there, taken := byID[to]
	if !taken {
		// A marker there that couldn't be read is in the way as well.
		_, err := os.Lstat(filepath.Join(dir, to+markerSuffix))
		taken = !errors.Is(err, os.ErrNotExist)
	}
	if taken && !there.sameDispatch(m) {
		w.reportOnce(fmt.Sprintf("session %s runs under the id %s now, but the marker under that id isn't its own dispatch's, so it is still watched under its old id", m.SessionID, to))
		f.leaveBehind(m, to)
		return
	}
	if there.PreviousID != "" {
		f.leaveBehind(m, to)
		return
	}
	next := m
	next.SessionID, next.PreviousID = to, m.SessionID
	next = next.withRecorded(ids.Recorded).replacing(m, w.cfg.Now())
	if taken {
		next = next.replacing(there, w.cfg.Now())
	}
	if err := WriteMarker(dir, next); err != nil {
		w.reportOnce(err.Error())
		f.leaveBehind(m, to)
		return
	}
	w.finishMove(f, byID, m, next)
	f.certain[to] = f.moved[m.SessionID] == to
}

// finishMove moves what is kept for old's session to next's id and removes
// old's marker, which ends the move. The kept state goes first, and the
// session is watched under the id that state is under: until it has moved the
// session is left behind, and once it has, a step that fails is left to the
// next pass, which finds old's marker still there. Every step can run again.
func (w *Watcher) finishMove(f *followed, byID map[string]Marker, old, next Marker) {
	from, to := old.SessionID, next.SessionID
	if err := moveUnstickState(w.cfg.Home, from, to); err != nil {
		w.reportOnce(err.Error())
		delete(byID, to)
		f.leaveBehind(old, to)
		return
	}
	delete(byID, from)
	byID[to] = next
	f.moved[from] = to
	w.renameSession(from, to)
	err := moveAlertState(w.cfg.Home, from, to)
	if err == nil {
		err = RemoveMarker(hostdir.ObserverWatchedDir(w.cfg.Home), from)
	}
	if err != nil {
		w.reportOnce(err.Error())
		f.unfinished[to] = true
	}
}

// renameSession moves what the watcher remembers of a session to its new id.
// The transcript size isn't among it: the new id has a transcript of its own,
// and a size read from another file says nothing about growth.
func (w *Watcher) renameSession(from, to string) {
	delete(w.sizes, from)
	delete(w.markLooks, from)
	if r, ok := w.last[from]; ok {
		w.last[to] = r
		delete(w.last, from)
	}
	for _, set := range []map[string]bool{w.seenLive, w.liveAtBoot, w.orphanUnreadable} {
		if set[from] {
			set[to] = true
		}
		delete(set, from)
	}
	if b, ok := w.stopUnkept[from]; ok {
		w.stopUnkept[to] = b
		delete(w.stopUnkept, from)
	}
	if d, ok := w.stopDoubts[from]; ok {
		w.stopDoubts[to] = d
		delete(w.stopDoubts, from)
	}
	if a, ok := w.alerts[from]; ok {
		if there, both := w.alerts[to]; !both || earlierAlert(a, there) {
			w.alerts[to] = a
		}
		delete(w.alerts, from)
	}
}

// decide makes the pass's decision for m's session and returns its decision
// lines. It reads the session's kept state once and writes it at most once.
//
// A session whose act is queued, running or not drained yet is left to that
// act's outcome. An in_flight with no act behind it is an act a restart lost.
// It leaves a stopped session with the pending wake it held, a new one, the mark
// of a dropped wake or none of them: recoverLostAct says when. Where no wake is
// owed then, a cant-tell line says outcome-lost, and no attempt is counted. A
// pending wake is finished while the session is still stopped (finishPending).
// The mark a dropped wake leaves goes once a turn has run since the stop
// (checkMark). A session standing on a dialog goes through the decision table; the first pass
// on a dialog keeps its first-seen time, and a pass on no dialog drops it. A
// can't tell pass leaves the state as it is, since it doesn't say the dialog is
// gone, though it drops an orphan note as any class other than idle does. The
// attempt count goes back
// to zero first when the pass says so (resetAttempts; endedFree says the pass
// classes the session as a turn that ended with nothing waiting on a
// person), and for a dialog when a person was active since the latest
// attempt. A state file that can't be
// read is left untouched and a dialog's decision is cant-tell; one that can't
// be written is reported, and the decision still stands on the time this
// pass read. canAct says the host is armed and has an acting function; only
// then is the table's last row act, which starts the act and writes no line
// until its outcome is drained. Where that act was refused before it stopped
// or woke anything, the row starts no act and writes no line until RefusedWait
// has passed; mode-changed, case-changed and disarmed start no such wait
// (settleAct). wakeWaits says that of a wake the session is owed, which waits
// after mode-changed and case-changed too.
func (w *Watcher) decide(m Marker, class Class, endedFree, question bool, callID string, prompt PromptLook, host **hostHistory, canAct bool, now time.Time) (lines []DecisionLine, wakeWaits bool) {
	if w.actor.holds(m.SessionID) {
		return nil, false
	}
	if class == ClassCantTell {
		// A can't tell pass leaves the dialog state as it is, but like any
		// class other than idle it drops an orphan note, so a worker that
		// is idle again waits its own 10 minutes.
		w.dropOrphanNote(m, now)
		return nil, false
	}
	st, err := ReadUnstickState(w.cfg.Home, m.SessionID)
	if err != nil {
		if !standingOnDialog(class) {
			return nil, false
		}
		w.reportSession(m.SessionID, fmt.Sprintf("the unstick state of session %s couldn't be read: %v", m.SessionID, err))
		in := w.decideInput(m, class, question, w.hostFor(host), canAct, now)
		decision, reason := Decide(in)
		line := DecisionLine{T: now, Kind: kindDecision, Session: m.SessionID, Class: class, Decision: decision, Reason: reason, Would: promptOwnerWould(reason)}
		line.showDoubt(in.Facts)
		return []DecisionLine{line}, false
	}
	changed := st.resetAttempts(endedFree, now)
	if class != ClassTurnEndedIdle && st.Orphan != nil {
		// A worker that leaves the idle class drops its note, so a later
		// idle spell waits its own 10 minutes.
		st.Orphan = nil
		changed = true
	}
	if !st.InFlight.IsZero() {
		lines = append(lines, w.recoverLostAct(m, class, &st, now)...)
		changed = true
	}
	if st.confirmStop(class) {
		changed = true
	}
	if st.PendingWake != nil {
		l, wrote := w.finishPending(m, class, &st, host, canAct, now)
		lines = append(lines, l...)
		if wrote {
			return lines, false
		}
		wakeWaits = len(l) == 0
		changed = true
	}
	if w.checkMark(m, class, &st) {
		changed = true
	}
	if !standingOnDialog(class) {
		if next, dropped := st.offDialog(now); dropped || changed {
			next.Updated = now
			w.writeState(m, next)
		}
		return lines, wakeWaits
	}
	st = st.onDialog(class, callID, prompt.ID, now)
	in := w.decideInput(m, class, question, w.hostFor(host), canAct, now)
	st.resetAttemptsOnActivity(in.Facts.LastPersonActivity)
	in.StateOK, in.FirstSeen = true, st.FirstSeen
	in.Attempts, in.Wakes, in.InFlight = st.Attempts, st.Wakes, st.InFlight
	in.PromptRefusal = prompt.Refusal
	// With acting off the answer would change nothing, so no command is
	// started: niwa's own mode record decides, and the mode answer, auto time
	// and hold st keeps stay as the last asking pass left them.
	var mode ModeAnswer
	if canAct && in.PromptOwner == PromptOwnerNone {
		mode = w.askMode(m, DialogFor(class, st.CallID, st.FirstSeen), &st, &in, now)
	}
	// The workspace's needs read is asked only once the mode reads auto: a
	// session that reads interactive is left as interactive whatever the
	// read would say, and its line carries no case.
	var needs Needs
	switch {
	case !canAct:
		// The held row stays out where a needs read takes its place.
		in.NeedsConnected = w.cfg.NeedsConnected != nil && w.cfg.NeedsConnected(m)
	case !(mode.Configured && mode.Fail != ""):
		needs = w.readCase(m, class, &in, now)
	}
	decision, reason := Decide(in)
	if mode.Configured && mode.Fail != "" {
		decision, reason = DecisionCantTell, mode.Fail
	}
	// A session stopped with niwa stop and opened again stands on its dialog
	// with the stop still in force. It starts no act, which the acting
	// function would refuse every time.
	if decision == DecisionAct || decision == DecisionWouldAct {
		if why := w.stopStanding(m, now); why != "" {
			decision, reason = refusalDecision(why), why
		} else if decision == DecisionAct && refusedLately(st.RefusedAt, now) {
			// The line of the refusal stands until the dialog is tried again.
			w.writeState(m, st)
			return lines, wakeWaits
		}
	}
	// The answer gate is asked only about a session the table would get
	// moving, and can only turn that into a leave.
	var verdict AnswerVerdict
	asked := false
	if decision == DecisionWouldAct {
		if verdict = w.unasked(m, false); verdict.Leave {
			asked = true
			decision, reason = refusalDecision(verdict.Reason), verdict.Reason
		}
	} else if decision == DecisionAct && reason == WhyNobodyThere && w.cfg.Answers != nil {
		verdict = w.cfg.Answers(m, DialogFor(class, st.CallID, st.FirstSeen), st, now)
		asked = true
		st.applyAnswer(verdict)
		if verdict.Leave {
			decision, reason = refusalDecision(verdict.Reason), verdict.Reason
		}
	}
	if decision == DecisionAct {
		if w.startAct(m, UnstickRequest{Class: class, CallID: st.CallID, PromptID: prompt.ID, Case: in.Case}, &st, *host, now) {
			return lines, wakeWaits
		}
		// The act couldn't be recorded as begun, so it doesn't start.
		decision, reason = DecisionCantTell, WhyAttemptsUnreadable
	} else {
		w.writeState(m, st)
	}
	line := DecisionLine{
		T:        now,
		Kind:     kindDecision,
		Session:  m.SessionID,
		Class:    class,
		Decision: decision,
		Reason:   reason,
		Would:    promptOwnerWould(reason),
		Attempts: st.Attempts,
		Case:     in.Case,
	}
	if reason == WhyNeedsUnreadable {
		line.Question, line.Command, line.Detail = QuestionNeeds, needs.Command, needs.Detail
	}
	if mode.Configured {
		line.Answers = slices.Clone(mode.Answers)
		line.Basis, line.Holder = mode.Basis, mode.Holder
		if mode.FinalSay && mode.Fail == "" {
			line.ModeSource = ModeSourceNiwa
			if mode.Decides() {
				line.ModeSource = ModeSourceWorkspace
			}
		}
		// A deferral (own-record) names the command too, so the line shows
		// the command handed the session to niwa's own record. An answer
		// that decided the mode names it whichever way it went: one that
		// made the session auto sends it on to a later row, and the line
		// still shows which command did that, unless that row named a
		// question of its own (the needs read's). A configuration that
		// can't be read names no command, as the other questions' line for
		// it doesn't.
		switch {
		case mode.Command == "":
			line.Detail = mode.Detail
		case mode.Fail != "" || mode.Mode == ModeOwnRecord || (mode.Decides() && line.Question == ""):
			line.Question, line.Command, line.Detail = QuestionMode, mode.Command, mode.Detail
		}
	}
	if asked {
		line.Answers = append(line.Answers, verdict.Answers...)
		if verdict.Leave && reason == verdict.Reason {
			line.Question, line.Command, line.Detail = verdict.Question, verdict.Command, verdict.Detail
		}
		if n := verdict.Mode; n != nil {
			line.Basis, line.Holder = n.Basis, n.Holder
			// A deferral (own-record) names the mode command, so the line
			// shows the command handed the session to niwa's own record.
			if n.Answer == ModeOwnRecord && !verdict.Leave {
				line.Question, line.Command = QuestionMode, n.Command
			}
		}
	}
	line.showDoubt(in.Facts)
	return append(lines, line), wakeWaits
}

// decideOrder is the order a pass decides its markers in: the sessions first
// names, in its order, then the rest in marker order.
func decideOrder(markers []Marker, first []string) []int {
	order := make([]int, 0, len(markers))
	taken := make([]bool, len(markers))
	for _, id := range first {
		for i, m := range markers {
			if !taken[i] && m.SessionID == id {
				order = append(order, i)
				taken[i] = true
				break
			}
		}
	}
	for i := range markers {
		if !taken[i] {
			order = append(order, i)
		}
	}
	return order
}

// decideInput is the table's input for m's session from everything but its
// kept state: its facts, as of now, and the host's act history.
func (w *Watcher) decideInput(m Marker, class Class, question bool, host *hostHistory, canAct bool, now time.Time) DecideInput {
	var facts SessionFacts
	if w.cfg.Facts != nil {
		facts = w.cfg.Facts(m, now)
	}
	owner := PromptOwnerNone
	if w.cfg.PromptOwner != nil {
		owner = w.cfg.PromptOwner(m)
	}
	return DecideInput{
		Class: class, PromptOwner: owner, Facts: facts, QuestionPending: question, Now: now,
		HostOK: host.ok, HostActs: host.acts, CanAct: canAct,
	}
}

// unasked is Config.Unasked's verdict for m's session, a zero one without it.
func (w *Watcher) unasked(m Marker, modeOnly bool) AnswerVerdict {
	if w.cfg.Unasked == nil {
		return AnswerVerdict{}
	}
	return w.cfg.Unasked(m, modeOnly)
}

// askMode asks m's workspace's mode command with final_say about its session,
// before the table's own mode row, on the pass's budget: for a dialog the
// session stands on, and for the wake a stop left it owed. The answer is the
// session's mode in in, and st keeps it with the time the mode last turned
// auto, which the table's wait counts from and an act's re-check compares
// with. An answer the command couldn't give moves neither time nor mode: the
// caller makes it a can't tell that leaves the session as it is. Without
// final_say the command isn't asked here (Config.Mode answers not Configured)
// and nothing changes; a dialog's answer gate asks it then, and can only hold
// the session back.
func (w *Watcher) askMode(m Marker, d Dialog, st *UnstickState, in *DecideInput, now time.Time) ModeAnswer {
	if w.cfg.Mode == nil {
		return ModeAnswer{}
	}
	mode := w.cfg.Mode(m, d, now)
	if !mode.Configured {
		return mode
	}
	st.ModeAnswer = mode.Note(now)
	if mode.Decides() {
		in.Facts.Mode = Fact[string]{Value: mode.Mode, OK: true}
	}
	if mode.Fail == "" {
		st.AutoSince = mode.AutoSince
	}
	if mode.FinalSay {
		in.AutoSince = st.AutoSince
	}
	return mode
}

// readCase asks m's workspace's needs read about its session, when one is
// configured, nothing else owns the dialog and the session's mode reads auto,
// and sets in's needs fields from what it gave and the dialog's pending calls,
// read from the transcript now. It returns what the read gave, the zero value
// when it wasn't asked.
func (w *Watcher) readCase(m Marker, class Class, in *DecideInput, now time.Time) Needs {
	if w.cfg.Needs == nil || in.PromptOwner != PromptOwnerNone || !in.Facts.Mode.OK || in.Facts.Mode.Value != ModeAuto {
		return Needs{}
	}
	n := w.cfg.Needs(m, now)
	if !n.Configured {
		return Needs{}
	}
	in.NeedsConnected = true
	calls, err := w.pendingCalls(m)
	in.Case = DialogCase(class, calls, err, n)
	if in.Case == CaseUnreadable && !n.Unreadable {
		n.Detail = "the dialog's pending calls couldn't be read"
	}
	return n
}

// pendingCalls reads the calls m's session's transcript leaves pending.
func (w *Watcher) pendingCalls(m Marker) ([]sources.PendingCall, error) {
	path, err := w.transcriptPath(m)
	if err != nil {
		return nil, err
	}
	return w.pending.Read(path)
}

// hostFor reads the host's act history once a pass, the first time a
// decision needs it.
func (w *Watcher) hostFor(host **hostHistory) *hostHistory {
	if *host == nil {
		*host = w.readHost()
	}
	return *host
}

// dropOrphanNote removes the session's orphan note, if it has one. A state
// that can't be read is left alone; the idle path reports it.
func (w *Watcher) dropOrphanNote(m Marker, now time.Time) {
	st, err := ReadUnstickState(w.cfg.Home, m.SessionID)
	if err != nil || st.Orphan == nil {
		return
	}
	st.Orphan = nil
	st.Updated = now
	w.writeState(m, st)
}

// writeState writes m's session's kept state and reports a write that fails.
// It returns whether the state was written.
func (w *Watcher) writeState(m Marker, st UnstickState) bool {
	if err := WriteUnstickState(w.cfg.Home, m.SessionID, st); err != nil {
		w.reportOnce(err.Error())
		return false
	}
	return true
}

// readArmed reads whether the host is armed as of the pass at now. A marker
// that is missing or can't be used leaves the host unarmed; one that can't be
// used is reported. When a day has passed since the marker was last checked,
// or the clock went back past that check, the record is scored again: if a
// condition no longer holds, the marker is removed and the returned line says
// so, naming the first condition that fails in the summary's order. A record
// that can't be scored, or a marker that can't be removed, leaves the host
// unarmed for this pass and is checked again on the next.
func (w *Watcher) readArmed(now time.Time) (bool, *DecisionLine) {
	home := w.cfg.Home
	a, err := ReadArmed(home)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			w.reportOnce(fmt.Sprintf("%v; acting stays off", err))
		}
		return false, nil
	}
	w.armedBy = a.ArmedBy
	if since := now.Sub(lastArmCheck(home, a)); since >= 0 && since < ArmCheckInterval {
		return true, nil
	}
	s, err := ReadSummary(home)
	if err != nil {
		w.reportOnce(fmt.Sprintf("the armed host's record couldn't be scored, so acting is off until it can be: %v", err))
		return false, nil
	}
	failing := FailingConditions(s)
	if len(failing) == 0 {
		if err := writeArmCheck(home, a, now); err != nil {
			w.reportOnce(err.Error())
		}
		return true, nil
	}
	if err := w.disarm(); err != nil {
		w.reportOnce(fmt.Sprintf("the record fails %q, but acting couldn't be turned off: %v", failing[0], err))
		return false, nil
	}
	return false, &DecisionLine{T: now, Kind: kindDecision, Decision: DecisionLeave, Reason: WhyDisarmed, Condition: failing[0]}
}

// hostHistory is the host's act history as a pass read it; ok is false when
// it couldn't be read.
type hostHistory struct {
	acts []time.Time
	ok   bool
}

// readHost reads the host's act history for a pass. One that can't be read is
// reported and left untouched, and every decision of the pass is cant-tell.
func (w *Watcher) readHost() *hostHistory {
	h, err := ReadUnstickHost(w.cfg.Home)
	if err != nil {
		w.reportOnce(fmt.Sprintf("the host's unstick history couldn't be read: %v", err))
		return &hostHistory{}
	}
	return &hostHistory{acts: h.Acts, ok: true}
}

// sessionLine is the record line for one watched session's reading at now.
func sessionLine(now time.Time, id, workspace, instance string, r Reading) SessionLine {
	return SessionLine{
		T:               now,
		Kind:            kindSession,
		Session:         id,
		Workspace:       workspace,
		Instance:        instance,
		Watched:         true,
		WaitingOnPerson: r.WaitingOnPerson,
		Sources:         r.Sources,
		Class:           r.Class,
		State:           r.Class.State().String(),
		Reason:          r.Reason,
		Would:           r.Would,
	}
}

// readJob reads m's session's job state afresh: what it says about a question
// the session asked, whether the runner holds it for a person, and how much
// work is queued for it. A session the runner continued has its entry under
// the first id. That entry is taken for the session's only when certain says
// this pass's CurrentID tied the two ids together, and reads as unreadable
// otherwise.
func (w *Watcher) readJob(m Marker, certain bool) sources.JobRecord {
	switch {
	case w.cfg.JobsDir == "" || (m.continued() && !certain):
		return sources.JobRecord{Ask: sources.AskUnreadable, Block: sources.JobBlockUnreadable}
	case m.continued():
		return sources.ReadResumedJobRecord(w.cfg.JobsDir, m.SessionID, m.Recorded())
	}
	return sources.ReadJobRecord(w.cfg.JobsDir, m.SessionID)
}

// beforeSecondLook runs between the exiting flag and the second look at the
// watched directory. It does nothing; a test replaces it to write a marker in
// that window, the one a dispatch racing a leaving watcher lands in.
var beforeSecondLook = func() {}

// afterMarkerRemoved runs between the removal of a finished session's marker
// and that of its state. It does nothing; a test replaces it to have a resume,
// a kill or an act's end land there.
var afterMarkerRemoved = func() {}

// leave reports whether the watcher should end now, after a pass, following
// the order Run describes: no marker, the exiting flag, a second look, and a
// final pass line. Anything it can't read or write keeps the watcher running,
// except the final line, which is reported and doesn't keep it.
func (w *Watcher) leave() bool {
	watched := hostdir.ObserverWatchedDir(w.cfg.Home)
	if has, err := HasMarkers(watched); err != nil || has {
		if err != nil {
			fmt.Fprintf(w.cfg.Log, "niwa observe: %v\n", err)
		}
		return false
	}
	exiting := hostdir.ObserverExitingPath(w.cfg.Home)
	if err := writeStamp(exiting, w.cfg.Now()); err != nil {
		fmt.Fprintf(w.cfg.Log, "niwa observe: %v\n", err)
		return false
	}
	beforeSecondLook()
	if has, err := HasMarkers(watched); err != nil || has {
		if err != nil {
			fmt.Fprintf(w.cfg.Log, "niwa observe: %v\n", err)
		}
		if err := removeIfPresent(exiting); err != nil {
			fmt.Fprintf(w.cfg.Log, "niwa observe: %v\n", err)
		}
		return false
	}
	if err := w.recordFinal(); err != nil {
		fmt.Fprintf(w.cfg.Log, "niwa observe: the final pass couldn't be recorded: %v\n", err)
	}
	return true
}

// recordFinal appends the pass line of a watcher that is ending: no sessions,
// nothing read, and final set.
func (w *Watcher) recordFinal() error {
	now := w.cfg.Now().UTC()
	data, err := encodeLines(PassLine{
		T:          now,
		Kind:       kindPass,
		PID:        w.cfg.PID,
		Runner:     w.version,
		RunnerPath: w.runnerPath,
		Counts:     map[string]int{},
		Unchanged:  []string{},
		Final:      true,
	})
	if err != nil {
		return err
	}
	return appendRecord(hostdir.ObserverRecordDir(w.cfg.Home), now, data)
}

// readTrees asks for the readings of queries in one call, or none when no
// session needs one.
func (w *Watcher) readTrees(ctx context.Context, queries []TreeQuery) map[string]TreeReading {
	if len(queries) == 0 || w.cfg.Trees == nil {
		return nil
	}
	return w.cfg.Trees(ctx, queries)
}

// answered is the hook's answer for a session with rows, every part the hook
// left unread made unreadable: the verdict for a session with no row, the
// tree always, and the pid's process for a row with a pid.
func answered(r TreeReading, rows []runner.Row) TreeReading {
	if r.Tree == TreeUnread {
		r.Tree = TreeUnreadable
	}
	if len(rows) == 0 {
		if r.Liveness == LivenessUnread {
			r.Liveness = LivenessUnreadable
		}
		r.Process = ProcessUnread
		return r
	}
	r.Liveness = LivenessUnread
	if rows[0].PID <= 0 {
		r.Process = ProcessUnread
	} else if r.Process == ProcessUnread {
		r.Process = ProcessUnreadable
	}
	return r
}

// readDaemonJobs reads the daemon log once for the jobs a pass needs, or
// not at all when none does. With no log configured every job has no event.
func (w *Watcher) readDaemonJobs(jobs map[string]bool) (map[string]sources.DaemonJob, error) {
	if len(jobs) == 0 || w.cfg.DaemonLog == "" {
		return nil, nil
	}
	read, err := sources.ReadDaemonJobs(w.cfg.DaemonLog, jobs)
	if err != nil {
		if msg := fmt.Sprintf("the daemon log couldn't be read: %v", err); !w.reported[msg] {
			w.reported[msg] = true
			fmt.Fprintf(w.cfg.Log, "niwa observe: %s\n", msg)
		}
	}
	return read, err
}

// rebooted reports whether a reboot explains why session, whose job the
// daemon log last claimed at claimed and never settled, has no live process:
// the claim is from before the machine started, and so is the session's last
// live line on the record. The record is read once per watcher, since what it
// says from before the start doesn't change after it. markers are the pass's
// own: the line that ties a session's new id to its old one may not be on the
// record yet, and its marker names both. Anything that can't be read is
// reported once and explains nothing.
func (w *Watcher) rebooted(session string, claimed time.Time, markers []Marker) bool {
	if w.cfg.BootTime == nil || claimed.IsZero() {
		return false
	}
	boot, err := w.cfg.BootTime()
	if err != nil {
		w.reportOnce(fmt.Sprintf("when the machine started couldn't be read: %v", err))
		return false
	}
	if !claimed.Before(boot) {
		return false
	}
	if w.liveAtBoot == nil {
		lines, err := readHostRecord(w.cfg.Home)
		if err != nil {
			w.reportOnce(fmt.Sprintf("the record couldn't be read for what ran before the machine started: %v", err))
			return false
		}
		w.liveAtBoot = liveBefore(lines, boot)
		for _, m := range markers {
			carryLive(w.liveAtBoot, m.PreviousID, m.SessionID)
		}
	}
	return w.liveAtBoot[session]
}

// liveBefore is the watched sessions whose last line before t shows a live
// process. A listing-unreadable line says nothing of the session, so the one
// before it stands, and a line that names the session's previous id, whenever
// it was written, carries that id's answer over.
func liveBefore(lines []recordLine, t time.Time) map[string]bool {
	live := map[string]bool{}
	for _, l := range lines {
		s := l.session
		if s != nil {
			carryLive(live, s.PreviousSession, s.Session)
		}
		if s == nil || !s.Watched || s.Reason == ReasonListingUnreadable || !s.T.Before(t) {
			continue
		}
		live[s.Session] = s.Sources.PID > 0 && s.Sources.Status != ""
	}
	return live
}

// carryLive moves what live says of the id from, if anything, to the id to.
func carryLive(live map[string]bool, from, to string) {
	if was, ok := live[from]; ok {
		live[to] = was
		delete(live, from)
	}
}

// readTurn reads how the last turn of m's session's transcript at path ended,
// and what its error line says when it ended on one, refusing a transcript
// inside the session's instance.
func (w *Watcher) readTurn(m Marker, path string) (sources.TurnEnd, sources.TurnError) {
	end, turnErr, err := sources.ReadTurn(path, m.Instance)
	if err != nil {
		w.reportSession(m.SessionID, fmt.Sprintf("the transcript of session %s couldn't be read: %v", m.SessionID, err))
	}
	return end, turnErr
}

// transcriptPath is the path of m's session's transcript, refused when niwa
// can name none or it lies inside the session's instance, the same refusal
// readTurn makes, so the watcher never opens a file inside an instance.
func (w *Watcher) transcriptPath(m Marker) (string, error) {
	path := ""
	if w.cfg.Transcript != nil {
		path = w.cfg.Transcript(m)
	}
	if path == "" {
		return "", errors.New("niwa can name no transcript for it")
	}
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return "", errors.New("the transcript path is not absolute and clean")
	}
	if inst := filepath.Clean(m.Instance); m.Instance != "" && (path == inst || strings.HasPrefix(path, inst+string(filepath.Separator))) {
		return "", errors.New("the transcript path is inside the instance")
	}
	return path, nil
}

// readGrowth reads the size of m's session's transcript at path and compares
// it with the size sizes holds for the session, the one from the last
// recorded pass, then puts the new size in sizes. The file must be a regular
// file the user owns, looked at without following a symlink; anything else,
// or a path refused (pathErr), is unreadable and leaves sizes as it is.
func (w *Watcher) readGrowth(m Marker, path string, pathErr error, sizes map[string]int64) Growth {
	err := pathErr
	var size int64
	if err == nil {
		size, err = transcriptSize(path)
	}
	if err != nil {
		w.reportSession(m.SessionID, fmt.Sprintf("the transcript size of session %s couldn't be read: %v", m.SessionID, err))
		return GrowthUnreadable
	}
	prev, had := sizes[m.SessionID]
	sizes[m.SessionID] = size
	switch {
	case !had:
		return GrowthFirst
	case size > prev:
		return GrowthGrew
	default:
		return GrowthSame
	}
}

// seenLiveAfter is whether a session is known to have run since its job's
// last settle once the pass that took snapshot s and reading r is recorded:
// a live row sets it; a settle the daemon log read for the job, or a stop
// class other than process died, clears it; anything else, an unreadable
// listing included, leaves it as the snapshot carried it.
func seenLiveAfter(s Snapshot, r Reading) bool {
	if r.Sources.PID > 0 && r.Sources.Status != "" {
		return true
	}
	switch s.Daemon {
	case sources.DaemonDone, sources.DaemonKilled, sources.DaemonCrashed, sources.DaemonRetired, sources.DaemonUnknownSettle:
		return false
	}
	if r.Class.State() == StateStopped && r.Class != ClassProcessDied {
		return false
	}
	return s.SeenLive
}

// relaunchUnread reports whether the runner's relaunch note is still to be
// read after last, the session's reading at the pass before: not when that
// one already recorded the death. A reboot reading counts as the can't tell
// it is decided as (DecidedClass), so the pass that finds the session back
// decides about it as it would have without that reading.
func relaunchUnread(last Reading) bool { return DecidedClass(last) != ClassProcessDied }

// readRelaunch reports whether m's session's transcript at path gained the
// runner's relaunch note past from, its size at the last recorded pass. It is
// read only for a live row whose transcript grew since that pass, and only
// when the pass before didn't already record the session's process as dead,
// so one death gives one process died. A transcript that can't be read gives
// no reading: false, reported once, and the row decides the class.
func (w *Watcher) readRelaunch(m Marker, path string, from int64) bool {
	found, err := sources.ReadRelaunchNote(path, from)
	if err != nil {
		w.reportSession(m.SessionID, fmt.Sprintf("the transcript of session %s couldn't be read for a relaunch: %v", m.SessionID, err))
		return false
	}
	return found
}

// transcriptSize is the size of the regular file at path, which the user must
// own. A symlink is not followed.
func transcriptSize(path string) (int64, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return 0, err
	}
	if !info.Mode().IsRegular() {
		return 0, errors.New("the transcript is not a regular file")
	}
	if !hostdir.OwnedByUser(info) {
		return 0, errors.New("the transcript is not owned by the current user")
	}
	return info.Size(), nil
}

// questionTools are the tool calls that put a question to a person. Retask
// reads the same list through IsQuestionTool, so the observer's question
// dialog and retask's waiting-on-a-person check agree on what a question is.
var questionTools = map[string]bool{"AskUserQuestion": true, "ExitPlanMode": true}

// IsQuestionTool reports whether a tool call of this name puts a question to
// a person.
func IsQuestionTool(name string) bool { return questionTools[name] }

// readStatusRecord reads Claude Code's per-process status record for the
// first usable live row of m's session the listing shows at a permission
// prompt, and says whether it reads waiting on one. A record that can't be
// trusted is reported once and read as unreadable, which leaves the
// transcript's verdict as it is.
func (w *Watcher) readStatusRecord(m Marker, rows []runner.Row) sources.StatusRecord {
	for _, row := range rows {
		if row.Unusable || !live(row) || row.WaitingFor != waitingPermissionPrompt {
			continue
		}
		rec, err := sources.ReadStatusRecord(w.cfg.SessionsDir, row.PID, m.SessionID)
		if err != nil {
			w.reportSession(m.SessionID, fmt.Sprintf("the status record of session %s couldn't be read: %v", m.SessionID, err))
		}
		return rec
	}
	return sources.StatusRecordUnread
}

// promptSources is where to read about the dialog m's session stands on, at
// the live row rows hold. certain is readJob's.
func (w *Watcher) promptSources(m Marker, rows []runner.Row, certain bool) PromptSources {
	s := PromptSources{Session: m.SessionID, Recorded: m.Recorded(), JobsDir: w.cfg.JobsDir, SessionsDir: w.cfg.SessionsDir, Pending: &w.pending}
	for _, row := range rows {
		if !row.Unusable && live(row) {
			s.WaitingFor, s.PID = row.WaitingFor, row.PID
			break
		}
	}
	// An id that isn't certain may name another session's job state, so none is
	// read: that counts as an unreadable one, and the dialog is left.
	if m.continued() && !certain {
		s.JobsDir = ""
	}
	if path, err := w.transcriptPath(m); err == nil {
		s.Transcript = path
	}
	if w.cfg.ProcessStart != nil {
		s.Started = w.cfg.ProcessStart(s.PID)
	}
	return s
}

// readPending reads whether the last turn of m's session's transcript at path
// holds a tool call with no result yet, and whether one of those calls is a
// question tool. A path refused (pathErr), a transcript that can't be read,
// and one whose open calls can't be told are unreadable.
//
// callID is the dialog's call: a question tool's call when one is pending,
// otherwise the first pending call, "" when none is or they couldn't be read.
func (w *Watcher) readPending(m Marker, path string, pathErr error) (Pending, bool, string) {
	if pathErr != nil {
		return PendingUnreadable, false, ""
	}
	calls, err := w.pending.Read(path)
	if err != nil {
		w.reportSession(m.SessionID, fmt.Sprintf("the pending tool calls of session %s couldn't be read: %v", m.SessionID, err))
		return PendingUnreadable, false, ""
	}
	question := false
	for _, c := range calls {
		if questionTools[c.Name] {
			question = true
		}
	}
	if len(calls) > 0 {
		return PendingYes, question, dialogCall(calls)
	}
	return PendingNo, false, ""
}

// maxCallIDLen bounds a pending call id the alert store keeps. A real one is
// a few dozen bytes.
const maxCallIDLen = 128

// alertCallID is the dialog's call id as the alert store keeps it: "" when
// it isn't a bare name within maxCallIDLen.
func alertCallID(id string) string {
	if !runner.BareName(id) || len(id) > maxCallIDLen {
		return ""
	}
	return id
}

// passEntry is one session a pass reads: a marker's, or, on a host with an
// alert route, a live session the listing shows that has no marker. An
// unwatched entry's marker carries only its session id; cwd and name come
// from its listing row and never reach the record. transcript and callID
// are filled as the pass reads them, and pending, when set, is the reader an
// alert's detail goes through.
type passEntry struct {
	m          Marker
	watched    bool
	cwd, name  string
	transcript string
	pending    *sources.PendingReader
	callID     string
	// leftToPerson says the pass's look at the session's dialog found a
	// subagent's call open beside another one. niwa doesn't act while
	// that is so, and an alert says so. Each pass looks again.
	leftToPerson bool
}

// passEntries is the pass's sessions: one per marker, in marker order, then,
// when unwatched is set, one per session with a live, usable row in listing
// that no marker names, sorted by session id. A session with a marker is
// never also an unwatched entry, and neither is an id in other, which a
// marked session runs under but couldn't be moved to.
func passEntries(markers []Marker, listing runner.Listing, other map[string]bool, unwatched bool) []passEntry {
	entries := make([]passEntry, 0, len(markers))
	marked := make(map[string]bool, len(markers))
	for _, m := range markers {
		marked[m.SessionID] = true
		e := passEntry{m: m, watched: true}
		for _, row := range listing.Matching(m.SessionID) {
			if e.name == "" {
				e.name = row.Name
			}
			if e.cwd == "" {
				e.cwd = row.Cwd
			}
		}
		entries = append(entries, e)
	}
	if !unwatched {
		return entries
	}
	var extra []passEntry
	seen := map[string]bool{}
	for _, row := range listing.Rows {
		id := row.SessionID
		if row.Unusable || !live(row) || !runner.BareName(id) || marked[id] || other[id] || seen[id] {
			continue
		}
		seen[id] = true
		extra = append(extra, passEntry{m: Marker{SessionID: id}, cwd: row.Cwd, name: row.Name})
	}
	sort.Slice(extra, func(i, j int) bool { return extra[i].m.SessionID < extra[j].m.SessionID })
	return append(entries, extra...)
}

// entryTranscriptPath is the transcript of e's session. A marker entry's goes
// through transcriptPath. An unwatched entry has no instance: its transcript
// is named by the same Config.Transcript function, from its row's working
// directory, and refused when the row gave none or the path isn't absolute
// and clean.
func (w *Watcher) entryTranscriptPath(e passEntry) (string, error) {
	if e.watched {
		return w.transcriptPath(e.m)
	}
	if e.cwd == "" || !filepath.IsAbs(e.cwd) || filepath.Clean(e.cwd) != e.cwd {
		return "", errors.New("its listing row gives no usable working directory")
	}
	path := ""
	if w.cfg.Transcript != nil {
		path = w.cfg.Transcript(Marker{SessionID: e.m.SessionID, Instance: e.cwd})
	}
	if path == "" {
		return "", errors.New("niwa can name no transcript for it")
	}
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return "", errors.New("the transcript path is not absolute and clean")
	}
	return path, nil
}

// dialogCall is the call a dialog stands on: the first pending question
// tool's call, otherwise the first pending call.
func dialogCall(calls []sources.PendingCall) string {
	for _, c := range calls {
		if questionTools[c.Name] {
			return c.ID
		}
	}
	if len(calls) > 0 {
		return calls[0].ID
	}
	return ""
}

// readQuestionCall reads the call a session on a question dialog stands on,
// for the answer gate's request and for the act, whose last look before the
// stop compares it (StillStands): nothing classifies from it, and a transcript
// that can't be read gives "" without a report.
func (w *Watcher) readQuestionCall(path string, pathErr error) string {
	if pathErr != nil {
		return ""
	}
	calls, err := w.pending.Read(path)
	if err != nil {
		return ""
	}
	return dialogCall(calls)
}

// resolveRunner finds the runner again through Config.Resolve, before a
// pass's listing. A binary other than the last pass's has its version read
// again and is said once in the log; one that can't be found leaves the pass
// with no runner, so its listing fails and the pass line names no binary.
func (w *Watcher) resolveRunner(ctx context.Context) {
	if w.cfg.Resolve == nil {
		return
	}
	r, path, err := w.cfg.Resolve()
	if err != nil {
		w.reader, w.runnerPath, w.version = runner.Unavailable(err), "", ""
		return
	}
	if path == w.runnerPath && w.version != "" {
		w.reader = r
		return
	}
	version, verr := r.Version(ctx)
	if verr != nil {
		w.reportFault("version", runner.FaultKind(verr), fmt.Sprintf("the runner version couldn't be read: %v", verr))
	}
	if w.runnerPath != "" && path != w.runnerPath {
		fmt.Fprintf(w.cfg.Log, "niwa observe: the runner is now %s (%s), was %s (%s)\n", path, version, w.runnerPath, w.version)
	}
	w.reader, w.runnerPath, w.version = r, path, version
}

// reportFault writes msg to the log the first time the watcher sees a fault
// of this kind on this listing ("session" or "process"), and never again for
// the watcher's lifetime: a listing that fails every pass logs one line per
// kind of fault, not one per pass.
// finishActs is the watcher's last step: no queued act starts, the act
// running (if any) is waited for up to ActDrain, and every outcome is
// settled into its session's state and the record, as a pass would. An act
// still running once ActDrain runs out is stopped by ending its context,
// and a stop line names it. A delivered wake the ledger doesn't show sets
// the ledger latch, so the next watcher turns acting off.
func (w *Watcher) finishActs() {
	if w.actor == nil {
		return
	}
	job := w.actor.stop()
	start := time.Now()
	if job != nil {
		deadline := time.NewTimer(w.cfg.ActDrain)
		tick := time.NewTicker(20 * time.Millisecond)
	wait:
		for w.actor.busy() {
			select {
			case <-deadline.C:
				break wait
			case <-tick.C:
			}
		}
		deadline.Stop()
		tick.Stop()
	}
	now := w.cfg.Now().UTC()
	var values []any
	if job != nil && w.actor.busy() {
		waited := time.Since(start).Round(time.Second)
		fmt.Fprintf(w.cfg.Log, "niwa observe: stopping with the act on session %s unfinished after waiting %s\n", job.m.SessionID, waited)
		values = append(values, UnfinishedActLine{T: now, Kind: kindUnfinished, PID: w.cfg.PID, Session: job.m.SessionID, Class: job.req.Class, Waited: waited.String()})
	}
	w.actCancel()
	settled, ledgerMissing := w.settleActs()
	values = append(settled, values...)
	if ledgerMissing {
		if err := writeLedgerLatch(w.cfg.Home, now); err != nil {
			fmt.Fprintf(w.cfg.Log, "niwa observe: %v\n", err)
		}
	}
	if len(values) == 0 {
		return
	}
	data, err := encodeLines(values...)
	if err == nil {
		err = appendRecord(hostdir.ObserverRecordDir(w.cfg.Home), now, data)
	}
	if err != nil {
		fmt.Fprintf(w.cfg.Log, "niwa observe: the acts finished on the way out couldn't be recorded: %v\n", err)
	}
}

func (w *Watcher) reportFault(listing, kind, msg string) {
	key := listing + "\x00" + kind
	if w.faults[key] {
		return
	}
	w.faults[key] = true
	fmt.Fprintf(w.cfg.Log, "niwa observe: %s\n", msg)
}

// reportSession writes msg, a message about session, to the log the first
// time the watcher sees it for that session. What it has written for a
// session is forgotten once a recorded pass no longer reads the session.
func (w *Watcher) reportSession(session, msg string) {
	set := w.sessionReported[session]
	if set == nil {
		if w.sessionReported == nil {
			w.sessionReported = map[string]map[string]bool{}
		}
		set = map[string]bool{}
		w.sessionReported[session] = set
	}
	if !set[msg] {
		set[msg] = true
		fmt.Fprintf(w.cfg.Log, "niwa observe: %s\n", msg)
	}
}

// reportOnce writes msg to the log the first time the watcher sees it. A
// message about one session goes through reportSession instead.
func (w *Watcher) reportOnce(msg string) {
	if !w.reported[msg] {
		w.reported[msg] = true
		fmt.Fprintf(w.cfg.Log, "niwa observe: %s\n", msg)
	}
}

// Run is the watcher process. It makes the observer tree private, takes the
// host's lifetime lock (waiting up to cfg.LockWait) and holds it until ctx
// ends. When the wait ends with another watcher still holding the lock, it
// returns nil, so a racing start exits 0 and the watcher from before stays
// the watcher. Holding the lock, it reads the runner version once, runs a
// pass at once and then one every cfg.Interval until ctx ends, and returns
// nil then. A pass that fails is reported to the log and the next one runs
// on time.
//
// Once it holds the lock it removes the exiting flag and the spawned file a
// command left (lifecycle.go): from here on it is the watcher a command finds.
// It then prunes the record (retention.go), and again before the first pass
// of each new UTC day, gives each marker that names no dispatch the id of its
// own where that can be told (nameDispatches), and fills in (fillIn) a marker
// for each live dispatched session that has none, so a session dispatched
// before this watcher started is read from its first pass. Kept states an
// earlier watcher left with no marker are cleared then (clearUnmarkedStates).
//
// A pass removes the marker of a session it recorded finished or gone. After a
// pass that leaves no marker, the watcher ends: it writes the exiting flag,
// looks at the watched directory once more, and, still finding no marker,
// records a final pass line and returns. A marker found on that second look
// was written while the watcher was leaving; the watcher removes the flag and
// stays, and the marker's session is read at the next pass. The flag goes
// before the second look so that a command writing a marker after it always
// finds the flag, and starts a new watcher that waits for the lock this one is
// about to release. When the watched directory can't be read, the watcher
// stays.
func Run(ctx context.Context, cfg Config) error {
	cfg = cfg.withDefaults()
	if cfg.Reader == nil {
		return errors.New("the session watcher has no runner to read")
	}
	if err := hostdir.EnsureObserverTree(cfg.Home); err != nil {
		return err
	}
	release, err := filelock.WaitFileLock(ctx, hostdir.ObserverLockPath(cfg.Home), fmt.Sprintf("niwa observe run %d", cfg.PID), cfg.LockWait)
	switch {
	case errors.Is(err, filelock.ErrLockHeld):
		return nil
	case err != nil && ctx.Err() != nil:
		return nil
	case err != nil:
		return err
	}
	defer release()
	// The unreadable file is this watcher's to keep from here on: one an
	// earlier watcher left says nothing about this one, and none outlives
	// the watcher that wrote it.
	unreadable := hostdir.ObserverListingUnreadablePath(cfg.Home)
	defer func() { _ = removeIfPresent(unreadable) }()
	if cfg.NiwaVersion != "" {
		if err := WriteWatcherVersion(cfg.Home, WatcherVersion{PID: cfg.PID, Version: cfg.NiwaVersion, Self: true}); err != nil {
			fmt.Fprintf(cfg.Log, "niwa observe: %v\n", err)
		}
		defer removeWatcherVersion(cfg.Home, cfg.PID)
	}
	for _, path := range []string{hostdir.ObserverExitingPath(cfg.Home), hostdir.ObserverSpawnedPath(cfg.Home), unreadable} {
		if err := removeIfPresent(path); err != nil {
			fmt.Fprintf(cfg.Log, "niwa observe: %v\n", err)
		}
	}

	version, err := cfg.Reader.Version(ctx)
	if err != nil {
		fmt.Fprintf(cfg.Log, "niwa observe: the runner version couldn't be read: %v\n", err)
	}
	w := NewWatcher(cfg, version)
	// However the watcher ends, an act it is in the middle of finishes
	// first, while the lock is still held.
	defer w.finishActs()
	w.prune()
	nameDispatches(cfg)
	fillIn(ctx, cfg)
	clearUnmarkedStates(cfg)
	ticker := time.NewTicker(cfg.Interval)
	defer ticker.Stop()
	for {
		w.prune()
		if err := w.Pass(ctx); err != nil {
			fmt.Fprintf(cfg.Log, "niwa observe: a pass couldn't be recorded: %v\n", err)
		}
		if w.leave() {
			return nil
		}
		// An act's outcome brings the next pass forward, so the act's line
		// lands as soon as it ended rather than a whole interval later.
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		case <-w.actor.readyChan():
		}
	}
}

// nameDispatches writes into each marker the dispatch id cfg.OwnDispatchID
// gives for it, and changes nothing else in it. Both markers of a move that
// was cut short name one recorded session, so both get the same id and stay
// one dispatch's. A marker that can't be written is logged and stays as it is
// until the next start.
func nameDispatches(cfg Config) {
	if cfg.OwnDispatchID == nil {
		return
	}
	dir := hostdir.ObserverWatchedDir(cfg.Home)
	markers, _ := ReadMarkers(dir)
	for _, m := range markers {
		id := cfg.OwnDispatchID(m)
		if id == "" {
			continue
		}
		m.DispatchID = id
		if err := WriteMarker(dir, m); err != nil {
			fmt.Fprintf(cfg.Log, "niwa observe: %v\n", err)
		}
	}
}

// fillIn writes a marker for each live dispatched session cfg.FillIn finds
// that has none. It reads one runner listing for that, under
// cfg.FillInTimeout, and when the listing can't be read it fills in nothing
// and says so once. It leaves the marker of a session that has one untouched:
// the one dispatch wrote is never replaced, and a session the runner continued
// gets none beside the one it has under an earlier id. Every error FillIn
// returns, and every marker that can't be written, is logged once; none stops
// the watcher.
func fillIn(ctx context.Context, cfg Config) {
	if cfg.FillIn == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, cfg.FillInTimeout)
	defer cancel()
	listing, err := cfg.Reader.List(ctx)
	if err != nil {
		fmt.Fprintf(cfg.Log, "niwa observe: no session was filled in at start: the session listing couldn't be read: %v\n", err)
		return
	}
	markers, errs := cfg.FillIn(ctx, listing)
	seen := map[string]bool{}
	for _, err := range errs {
		if msg := err.Error(); !seen[msg] {
			seen[msg] = true
			fmt.Fprintf(cfg.Log, "niwa observe: filling in: %s\n", msg)
		}
	}
	dir := hostdir.ObserverWatchedDir(cfg.Home)
	watched := map[string]bool{}
	there, _ := ReadMarkers(dir)
	for _, m := range there {
		watched[m.Recorded()] = true
	}
	free := func(id string) bool {
		_, err := os.Lstat(filepath.Join(dir, id+markerSuffix))
		return errors.Is(err, os.ErrNotExist)
	}
	for _, m := range markers {
		if !runner.BareName(m.SessionID) {
			fmt.Fprintf(cfg.Log, "niwa observe: not filling in session %q: its id is not a bare name\n", m.SessionID)
			continue
		}
		if watched[m.Recorded()] || !free(m.SessionID) || !free(m.Recorded()) {
			// A marker is there already (or can't be checked): leave it.
			continue
		}
		if err := WriteMarker(dir, m); err != nil {
			fmt.Fprintf(cfg.Log, "niwa observe: %v\n", err)
		}
	}
}

// decideOrphan is the orphan path for m's session, which the pass classed as
// idle, and returns the line it writes, nil when nothing changed. It reads
// the session's kept state again, after decide wrote it, and writes it only
// when the note changes. A session with an act on it, in flight or owed a
// wake, is left to that act. A state that can't be read writes a
// state-unreadable line once per observer run and is left as it is.
func (w *Watcher) decideOrphan(m Marker, now time.Time) *DecisionLine {
	if w.actor.holds(m.SessionID) {
		return nil
	}
	st, err := ReadUnstickState(w.cfg.Home, m.SessionID)
	if err != nil {
		if w.orphanUnreadable[m.SessionID] {
			return nil
		}
		if w.orphanUnreadable == nil {
			w.orphanUnreadable = map[string]bool{}
		}
		w.orphanUnreadable[m.SessionID] = true
		return &DecisionLine{T: now, Kind: kindDecision, Session: m.SessionID, Class: ClassTurnEndedIdle, Decision: DecisionCantTell, Reason: WhyStateUnreadable}
	}
	delete(w.orphanUnreadable, m.SessionID)
	if !st.InFlight.IsZero() || st.PendingWake != nil {
		return nil
	}
	in := OrphanInput{Kept: st.Orphan, Now: now}
	if w.cfg.Parent != nil {
		in.Parent = w.cfg.Parent(m)
	} else {
		in.Parent = ParentFacts{OK: true}
	}
	if w.cfg.Owner != nil {
		in.Owner = func(parent string, goneSince time.Time) OwnerAnswer {
			return w.cfg.Owner(m, parent, goneSince, now)
		}
	}
	if w.cfg.Ancestors != nil {
		in.Ancestors = func(parent string) AncestorFacts {
			return w.cfg.Ancestors(m, parent)
		}
	}
	r := DecideOrphan(in)
	if !r.changedFrom(st.Orphan) {
		if st.Orphan != nil && !st.Orphan.GoneSince.Equal(r.GoneSince) {
			st.Orphan.GoneSince = r.GoneSince
			st.Updated = now
			w.writeState(m, st)
		}
		return nil
	}
	st.Orphan = r.note()
	st.Updated = now
	// A note that can't be kept is reported, and the line comes again on
	// the next pass that can't compare against it.
	w.writeState(m, st)
	l := r.line(m, st.Attempts, now)
	return &l
}
