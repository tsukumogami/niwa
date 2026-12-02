// Package observe is the session watcher: the pass loop, the classifier and
// the record. It observes the sessions niwa dispatched and records what it
// sees, and it acts on none of them.
//
// That holds by construction rather than by care. The package imports no
// code that launches, stops, resumes, retasks, destroys or attaches to a
// session (import_test.go fails the build otherwise); its only access to the
// runner is runner.Reader, whose exec wrapper runs nothing but the listing and
// the version query; and its would-have actions are values with no code
// behind them.
package observe

import (
	"context"
	"errors"
	"fmt"
	"io"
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
)

// Config is what a watcher runs with. Every field a test needs to replace is
// here, so a test runs passes against a fake runner, a fake clock and a
// temporary home.
type Config struct {
	// Home is the home directory whose ~/.niwa/observer the watcher keeps.
	Home string
	// Reader is the runner.
	Reader runner.Reader
	// RunnerPath is the resolved runner binary, for the pass line.
	RunnerPath string
	// PID is the watcher's process id, for the pass line and the lock's
	// holder line.
	PID int
	// Now is the clock; time.Now when nil.
	Now func() time.Time
	// Interval is the time between passes; DefaultInterval when zero.
	Interval time.Duration
	// LockWait is how long to wait for the lifetime lock; DefaultLockWait
	// when zero.
	LockWait time.Duration
	// Log receives what the watcher has to say about itself (a marker it
	// skipped, a pass it couldn't record); io.Discard when nil.
	Log io.Writer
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
	// DaemonLog is the runner's daemon log, which says how each job last
	// settled. Empty means the runner keeps none, the same as a log that
	// doesn't exist: no job has an event.
	DaemonLog string
}

// TreeQuery names one session whose reading a pass needs, the instance it ran
// in, and its row's pid (zero when it has no row or the row has no pid).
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
	if c.Log == nil {
		c.Log = io.Discard
	}
	return c
}

// Watcher runs passes. It remembers each watched session's last recorded
// reading, so a pass writes a session line only when that changes.
type Watcher struct {
	cfg      Config
	version  string
	last     map[string]Reading
	reported map[string]bool
}

// NewWatcher returns a watcher that has recorded nothing yet, so its first
// pass writes a line for every watched session. version is the runner
// version every pass line carries.
func NewWatcher(cfg Config, version string) *Watcher {
	return &Watcher{
		cfg:      cfg.withDefaults(),
		version:  version,
		last:     map[string]Reading{},
		reported: map[string]bool{},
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
func (w *Watcher) Pass(ctx context.Context) error {
	markers, bad := ReadMarkers(hostdir.ObserverWatchedDir(w.cfg.Home))
	for _, err := range bad {
		if msg := err.Error(); !w.reported[msg] {
			w.reported[msg] = true
			fmt.Fprintf(w.cfg.Log, "niwa observe: %s\n", msg)
		}
	}

	var listing runner.Listing
	var listErr error
	if len(markers) > 0 {
		listing, listErr = w.cfg.Reader.List(ctx)
		if listErr != nil {
			fmt.Fprintf(w.cfg.Log, "niwa observe: the session listing couldn't be read: %v\n", listErr)
		}
	}

	now := w.cfg.Now().UTC()
	pass := PassLine{
		T:          now,
		Kind:       kindPass,
		PID:        w.cfg.PID,
		Runner:     w.version,
		RunnerPath: w.cfg.RunnerPath,
		Counts:     map[string]int{},
		Unchanged:  []string{},
		Unreadable: listErr != nil,
	}
	snaps := make([]Snapshot, len(markers))
	var queries []TreeQuery
	for i, m := range markers {
		snaps[i] = Snapshot{Session: m.SessionID, ListingUnreadable: listErr != nil}
		if listErr != nil {
			continue
		}
		rows := listing.Matching(m.SessionID)
		snaps[i].Rows = rows
		switch {
		case NeedsTree(rows):
			q := TreeQuery{Session: m.SessionID, Instance: m.Instance}
			if len(rows) == 1 {
				q.PID = rows[0].PID
			}
			queries = append(queries, q)
		case NeedsAsk(rows):
			snaps[i].Ask = sources.ReadAsk(w.cfg.JobsDir, m.SessionID)
		}
	}
	trees := w.readTrees(ctx, queries)
	jobs := map[string]bool{}
	for i, m := range markers {
		if snaps[i].ListingUnreadable || !NeedsTree(snaps[i].Rows) {
			continue
		}
		snaps[i].Tree = answered(trees[m.SessionID], snaps[i].Rows)
		if NeedsStopSources(snaps[i].Rows, snaps[i].Tree.Tree) {
			snaps[i].TurnEnd = w.readTurnEnd(m)
			if id := snaps[i].Rows[0].ID; id != "" {
				jobs[id] = true
			}
		}
	}
	events, daemonErr := w.readDaemonEvents(jobs)
	for i := range markers {
		if snaps[i].ListingUnreadable || !NeedsStopSources(snaps[i].Rows, snaps[i].Tree.Tree) {
			continue
		}
		if daemonErr != nil {
			snaps[i].Daemon = sources.DaemonUnreadable
			continue
		}
		snaps[i].Daemon = events[snaps[i].Rows[0].ID]
	}

	var values []any
	var finished []string
	next := make(map[string]Reading, len(markers))
	for i, m := range markers {
		r := Classify(snaps[i])
		next[m.SessionID] = r
		if r.Class == ClassFinished || r.Class == ClassGone {
			finished = append(finished, m.SessionID)
		}
		pass.Counts[string(r.Class)]++
		if prev, ok := w.last[m.SessionID]; ok && prev == r {
			pass.Unchanged = append(pass.Unchanged, shortID(m.SessionID))
			continue
		}
		values = append(values, SessionLine{
			T:         now,
			Kind:      kindSession,
			Session:   m.SessionID,
			Workspace: m.WorkspaceRoot,
			Instance:  m.Instance,
			Sources:   r.Sources,
			Class:     r.Class,
			State:     r.Class.State().String(),
			Reason:    r.Reason,
			Would:     r.Would,
		})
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
	// A finished or gone session's marker goes only once that line is on
	// the record, so the record never loses a session it stopped watching.
	// A marker that can't be removed is reported, and the next pass reads
	// the session again.
	for _, id := range finished {
		if err := RemoveMarker(hostdir.ObserverWatchedDir(w.cfg.Home), id); err != nil {
			fmt.Fprintf(w.cfg.Log, "niwa observe: %v\n", err)
			continue
		}
		delete(w.last, id)
	}
	return nil
}

// beforeSecondLook runs between the exiting flag and the second look at the
// watched directory. It does nothing; a test replaces it to write a marker in
// that window, the one a dispatch racing a leaving watcher lands in.
var beforeSecondLook = func() {}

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
		RunnerPath: w.cfg.RunnerPath,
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

// readDaemonEvents reads the daemon log once for the jobs a pass needs, or
// not at all when none does. With no log configured every job has no event.
func (w *Watcher) readDaemonEvents(jobs map[string]bool) (map[string]sources.DaemonEvent, error) {
	if len(jobs) == 0 || w.cfg.DaemonLog == "" {
		return nil, nil
	}
	events, err := sources.ReadDaemonEvents(w.cfg.DaemonLog, jobs)
	if err != nil {
		if msg := fmt.Sprintf("the daemon log couldn't be read: %v", err); !w.reported[msg] {
			w.reported[msg] = true
			fmt.Fprintf(w.cfg.Log, "niwa observe: %s\n", msg)
		}
	}
	return events, err
}

// readTurnEnd reads how m's session's last turn ended, refusing a transcript
// inside its instance.
func (w *Watcher) readTurnEnd(m Marker) sources.TurnEnd {
	path := ""
	if w.cfg.Transcript != nil {
		path = w.cfg.Transcript(m)
	}
	if path == "" {
		return sources.TurnEndUnreadable
	}
	te, err := sources.ReadTurnEnd(path, m.Instance)
	if err != nil {
		if msg := fmt.Sprintf("the transcript of session %s couldn't be read: %v", m.SessionID, err); !w.reported[msg] {
			w.reported[msg] = true
			fmt.Fprintf(w.cfg.Log, "niwa observe: %s\n", msg)
		}
	}
	return te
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
	for _, path := range []string{hostdir.ObserverExitingPath(cfg.Home), hostdir.ObserverSpawnedPath(cfg.Home)} {
		if err := removeIfPresent(path); err != nil {
			fmt.Fprintf(cfg.Log, "niwa observe: %v\n", err)
		}
	}

	version, err := cfg.Reader.Version(ctx)
	if err != nil {
		fmt.Fprintf(cfg.Log, "niwa observe: the runner version couldn't be read: %v\n", err)
	}
	w := NewWatcher(cfg, version)
	ticker := time.NewTicker(cfg.Interval)
	defer ticker.Stop()
	for {
		if err := w.Pass(ctx); err != nil {
			fmt.Fprintf(cfg.Log, "niwa observe: a pass couldn't be recorded: %v\n", err)
		}
		if w.leave() {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}
