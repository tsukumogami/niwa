package cli

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A dispatch knows its worker by the directory alone, since it made that
// directory a moment ago. A resume can't: the instance may hold the record of
// an older session, stopped and in none of niwa's records, and taking that for
// the worker would move the session's state and records to an id nothing runs
// under. So a resume looks at the records before it launches, and afterwards
// goes by what is different.
//
// Claude Code doesn't say whether a resumed session goes on in the record it
// had or gets a new one, so both are the worker's: a record that wasn't there
// before, and one that was, whose session didn't run before the launch and
// runs after it. Under any id but the recorded one, such an older record must
// also have changed since the look: taking it moves the state and the records
// to its id, and a session that runs beside a record as it was hasn't shown
// that it is the one just launched. Under the recorded id nothing moves, so
// running is enough.

// resumeCapture is resume's capture seam. Production wires it to
// captureResumedSession; tests replace it.
var resumeCapture = captureResumedSession

var (
	// resumeListTimeout bounds one listing the capture makes, so that one
	// that hangs costs a resume no more than this.
	resumeListTimeout = 10 * time.Second
	// resumeListEvery is how long a listing's answer is used before the next
	// one: the capture looks at the records many times a second, and each
	// listing starts a process.
	resumeListEvery = time.Second
	// resumeNamedWait is how long an older record that names another id for
	// its session is held back for a record of that id. Claude Code may write
	// none, so the wait ends well before the capture's does.
	resumeNamedWait = 3 * time.Second
)

// resumeLook is what a resume saw before its launch.
type resumeLook struct {
	records     agentplan.SessionRecords
	recordsRoot string
	// files holds every record file that was there, those no record could be
	// made of included: one that can be read later isn't new.
	files map[string]seenRecord
	// err says why the records couldn't be read.
	err error

	root, instancePath, launchDir string
	// recordedID is the id niwa has the session under.
	recordedID string
	// rows is the listing resume checked before the launch.
	rows []removalpass.ClaudeSessionRow
}

// seenRecord is one record file as it was: a digest of what the record is
// read from, when that could be read.
type seenRecord struct {
	read   bool
	digest [sha256.Size]byte
}

func lookBeforeResume(records agentplan.SessionRecords, home, root, instancePath, launchDir, recordedID string, rows []removalpass.ClaudeSessionRow) resumeLook {
	look := resumeLook{
		records:      records,
		recordsRoot:  removal.RecordStoreRoot(records, home, os.Getenv),
		files:        map[string]seenRecord{},
		root:         root,
		instancePath: instancePath,
		launchDir:    launchDir,
		recordedID:   recordedID,
		rows:         rows,
	}
	if why := removal.StoreRootUnresolved(records, home, os.Getenv); why != "" {
		look.err = errors.New(why)
		return look
	}
	look.err = removal.WalkRecordFiles(look.recordsRoot, records, func(f removal.RecordFile) {
		seen := seenRecord{read: f.Read}
		if f.Read {
			seen.digest = sha256.Sum256(f.Data)
		}
		look.files[f.Path] = seen
	})
	return look
}

// captureResumedSession waits for the record of the session a resume just
// launched and returns its id and handle, as captureSessionID does for a
// dispatch: no record in time is an error, and so are two.
func captureResumedSession(ctx context.Context, look resumeLook, timeout time.Duration) (sessionID, handle string, err error) {
	if look.err != nil {
		// Without the look no record can be told from an older one.
		return "", "", fmt.Errorf("the session records couldn't be read before the launch: %w", look.err)
	}
	listing := resumeListing{ctx: ctx, deadline: time.Now().Add(timeout)}
	return pollForSession(look.launchDir, timeout, nil, 0, func(targetDir string) (removal.SessionRecord, bool, error) {
		return look.match(targetDir, &listing)
	})
}

// match looks once for the launched session's record among those whose
// directory is targetDir. It answers as authcheck.MatchRecordByCwd does, a new
// record without an id yet included.
func (l resumeLook) match(targetDir string, listing *resumeListing) (removal.SessionRecord, bool, error) {
	var fresh, older []removal.SessionRecord
	err := removal.WalkRecordFiles(l.recordsRoot, l.records, func(f removal.RecordFile) {
		if !f.Decoded || removalpass.NormalizePath(f.Record.Cwd) != targetDir {
			return
		}
		seen, there := l.files[f.Path]
		switch {
		case !there:
			fresh = append(fresh, f.Record)
		case !workspace.ValidSessionID(f.Record.ID):
		case f.Record.ID == l.recordedID:
			// Its session going on is enough: under this id the state and
			// the records stay where they are.
			older = append(older, f.Record)
		case seen.read && seen.digest != sha256.Sum256(f.Data):
			older = append(older, f.Record)
		}
	})
	if err != nil {
		return removal.SessionRecord{}, false, err
	}
	matches := fresh
	if len(older) > 0 {
		rows := listing.rows()
		for _, rec := range older {
			// An older record can name the id its session runs under now.
			// With a new record of that id both are one session, and the
			// new one is its own.
			running := removalpass.ResumedRunningID(rec.ID, l.instancePath, l.root)
			if slices.ContainsFunc(fresh, func(f removal.SessionRecord) bool { return f.ID == running }) {
				continue
			}
			if !l.startedSince(rec.ID, rows) {
				continue
			}
			if running != rec.ID && !listing.waitedForNamed() {
				// That new record may still be on its way, and one without
				// an id yet may be it. Any other new one is a second session.
				other := slices.ContainsFunc(fresh, func(f removal.SessionRecord) bool { return workspace.ValidSessionID(f.ID) })
				return removal.SessionRecord{}, other, nil
			}
			matches = append(matches, rec)
		}
	}
	if len(matches) > 1 {
		return removal.SessionRecord{}, true, nil
	}
	if len(matches) == 1 && workspace.ValidSessionID(matches[0].ID) {
		return matches[0], false, nil
	}
	return removal.SessionRecord{}, false, nil
}

// startedSince reports whether id's session runs in rows and didn't in the
// listing from before the launch.
func (l resumeLook) startedSince(id string, rows []removalpass.ClaudeSessionRow) bool {
	return runsUnder(rows, id, l.instancePath, l.root) && !runsUnder(l.rows, id, l.instancePath, l.root)
}

// resumeListing is Claude Code's session listing as the capture reads it, and
// what the capture keeps from one look to the next.
type resumeListing struct {
	ctx      context.Context
	deadline time.Time
	next     time.Time
	last     []removalpass.ClaudeSessionRow
	// named is when an older record naming another id was first held back.
	named time.Time
}

// waitedForNamed reports whether resumeNamedWait has passed since its first
// call.
func (l *resumeListing) waitedForNamed() bool {
	if l.named.IsZero() {
		l.named = time.Now()
	}
	return time.Since(l.named) >= resumeNamedWait
}

// rows returns a listing no older than resumeListEvery. One that fails, or
// doesn't end within its limit or the capture's, has no rows, so no older
// record counts on it.
func (l *resumeListing) rows() []removalpass.ClaudeSessionRow {
	now := time.Now()
	if now.Before(l.next) {
		return l.last
	}
	ctx, cancel := context.WithTimeout(l.ctx, min(resumeListTimeout, l.deadline.Sub(now)))
	defer cancel()
	// Its own goroutine, since a listing can outlast its context: a child of
	// the agent's that keeps the output open holds the read.
	list := removalpass.ListClaudeSessionsFunc
	done := make(chan []removalpass.ClaudeSessionRow, 1)
	go func() {
		rows, err := list(ctx)
		if err != nil {
			rows = nil
		}
		done <- rows
	}()
	select {
	case l.last = <-done:
	case <-ctx.Done():
		l.last = nil
	}
	l.next = time.Now().Add(resumeListEvery)
	return l.last
}
