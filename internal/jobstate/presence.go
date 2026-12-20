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
// exist", "is writable by everyone (mode 0777)"). Fix, when set, is the
// command that clears a mode fault, without its path ("chmod go-w").
type RootError struct {
	Dir string
	Why string
	Fix string
}

func (e *RootError) Error() string { return e.Dir + " " + e.Why }

// ReadPresence reads whether sessionID still has a job entry under jobsDir,
// as ReadChecked reads it, after checking that jobsDir is a directory, not a
// symlink, owned by ownerUID, not writable by everyone, and writable by its
// group only when groupPrivate says that group is the user's private group,
// one no other account can use (a root made under umask 002 on a host with a
// group per user). A nil groupPrivate trusts no group-write bit, and an
// error from it refuses the root. Only a missing entry under such a root is
// absent. A root that doesn't exist is unknown, not absent: deleting a
// session never removes the root, so a missing root says nothing about any
// one session.
func ReadPresence(jobsDir, sessionID string, ownerUID int, groupPrivate func(gid uint32) (bool, error)) Presence {
	p, _ := CheckPresence(jobsDir, sessionID, ownerUID, groupPrivate)
	return p
}

// CheckPresence is ReadPresence with the reason for an unknown answer: a
// *RootError when the root is what couldn't be trusted, and ReadChecked's
// error when the entry exists and can't be read. The error is nil for
// present and absent.
func CheckPresence(jobsDir, sessionID string, ownerUID int, groupPrivate func(gid uint32) (bool, error)) (Presence, error) {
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
	if why, fix := rootFault(info, ownerUID, groupPrivate); why != "" {
		return PresenceUnknown, &RootError{Dir: jobsDir, Why: why, Fix: fix}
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

// rootFault says what keeps a jobs root from being trusted, or "", and for a
// mode fault the chmod that clears it. A group-write bit is trusted only when
// groupPrivate says the root's group is one no other account can use; a nil
// groupPrivate trusts no group.
func rootFault(info fs.FileInfo, ownerUID int, groupPrivate func(gid uint32) (bool, error)) (why, fix string) {
	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		return "is a symlink", ""
	case !info.IsDir():
		return "isn't a directory", ""
	case info.Mode().Perm()&0o002 != 0:
		return fmt.Sprintf("is writable by everyone (mode %04o)", info.Mode().Perm()), "chmod go-w"
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(st.Uid) != ownerUID {
		return "isn't owned by the current user", ""
	}
	if info.Mode().Perm()&0o020 == 0 {
		return "", ""
	}
	if groupPrivate == nil {
		return fmt.Sprintf("is writable by its group %d", st.Gid), "chmod g-w"
	}
	switch private, err := groupPrivate(st.Gid); {
	case err != nil:
		return fmt.Sprintf("is writable by its group %d, whose members can't be read (%s)", st.Gid, err), "chmod g-w"
	case !private:
		return fmt.Sprintf("is writable by its group %d, which isn't the user's private group", st.Gid), "chmod g-w"
	}
	return "", ""
}
