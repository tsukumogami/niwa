package cli

import (
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// resumedLaunchRecord is the launch record of the dispatched session arg
// runs as after its agent resumed it under a new id, for resolveLaunchRecord
// once no identifier matched: arg must be a valid session id, removalpass.ResumedOriginal
// must name the id it resumes, exactly one readable record in entries must
// hold that id, and removalpass.ResumedTie must tie arg to that id in the record's
// instance. Anything else is no match, as it was before.
func resumedLaunchRecord(root, arg string, entries []workspace.LaunchRecordEntry) []workspace.LaunchRecord {
	if !workspace.ValidSessionID(arg) {
		return nil
	}
	original, _, ok := removalpass.ResumedOriginal(arg)
	if !ok {
		return nil
	}
	var found []workspace.LaunchRecord
	for _, e := range entries {
		if e.Err == nil && e.Record.SessionID == original {
			found = append(found, e.Record)
		}
	}
	if len(found) != 1 {
		return nil
	}
	name := found[0].InstanceName
	if name == "" || name == "." || name == ".." || filepath.Base(name) != name {
		return nil
	}
	instance := workspace.CanonicalPath(filepath.Join(root, name))
	if o, _, ok := removalpass.ResumedTie(arg, instance, root); !ok || o != original {
		return nil
	}
	return found
}
