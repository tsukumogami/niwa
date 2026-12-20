package jobstate

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"syscall"
)

// Presence is what a session's job entry says about whether the session
// still exists.
type Presence int

const (
	// PresenceUnknown is an entry that couldn't be read, or a jobs root that
	// couldn't be trusted, listed, or doesn't exist.
	PresenceUnknown Presence = iota
	// PresencePresent is an entry that passes the checked read and names the
	// session.
	PresencePresent
	// PresenceAbsent is a trusted jobs root that holds no entry for the
	// session, under its full id or a leading slice of it.
	PresenceAbsent
)

// RootError is a jobs root CheckPresence wouldn't read: Dir is the root and
// Why says what is wrong with it, in words that follow the path ("doesn't
// exist", "is writable by others").
type RootError struct {
	Dir string
	Why string
}

func (e *RootError) Error() string { return e.Dir + " " + e.Why }

// ReadPresence reads whether sessionID still has a job entry under jobsDir,
// as ReadChecked reads it, after checking that jobsDir is a directory, not a
// symlink, owned by ownerUID and writable by no one else. Only a missing
// entry under such a root is absent. A root that doesn't exist is unknown,
// not absent: deleting a session never removes the root, so a missing root
// says nothing about any one session.
func ReadPresence(jobsDir, sessionID string, ownerUID int) Presence {
	p, _ := CheckPresence(jobsDir, sessionID, ownerUID)
	return p
}

// CheckPresence is ReadPresence with the reason for an unknown answer: a
// *RootError when the root is what couldn't be trusted, and ReadChecked's
// error when the entry exists and can't be read. The error is nil for
// present and absent.
func CheckPresence(jobsDir, sessionID string, ownerUID int) (Presence, error) {
	if jobsDir == "" {
		return PresenceUnknown, errors.New("no Claude Code jobs directory")
	}
	info, err := os.Lstat(jobsDir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return PresenceUnknown, &RootError{Dir: jobsDir, Why: "doesn't exist"}
		}
		return PresenceUnknown, &RootError{Dir: jobsDir, Why: "can't be read"}
	}
	if why := rootFault(info, ownerUID); why != "" {
		return PresenceUnknown, &RootError{Dir: jobsDir, Why: why}
	}
	switch _, err := ReadChecked(jobsDir, sessionID, ownerUID); {
	case err == nil:
		return PresencePresent, nil
	case errors.Is(err, fs.ErrNotExist):
		// ReadChecked reads a root that went away after the check above as
		// holding nothing, so the root is checked again before absent.
		if after, err := os.Lstat(jobsDir); err != nil || !os.SameFile(info, after) {
			return PresenceUnknown, &RootError{Dir: jobsDir, Why: "changed while it was read"}
		}
		return PresenceAbsent, nil
	default:
		return PresenceUnknown, err
	}
}

// rootFault says what keeps a jobs root from being trusted, or "".
func rootFault(info fs.FileInfo, ownerUID int) string {
	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		return "is a symlink"
	case !info.IsDir():
		return "isn't a directory"
	case info.Mode().Perm()&0o022 != 0:
		return fmt.Sprintf("is writable by others (mode %04o)", info.Mode().Perm())
	}
	if st, ok := info.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != ownerUID {
		return "isn't owned by the current user"
	}
	return ""
}
