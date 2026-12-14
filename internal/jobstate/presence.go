package jobstate

import (
	"errors"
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

// ReadPresence reads whether sessionID still has a job entry under jobsDir,
// as ReadChecked reads it, after checking that jobsDir is a directory, not a
// symlink, owned by ownerUID and writable by no one else. Only a missing
// entry under such a root is absent. A root that doesn't exist is unknown,
// not absent: deleting a session never removes the root, so a missing root
// says nothing about any one session.
func ReadPresence(jobsDir, sessionID string, ownerUID int) Presence {
	if jobsDir == "" {
		return PresenceUnknown
	}
	info, err := os.Lstat(jobsDir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0o022 != 0 {
		return PresenceUnknown
	}
	if st, ok := info.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != ownerUID {
		return PresenceUnknown
	}
	switch _, err := ReadChecked(jobsDir, sessionID, ownerUID); {
	case err == nil:
		return PresencePresent
	case errors.Is(err, fs.ErrNotExist):
		// ReadChecked reads a root that went away after the check above as
		// holding nothing, so the root is checked again before absent.
		if after, err := os.Lstat(jobsDir); err != nil || !os.SameFile(info, after) {
			return PresenceUnknown
		}
		return PresenceAbsent
	default:
		return PresenceUnknown
	}
}
