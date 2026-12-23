package cli

import (
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A dispatched session that its agent resumes under a new id keeps the id it
// started under in the agent's own record and names the new one beside it
// (SessionRecords.ResumeIDPath). niwa's launch record and session mapping
// still name the first id, while the agent lists the session, writes its
// transcript and runs its commands under the new one. The functions here tie
// the two ids together, with the same checks wherever niwa does it: `niwa
// authority check` (resumedDispatch), and retask and resume (resumedRunningID
// and the running-id match in resolveLaunchRecord).

// resumedOriginal is the id sessionID resumes, by the agent's own record, and
// that record's working directory, normalized. It holds only when exactly one
// record in the agent's record root, under the home the user database names
// (callerRecordsRoot: never $HOME or the agent's relocation variable), names
// sessionID as its resume id, and that record's own id is a different, valid
// session id and its working directory an absolute path. A record is read only
// as readSessionRecordDoc allows: a real directory, a regular file opened
// without following a symlink, owned by the current user, no larger than
// maxCallerRecordBytes. Two records naming it identify nobody, and any read
// that fails ties to nothing.
func resumedOriginal(sessionID string) (original, cwd string, ok bool) {
	for _, ag := range agent.All() {
		spec, ok := enginebase.DispatchLaunchSpec(ag)
		if !ok {
			continue
		}
		r := spec.Records
		if len(r.ResumeIDPath) == 0 || r.FileName == "" {
			continue
		}
		root := callerRecordsRoot(r)
		if root == "" {
			continue
		}
		dirs, err := descend(root, r.Depth)
		if err != nil {
			return "", "", false
		}
		for _, dir := range dirs {
			doc, ok := readSessionRecordDoc(dir, r)
			if !ok || stringAt(doc, r.ResumeIDPath) != sessionID {
				continue
			}
			if original != "" {
				return "", "", false
			}
			id := stringAt(doc, r.IDPath)
			c := stringAt(doc, r.CwdPath)
			if id == sessionID || !workspace.ValidSessionID(id) || c == "" || !filepath.IsAbs(c) {
				return "", "", false
			}
			original, cwd = id, normalizePath(c)
		}
	}
	return original, cwd, original != ""
}

// resumedTie is the dispatched session sessionID resumes in the instance at
// instance, under the workspace at root: resumedOriginal's record, whose
// working directory is at or under the instance, and the original id's
// session mapping, which must be dispatch-written and name the instance. The
// mapping is returned as read. instance is compared symlinks resolved.
func resumedTie(sessionID, instance, root string) (string, workspace.SessionMapping, bool) {
	original, cwd, ok := resumedOriginal(sessionID)
	if !ok || !removal.PathWithin(cwd, instance) {
		return "", workspace.SessionMapping{}, false
	}
	m, err := authorityReadSessionMapping(root, original)
	if err != nil || m.Origin != workspace.MappingOriginDispatch || !mappingNamesInstance(m, instance) {
		return "", workspace.SessionMapping{}, false
	}
	return original, m, true
}

// resumedLaunchRecord is the launch record of the dispatched session arg
// runs as after its agent resumed it under a new id, for resolveLaunchRecord
// once no identifier matched: arg must be a valid session id, resumedOriginal
// must name the id it resumes, exactly one readable record in entries must
// hold that id, and resumedTie must tie arg to that id in the record's
// instance. Anything else is no match, as it was before.
func resumedLaunchRecord(root, arg string, entries []workspace.LaunchRecordEntry) []workspace.LaunchRecord {
	if !workspace.ValidSessionID(arg) {
		return nil
	}
	original, _, ok := resumedOriginal(arg)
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
	if o, _, ok := resumedTie(arg, instance, root); !ok || o != original {
		return nil
	}
	return found
}

// resumedRunningID is the id the session dispatched as original, in the
// instance at instancePath under the workspace at root, runs under now. It is
// the resume id the agent's record for original names, when exactly one
// record has original as its own id and names a different resume id, and
// resumedTie ties that id back to original in that instance. Otherwise,
// including any read that fails, it is original: what retask and resume did
// before they followed the tie, so a failed lookup never widens what either
// acts on.
func resumedRunningID(original, instancePath, root string) string {
	if !workspace.ValidSessionID(original) || instancePath == "" {
		return original
	}
	running := ""
	for _, ag := range agent.All() {
		spec, ok := enginebase.DispatchLaunchSpec(ag)
		if !ok {
			continue
		}
		r := spec.Records
		if len(r.ResumeIDPath) == 0 || r.FileName == "" {
			continue
		}
		recRoot := callerRecordsRoot(r)
		if recRoot == "" {
			continue
		}
		dirs, err := descend(recRoot, r.Depth)
		if err != nil {
			return original
		}
		for _, dir := range dirs {
			doc, ok := readSessionRecordDoc(dir, r)
			if !ok || stringAt(doc, r.IDPath) != original {
				continue
			}
			id := stringAt(doc, r.ResumeIDPath)
			if id == "" || id == original {
				continue
			}
			if running != "" {
				return original
			}
			running = id
		}
	}
	if running == "" || !workspace.ValidSessionID(running) {
		return original
	}
	if o, _, ok := resumedTie(running, workspace.CanonicalPath(instancePath), root); !ok || o != original {
		return original
	}
	return running
}
