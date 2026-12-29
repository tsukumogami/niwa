package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// observerOtherInstance is observe.Config's OtherInstance: whether an instance
// niwa's records name for m's session is there. A program can register a
// session in a second instance, and the watcher's marker goes on naming the
// first. The session's mapping names the last one it was put in, and each
// launch record that holds its id names one more.
//
// An instance is judged as the marker's own is: one that can't be looked at is
// there, and one another dispatch has made at the path since isn't
// (observerInstanceRetaken). An error means that none was found to be there and
// that a record which may name one couldn't be read; it names the first such
// file and quotes nothing from it.
func observerOtherInstance(m observe.Marker) (bool, error) {
	// With the workspace's root gone, so are its records and its instances.
	if _, err := os.Stat(m.WorkspaceRoot); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	ids := markerSessionIDs(m)
	there, unread := mappedInstanceThere(m, ids)
	if there {
		return true, nil
	}
	there, err := launchedInstanceThere(m.WorkspaceRoot, ids)
	if there {
		return true, nil
	}
	if unread != nil {
		return false, unread
	}
	return false, err
}

// markerSessionIDs are the ids m's session has had, as far as m holds them.
func markerSessionIDs(m observe.Marker) []string {
	var ids []string
	for _, id := range []string{m.SessionID, m.Recorded(), m.PreviousID} {
		if workspace.ValidSessionID(id) && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

// mappedInstanceThere is observerOtherInstance for the session mappings.
func mappedInstanceThere(m observe.Marker, ids []string) (there bool, unread error) {
	for _, id := range ids {
		mapping, err := workspace.ReadSessionMapping(m.WorkspaceRoot, id)
		switch {
		case errors.Is(err, config.ErrConfigDirMissing), errors.Is(err, config.ErrConfigDirBusy):
			// The read has waited for the folder already, and the other ids'
			// mappings are in it too.
			return false, fmt.Errorf("the session mappings in %s can't be read now", filepath.Join(m.WorkspaceRoot, workspace.StateDir))
		case errors.Is(err, fs.ErrNotExist):
			continue
		case err != nil || mapping.PathUnread != "" || !filepath.IsAbs(mapping.InstancePath):
			if unread == nil {
				unread = fmt.Errorf("the session mapping %s names no instance that can be read",
					filepath.Join(m.WorkspaceRoot, workspace.StateDir, "sessions", id+".json"))
			}
			continue
		}
		// A mapping without a dispatch doesn't say whose the instance at its
		// path is. At the marker's own path, the marker does.
		dispatchID := mapping.DispatchID
		if !authority.ValidDispatchID(dispatchID) && sameInstanceDir(mapping.InstancePath, m.Instance) {
			dispatchID = m.DispatchID
		}
		if ownInstanceThere(mapping.InstancePath, dispatchID) {
			return true, nil
		}
	}
	return false, unread
}

// launchedInstanceThere is observerOtherInstance for the launch records.
func launchedInstanceThere(root string, ids []string) (there bool, unread error) {
	records, err := workspace.ListLaunchRecords(root)
	if err != nil {
		return false, fmt.Errorf("the launch records in %s can't be read", workspace.LaunchDir(root))
	}
	for _, r := range records {
		rec := r.Record
		switch {
		case errors.Is(r.Err, fs.ErrNotExist), errors.Is(r.Err, workspace.ErrLaunchRecordName):
			// Gone since the listing, or no record at all.
			continue
		case r.Err == nil && !slices.Contains(ids, rec.SessionID):
			continue
		case r.Err != nil && lineageRulesOut(root, strings.TrimSuffix(r.Name, ".json"), ids):
			continue
		case r.Err != nil || !enginebase.ValidInstanceName(rec.InstanceName):
			if unread == nil {
				unread = fmt.Errorf("the launch record %s can't be read", filepath.Join(workspace.LaunchDir(root), r.Name))
			}
			continue
		}
		if ownInstanceThere(filepath.Join(root, rec.InstanceName), rec.DispatchID) {
			return true, nil
		}
	}
	return false, unread
}

// lineageRulesOut reports whether the lineage entry of a dispatch whose launch
// record can't be read shows that the record needn't be: it names a session
// that isn't one of ids, or an instance that is gone.
func lineageRulesOut(root, dispatchID string, ids []string) bool {
	stored, found, err := workspace.ReadLineageEntry(root, dispatchID)
	if err != nil || !found || stored.Parsed.LaterVersion {
		return false
	}
	entry := stored.Parsed.Entry
	if entry.SessionID != "" && !slices.Contains(ids, entry.SessionID) {
		return true
	}
	return enginebase.ValidInstanceName(entry.Instance) && !ownInstanceThere(filepath.Join(root, entry.Instance), dispatchID)
}

// ownInstanceThere reports whether the instance dispatchID made at path is
// there, by the rule the watcher has for the marker's own.
func ownInstanceThere(path, dispatchID string) bool {
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		return false
	}
	return !observerInstanceRetaken(observe.Marker{Instance: path, DispatchID: dispatchID})
}

// sameInstanceDir reports whether a and b are one directory that is there.
func sameInstanceDir(a, b string) bool {
	ai, err := os.Stat(a)
	if err != nil {
		return false
	}
	bi, err := os.Stat(b)
	return err == nil && os.SameFile(ai, bi)
}
