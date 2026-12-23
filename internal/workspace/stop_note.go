package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// StopNoteSchema is the schema a stop note carries.
const StopNoteSchema = "niwa.stop-note/v1"

// StopNoteDirName is the directory under the launch store that holds the
// stop notes, one per session.
const StopNoteDirName = "stop-notes"

// MaxStopNoteBytes bounds a stop note read.
const MaxStopNoteBytes = 64 << 10

// StopNote is what niwa writes before it stops a worker itself: which session
// it stopped, the tool calls the session's transcript left unanswered when it
// did, and what the session was doing. A later retask reads it to tell a call
// niwa's own stop cut from one a person was being asked about. It lives in
// the launch store, outside every instance, where the worker's agent doesn't
// write.
type StopNote struct {
	Schema    string `json:"schema"`
	SessionID string `json:"session_id"`
	// PendingCallIDs are the ids of the tool calls the transcript's last
	// turn left unanswered at the stop.
	PendingCallIDs []string `json:"pending_call_ids"`
	// PriorClass is what the session was doing: busy, idle,
	// awaiting-input, attached or stopped.
	PriorClass string    `json:"prior_class"`
	WrittenAt  time.Time `json:"written_at"`
	// By names who wrote the note: StopNoteByNiwaStop for niwa stop, or the
	// retask caller kind (cli, watch, observe, authority-change, wake or
	// review-followup) for a note retask wrote before its own stop. A note an
	// older niwa wrote has none, and isn't read as a person's stop.
	By string `json:"by,omitempty"`
}

// StopNoteByNiwaStop is the By of a note niwa stop wrote: a person, or a
// program acting for one, stopped the session on purpose.
const StopNoteByNiwaStop = "niwa stop"

// StoppedOnPurpose reports whether the note was written by niwa stop.
func (n StopNote) StoppedOnPurpose() bool { return n.By == StopNoteByNiwaStop }

// StopNoteDir is the stop note directory under root.
func StopNoteDir(root string) string {
	return filepath.Join(LaunchDir(root), StopNoteDirName)
}

func stopNotePath(root, sessionID string) (string, error) {
	if !ValidSessionID(sessionID) {
		return "", errors.New("not a session id")
	}
	return filepath.Join(StopNoteDir(root), sessionID+".json"), nil
}

// WriteStopNote writes note under root, atomically, as a 0600 file in 0700
// directories, replacing an earlier note for the session. The session id is
// validated before any path is built from it, and WrittenAt is stamped when
// zero.
func WriteStopNote(root string, note StopNote) error {
	target, err := stopNotePath(root, note.SessionID)
	if err != nil {
		return err
	}
	note.Schema = StopNoteSchema
	if note.WrittenAt.IsZero() {
		note.WrittenAt = time.Now().UTC()
	}
	if note.PendingCallIDs == nil {
		note.PendingCallIDs = []string{}
	}
	if err := prepareLaunchStore(root, StopNoteDirName); err != nil {
		return err
	}
	data, err := json.MarshalIndent(note, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding the stop note: %w", err)
	}
	tmp, err := os.CreateTemp(StopNoteDir(root), note.SessionID+".*.tmp")
	if err != nil {
		return fmt.Errorf("writing the stop note: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("writing the stop note: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("writing the stop note: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("writing the stop note: %w", err)
	}
	if err := os.Rename(tmpName, target); err != nil {
		return fmt.Errorf("finalizing the stop note: %w", err)
	}
	return nil
}

// ReadStopNote reads the stop note for sessionID the way a reader about to
// act on it must: opened without following a symlink, a regular file owned by
// the current user with mode 0600, bounded in size, of the stop note schema
// and naming the session its file is named for. A note that isn't there
// wraps fs.ErrNotExist.
func ReadStopNote(root, sessionID string) (StopNote, error) {
	path, err := stopNotePath(root, sessionID)
	if err != nil {
		return StopNote{}, err
	}
	if err := checkLaunchStore(root, StopNoteDirName); err != nil {
		return StopNote{}, err
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return StopNote{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return StopNote{}, err
	}
	if !info.Mode().IsRegular() {
		return StopNote{}, errors.New("the stop note is not a regular file")
	}
	if err := checkOwnerMode(info, 0o600); err != nil {
		return StopNote{}, fmt.Errorf("the stop note: %w", err)
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxStopNoteBytes+1))
	if err != nil {
		return StopNote{}, err
	}
	if len(data) > MaxStopNoteBytes {
		return StopNote{}, fmt.Errorf("the stop note is larger than %d bytes", MaxStopNoteBytes)
	}
	var note StopNote
	if err := json.Unmarshal(data, &note); err != nil {
		return StopNote{}, fmt.Errorf("the stop note does not parse: %w", err)
	}
	if note.Schema != StopNoteSchema {
		return StopNote{}, fmt.Errorf("the stop note's schema is not %s", StopNoteSchema)
	}
	if note.SessionID != sessionID {
		return StopNote{}, errors.New("the stop note names another session")
	}
	return note, nil
}

// RemoveStopNote removes the stop note for sessionID. A note that is already
// gone is not an error; a stop note store that is a symlink, isn't a
// directory or belongs to another user is.
func RemoveStopNote(root, sessionID string) error {
	path, err := stopNotePath(root, sessionID)
	if err != nil {
		return err
	}
	if err := checkLaunchStore(root, StopNoteDirName); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
