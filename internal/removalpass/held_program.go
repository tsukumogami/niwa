package removalpass

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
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
// passes read says it is needed. The holder record says it instead. Every step
// of a pass that would remove something of an instance asks OpenHold first,
// which asks HeldByProgram and then for a process that has a session open, under
// the instance's lock, which registering a session takes too. JudgeByRule asks
// it as well, but not of an instance its caller just made, and takes no lock
// itself. HeldByProgram alone is asked for a caller of JudgeByRule that sets
// RegisteredOnly.
// ProgramHold is asked by the commands a person or an agent gives for one
// instance (destroy, reset, stop, retire, cleanup), before a session is started
// again (resume and retask's core, for each caller), by niwa watch, by the
// sweep of worktrees whose session ended, by SettleStoredMapping before a
// session's record goes, and by OpenHold for each session it is about.
// GoneInstanceHold is asked before a session is started again too, and by
// OpenHold for an instance whose folder is gone. A removal of the whole workspace
// asks AnyProgramHold. Removing a named worktree asks nothing.

// listHolders is launchreg.ListHolders. A test replaces it to make one read
// fail.
var listHolders = launchreg.ListHolders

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
	return heldWhere(root, now,
		func(h launchreg.HolderRecord) (bool, error) { return holdIsOn(h, instancePath) },
		func(u launchreg.UnreadHolder, mappings []workspace.SessionMapping, damaged bool) bool {
			return unreadHoldMayBeOnFolder(u, mappings, damaged, instancePath)
		})
}

// GoneInstanceHold is HeldByProgram for an instance with nothing at its path,
// and an empty reason for one that has something there. The instance has no
// authority record to read then, so dispatchID is the one its launch record
// names, empty when there is none. A holder record names the instance by that id
// or by its path (sameGoneFolder).
func GoneInstanceHold(root, instancePath, dispatchID string, now time.Time) KeepWhy {
	if instancePath == "" {
		return KeepWhy{}
	}
	if _, err := os.Lstat(instancePath); !errors.Is(err, fs.ErrNotExist) {
		return KeepWhy{}
	}
	same := func(recorded string) (bool, error) { return sameGoneFolder(recorded, instancePath) }
	return heldWhere(root, now,
		func(h launchreg.HolderRecord) (bool, error) {
			if dispatchID != "" && h.DispatchID == dispatchID {
				return true, nil
			}
			return same(h.Instance)
		},
		func(u launchreg.UnreadHolder, mappings []workspace.SessionMapping, damaged bool) bool {
			return unreadHoldMayBeOn(u, mappings, damaged, dispatchID, same)
		})
}

// heldWhere is why a holder record keeps an instance: isOn says whether a record
// is on it, and mayBeOn whether one that can't be read may be, given the workspace's
// session records and whether any of those is damaged.
func heldWhere(root string, now time.Time, isOn func(launchreg.HolderRecord) (bool, error),
	mayBeOn func(u launchreg.UnreadHolder, mappings []workspace.SessionMapping, damaged bool) bool) KeepWhy {
	holders, unread, err := listHolders(root)
	if err != nil {
		return holdersUnread(root, err)
	}
	var untold KeepWhy
	for _, h := range holders {
		if !keepsInstance(h, now) {
			continue
		}
		on, err := isOn(h)
		if on && !h.Holds() {
			return HeldWhy("a program that hosts Claude Code began to register session " + h.SessionID + " in it, and the wait for that isn't over " + holderNote(root, h))
		}
		if on {
			return HeldWhy("a program that hosts Claude Code holds session " + h.SessionID + " in it " + holderNote(root, h))
		}
		if err != nil && untold.Reason == "" {
			untold = holdUnread("whether a program that hosts Claude Code holds it can't be told "+holderNote(root, h)+
				"; the program ends its hold when it is done with the session, and if the program is gone, a person ends it with niwa hold end "+h.SessionID+": ", err)
		}
	}
	if untold.Reason != "" {
		return untold
	}
	if len(unread) == 0 {
		return KeepWhy{}
	}
	mappings, damaged, err := workspace.ReadSessionStore(root)
	for _, u := range unread {
		if err != nil || mayBeOn(u, mappings, len(damaged) > 0) {
			return recordUnread(root, "a holder record niwa can't read may name it", u)
		}
	}
	return KeepWhy{}
}

// ProgramHold is why a program that hosts Claude Code keeps the instance at
// instancePath or the session sessionID, wherever that session's instance is.
// Either may be empty. An instance that isn't there is asked about by its
// session alone, and GoneInstanceHold asks about the instance itself. As with
// HeldByProgram, the answer is good only while the caller has the instance's
// lock.
func ProgramHold(root, instancePath, sessionID string, now time.Time) KeepWhy {
	if instancePath != "" {
		if _, err := os.Lstat(instancePath); !errors.Is(err, fs.ErrNotExist) {
			if why := HeldByProgram(root, instancePath, now); why.Reason != "" {
				return why
			}
		}
	}
	if !workspace.ValidSessionID(sessionID) {
		return KeepWhy{}
	}
	h, err := launchreg.ReadHolder(root, sessionID)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return KeepWhy{}
	case err != nil:
		return recordUnread(root, "whether a program that hosts Claude Code holds session "+sessionID+" can't be told, since its holder record can't be read",
			launchreg.UnreadHolder{SessionID: sessionID, Err: err})
	case !keepsInstance(h, now):
		return KeepWhy{}
	}
	return HeldWhy(holdText(root, h))
}

// AnyProgramHold is why a program that hosts Claude Code keeps the workspace at
// root: any hold in it, any registration whose wait isn't over and any holder
// record that can't be read. Holder records that couldn't be listed keep it too,
// whatever another read would say.
func AnyProgramHold(root string, now time.Time) KeepWhy {
	holders, unread, err := listHolders(root)
	if err != nil {
		return holdersUnread(root, err)
	}
	for _, h := range holders {
		if keepsInstance(h, now) {
			return HeldWhy(holdText(root, h))
		}
	}
	if len(unread) > 0 {
		return recordUnread(root, "a holder record can't be read", unread[0])
	}
	return KeepWhy{}
}

// holdText says which session a program holds, or began to register, and where.
func holdText(root string, h launchreg.HolderRecord) string {
	where := " in " + removal.ScrubEvidence(h.Instance, 400) + " "
	if !h.Holds() {
		return "a program that hosts Claude Code began to register session " + h.SessionID + where + "and the wait for that isn't over " + holderNote(root, h)
	}
	return "a program that hosts Claude Code holds session " + h.SessionID + where + holderNote(root, h)
}

// holderNote names h's file and the program it says, in brackets. The program is
// whatever wrote the record's own word, so it is scrubbed and cut.
func holderNote(root string, h launchreg.HolderRecord) string {
	path := filepath.Join(holdersDir(root), h.SessionID+".json")
	if program := strings.TrimSpace(removal.ScrubEvidence(h.Program, 60)); program != "" {
		return "(" + program + ", " + path + ")"
	}
	return "(" + path + ")"
}

// keepsInstance reports whether the record keeps its instance at now.
func keepsInstance(h launchreg.HolderRecord, now time.Time) bool {
	return h.Holds() || registering(h, now)
}

// registering reports whether the record is of a registration that hasn't
// finished and whose wait, DispatchBackstopTTL from PreparedAt, isn't over at
// now. A time that is missing or still to come gives no wait, so no unfinished
// record can keep an instance for longer than that. now is when a pass began, and
// a registration can begin after it: what is still to come is told by the clock.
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

// holdersDir is the folder of the holder records.
func holdersDir(root string) string {
	return filepath.Join(workspace.LaunchDir(root), launchreg.HolderDirName)
}

// holdersUnread is the answer when err is of the folder of the holder records,
// which niwa hold end can't use either.
func holdersUnread(root string, err error) KeepWhy {
	return holdUnread("whether a program that hosts Claude Code holds a session here can't be told until niwa can read "+holdersDir(root)+" and the folder it is in (keep the holder records when you repair that): ", err)
}

// recordUnread is the answer for one record that can't be read, said by what. It
// names niwa hold end only where that can end the hold: not when the folder is
// what can't be read, and not for a file no session id leads to. The path is
// put in apart from the error, whose text is scrubbed, which can mask a long
// folder name. A command's refusal prints it whole. The passes and sweeps scrub
// their whole lines once more.
func recordUnread(root, what string, u launchreg.UnreadHolder) KeepWhy {
	var folder *launchreg.FolderError
	switch {
	case errors.As(u.Err, &folder):
		return holdersUnread(root, u.Err)
	case u.SessionID == "":
		path := filepath.Join(holdersDir(root), removal.ScrubEvidence(u.File, 200))
		return holdUnread(what+"; no session id leads to it, so move "+path+" out of its folder or delete it: ", u.Err)
	}
	path := filepath.Join(holdersDir(root), u.SessionID+".json")
	return holdUnread(what+"; repair "+path+", or end its hold with niwa hold end once no program uses the session: ", u.Err)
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
// program's spelling, which can differ in letter case or go through a link. So an
// instance without an id, made at the path of an old hold nobody ended, is kept
// by that hold: nothing tells it from the one the hold was made for. A person
// ends the hold with niwa hold end.
func holdIsOn(h launchreg.HolderRecord, instancePath string) (bool, error) {
	if id := dispatchOf(instancePath); id != "" {
		return id == h.DispatchID, nil
	}
	return sameFolder(h.Instance, instancePath)
}

// dispatchOf is the dispatch id in the instance's own authority record, or empty
// when it has no valid one that can be read.
func dispatchOf(instancePath string) string {
	rec, found, err := workspace.ReadAuthorityRecord(instancePath)
	if err != nil || !found || !authority.ValidDispatchID(rec.DispatchID) {
		return ""
	}
	return rec.DispatchID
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

// sameGoneFolder is sameFolder for an instancePath with nothing at it: recorded
// has to have the same last name in the same folder. Letter case doesn't count:
// a disk may ignore it, and with no folder there to compare, a refusal too many
// is safer than a hold not seen.
func sameGoneFolder(recorded, instancePath string) (bool, error) {
	if !strings.EqualFold(filepath.Base(recorded), filepath.Base(instancePath)) {
		return false, nil
	}
	return sameFolder(filepath.Dir(recorded), filepath.Dir(instancePath))
}

// unreadHoldMayBeOnFolder is unreadHoldMayBeOn for the instance that is there at
// instancePath.
func unreadHoldMayBeOnFolder(u launchreg.UnreadHolder, mappings []workspace.SessionMapping, damaged bool, instancePath string) bool {
	return unreadHoldMayBeOn(u, mappings, damaged, dispatchOf(instancePath),
		func(recorded string) (bool, error) { return sameFolder(recorded, instancePath) })
}

// unreadHoldMayBeOn reports whether a holder record that can't be read may be
// on an instance: the one with dispatchID, empty when it has none that can be
// read, whose path same knows. The session's own mapping, written before a
// registration finishes, says which instance it is on: by its dispatch id where
// the instance has one too, as in holdIsOn, and otherwise by its path. A path
// with nothing at it says nothing: the instance was removed, or renamed. Without
// a mapping that says it, as when the file isn't named for a session, the hold
// isn't on an instance whose mappings are all of other sessions, provided every
// session record could be read; it may be on any other. So one damaged file
// doesn't stop every removal in the workspace.
func unreadHoldMayBeOn(u launchreg.UnreadHolder, mappings []workspace.SessionMapping, damaged bool, dispatchID string, same func(recorded string) (bool, error)) bool {
	others := false
	for _, m := range mappings {
		own := u.SessionID != "" && m.SessionID == u.SessionID
		if own && dispatchID != "" && authority.ValidDispatchID(m.DispatchID) {
			return m.DispatchID == dispatchID
		}
		if m.PathUnread != "" || m.InstancePath == "" {
			damaged = damaged || m.PathUnread != ""
			continue
		}
		on, err := same(m.InstancePath)
		if !own {
			others = others || on
			continue
		}
		if on || err != nil {
			return true
		}
		if _, err := os.Stat(m.InstancePath); !errors.Is(err, fs.ErrNotExist) {
			return false // it is on the instance that is there
		}
	}
	return damaged || !others
}

// launchRecordHeld reports whether a launch record is of a session a program
// that hosts Claude Code holds, or registers now. Such a session may not have
// started yet, so its missing transcript says nothing. The holder record's own
// state decides, wherever the instance is: it may have been renamed, and a hold
// its program hasn't ended is one the program can still use. So the record is
// judged like any other once the hold was ended or an unfinished registration's
// wait is over. A holder record that can't be read counts when it is the
// session's, or when its file isn't named for a session and it may be on the
// instance (unreadHoldMayBeOn) that is there.
func launchRecordHeld(root string, rec workspace.LaunchRecord, now time.Time) bool {
	holders, unread, err := launchreg.ListHolders(root)
	if err != nil {
		return true
	}
	for _, u := range unread {
		if u.SessionID == rec.SessionID || u.SessionID == "" && namelessHoldMayBeOn(root, u, rec.InstanceName) {
			return true
		}
	}
	for _, h := range holders {
		if h.SessionID == rec.SessionID && h.DispatchID == rec.DispatchID && keepsInstance(h, now) {
			return true
		}
	}
	return false
}

// namelessHoldMayBeOn reports whether the workspace's instance of that name is
// there and may be the one u is on.
func namelessHoldMayBeOn(root string, u launchreg.UnreadHolder, name string) bool {
	instance := filepath.Join(root, name)
	if _, err := os.Lstat(instance); errors.Is(err, fs.ErrNotExist) {
		return false
	}
	mappings, damaged, err := workspace.ReadSessionStore(root)
	return err != nil || unreadHoldMayBeOnFolder(u, mappings, len(damaged) > 0, instance)
}

// anyHolder reports whether the workspace has a holder record, one that can't be
// read included, or whether that can't be told. Without one no program that hosts
// Claude Code has registered a session in the workspace.
func anyHolder(root string) bool {
	holders, unread, err := launchreg.ListHolders(root)
	return err != nil || len(holders)+len(unread) > 0
}

// sweepHolders removes the holder records that keep nothing any more: the hold
// was ended, or the registration never finished and its wait is over, nothing is
// at the instance's path, and no session mapping names the session. One that
// can't be read stays, and so does one that can't be placed (instanceGone). A
// finished hold nobody ended stays too, with or without its instance: only its
// program ends it. The drafts killed writes left go as well, records or not, once
// they are as old as that wait.
func sweepHolders(root string, w io.Writer, now time.Time) {
	// A folder that can't be listed is named in the kept line of every instance.
	holders, _, err := launchreg.ListHolders(root)
	if err != nil {
		return
	}
	if err := launchreg.RemoveDrafts(root, now.Add(-DispatchBackstopTTL)); err != nil {
		fmt.Fprintf(w, "niwa: warning: could not remove a leftover draft of a holder record: %s\n",
			removal.ScrubEvidence(err.Error(), 400))
	}
	for _, h := range holders {
		if keepsInstance(h, now) || !instanceGone(root, h) || ProtectedWhy(root, h.Instance).Reason != "" {
			continue
		}
		if err := sweepHolder(root, h, now); err != nil {
			fmt.Fprintf(w, "niwa: warning: could not remove the holder record of session %s: %s\n",
				h.SessionID, removal.ScrubEvidence(err.Error(), 400))
		}
	}
}

// sweepHolder removes one record sweepHolders chose. A registration takes the
// instance's lock, so the record is read and judged again under it. Without the
// lock the record is left for a later pass (lockUntaken).
func sweepHolder(root string, h launchreg.HolderRecord, now time.Time) error {
	release, err := instancelock.Take(h.Instance, "reap")
	if err != nil {
		return lockUntaken(err)
	}
	defer release()
	again, err := launchreg.ReadHolder(root, h.SessionID)
	if err != nil || again.Instance != h.Instance || keepsInstance(again, now) || !instanceGone(root, again) ||
		ProtectedWhy(root, again.Instance).Reason != "" {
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

// lockUntaken is the error of a sweep that leaves a record because it didn't get
// the instance's lock: none when another command has it, since a later pass gets
// it, and otherwise why, since that can last until somebody repairs it.
func lockUntaken(err error) error {
	if errors.Is(err, workspace.ErrLockHeld) {
		return nil
	}
	return errors.New(instancelock.Reason(err))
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
// isn't over at now. The backstop can choose an instance before that marker is
// there, when its create took longer than the wait: a create that was given a
// niwa path writes the marker again as its last step, and a plain dispatch
// writes its first one after its create has released the lock. The answer is
// good only under the instance's lock.
func markedLately(instancePath string, now time.Time) bool {
	at, ok := removal.ReadDispatchPending(instancePath)
	return ok && now.Sub(at) < DispatchBackstopTTL
}
