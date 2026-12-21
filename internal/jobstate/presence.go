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
// command that clears a mode fault, without its path ("chmod go-w"). Detail,
// when set, explains a mode fault in a clause of its own ("group 20 isn't
// the user's private group"), so a reader can give the fix first and the
// explanation after it.
type RootError struct {
	Dir    string
	Why    string
	Fix    string
	Detail string
}

func (e *RootError) Error() string {
	if e.Detail != "" {
		return e.Dir + " " + e.Why + " (" + e.Detail + ")"
	}
	return e.Dir + " " + e.Why
}

// ReadPresence reads whether sessionID still has a job entry under jobsDir,
// as ReadChecked reads it, after checking that jobsDir is a directory, not a
// symlink, owned by ownerUID, not writable by everyone, and writable by its
// group only when groupPrivate says that group is the user's private group,
// one no other account can use (a root made under umask 002 on a host with a
// group per user). A nil groupPrivate trusts no group-write bit, and an
// error from it refuses the root. A write bit, the group's or everyone's, is
// also trusted when closed says a directory on the way to jobsDir is closed
// to other accounts, so none can reach the root; a nil closed counts no
// directory as closed, and an error from it trusts no write bit. Only a
// missing entry under such a root is absent. A root that doesn't exist is
// unknown, not absent: deleting a session never removes the root, so a
// missing root says nothing about any one session.
func ReadPresence(jobsDir, sessionID string, ownerUID int, groupPrivate func(gid uint32) (bool, error), closed func(jobsDir string) (bool, error)) Presence {
	p, _ := CheckPresence(jobsDir, sessionID, ownerUID, groupPrivate, closed)
	return p
}

// CheckPresence is ReadPresence with the reason for an unknown answer: a
// *RootError when the root is what couldn't be trusted, and ReadChecked's
// error when the entry exists and can't be read. The error is nil for
// present and absent.
func CheckPresence(jobsDir, sessionID string, ownerUID int, groupPrivate func(gid uint32) (bool, error), closed func(jobsDir string) (bool, error)) (Presence, error) {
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
	if f := rootFault(jobsDir, info, ownerUID, groupPrivate, closed); f.Why != "" {
		f.Dir = jobsDir
		return PresenceUnknown, &f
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

// rootFault says what keeps the jobs root dir from being trusted, with Why
// empty when nothing does, and for a mode fault the chmod that clears it and
// what explains it. A write bit is trusted when closed says a directory on
// the way to the root is closed to other accounts, the rule the check before
// claude rm uses; it is asked only about a root with a write bit. Otherwise a
// group-write bit is trusted only when groupPrivate says the root's group is
// one no other account can use; a nil groupPrivate trusts no group.
func rootFault(dir string, info fs.FileInfo, ownerUID int, groupPrivate func(gid uint32) (bool, error), closed func(jobsDir string) (bool, error)) RootError {
	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		return RootError{Why: "is a symlink"}
	case !info.IsDir():
		return RootError{Why: "isn't a directory"}
	}
	perm := info.Mode().Perm()
	var closedErr error
	if perm&0o022 != 0 && closed != nil {
		ok, err := closed(dir)
		if ok {
			perm &^= 0o022
		}
		closedErr = err
	}
	// detail joins what explains a mode fault with why no directory on the
	// way could be called closed, when that couldn't be read.
	detail := func(s string) string {
		if closedErr == nil {
			return s
		}
		c := "whether a directory on the way to it is closed to other accounts can't be read: " + closedErr.Error()
		if s == "" {
			return c
		}
		return s + "; " + c
	}
	if perm&0o002 != 0 {
		return RootError{Why: fmt.Sprintf("is writable by everyone (mode %04o)", perm), Fix: "chmod go-w", Detail: detail("")}
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(st.Uid) != ownerUID {
		// Short, so the kept line's cut leaves room for the way out.
		return RootError{Why: "isn't yours"}
	}
	if perm&0o020 == 0 {
		return RootError{}
	}
	why := fmt.Sprintf("is writable by its group %d", st.Gid)
	if groupPrivate == nil {
		return RootError{Why: why, Fix: "chmod g-w", Detail: detail("")}
	}
	switch private, err := groupPrivate(st.Gid); {
	case err != nil:
		return RootError{Why: why, Fix: "chmod g-w", Detail: detail(fmt.Sprintf("the members of group %d can't be read: %s", st.Gid, err))}
	case !private:
		return RootError{Why: why, Fix: "chmod g-w", Detail: detail(fmt.Sprintf("group %d isn't the user's private group", st.Gid))}
	}
	return RootError{}
}
