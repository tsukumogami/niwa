package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/shellword"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// When Claude Code reports a resumed session under a new id, resume moves
// niwa's records to it in this order:
//
//  1. the state file (workspace.MoveSessionState)
//  2. the session record under the new id
//  3. the hold
//  4. the removal of the old session record
//  5. the launch record
//
// The launch record goes last, and only once the others are done, so until
// the move is whole the old id and the instance name both still lead to it.
// Claude Code's own records tie the two ids together only while the old id's
// record names the new one as the id its session was resumed under
// (removalpass.ResumedRunningID). A resume that finds the launch record on the
// old id can't count on that, so it also finds the session by the session
// record step 2 wrote (settleRekey), or, before that, by the listing
// (refuseUnplacedRunning).

// finishRekey does steps 3 to 5 of the move of rec's session to id, and
// returns rec as it is on disk afterwards. It stops at the first step that
// fails, with the launch record still on the old id. Each step does nothing
// when it was done before, so an unfinished move is finished by the same call.
func finishRekey(ctx context.Context, root string, rec workspace.LaunchRecord, id string) (workspace.LaunchRecord, error) {
	old := rec.SessionID
	if err := moveRekeyHold(ctx, root, old, id); err != nil {
		return rec, err
	}
	if err := workspace.DeleteSessionMapping(root, old); err != nil {
		return rec, fmt.Errorf("could not remove the session record under the old id: %w", err)
	}
	moved := rec
	moved.SessionID = id
	if err := launchreg.WriteLaunchRecord(root, moved); err != nil {
		return rec, fmt.Errorf("could not update the launch record %s: %w", launchRecordPath(root, rec), err)
	}
	return moved, nil
}

// moveRekeyHold moves old's hold to id. A hold in the way of the move is a
// person's to lift, and the error says how.
func moveRekeyHold(ctx context.Context, root, old, id string) error {
	// The move takes the new id's hold lock, after MoveSessionState released
	// it, so a niwa wait clear there never removes a hold that moved in after
	// its check.
	_, err := workspace.MoveHoldLocked(ctx, root, old, id, "niwa resume")
	if err == nil {
		return nil
	}
	way := ""
	if !errors.Is(err, workspace.ErrSessionStateBusy) {
		_, fromErr := workspace.ReadHold(root, old)
		_, toErr := workspace.ReadHold(root, id)
		switch {
		case fromErr != nil && !errors.Is(fromErr, fs.ErrNotExist):
			way = fmt.Sprintf("; a person can remove a hold niwa can't read with niwa wait clear --session %s", old)
		case fromErr == nil && toErr == nil:
			way = fmt.Sprintf("; both ids have a hold, so lift the older one first with niwa wait clear --session %s", old)
		case toErr != nil && !errors.Is(toErr, fs.ErrNotExist):
			way = fmt.Sprintf("; a person can remove the new id's hold, which niwa can't read, with niwa wait clear --session %s", id)
		}
	}
	return fmt.Errorf("could not move session %s's hold to %s: %w%s", old, id, err, way)
}

func launchRecordPath(root string, rec workspace.LaunchRecord) string {
	return filepath.Join(workspace.LaunchDir(root), rec.DispatchID+".json")
}

// settleRekey finishes a move to a new id that an earlier resume of rec's
// session left unfinished, and returns the launch record to go on with and
// whether it finished one. The caller holds the instance's lock.
//
// Such a move shows as a second session record of the same dispatch in the
// same instance. Records of any other dispatch are never read as part of it
// or changed. The second record alone doesn't say which id is current when
// the launch record's own id has one too: a niwa that wrote the launch record
// although it couldn't remove the old session record left the same pair the
// other way round. So the session that runs decides, then the one that holds
// the state file, which moves first. When neither runs, and both or neither
// hold a state file, it refuses, unless the launch record's own id has no
// session record any more: then the move was past that step, and is finished.
func settleRekey(ctx context.Context, root, arg, instancePath string, rec workspace.LaunchRecord) (workspace.LaunchRecord, bool, error) {
	unknown := func(format string, args ...any) (workspace.LaunchRecord, bool, error) {
		return rec, false, workerRefuse(verbResume, arg, retaskStateUnknown, format, args...)
	}
	mappings, err := workspace.ListSessionMappings(root)
	if err != nil {
		return unknown("the workspace's session records can't be read, so niwa can't tell which id session %s runs under: %v", rec.SessionID, err)
	}
	instance := workspace.CanonicalPath(instancePath)
	var ids []string
	ownRecord := false
	for _, m := range mappings {
		if m.Origin != workspace.MappingOriginDispatch || m.DispatchID != rec.DispatchID || !workspace.ValidSessionID(m.SessionID) ||
			m.InstancePath == "" || workspace.CanonicalPath(m.InstancePath) != instance {
			continue
		}
		if m.SessionID == rec.SessionID {
			ownRecord = true
			continue
		}
		ids = append(ids, m.SessionID)
	}
	sessionsDir := filepath.Join(root, workspace.StateDir, "sessions")
	switch len(ids) {
	case 0:
		return rec, false, nil
	case 1:
	default:
		return unknown("the workspace holds more than one other session record of this dispatch in instance %s (%s), so niwa can't tell which session is current; nothing was changed or launched; compare them with niwa sessions <id> --last-message, remove the records of the ones that aren't current from %s, and run niwa resume %s again",
			rec.InstanceName, strings.Join(ids, ", "), sessionsDir, shellword.Token(rec.InstanceName))
	}
	id := ids[0]

	// The record was read before the lock was taken, and another resume may
	// have finished in between.
	now, err := workspace.ReadLaunchRecord(root, rec.DispatchID)
	if err != nil {
		return unknown("the launch record can't be read again: %v", err)
	}
	if now.SessionID != rec.SessionID {
		return rec, false, workerRefuse(verbResume, arg, retaskConcurrency, "another niwa command changed session %s's launch record while this one started; run niwa resume %s again",
			rec.SessionID, shellword.Token(rec.InstanceName))
	}

	rows, err := removalpass.ListClaudeSessionsFunc(ctx)
	if err != nil {
		return rec, false, resumeRefusal(verbResume, arg, "could not list Claude Code's sessions to check whether session %s is running (%v)", id, err)
	}
	if runsUnder(rows, rec.SessionID, instancePath, root) {
		// The launch record already names the session that runs, and resume's
		// own check refuses it.
		return rec, false, nil
	}
	running := runsUnder(rows, id, instancePath, root)
	if !running {
		own, other := hasSessionState(root, rec.SessionID), hasSessionState(root, id)
		if own && !other {
			return rec, false, nil
		}
		if ownRecord && own == other {
			return unknown("the workspace holds two session records of this dispatch in instance %s, %s and %s, neither session is running, and nothing says which one is current; compare them with niwa sessions <id> --last-message, remove the other one's record from %s, and run niwa resume %s again",
				rec.InstanceName, rec.SessionID+".json", id+".json", sessionsDir, shellword.Token(rec.InstanceName))
		}
	}

	// Resume asks about the id it settles on before the move writes.
	if err := refuseHeldStart(verbResume, arg, root, instancePath, rec.DispatchID, id, removalpass.ResumedRunningID(id, instancePath, root)); err != nil {
		return rec, false, err
	}
	moved, err := finishRekey(ctx, root, now, id)
	if err != nil {
		state := ""
		if running {
			state = ", where it is running now"
		}
		return unknown("an earlier resume continued session %s under %s%s, and niwa couldn't finish moving its records there: %v; nothing was launched; run niwa resume %s again once that is settled",
			rec.SessionID, id, state, err, shellword.Token(rec.InstanceName))
	}
	return moved, true, nil
}

// runsUnder reports whether rows hold a running session under id, or under
// the id the agent's records say id runs under now.
func runsUnder(rows []removalpass.ClaudeSessionRow, id, instancePath, root string) bool {
	running := removalpass.ResumedRunningID(id, instancePath, root)
	for _, r := range rows {
		if r.Running() && (r.SessionID == id || r.SessionID == running) {
			return true
		}
	}
	return false
}

// hasSessionState reports whether a state file is there for id, one that
// can't be read included.
func hasSessionState(root, id string) bool {
	_, err := workspace.ReadSessionState(root, id)
	return !errors.Is(err, fs.ErrNotExist)
}

// refuseUnplacedRunning refuses the resume of rec's session when rows hold a
// running session that may be it under an id niwa doesn't know: one that
// works in the instance, or whose directory niwa can't place, and that no
// session record gives to another dispatch. A record in this instance that
// names no dispatch gives it to none. An earlier resume that stopped
// before it wrote the new id's record, or couldn't confirm that id, leaves
// exactly that. A session a person started in the instance reads the same,
// and refuses too. A stopped entry never does. known are the ids the caller
// has already checked.
func refuseUnplacedRunning(root, arg, instancePath string, rec workspace.LaunchRecord, rows []removalpass.ClaudeSessionRow, known ...string) error {
	var open []removalpass.ClaudeSessionRow
	for _, r := range rows {
		if r.Running() && (r.SessionID == "" || !slices.Contains(known, r.SessionID)) {
			open = append(open, r)
		}
	}
	if len(open) == 0 {
		return nil
	}
	mappings, err := workspace.ListSessionMappings(root)
	if err != nil {
		return workerRefuse(verbResume, arg, retaskStateUnknown, "the workspace's session records can't be read, so niwa can't tell whether session %s runs under another id: %v", rec.SessionID, err)
	}
	instance := workspace.CanonicalPath(instancePath)
	for _, m := range mappings {
		if m.DispatchID == rec.DispatchID || !workspace.ValidSessionID(m.SessionID) ||
			(m.DispatchID == "" && (m.InstancePath == "" || workspace.CanonicalPath(m.InstancePath) == instance)) {
			continue
		}
		running := removalpass.ResumedRunningID(m.SessionID, m.InstancePath, root)
		open = slices.DeleteFunc(open, func(r removalpass.ClaudeSessionRow) bool {
			return r.SessionID != "" && (r.SessionID == m.SessionID || r.SessionID == running)
		})
	}
	if in := removalpass.SessionsRootedAtInstance(open, instancePath, ""); len(in) > 0 {
		return workerRefuse(verbResume, arg, retaskStraySession,
			"%s, and niwa can't tell whether it is session %s running under a new id, so nothing was launched; look at it with claude agents, and once it has ended or you have closed it run niwa resume %s again",
			strayNames(in), rec.SessionID, shellword.Token(rec.InstanceName))
	}
	why := removalpass.UnplacedRunningSession(open, instancePath)
	for _, r := range open {
		if why == "" && !filepath.IsAbs(r.Cwd) {
			name := "one under an unusable id"
			if safeRetaskHandle(r.ID) {
				name = r.ID
			}
			why = fmt.Sprintf("Claude Code lists a running session (%s) without the directory it works in, so niwa can't tell whether it is in this instance", name)
		}
	}
	if why != "" {
		return workerRefuse(verbResume, arg, retaskStateUnknown, "%s; nothing was launched; look at it with claude agents, and run niwa resume %s again once that session has ended", why, shellword.Token(rec.InstanceName))
	}
	return nil
}
