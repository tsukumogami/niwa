package niwa

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/dispatchmode"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// programLimit is the dispatch whose instance this program's working folder is
// in, with the permission mode it runs in, read as niwa dispatch reads it. A
// program anywhere else has none. As for niwa dispatch, an instance counts by the
// record of its session, so one whose session a program registered is held too:
// to default, and once its launch was composed, to the mode that was recorded.
//
// niwa dispatch refuses where it can't tell which folder it runs in. A program
// can be kept running after its folder is gone, so here the call goes on with
// no limit and a warning. An authority record that is there and can't be used
// is an error, as it is for niwa dispatch. So is an instance whose workspace is
// partway through a configuration refresh.
func programLimit(warn func(string, ...any)) (launchplan.ProgramLimit, error) {
	var found workspace.FoundInstance
	inside := false
	dir, err := os.Getwd()
	if err == nil {
		found, inside, err = workspace.FindInstance(dir)
	}
	if err != nil {
		// The error can hold a path from the environment.
		warn("niwa can't tell which folder this program runs in, so the session's permission mode isn't held to that of a dispatch the program may run under")
		return launchplan.ProgramLimit{}, nil
	}
	if err := midRefresh(dir, found.Instance); err != nil || !inside {
		return launchplan.ProgramLimit{}, err
	}
	root, name := found.WorkspaceRoot, filepath.Base(found.Instance)
	stored, storeErr := workspace.ReadStoredSessions(root)

	rec, _, recorded, err := dispatchmode.InstanceRecord(root, found.Instance)
	if err != nil {
		return launchplan.ProgramLimit{}, fmt.Errorf("this program runs in the instance %s, whose authority record can't be used, so niwa can't tell which dispatch the session is held to; start the program from a folder outside the instance: %w", name, err)
	}
	dispatchID, uncomposed := rec.DispatchID, false
	if !recorded {
		// An instance that lost its record is still a dispatch's by its
		// session's.
		var mappings []workspace.SessionMapping
		unread := storeErr != nil
		for _, s := range stored {
			if s.Unread != nil {
				unread = true
				continue
			}
			mappings = append(mappings, s.Mapping)
		}
		m, ok := dispatchmode.Naming(mappings, found.Instance)
		if !ok {
			if unread {
				warn("this program runs in the instance %s, and niwa can't read every session record there, so it can't tell whether a dispatch made the instance; the session's permission mode isn't held to one", name)
			}
			return launchplan.ProgramLimit{}, nil
		}
		dispatchID, uncomposed = m.DispatchID, registeredOnly(root, m)
	}

	held := &dispatchmode.Held{Dispatchers: []dispatchmode.Dispatcher{dispatchmode.Made(root, dispatchID)}}
	// No agent's session was found behind the program, so there is no calling
	// session to compare.
	held.ReadRunning(root, func(id string) (workspace.SessionMapping, error) {
		if storeErr != nil {
			return workspace.SessionMapping{}, errors.New("the session records can't be read")
		}
		for _, s := range stored {
			switch {
			case s.File != id+".json":
			case s.Unread != nil:
				return workspace.SessionMapping{}, errors.New("the session record can't be read")
			default:
				return s.Mapping, nil
			}
		}
		return workspace.SessionMapping{}, fs.ErrNotExist
	}, "")
	// A mode on record wins, whether or not the record names the session.
	if d := &held.Dispatchers[0]; uncomposed && d.Unknown != "" {
		d.Unknown = "a program registered its session, and no launch of it was composed"
		d.Running.Unsure = "niwa keeps no mode for such a session"
	}
	return launchplan.ProgramLimit{Instance: name, Held: held}, nil
}

// registeredOnly reports whether m is of a session a program registered and
// composed no launch for. Such a session has no launch record that names it, and
// nothing is wrong with that.
func registeredOnly(root string, m workspace.SessionMapping) bool {
	launched, _, err := workspace.AuthorityRecordSession(root, m.DispatchID)
	if err != nil || launched != "" {
		return false
	}
	h, err := launchreg.ReadHolder(root, m.SessionID)
	return err == nil && h.DispatchID == m.DispatchID
}

// midRefresh refuses when dir lies in an instance whose workspace is partway
// through a configuration refresh. config.EnclosingInstance finds such an
// instance; workspace.FindInstance, whose answer for dir is found or "", doesn't
// (see EnclosingInstance). Both give the outermost, so they differ only there.
func midRefresh(dir, found string) error {
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return fmt.Errorf("finding out which instance this program runs in: %w", err)
	}
	instance := config.EnclosingInstance(resolved)
	if instance == "" || instance == found {
		return nil
	}
	return enginebase.Refuse(clidoc.ReasonMidRefresh, "this program runs in the instance %s, whose workspace was left partway through a configuration refresh, so niwa can't tell which dispatch the session is held to", filepath.Base(instance))
}

// warnUnsure says so when niwa can't tell which mode a dispatch the launch was
// held to runs in now.
func warnUnsure(limit launchplan.ProgramLimit, warn func(string, ...any)) {
	if limit.Held == nil {
		return
	}
	for _, d := range limit.Held.Dispatchers {
		if d.Running.Unsure != "" {
			warn("the session's permission mode was held only to what niwa has on record of the session the instance %s was made for: %s", limit.Instance, d.Describe())
		}
	}
}
