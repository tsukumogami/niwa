package cli

import (
	"os"
	"time"

	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removal"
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
// enginebase.HomeDir and os.Getenv, read on every call.
//
// Nothing in this file names an agent, and it must stay that way; the scan in
// dispatch_layout_test.go is what enforces it.

// sessionRecord is one decoded record from an agent's store.
type sessionRecord = removal.SessionRecord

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

// withHandle fills in a record's user-facing handle; see removal.WithHandle.
func withHandle(rec sessionRecord, dir string, r agentplan.SessionRecords) sessionRecord {
	return removal.WithHandle(rec, dir, r)
}

// recordForInstance finds the record belonging to sessionID, confirming it was
// started in the instance directory; see removal.RecordForInstance.
func recordForInstance(r agentplan.SessionRecords, instancePath, sessionID string) (sessionRecord, bool) {
	return removal.RecordForInstance(r, enginebase.HomeDir(), os.Getenv, instancePath, sessionID)
}
