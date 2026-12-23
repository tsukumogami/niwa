package cli

import (
	"os"
	"time"

	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// This file is package cli's door to the session-record reader, the record an
// agent writes when a session starts: the one that says which session it is
// and which directory it was started in. Two things in niwa need it. The
// dispatch capture path correlates a just-launched worker to the unique
// instance directory it was given, and the reaper asks whether a mapped
// session still exists before reclaiming the instance it lives in.
//
// The reader itself lives in internal/removal (sessionrecords.go), beside the
// liveness reading that reap and the session watcher share. The names here
// keep their old shape for this package's callers and tests, and resolve the
// home directory and environment the way they always have: through
// userHomeDir and os.Getenv, read on every call.
//
// Nothing in this file names an agent, and it must stay that way; the scan in
// dispatch_layout_test.go is what enforces it.

// sessionRecord is one decoded record from an agent's store.
type sessionRecord = removal.SessionRecord

// recordStoreRoot resolves the directory an agent keeps its session records
// under; see removal.RecordStoreRoot.
func recordStoreRoot(r agentplan.SessionRecords, home string, lookupEnv func(string) string) string {
	return removal.RecordStoreRoot(r, home, lookupEnv)
}

// writerLockDir resolves the directory an agent keeps its per-session advisory
// locks in; see removal.WriterLockDir.
func writerLockDir(r agentplan.SessionRecords, home string, lookupEnv func(string) string) string {
	return removal.WriterLockDir(r, home, lookupEnv)
}

// writerLockHeld probes one advisory lock; see removal.WriterLockHeld.
func writerLockHeld(lockPath string) (held bool, known bool) {
	return removal.WriterLockHeld(lockPath)
}

// recordActivityLive answers, for an agent whose records are never removed,
// whether one of them still belongs to a session somebody is using; see
// removal.RecordActivityLive.
func recordActivityLive(r agentplan.SessionRecords, rec sessionRecord, home string, lookupEnv func(string) string, now time.Time, grace time.Duration) (live bool, known bool) {
	return removal.RecordActivityLive(r, rec, home, lookupEnv, now, grace)
}

// scanSessionRecords decodes every record of a store; see
// removal.ScanSessionRecords.
func scanSessionRecords(root string, r agentplan.SessionRecords) ([]sessionRecord, error) {
	return removal.ScanSessionRecords(root, r)
}

// withHandle fills in a record's user-facing handle; see removal.WithHandle.
func withHandle(rec sessionRecord, dir string, r agentplan.SessionRecords) sessionRecord {
	return removal.WithHandle(rec, dir, r)
}

// descend returns every directory exactly depth levels below root; see
// removal.Descend.
func descend(root string, depth int) ([]string, error) {
	return removal.Descend(root, depth)
}

// stringAt walks a decoded document down a field path; see removal.StringAt.
func stringAt(doc map[string]any, path []string) string {
	return removal.StringAt(doc, path)
}

// matchRecordByCwd does a single pass over a store and returns the record whose
// recorded working directory is targetDir, already normalized by the caller.
//
// It reports ambiguous when more than one record claims targetDir. That is not
// a case to resolve: the caller hands over a freshly created, unique directory,
// so two sessions claiming it means something happened that niwa's model does
// not cover, and picking one would be a guess presented as a fact.
//
// A record that matches the directory but whose id has not been written yet is
// counted toward ambiguity and not returned as a match, so a caller polling for
// a launch keeps polling rather than concluding the session does not exist.
func matchRecordByCwd(root string, r agentplan.SessionRecords, targetDir string) (rec sessionRecord, ambiguous bool, err error) {
	records, err := scanSessionRecords(root, r)
	if err != nil {
		return sessionRecord{}, false, err
	}

	var found sessionRecord
	matches := 0
	for _, candidate := range records {
		if normalizePath(candidate.Cwd) != targetDir {
			continue
		}
		matches++
		if matches > 1 {
			return sessionRecord{}, true, nil
		}
		if workspace.ValidSessionID(candidate.ID) {
			found = candidate
		}
	}
	return found, false, nil
}

// recordForInstance finds the record belonging to sessionID, confirming it was
// started in the instance directory; see removal.RecordForInstance.
func recordForInstance(r agentplan.SessionRecords, instancePath, sessionID string) (sessionRecord, bool) {
	return removal.RecordForInstance(r, userHomeDir(), os.Getenv, instancePath, sessionID)
}

// instanceHasRecordedSession reports whether any agent niwa can launch has a
// session record whose working directory is at or under instancePath; see
// removal.InstanceHasRecordedSession.
func instanceHasRecordedSession(instancePath string, now time.Time) (reason string, found bool) {
	return removal.InstanceHasRecordedSession(userHomeDir(), os.Getenv, reapIdleGrace(), instancePath, now)
}

// normalizePath resolves symlinks then cleans path so two spellings of the same
// directory compare equal; see removal.NormalizePath.
func normalizePath(path string) string {
	return removal.NormalizePath(path)
}

// livenessEnv is the liveness reading's environment as this package resolves
// it: the given jobs directory, userHomeDir and os.Getenv read now, and the
// reap's grace period.
func livenessEnv(jobsDir string, now time.Time) removal.LivenessEnv {
	return removal.LivenessEnv{
		JobsDir:   jobsDir,
		Home:      userHomeDir(),
		LookupEnv: os.Getenv,
		IdleGrace: reapIdleGrace(),
		Now:       now,
	}
}
