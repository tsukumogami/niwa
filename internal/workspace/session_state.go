package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/filelock"
)

// The session-state store keeps what niwa records about a dispatched session
// after its launch: the session's current mode, once someone changes it. It
// lives in the launch store beside the holds, outside every instance, so the
// session's agent reaches it only through niwa. The launch record and the
// settings Claude Code saved with the job are never touched by it: resume and
// retask compare those against what they relaunch with, and a mode switch
// must not look like drift to them.
//
// The file is created lazily, by the first change. Until it exists a reader
// takes the mode from the launch record, so a session dispatched before this
// store existed reads without anything being written for it.

// SessionStateSchema is the schema a session-state file carries.
const SessionStateSchema = "niwa.session-state/v1"

// SessionStateDirName is the directory under the launch store that holds the
// session-state files, one per session, and their lock files.
const SessionStateDirName = "session-state"

// MaxSessionStateBytes bounds a session-state read.
const MaxSessionStateBytes = 64 << 10

// Who set a session's mode, as the state file records it. The dispatch-time
// mode is never written here: it is read from the launch record.
const (
	ModeSetByPerson = "person"
	ModeSetByAgent  = "agent"
)

// How a person's mode change arrived.
const (
	ModeViaOutside       = "outside"
	ModeViaInSessionTurn = "in-session-turn"
)

// sessionStateLockTimeout is how long a writer waits for a session's lock
// before giving up. A package variable so tests can shorten it.
var sessionStateLockTimeout = 5 * time.Second

// ErrSessionStateNoChange is what an UpdateSessionState callback returns to
// say there is nothing to write. The update then leaves the file as it is.
var ErrSessionStateNoChange = errors.New("no change to the session state")

// ErrSessionStateBusy wraps a failure to take a session's state lock: another
// writer held it past the timeout, or the platform has no file locking.
var ErrSessionStateBusy = errors.New("the session state is locked by another writer")

// ModeFact is a session's current mode as a change recorded it.
type ModeFact struct {
	Value string `json:"value"`
	SetBy string `json:"set_by"`
	// Via is how a person's change arrived; empty for an agent's.
	Via   string    `json:"via,omitempty"`
	SetAt time.Time `json:"set_at"`
}

// SessionState is the session-state file. Mode is nil until someone changes
// the session's mode.
type SessionState struct {
	Schema    string    `json:"schema"`
	SessionID string    `json:"session_id"`
	Mode      *ModeFact `json:"mode,omitempty"`
}

// SessionStateDir is the session-state directory under root.
func SessionStateDir(root string) string {
	return filepath.Join(LaunchDir(root), SessionStateDirName)
}

// SessionStatePath is the path of sessionID's state file under root. The
// session id is validated before any path is built from it, so no id can name
// a path outside the directory.
func SessionStatePath(root, sessionID string) (string, error) {
	if !ValidSessionID(sessionID) {
		return "", errors.New("not a session id")
	}
	return filepath.Join(SessionStateDir(root), sessionID+".json"), nil
}

func sessionStateLockPath(root, sessionID string) (string, error) {
	if !ValidSessionID(sessionID) {
		return "", errors.New("not a session id")
	}
	return filepath.Join(SessionStateDir(root), sessionID+".lock"), nil
}

// checkSessionState reports why st can't be sessionID's state, or nil.
func checkSessionState(st SessionState, sessionID string) error {
	if st.Schema != SessionStateSchema {
		return fmt.Errorf("the session state's schema is not %s", SessionStateSchema)
	}
	if st.SessionID != sessionID {
		return errors.New("the session state names another session")
	}
	if m := st.Mode; m != nil {
		if m.Value != config.DispatchModeInteractive && m.Value != config.DispatchModeAuto {
			return errors.New("the session state's mode is not interactive or auto")
		}
		switch m.SetBy {
		case ModeSetByPerson:
			if m.Via != ModeViaOutside && m.Via != ModeViaInSessionTurn {
				return errors.New("the session state's mode has no valid via for a person's change")
			}
		case ModeSetByAgent:
			if m.Via != "" {
				return errors.New("the session state's mode has a via for an agent's change")
			}
		default:
			return errors.New("the session state's mode has no valid set_by")
		}
		if m.SetAt.IsZero() {
			return errors.New("the session state's mode has no set_at")
		}
	}
	return nil
}

// ReadSessionState reads sessionID's state the way the hold is read: opened
// without following a symlink or blocking on a FIFO, a regular file owned by
// the current user with mode 0600, bounded in size, of the schema, naming the
// session its file is named for, with a well-formed mode. It takes no lock. A
// session with no state file gets an error that wraps fs.ErrNotExist; any
// other error means a file is there and can't be trusted, which a caller
// shows as unreadable and never reads as no state.
func ReadSessionState(root, sessionID string) (SessionState, error) {
	path, err := SessionStatePath(root, sessionID)
	if err != nil {
		return SessionState{}, err
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return SessionState{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return SessionState{}, err
	}
	if !info.Mode().IsRegular() {
		return SessionState{}, errors.New("the session state is not a regular file")
	}
	if err := checkOwnerMode(info, 0o600); err != nil {
		return SessionState{}, fmt.Errorf("the session state: %w", err)
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxSessionStateBytes+1))
	if err != nil {
		return SessionState{}, err
	}
	if len(data) > MaxSessionStateBytes {
		return SessionState{}, fmt.Errorf("the session state is larger than %d bytes", MaxSessionStateBytes)
	}
	var st SessionState
	if err := json.Unmarshal(data, &st); err != nil {
		return SessionState{}, errors.New("the session state does not parse")
	}
	if err := checkSessionState(st, sessionID); err != nil {
		return SessionState{}, err
	}
	return st, nil
}

// UpdateSessionState changes sessionID's state under the session's lock: it
// reads the current state, hands it to fn and writes what fn leaves, by temp
// file and rename, as a 0600 file in 0700 directories. holder names the
// writer in the lock file.
//
// A missing file starts from an empty state. A file that fails its strict read
// is renamed aside to <id>.json.unreadable and the update starts from an empty
// state too, so the next write repairs a damaged record instead of being stuck
// behind it, and the bad bytes stay for a person to look at. When fn returns
// ErrSessionStateNoChange nothing is written and the current state comes
// back, except that an unreadable file is still set aside and replaced with
// that state; any other error from fn is returned as it is.
//
// The lock is waited for up to sessionStateLockTimeout; an error wrapping
// ErrSessionStateBusy says it wasn't taken. Readers never lock.
func UpdateSessionState(ctx context.Context, root, sessionID, holder string, fn func(*SessionState) error) (SessionState, error) {
	path, err := SessionStatePath(root, sessionID)
	if err != nil {
		return SessionState{}, err
	}
	lockPath, err := sessionStateLockPath(root, sessionID)
	if err != nil {
		return SessionState{}, err
	}
	for _, dir := range []string{LaunchDir(root), SessionStateDir(root)} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return SessionState{}, fmt.Errorf("creating the session-state store: %w", err)
		}
		if err := os.Chmod(dir, 0o700); err != nil {
			return SessionState{}, fmt.Errorf("securing the session-state store: %w", err)
		}
	}
	release, err := filelock.WaitFileLock(ctx, lockPath, holder, sessionStateLockTimeout)
	if err != nil {
		if errors.Is(err, filelock.ErrLockHeld) || errors.Is(err, filelock.ErrLockUnsupported) ||
			errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return SessionState{}, fmt.Errorf("%w: %v", ErrSessionStateBusy, err)
		}
		return SessionState{}, err
	}
	defer release()

	unreadable := false
	st, err := ReadSessionState(root, sessionID)
	switch {
	case err == nil:
	case errors.Is(err, fs.ErrNotExist):
		st = SessionState{}
	default:
		unreadable = true
		st = SessionState{}
	}
	st.Schema = SessionStateSchema
	st.SessionID = sessionID
	current := st
	if fn != nil {
		if err := fn(&st); err != nil {
			if !errors.Is(err, ErrSessionStateNoChange) {
				return SessionState{}, err
			}
			if !unreadable {
				return current, nil
			}
			// Nothing to change, but the record on disk can't be read:
			// repair it with the empty state, so readers stop seeing it
			// unreadable.
			st = current
		}
	}
	st.Schema = SessionStateSchema
	st.SessionID = sessionID
	if err := checkSessionState(st, sessionID); err != nil {
		return SessionState{}, err
	}
	if unreadable {
		if err := os.Rename(path, path+".unreadable"); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return SessionState{}, fmt.Errorf("setting the unreadable session state aside: %w", err)
		}
	}
	if err := writeSessionStateFile(path, st); err != nil {
		return SessionState{}, err
	}
	return st, nil
}

// writeSessionStateFile writes st to path by temp file and rename.
func writeSessionStateFile(path string, st SessionState) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding the session state: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), st.SessionID+".*.tmp")
	if err != nil {
		return fmt.Errorf("writing the session state: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("writing the session state: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("writing the session state: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("writing the session state: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("finalizing the session state: %w", err)
	}
	return nil
}
