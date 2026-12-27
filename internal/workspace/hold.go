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
	"reflect"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tsukumogami/niwa/internal/attribution"
)

// HoldSchema is the schema a hold record carries.
const HoldSchema = "niwa.held-for-person/v1"

// HoldDirName is the directory under the launch store that holds the hold
// records, one per session.
const HoldDirName = "held"

// MaxHoldBytes bounds a hold record read.
const MaxHoldBytes = 64 << 10

// MaxHoldReasonBytes is the longest reason a hold carries.
const MaxHoldReasonBytes = 512

// Hold is what a session records when it can't move until a person answers:
// the session, why, and when it said so. A retask refuses a session that has
// one. It lives in the launch store, outside every instance, so the session's
// agent reaches it only through niwa wait.
type Hold struct {
	Schema    string    `json:"schema"`
	SessionID string    `json:"session_id"`
	Reason    string    `json:"reason"`
	SetAt     time.Time `json:"set_at"`
	// Attribution is who set the hold, as niwa placed the caller of niwa
	// wait set. It is nil on a hold written without one, before niwa placed
	// callers, which reads as it did.
	Attribution *attribution.Attribution `json:"attribution,omitempty"`
	// PersonTurn is whether the turn niwa wait set ran in was labelled a
	// person's and claimed by no ledger entry. Nil on a hold written without
	// the record, before niwa kept it or by a niwa that dropped it rewriting
	// the hold.
	PersonTurn *bool `json:"person_turn,omitempty"`
}

// PersonAsked reports whether h reads as a hold a person asked for, which
// only a person may lift. Only a hold an identified agent set, recorded as
// set in a turn that wasn't a person's, reads otherwise. A hold with no
// attribution, or no record of whether a person's turn set it, reads as a
// person's: it may predate the record, or an older niwa may have dropped it
// rewriting the hold, and reading it as a person's holds.
func (h Hold) PersonAsked() bool {
	if h.Attribution == nil || !h.Attribution.Identified() || h.PersonTurn == nil {
		return true
	}
	return *h.PersonTurn
}

// HoldDir is the hold directory under root.
func HoldDir(root string) string {
	return filepath.Join(LaunchDir(root), HoldDirName)
}

func holdPath(root, sessionID string) (string, error) {
	if !ValidSessionID(sessionID) {
		return "", errors.New("not a session id")
	}
	return filepath.Join(HoldDir(root), sessionID+".json"), nil
}

// ValidateHoldReason reports why reason can't be a hold's reason, or nil when
// it can. A reason is shown to a person and to programs that read niwa's
// output, so it is limited to printable text: non-empty, at most
// MaxHoldReasonBytes bytes of valid UTF-8, with no control character (C0, DEL
// or C1), no line break (U+2028 and U+2029 included) and no format character
// (the bidirectional controls and the other Unicode Cf characters).
func ValidateHoldReason(reason string) error {
	if strings.TrimSpace(reason) == "" {
		return errors.New("the reason is empty")
	}
	if len(reason) > MaxHoldReasonBytes {
		return fmt.Errorf("the reason is longer than %d bytes", MaxHoldReasonBytes)
	}
	if !utf8.ValidString(reason) {
		return errors.New("the reason isn't valid UTF-8")
	}
	for _, r := range reason {
		switch {
		case r == '\n' || r == '\r' || r == ' ' || r == ' ':
			return errors.New("the reason holds a line break")
		case unicode.IsControl(r):
			return errors.New("the reason holds a control character")
		case unicode.Is(unicode.Cf, r):
			return errors.New("the reason holds a format character")
		}
	}
	return nil
}

// WriteHold writes a hold for sessionID with reason, atomically, as a 0600
// file in 0700 directories, replacing an earlier hold for the session. The
// session id is validated before any path is built from it, and so is the
// reason. SetAt is the current time, in UTC.
func WriteHold(root, sessionID, reason string) (Hold, error) {
	return WriteHoldBy(root, sessionID, reason, nil)
}

// WriteHoldBy is WriteHold with the hold naming who set it; a nil by leaves
// the hold's attribution out. An attribution that can't stand in a record is
// refused before anything is written.
func WriteHoldBy(root, sessionID, reason string, by *attribution.Attribution) (Hold, error) {
	return writeHold(root, sessionID, reason, by, nil)
}

// WriteHoldInTurn is WriteHoldBy with the hold also recording whether the
// turn that set it was a person's.
func WriteHoldInTurn(root, sessionID, reason string, by *attribution.Attribution, personTurn bool) (Hold, error) {
	return writeHold(root, sessionID, reason, by, &personTurn)
}

func writeHold(root, sessionID, reason string, by *attribution.Attribution, personTurn *bool) (Hold, error) {
	target, err := holdPath(root, sessionID)
	if err != nil {
		return Hold{}, err
	}
	if err := ValidateHoldReason(reason); err != nil {
		return Hold{}, err
	}
	if by != nil {
		if err := by.Check(ValidSessionID); err != nil {
			return Hold{}, fmt.Errorf("the hold: %w", err)
		}
	}
	hold := Hold{
		Schema:      HoldSchema,
		SessionID:   sessionID,
		Reason:      reason,
		SetAt:       time.Now().UTC().Truncate(time.Second),
		Attribution: by,
		PersonTurn:  personTurn,
	}
	if err := writeHoldFile(root, target, hold); err != nil {
		return Hold{}, err
	}
	return hold, nil
}

// writeHoldFile writes hold to target, atomically, as a 0600 file in 0700
// directories.
func writeHoldFile(root, target string, hold Hold) error {
	if err := prepareLaunchStore(root, HoldDirName); err != nil {
		return err
	}
	data, err := json.MarshalIndent(hold, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding the hold: %w", err)
	}
	tmp, err := os.CreateTemp(HoldDir(root), hold.SessionID+".*.tmp")
	if err != nil {
		return fmt.Errorf("writing the hold: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("writing the hold: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("writing the hold: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("writing the hold: %w", err)
	}
	if err := os.Rename(tmpName, target); err != nil {
		return fmt.Errorf("finalizing the hold: %w", err)
	}
	return nil
}

// MoveHoldLocked is MoveHold under toID's hold lock, so a hold that lands
// under toID waits for a niwa wait clear between its check and its removal
// there. fromID's lock isn't taken: resume moves the hold after
// MoveSessionState has removed fromID's lock file, and taking the lock would
// make it again for an id the session no longer runs as. A clear on fromID
// meanwhile removes at most the hold it checked, and the move has copied it
// to toID or finds nothing. holder names the mover in the lock file; an error
// wrapping ErrSessionStateBusy says the lock wasn't taken and nothing moved.
func MoveHoldLocked(ctx context.Context, root, fromID, toID, holder string) (bool, error) {
	if fromID == toID {
		return false, nil
	}
	releaseTo, err := LockHold(ctx, root, toID, holder)
	if err != nil {
		return false, err
	}
	defer releaseTo()
	return MoveHold(root, fromID, toID)
}

// MoveHold moves fromID's hold to toID, for a resume that Claude Code
// reported under a new session id, keeping every field but the session id
// (its reason, set time, attribution and person_turn), and reports whether
// there was one to move. It takes no lock; MoveHoldLocked does. A session with no hold gets false
// and nil. A hold under fromID that fails its strict read is left where it
// is, with an error, and so is everything when anything already sits at
// toID's path: the move never overwrites. The one exception is the same hold
// already under toID, which a move that stopped before its removal left: then
// only the removal is left to do.
func MoveHold(root, fromID, toID string) (bool, error) {
	if _, err := holdPath(root, fromID); err != nil {
		return false, err
	}
	target, err := holdPath(root, toID)
	if err != nil {
		return false, err
	}
	if fromID == toID {
		return false, nil
	}
	hold, err := ReadHold(root, fromID)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("session %s's hold can't be read, so it wasn't moved: %w", fromID, err)
	}
	hold.SessionID = toID
	if _, err := os.Lstat(target); err == nil {
		if there, err := ReadHold(root, toID); err != nil || !reflect.DeepEqual(there, hold) {
			return false, fmt.Errorf("session %s already has a hold, so session %s's wasn't moved onto it", toID, fromID)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return false, err
	} else if err := writeHoldFile(root, target, hold); err != nil {
		return false, err
	}
	if _, err := RemoveHold(root, fromID); err != nil {
		return false, fmt.Errorf("removing session %s's hold after moving it: %w", fromID, err)
	}
	return true, nil
}

// ReadHold reads the hold for sessionID the way a reader about to act on it
// must: opened without following a symlink, a regular file owned by the
// current user with mode 0600, bounded in size, of the hold schema, naming
// the session its file is named for, with a reason that passes
// ValidateHoldReason and a set time. A session with no hold gets an error that
// wraps fs.ErrNotExist; any other error means a hold record is there and
// can't be trusted, which a caller must not read as no hold.
func ReadHold(root, sessionID string) (Hold, error) {
	path, err := holdPath(root, sessionID)
	if err != nil {
		return Hold{}, err
	}
	if err := checkLaunchStore(root, HoldDirName); err != nil {
		return Hold{}, err
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return Hold{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return Hold{}, err
	}
	if !info.Mode().IsRegular() {
		return Hold{}, errors.New("the hold is not a regular file")
	}
	if err := checkOwnerMode(info, 0o600); err != nil {
		return Hold{}, fmt.Errorf("the hold: %w", err)
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxHoldBytes+1))
	if err != nil {
		return Hold{}, err
	}
	if len(data) > MaxHoldBytes {
		return Hold{}, fmt.Errorf("the hold is larger than %d bytes", MaxHoldBytes)
	}
	var hold Hold
	if err := json.Unmarshal(data, &hold); err != nil {
		return Hold{}, errors.New("the hold does not parse")
	}
	if hold.Schema != HoldSchema {
		return Hold{}, fmt.Errorf("the hold's schema is not %s", HoldSchema)
	}
	if hold.SessionID != sessionID {
		return Hold{}, errors.New("the hold names another session")
	}
	if err := ValidateHoldReason(hold.Reason); err != nil {
		return Hold{}, fmt.Errorf("the hold's reason fails its check: %w", err)
	}
	if hold.SetAt.IsZero() {
		return Hold{}, errors.New("the hold has no set_at")
	}
	if a := hold.Attribution; a != nil {
		if err := a.Check(ValidSessionID); err != nil {
			return Hold{}, fmt.Errorf("the hold: %w", err)
		}
	}
	return hold, nil
}

// LockHold takes sessionID's session-state lock, which niwa wait set holds
// while it writes a hold and niwa wait clear holds from reading a hold to
// removing it, so a hold written between that read and the removal waits
// rather than being removed unread. It waits up to the session-state lock's
// timeout; an error wrapping ErrSessionStateBusy says the lock wasn't taken.
// holder names the caller in the lock file.
func LockHold(ctx context.Context, root, sessionID, holder string) (func(), error) {
	return lockSessionState(ctx, root, sessionID, holder)
}

// RemoveHold removes the hold for sessionID and reports whether there was
// one. A hold that is already gone is not an error; a hold store that is a
// symlink, isn't a directory or belongs to another user is.
func RemoveHold(root, sessionID string) (bool, error) {
	path, err := holdPath(root, sessionID)
	if err != nil {
		return false, err
	}
	if err := checkLaunchStore(root, HoldDirName); err != nil {
		return false, err
	}
	if err := os.Remove(path); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}
