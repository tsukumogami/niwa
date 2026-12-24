package removalpass

import (
	"fmt"
	"path/filepath"
	"time"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// EndedReading is whether the sessions of an instance someone named to remove
// have ended: every session mapped to it is stopped or gone, and no process is
// left in it. Ended is what the pre-removal command hears as
// NIWA_REMOVE_SESSIONS_ENDED. When it is false, Why says what stood in the
// way; it is empty for an instance no session is mapped to, which has no
// session to have ended, unless a record that can't be read may name one.
type EndedReading struct {
	Ended bool
	Why   string
}

// ReadSessionsEnded is the reading niwa cleanup and niwa destroy make right
// before they ask the pre-removal command. The sessions are read by
// StoppedLivenessOf, the reading niwa retire decides by, so a session rooted
// in the instance under an id no mapping holds, as one Claude Code resumed
// does, reads live here too. Claude Code's own listing isn't read: both
// callers have already refused, or withheld the value, for a session it lists
// as running.
//
// mappings and unreadRecords are one reading of the session store
// (workspace.ReadSessionStore).
//
// jobsRoot resolves Claude Code's jobs root. processes takes the process
// listing, and is nil when the instance's directory is gone and no process
// can be in it. Neither is called for an instance no session is mapped to.
func ReadSessionsEnded(workspaceRoot, instancePath string, mappings []workspace.SessionMapping, unreadRecords []error, jobsRoot func() (string, error), processes func() *removal.Listing, at time.Time, grace *sessionlist.GraceWarning) EndedReading {
	if why := unreadRecordsWhy(unreadRecords); why != "" {
		return EndedReading{Why: why}
	}
	mapped := MappingsByInstance(mappings)[filepath.Clean(instancePath)]
	if len(mapped) == 0 {
		return EndedReading{}
	}
	jobsDir, err := jobsRoot()
	if err != nil {
		return EndedReading{Why: "the jobs root can't be resolved: " + err.Error()}
	}
	first := mapped[0]
	t := ReapTarget{SessionID: first.SessionID, InstancePath: instancePath, Agent: first.Agent, Mapping: first}
	liveness, why := StoppedLivenessOf(workspaceRoot, t, mappings, jobsDir, at, grace)
	ids := make([]string, 0, len(mapped))
	for _, m := range mapped {
		ids = append(ids, m.SessionID)
	}
	if !SessionsEnded(liveness, ids, true) {
		return EndedReading{Why: NamedReason(why)}
	}
	if processes != nil {
		listing := processes()
		if listing == nil || listing.Err != nil {
			return EndedReading{Why: "the process listing couldn't be read"}
		}
		if procs := listing.Within(instancePath); len(procs) > 0 {
			return EndedReading{Why: fmt.Sprintf("process %d is still using the instance", procs[0].PID)}
		}
	}
	return EndedReading{Ended: true}
}

// unreadRecordsWhy withholds the value while any session record in the
// workspace can't be read: which instance it names can't be told, so a session
// niwa hasn't looked at may be mapped to this one. It is "" when every record
// was read. Every route that names an instance asks here: retire in actReap,
// cleanup and destroy in ReadSessionsEnded.
func unreadRecordsWhy(unread []error) string {
	if len(unread) == 0 {
		return ""
	}
	return "another session may be mapped to it; " + RepairRecordStep(unread)
}

// WithheldReason is what a refusal adds when the pre-removal command refused
// without hearing that the sessions ended: an unfinished run may be all that
// keeps the instance, and why is what to settle first.
func WithheldReason(why string) string {
	return "the command wasn't told its sessions have ended: " + removal.ScrubEvidence(why, UnitEvidenceMax)
}
