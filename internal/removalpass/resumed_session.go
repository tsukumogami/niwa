package removalpass

import (
	"errors"
	"io/fs"
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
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
// authority check` (resumedDispatch in internal/authcheck), retask and resume
// (ResumedRunningID and the running-id match in resolveLaunchRecord), and stop
// and cleanup (stopRunningID, which asks ResumedRunningID). Cleanup removes the
// session on that answer. Dispatch asks CallerRunningID for the mode a
// dispatcher's session was last seen in.
// The observer asks ObservedRunningID, which ResumedRunningID is built on: it
// says whether the tie is certain, and the observer alone gives it a
// directory of its own to read.

// RecordsRoot gives the directory an agent keeps its session records in, or ""
// when there is none to read.
type RecordsRoot func(agentplan.SessionRecords) string

// ResumedOriginal is the id sessionID resumes, by the agent's own record, and
// that record's working directory, normalized. It holds only when exactly one
// record in the agent's record root, under the home the user database names
// (CallerRecordsRoot: never $HOME or the agent's relocation variable), names
// sessionID as its resume id, and that record's own id is a different, valid
// session id and its working directory an absolute path. A record is read only
// as ReadSessionRecordDoc allows: a real directory, a regular file opened
// without following a symlink, owned by the current user, no larger than
// MaxCallerRecordBytes. Two records naming it identify nobody, and any read
// that fails ties to nothing.
func ResumedOriginal(sessionID string) (original, cwd string, ok bool) {
	return resumedOriginal(sessionID, CallerRecordsRoot)
}

// resumedOriginal is ResumedOriginal over the records under recordsRoot.
func resumedOriginal(sessionID string, recordsRoot RecordsRoot) (original, cwd string, ok bool) {
	for _, ag := range agent.All() {
		spec, ok := enginebase.DispatchLaunchSpec(ag)
		if !ok {
			continue
		}
		r := spec.Records
		if len(r.ResumeIDPath) == 0 || r.FileName == "" {
			continue
		}
		root := recordsRoot(r)
		if root == "" {
			continue
		}
		dirs, err := descend(root, r.Depth)
		if err != nil {
			return "", "", false
		}
		for _, dir := range dirs {
			doc, ok := ReadSessionRecordDoc(dir, r)
			if !ok || StringAt(doc, r.ResumeIDPath) != sessionID {
				continue
			}
			if original != "" {
				return "", "", false
			}
			id := StringAt(doc, r.IDPath)
			c := StringAt(doc, r.CwdPath)
			if id == sessionID || !workspace.ValidSessionID(id) || c == "" || !filepath.IsAbs(c) {
				return "", "", false
			}
			original, cwd = id, NormalizePath(c)
		}
	}
	return original, cwd, original != ""
}

// ResumedTie is the dispatched session sessionID resumes in the instance at
// instance, under the workspace at root: ResumedOriginal's record, whose
// working directory is at or under the instance, and the original id's
// session mapping, which must be dispatch-written and name the instance. The
// mapping is returned as read. instance is compared symlinks resolved.
func ResumedTie(sessionID, instance, root string) (string, workspace.SessionMapping, bool) {
	return resumedTie(sessionID, instance, root, CallerRecordsRoot, AuthorityReadSessionMapping)
}

// mappingReader reads one session mapping of the workspace at root.
type mappingReader func(root, sessionID string) (workspace.SessionMapping, error)

// resumedTie is ResumedTie over the records under recordsRoot, with the mapping
// read by read.
func resumedTie(sessionID, instance, root string, recordsRoot RecordsRoot, read mappingReader) (string, workspace.SessionMapping, bool) {
	original, cwd, ok := resumedOriginal(sessionID, recordsRoot)
	if !ok || !removal.PathWithin(cwd, instance) {
		return "", workspace.SessionMapping{}, false
	}
	m, err := read(root, original)
	if err != nil || m.Origin != workspace.MappingOriginDispatch || !MappingNamesInstance(m, instance) {
		return "", workspace.SessionMapping{}, false
	}
	return original, m, true
}

// ResumedRunningID is the id the session dispatched as original, in the
// instance at instancePath under the workspace at root, runs under now. It is
// the resume id the agent's record for original names, when exactly one
// record has original as its own id and names a different resume id, and
// ResumedTie ties that id back to original in that instance. Otherwise,
// including any read that fails, it is original: what retask and resume did
// before they followed the tie, so a failed lookup never widens what either
// acts on.
func ResumedRunningID(original, instancePath, root string) string {
	if running, ok := ObservedRunningID(original, instancePath, root, CallerRecordsRoot); ok {
		return running
	}
	return original
}

// resumedRunningIDOrErr is ResumedRunningID for a removal, which acts on what
// it finds under the id: a session mapping the tie needs and that can't be read
// is an error instead of original. A mapping that isn't there ties nothing, as
// before.
func resumedRunningIDOrErr(original, instancePath, root string) (string, error) {
	var unread error
	running, ok := observedRunningID(original, instancePath, root, CallerRecordsRoot, func(root, id string) (workspace.SessionMapping, error) {
		m, err := workspace.ReadSessionMapping(root, id)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			unread = err
		}
		return m, err
	})
	switch {
	case unread != nil:
		return "", unread
	case ok:
		return running, nil
	}
	return original, nil
}

// ObservedRunningID is ResumedRunningID with the same checks over the records
// under recordsRoot, and it says whether the answer is certain. It is only
// when the agent has a record of original that can be read, and at most one
// such record names a different resume id, which ResumedTie's checks tie back
// to original in that instance. With none that does, the session runs under
// original. Otherwise ok is false, and running is the id the record names when
// there is one, which niwa couldn't tie to the session, and empty when there
// isn't or two records disagree.
//
// Only the observer may call it with a root of its own: it reads the records
// in the directory it reads the listing's job states from. Every other caller
// passes CallerRecordsRoot, as ResumedRunningID does for retask and resume.
// Authority, stop, retask, resume and removal act on what a session says it
// is, and a session can set its own $HOME, so they read under the home the
// user database names and no other.
func ObservedRunningID(original, instancePath, root string, recordsRoot RecordsRoot) (running string, ok bool) {
	return observedRunningID(original, instancePath, root, recordsRoot, AuthorityReadSessionMapping)
}

// CallerRunningID is ObservedRunningID for a dispatch, which reads its
// workspace's session mappings once: lookup gives the one it read.
func CallerRunningID(original, instancePath string, lookup func(sessionID string) (workspace.SessionMapping, error)) (running string, ok bool) {
	return observedRunningID(original, instancePath, "", CallerRecordsRoot, func(_, id string) (workspace.SessionMapping, error) {
		return lookup(id)
	})
}

// observedRunningID is ObservedRunningID with the mapping read by read.
func observedRunningID(original, instancePath, root string, recordsRoot RecordsRoot, read mappingReader) (running string, ok bool) {
	if !workspace.ValidSessionID(original) || instancePath == "" {
		return "", false
	}
	found := false
	for _, ag := range agent.All() {
		spec, ok := enginebase.DispatchLaunchSpec(ag)
		if !ok {
			continue
		}
		r := spec.Records
		if len(r.ResumeIDPath) == 0 || r.FileName == "" {
			continue
		}
		recRoot := recordsRoot(r)
		if recRoot == "" {
			continue
		}
		dirs, err := descend(recRoot, r.Depth)
		if err != nil {
			return "", false
		}
		for _, dir := range dirs {
			doc, ok := ReadSessionRecordDoc(dir, r)
			if !ok || StringAt(doc, r.IDPath) != original {
				continue
			}
			found = true
			id := StringAt(doc, r.ResumeIDPath)
			if id == "" || id == original {
				continue
			}
			if running != "" {
				return "", false
			}
			running = id
		}
	}
	switch {
	case !found:
		return "", false
	case running == "":
		return original, true
	case !workspace.ValidSessionID(running):
		return "", false
	}
	o, _, tied := resumedTie(running, workspace.CanonicalPath(instancePath), root, recordsRoot, read)
	return running, tied && o == original
}
