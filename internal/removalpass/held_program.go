package removalpass

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A program that hosts Claude Code can register a session before the session
// has a conversation, a process or a job directory, so none of the signs the
// passes read says it is needed. The holder record says it instead, and every
// step that would remove something of an instance asks HeldByProgram first,
// under the instance's lock, which registering a session takes too.

// HeldByProgram is why a program that hosts Claude Code keeps the instance at
// instancePath, or an empty reason when none does. A record that can't be read
// keeps every instance it may be on (unreadHoldMayBeOn), and holder records
// that can't be listed keep every instance. The answer is good only while the
// caller has the instance's lock.
//
// A registration that hasn't finished keeps its instance for the ordinary wait
// (registering), since the program may still be at it or have been killed a
// moment ago. After that, and once a hold was ended, the record keeps nothing.
// The ordinary rules then judge the instance: one no session mapping names goes
// by the backstop, DispatchBackstopTTL after its pending marker's time, and one
// with a mapping goes by the reap once its session is gone.
func HeldByProgram(root, instancePath string, now time.Time) KeepWhy {
	holders, unread, err := launchreg.ListHolders(root)
	if err != nil {
		dir := filepath.Join(workspace.LaunchDir(root), launchreg.HolderDirName)
		return holdUnread("whether a program that hosts Claude Code holds it can't be told until niwa can read "+dir+" and the folder it is in: ", err)
	}
	var untold error
	for _, h := range holders {
		if !keepsInstance(h, now) {
			continue
		}
		on, err := holdIsOn(h, instancePath)
		if on && !h.Holds() {
			return HeldWhy("a program that hosts Claude Code began to register session " + h.SessionID + " in it, and the wait for that isn't over")
		}
		if on {
			return HeldWhy("a program that hosts Claude Code holds session " + h.SessionID + " in it")
		}
		if err != nil && untold == nil {
			untold = err
		}
	}
	if untold != nil {
		return holdUnread("whether a program that hosts Claude Code holds it can't be told: ", untold)
	}
	if len(unread) == 0 {
		return KeepWhy{}
	}
	mappings, damaged, err := workspace.ReadSessionStore(root)
	for _, u := range unread {
		if err != nil || unreadHoldMayBeOn(u, mappings, len(damaged) > 0, instancePath) {
			return holdUnread("a hold record niwa can't read may name it; repair the file, or remove it once no program uses the session: ", u.Err)
		}
	}
	return KeepWhy{}
}

// keepsInstance reports whether the record keeps its instance at now.
func keepsInstance(h launchreg.HolderRecord, now time.Time) bool {
	return h.Holds() || registering(h, now)
}

// registering reports whether the record is of a registration that hasn't
// finished and whose wait, DispatchBackstopTTL from PreparedAt, isn't over at
// now. A time that is missing or still to come gives no wait, so no record can
// keep an instance for longer than that. now is when a pass began, and a
// registration can begin after it: what is still to come is told by the clock.
func registering(h launchreg.HolderRecord, now time.Time) bool {
	if h.RegisteredAt != nil || h.ReleasedAt != nil || h.PreparedAt.IsZero() {
		return false
	}
	latest := now
	if clock := time.Now(); clock.After(latest) {
		latest = clock
	}
	return !h.PreparedAt.After(latest) && now.Sub(h.PreparedAt) < DispatchBackstopTTL
}

func holdUnread(what string, err error) KeepWhy {
	return FailedWhy(what + removal.ScrubEvidence(err.Error(), GateReasonMax))
}

// holdCheck is why as the check a verdict carries.
func holdCheck(why KeepWhy) removal.Check {
	c := removal.Check{Name: removal.CheckHold, Class: removal.KeepHeld, Evidence: why.Reason}
	if why.Answer == clidoc.AnswerCouldNotCheck {
		c.Class = removal.KeepCouldNotCheck
	}
	return c
}

// holdIsOn reports whether h's instance is the one at instancePath. The
// dispatch id decides when the instance's own authority record has one, so a
// record outlived by its instance doesn't keep another made at the same path,
// and an instance somebody moved stays held. An instance whose record is
// missing or can't be read is compared as a folder: the path in h is the
// program's spelling, which can differ in letter case or go through a link.
func holdIsOn(h launchreg.HolderRecord, instancePath string) (bool, error) {
	if rec, found, err := workspace.ReadAuthorityRecord(instancePath); err == nil && found && authority.ValidDispatchID(rec.DispatchID) {
		return rec.DispatchID == h.DispatchID, nil
	}
	return sameFolder(h.Instance, instancePath)
}

// sameFolder reports whether recorded leads to the folder at instancePath. A
// recorded path with nothing at it leads to none, and any other failure to
// look is an error.
func sameFolder(recorded, instancePath string) (bool, error) {
	a, err := os.Stat(recorded)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	b, err := os.Stat(instancePath)
	if err != nil {
		return false, err
	}
	return os.SameFile(a, b), nil
}

// unreadHoldMayBeOn reports whether a hold record that can't be read may be on
// the instance at instancePath. The session's own mapping, written before a
// registration finishes, says which instance it is on. Without one, the hold
// isn't on an instance whose mappings are all of other sessions, provided every
// session record could be read; it may be on any other. So one damaged file
// doesn't stop every removal in the workspace.
func unreadHoldMayBeOn(u launchreg.UnreadHolder, mappings []workspace.SessionMapping, damaged bool, instancePath string) bool {
	others := false
	for _, m := range mappings {
		if m.PathUnread != "" || m.InstancePath == "" {
			damaged = damaged || m.PathUnread != ""
			continue
		}
		on, err := sameFolder(m.InstancePath, instancePath)
		if u.SessionID != "" && m.SessionID == u.SessionID {
			return on || err != nil
		}
		others = others || on
	}
	return damaged || !others
}

// launchRecordHeld reports whether a launch record is of a session a program
// that hosts Claude Code holds. Such a session may not have started yet, so its
// missing transcript says nothing. A holder record that can't be read counts.
// Once the instance is gone there is nothing left to hold, and the record is
// judged like any other.
func launchRecordHeld(root string, rec workspace.LaunchRecord, now time.Time) bool {
	h, err := launchreg.ReadHolder(root, rec.SessionID)
	if errors.Is(err, fs.ErrNotExist) {
		return false
	}
	if err != nil {
		return true
	}
	if !keepsInstance(h, now) || h.DispatchID != rec.DispatchID {
		return false
	}
	on, err := holdIsOn(h, filepath.Join(root, rec.InstanceName))
	return on || err != nil
}

// sweepHolders removes the holder records that keep nothing any more: the hold
// was ended, or the registration never finished and its wait is over, nothing is
// at the instance's path, and no session mapping names the session. One that
// can't be read stays, and so does one that can't be placed (instanceGone). A
// finished hold nobody ended stays too, with or without its instance: only its
// program ends it.
func sweepHolders(root string, w io.Writer, now time.Time) {
	// A folder that can't be listed is named in the kept line of every instance.
	holders, _, err := launchreg.ListHolders(root)
	if err != nil {
		return
	}
	for _, h := range holders {
		if keepsInstance(h, now) || !instanceGone(root, h) {
			continue
		}
		if err := sweepHolder(root, h, now); err != nil {
			fmt.Fprintf(w, "niwa: warning: could not remove the holder record of session %s: %s\n",
				h.SessionID, removal.ScrubEvidence(err.Error(), 400))
		}
	}
}

// sweepHolder removes one record sweepHolders chose. A registration takes the
// instance's lock, so the record is read and judged again under it. A lock
// another command has leaves the record for a later pass.
func sweepHolder(root string, h launchreg.HolderRecord, now time.Time) error {
	release, err := instancelock.Take(h.Instance, "reap")
	if err != nil {
		return nil
	}
	defer release()
	again, err := launchreg.ReadHolder(root, h.SessionID)
	if err != nil || again.Instance != h.Instance || keepsInstance(again, now) || !instanceGone(root, again) {
		return nil
	}
	mappings, damaged, err := workspace.ReadSessionStore(root)
	if err != nil || len(damaged) > 0 {
		return nil // a mapping that can't be read may be the session's
	}
	for _, m := range mappings {
		if m.SessionID == h.SessionID {
			return nil
		}
	}
	return launchreg.RemoveHolder(root, h.SessionID)
}

// instanceGone reports whether nothing is at the path of h's instance. A path
// that isn't directly under this workspace's root can't be placed, and nothing
// there then proves nothing: the folder above may be on a disk that isn't
// mounted. A link that leads nowhere is something.
func instanceGone(root string, h launchreg.HolderRecord) bool {
	if under, err := sameFolder(filepath.Dir(h.Instance), root); err != nil || !under {
		return false
	}
	_, err := os.Lstat(h.Instance)
	return errors.Is(err, fs.ErrNotExist)
}

// markedLately reports whether the instance's pending marker says that its wait
// isn't over at now. The create of a prepared instance writes the marker again
// when it ends, so one that took longer than the wait was selected by the time
// it began. The answer is good only under the instance's lock.
func markedLately(instancePath string, now time.Time) bool {
	at, ok := removal.ReadDispatchPending(instancePath)
	return ok && now.Sub(at) < DispatchBackstopTTL
}
