package launchreg

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The writes of Register. A test replaces one to make it fail, before or after
// it did its work.
var (
	createRecord   = createHolder
	replaceRecord  = replaceHolder
	removeRecord   = RemoveHolder
	writeMapping   = WriteSessionMapping
	restoreMapping = workspace.WriteSessionMapping
	deleteMapping  = workspace.DeleteSessionMapping
)

// Registering is a session a program wants to hold in an instance prepared for
// it.
type Registering struct {
	Root     string
	Instance string // canonical, directly under Root

	SessionID  string
	DispatchID string // made with the instance
	CallerKey  string // made with the instance
	Agent      string
	Program    string
	CopyID     string

	// AgentRecords gives the agent's own records that name a session id
	// (removalpass.AgentRecordsNaming, which this package can't import). The
	// agent can give a session an id that no record of niwa's has yet.
	// Without the function only niwa's records are asked.
	AgentRecords func(sessionID string) ([]AgentRecord, error)
}

// AgentRecord is one of the agent's session records: the id the session started
// under and the folder it works in, symlinks resolved.
type AgentRecord struct {
	SessionID string
	Cwd       string
}

// holderNamePattern is what each of a holder's two names may be.
var holderNamePattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// CheckHolder refuses a holder's names niwa won't record.
func CheckHolder(program, copyID string) error {
	for _, n := range []struct{ field, value string }{{"Program", program}, {"CopyID", copyID}} {
		if !holderNamePattern.MatchString(n.value) {
			return enginebase.Refuse(clidoc.ReasonRequestInvalid, "Holder.%s has to be 1 to 64 ASCII letters, digits or any of . _ -", n.field)
		}
	}
	return nil
}

// Register ties a session to its instance and holds it. It writes three times:
// the record of a registration that isn't finished, the session mapping, and
// the finished record, which alone makes the hold. So a process that dies in
// between leaves a record that keeps the instance for the ordinary wait and no
// longer.
//
// A write that fails takes back what this call wrote, and puts back the record
// and the mapping the session had before. The error of the last write counts
// only when the finished record isn't there. When it can't be made sure that no
// hold of this call is left, or that an earlier one is as it was, the refusal is
// hold-unsettled.
//
// The instance's lock is held throughout, and so is that of the instance the
// session was registered in before, and the one on the session's id, which a wake
// of the session holds too. None is waited for: a taken one is an error that
// wraps instancelock's.
func Register(ctx context.Context, r Registering) error {
	began := time.Now().UTC()
	if !workspace.ValidSessionID(r.SessionID) {
		return enginebase.Refuse(clidoc.ReasonSessionIDInvalid, "the session id isn't a lowercase UUID")
	}
	if err := CheckHolder(r.Program, r.CopyID); err != nil {
		return err
	}
	unlock, err := instancelock.TryFunc(r.Instance, instancelock.Holder("register"))
	if err != nil {
		return err
	}
	defer unlock()
	if err := r.checkInstance(); err != nil {
		return err
	}
	before, unlockOld, err := r.lockOld()
	if err != nil {
		return err
	}
	defer unlockOld()
	unlockSession, err := instancelock.TrySessionFunc(r.SessionID, instancelock.Holder("register"))
	if err != nil {
		return err
	}
	defer unlockSession()
	// The same launch again: its hold stands already. That the instance is still
	// the one it was made for can't be told when the folder was deleted and
	// another ready instance without an id of its own was put at its path. The
	// hold keeps that one too.
	if before != nil && before.Holds() && before.DispatchID == r.DispatchID &&
		before.Program == r.Program && before.CopyID == r.CopyID {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := r.mapAgain(began); err != nil {
			return err
		}
		RemovePending(r.Instance)
		return nil
	}
	mapped, err := r.checkFree(before)
	if err != nil {
		return err
	}
	// The last look at ctx: from here the call runs to its end.
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := r.write(began, before, mapped); err != nil {
		return err
	}
	// Nothing from here can fail the call. Without the marker the instance
	// isn't a leftover any more; the mapping says so too, so one that can't be
	// removed changes nothing.
	RemovePending(r.Instance)
	r.dropUnfinished()
	return nil
}

// checkInstance refuses an instance that isn't there whole, or isn't the one that
// was prepared. The caller has its lock, which every removal takes, so the answer
// stays true until the lock goes.
func (r Registering) checkInstance() error {
	switch info, err := os.Lstat(r.Instance); {
	case errors.Is(err, fs.ErrNotExist):
		return enginebase.Refuse(clidoc.ReasonInstanceGone, "%s isn't there any more", r.Instance)
	case err != nil:
		return fmt.Errorf("looking for the instance: %w", err)
	case !info.IsDir():
		return enginebase.Refuse(clidoc.ReasonInstanceGone, "%s isn't a folder any more", r.Instance)
	}
	state, err := workspace.LoadState(r.Instance)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return enginebase.Refuse(clidoc.ReasonInstanceRemoving, "%s has no state file any more, so its removal has begun", r.Instance)
	case err != nil:
		return fmt.Errorf("reading the instance's state: %w", err)
	case !state.IsReady():
		return enginebase.Refuse(clidoc.ReasonInstanceRemoving, "%s is marked as being removed", r.Instance)
	}
	return checkDispatch(r.Instance, r.DispatchID)
}

// checkDispatch refuses an instance whose own authority record has another
// dispatch id than the hold would have. A removal goes by the instance's id, so
// that hold would keep nothing. An instance with no id that can be read is let
// through: a removal compares that one by its folder, so the hold does keep it.
func checkDispatch(instance, dispatchID string) error {
	rec, found, err := workspace.ReadAuthorityRecord(instance)
	if err != nil || !found || !authority.ValidDispatchID(rec.DispatchID) || rec.DispatchID == dispatchID {
		return nil
	}
	return enginebase.Refuse(clidoc.ReasonInstanceGone, "another instance, with a dispatch id of its own, is at %s now", instance)
}

// lockOld reads the record the session has already, nil when it has none, and
// takes the lock of the instance it names when that is another. Of two
// registrations of one session only one gets that lock.
func (r Registering) lockOld() (*HolderRecord, func(), error) {
	none := func() {}
	first, err := r.readOld()
	if err != nil || first == nil || workspace.CanonicalPath(first.Instance) == r.Instance {
		return first, none, err
	}
	unlock, err := instancelock.TryFunc(first.Instance, instancelock.Holder("register"))
	if err != nil {
		return nil, nil, err
	}
	again, err := r.readOld()
	if err == nil && (again == nil || again.Instance != first.Instance) {
		err = errors.New("the session was registered or let go at the same time; try again")
	}
	if err != nil {
		unlock()
		return nil, nil, err
	}
	return again, unlock, nil
}

func (r Registering) readOld() (*HolderRecord, error) {
	h, err := ReadHolder(r.Root, r.SessionID)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, unreadable(r.SessionID, err)
	}
	return &h, nil
}

// unreadable is the refusal when a holder record can't be read. A folder's own
// error can say to remove a link or to move the folder aside, and the records in
// it are what keeps instances.
func unreadable(sessionID string, err error) error {
	keep := ""
	var folder *FolderError
	if errors.As(err, &folder) {
		keep = "; keep the holder records when you repair that, or niwa may remove instances they keep"
	}
	return enginebase.Refuse(clidoc.ReasonHoldUnreadable, "niwa can't read whether a program holds session %s: %v%s", sessionID, err, keep)
}

// checkFree refuses a session or an instance that isn't free for this holder,
// and gives the mapping an earlier registration of the session left, nil when
// there is none.
func (r Registering) checkFree(before *HolderRecord) (*workspace.SessionMapping, error) {
	refuse := func(format string, args ...any) error {
		return enginebase.Refuse(clidoc.ReasonHeldByProgram, format, args...)
	}
	if before != nil {
		if before.Program != r.Program || before.CopyID != r.CopyID {
			return nil, refuse("session %s is registered to another program, or to another copy of this one", r.SessionID)
		}
		if before.Holds() && workspace.CanonicalPath(before.Instance) != r.Instance {
			// Only a folder that is surely gone frees the session.
			if _, err := os.Lstat(before.Instance); !errors.Is(err, fs.ErrNotExist) {
				return nil, refuse("session %s is held in %s; end that hold first", r.SessionID, before.Instance)
			}
		}
	}
	holders, unread, err := ListHolders(r.Root)
	if err != nil {
		return nil, unreadable(r.SessionID, err)
	}
	// One that no session mapping puts in this instance keeps instances as it
	// did before, and doesn't stop another session here.
	for _, u := range unread {
		if u.SessionID == "" {
			continue
		}
		if m, err := workspace.ReadSessionMapping(r.Root, u.SessionID); err == nil && m.DispatchID == r.DispatchID {
			return nil, unreadable(u.SessionID, u.Err)
		}
	}
	for _, h := range holders {
		if h.SessionID != r.SessionID && h.DispatchID == r.DispatchID && h.Holds() {
			return nil, refuse("session %s is held in %s already", h.SessionID, r.Instance)
		}
	}

	inUse := func(by string) error {
		return enginebase.Refuse(clidoc.ReasonSessionInUse, "session id %s is in use: %s", r.SessionID, by)
	}
	ours := func(dispatchID string) bool {
		return dispatchID == r.DispatchID ||
			before != nil && dispatchID != "" && (dispatchID == before.DispatchID || dispatchID == before.MappingDispatchID)
	}
	records, err := workspace.ListLaunchRecords(r.Root)
	if err != nil {
		return nil, fmt.Errorf("reading the launch records: %w", err)
	}
	for _, rec := range records {
		if rec.Err == nil && rec.Record.SessionID == r.SessionID && !ours(rec.Record.DispatchID) {
			return nil, inUse("niwa started a session with it")
		}
	}
	if err := r.checkAgentRecords(holders, records, ours, inUse); err != nil {
		return nil, err
	}
	m, err := workspace.ReadSessionMapping(r.Root, r.SessionID)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading the session's record: %w", err)
	}
	if !ours(m.DispatchID) {
		return nil, inUse("niwa has a record of a session with it")
	}
	return &m, nil
}

// checkAgentRecords refuses a session id the agent's records give to a session
// niwa has another record of: one that started under an id niwa knows and
// continues under this one, or one that works in an instance niwa started a
// session in. A session this holder registered itself is its own to go on with.
func (r Registering) checkAgentRecords(holders []HolderRecord, launches []workspace.LaunchRecordEntry, ours func(string) bool, inUse func(string) error) error {
	if r.AgentRecords == nil {
		return nil
	}
	named, err := r.AgentRecords(r.SessionID)
	if err != nil {
		return fmt.Errorf("reading the agent's session records: %w", err)
	}
	for _, a := range named {
		for _, l := range launches {
			if l.Err != nil || ours(l.Record.DispatchID) {
				continue
			}
			if l.Record.SessionID == a.SessionID ||
				l.Record.InstanceName != "" && removal.PathWithin(a.Cwd, filepath.Join(workspace.CanonicalPath(r.Root), l.Record.InstanceName)) {
				return inUse("a session niwa started runs under it")
			}
		}
		if a.SessionID == r.SessionID || !workspace.ValidSessionID(a.SessionID) ||
			slices.ContainsFunc(holders, func(h HolderRecord) bool {
				return h.SessionID == a.SessionID && h.Program == r.Program && h.CopyID == r.CopyID
			}) {
			continue
		}
		m, err := workspace.ReadSessionMapping(r.Root, a.SessionID)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return fmt.Errorf("reading the record of session %s, which runs under this id: %w; repair it, then register again", a.SessionID, err)
		case !ours(m.DispatchID):
			return inUse("a session niwa has a record of runs under it")
		}
	}
	return nil
}

// dropUnfinished removes what registrations of other sessions left in this
// instance when they didn't finish, under the lock they had to take. What it
// can't remove keeps the instance no longer than the hold and is swept later.
func (r Registering) dropUnfinished() {
	holders, _, err := ListHolders(r.Root)
	if err != nil {
		return
	}
	for _, h := range holders {
		if h.SessionID == r.SessionID || h.DispatchID != r.DispatchID || h.RegisteredAt != nil || h.ReleasedAt != nil {
			continue
		}
		if m, err := workspace.ReadSessionMapping(r.Root, h.SessionID); err == nil && m.DispatchID == h.DispatchID {
			if workspace.DeleteSessionMapping(r.Root, h.SessionID) != nil {
				continue
			}
		}
		_ = RemoveHolder(r.Root, h.SessionID)
	}
}

// mapAgain writes the session's mapping when a finished hold is without it, as
// after a call that could take the mapping back and not the hold.
func (r Registering) mapAgain(now time.Time) error {
	m, err := workspace.ReadSessionMapping(r.Root, r.SessionID)
	switch {
	case err == nil && m.DispatchID == r.DispatchID:
		return nil
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("the session is held already; reading its record: %w", err)
	}
	if err := writeMapping(r.Root, r.mapping(), r.CallerKey, now); err != nil {
		return enginebase.Refuse(clidoc.ReasonHoldUnsettled, "the session is held already, and its record couldn't be written: %v", err)
	}
	return nil
}

func (r Registering) mapping() workspace.SessionMapping {
	return workspace.SessionMapping{
		SessionID:    r.SessionID,
		InstanceName: filepath.Base(r.Instance),
		InstancePath: r.Instance,
		Agent:        r.Agent,
		DispatchID:   r.DispatchID,
	}
}

// write makes the three writes, or undoes those it made. before and mapped are
// what the session had, nil for nothing.
func (r Registering) write(began time.Time, before *HolderRecord, mapped *workspace.SessionMapping) error {
	record := HolderRecord{
		Program: r.Program, CopyID: r.CopyID, SessionID: r.SessionID, DispatchID: r.DispatchID,
		Instance: r.Instance, PreparedAt: began,
	}
	if mapped != nil && mapped.DispatchID != r.DispatchID {
		record.MappingDispatchID = mapped.DispatchID
	}
	triedMapping, wroteMapping := false, false
	undo := func(why error) error { return r.undo(why, record, before, mapped, triedMapping, wroteMapping) }

	if before == nil {
		if err := createRecord(r.Root, record); errors.Is(err, fs.ErrExist) {
			// Of a registration in another instance, so nothing of it is undone.
			return enginebase.Refuse(clidoc.ReasonHeldByProgram, "session %s is being registered by another call", r.SessionID)
		} else if err != nil {
			return undo(fmt.Errorf("writing the holder record: %w", err))
		}
	} else if err := replaceRecord(r.Root, record); err != nil {
		return undo(fmt.Errorf("writing the holder record: %w", err))
	}

	triedMapping = true
	if err := writeMapping(r.Root, r.mapping(), r.CallerKey, began); err != nil {
		return undo(fmt.Errorf("writing the session's record: %w", err))
	}
	wroteMapping = true

	now := time.Now().UTC()
	finished := record
	finished.RegisteredAt, finished.MappingDispatchID = &now, ""
	if err := replaceRecord(r.Root, finished); err != nil {
		// The error doesn't say whether the record is there, so look.
		if is, readErr := r.readOld(); readErr == nil && is != nil && is.DispatchID == r.DispatchID && is.Holds() {
			return nil
		}
		return undo(fmt.Errorf("writing the finished holder record: %w", err))
	}
	return nil
}

// undo takes back what write wrote, last write first, and returns why. record is
// this call's unfinished record, triedMapping says whether it got as far as
// writing the mapping, and wroteMapping whether that write gave no error.
//
// A mapping that can't be put back does no lasting harm: the holder record is
// then left so that it names the launch the mapping is of, and the holder can
// register the session again. That is this launch only when its mapping was
// written. Otherwise the mapping is still the one the earlier record goes with.
// A mapping that can't be read either is taken to be as the write reported it.
// A hold that isn't as it was is hold-unsettled.
func (r Registering) undo(why error, record HolderRecord, before *HolderRecord, mapped *workspace.SessionMapping, triedMapping, wroteMapping bool) error {
	unsettled := func(what string, err error) error {
		return enginebase.Refuse(clidoc.ReasonHoldUnsettled, "%v; and %s: %v", why, what, err)
	}
	var mapErr error
	switch {
	case !triedMapping:
	case mapped != nil:
		mapErr = restoreMapping(r.Root, *mapped)
	default:
		mapErr = deleteMapping(r.Root, r.SessionID)
	}

	var recErr error
	switch {
	case before != nil:
		old := *before
		if mapErr != nil {
			written := wroteMapping
			if m, err := workspace.ReadSessionMapping(r.Root, r.SessionID); err == nil {
				written = m.DispatchID == r.DispatchID
			}
			if written {
				old.MappingDispatchID = r.DispatchID
			}
		}
		recErr = replaceRecord(r.Root, old)
	case mapErr != nil:
		recErr = replaceRecord(r.Root, record)
	default:
		// The first write can fail without having made a record. One that is
		// there may then be of another instance's registration, whose lock this
		// call doesn't have.
		is, err := r.readOld()
		if err != nil {
			return unsettled("whether the hold is there can't be told", err)
		}
		if is == nil || is.DispatchID != r.DispatchID {
			return why
		}
		recErr = removeRecord(r.Root, r.SessionID)
	}
	if recErr != nil {
		is, err := r.readOld()
		switch {
		case err != nil:
			return unsettled("whether the hold is there can't be told", err)
		case before != nil && before.Holds() && (is == nil || is.DispatchID != before.DispatchID || !is.Holds()):
			return unsettled("the hold it had in "+before.Instance+" couldn't be put back", recErr)
		case is != nil && is.DispatchID == r.DispatchID && is.Holds():
			return unsettled("the hold it wrote couldn't be taken back", recErr)
		}
	}
	if mapErr != nil {
		return fmt.Errorf("%w; and putting the session's record back: %v", why, mapErr)
	}
	return why
}
