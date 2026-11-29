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
// watched, classifies each watched session, and appends the session lines of
// those whose reading changed followed by one pass line. A marker that can't
// be used is skipped and reported to the log once. With no markers the
// listing isn't read and the pass line records no sessions.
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
	var values []any
	next := make(map[string]Reading, len(markers))
	for _, m := range markers {
		snap := Snapshot{Session: m.SessionID, ListingUnreadable: listErr != nil}
		if listErr == nil {
			snap.Rows = listing.Matching(m.SessionID)
		}
		r := Classify(snap)
		next[m.SessionID] = r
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
	return nil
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
// Nothing here removes a marker or ends the watcher when its last session is
// gone: the design gives both to later steps, which first need the finished
// and gone classes. Until then the watcher runs until it is signalled.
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
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}
