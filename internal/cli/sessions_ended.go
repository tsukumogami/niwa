package cli

import (
	"fmt"
	"path/filepath"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// endedReading is whether the sessions of an instance someone named to remove
// have ended: every session mapped to it is stopped or gone, and no process is
// left in it. Ended is what the pre-removal command hears as
// NIWA_REMOVE_SESSIONS_ENDED. When it is false, Why says what stood in the
// way and Answer whether that was found or couldn't be read; both are empty
// for an instance no session is mapped to, which has no session to have ended.
type endedReading struct {
	Ended  bool
	Why    string
	Answer string
}

// readSessionsEnded is the reading niwa cleanup and niwa destroy make right
// before they ask the pre-removal command. The sessions are read by
// stoppedLivenessOf, the reading niwa retire decides by, so a session rooted
// in the instance under an id no mapping holds, as one Claude Code resumed
// does, reads live here too. Claude Code's own listing isn't read: both
// callers have already refused, or withheld the value, for a session it lists
// as running.
//
// jobsRoot resolves Claude Code's jobs root. processes takes the process
// listing, and is nil when the instance's directory is gone and no process
// can be in it. Neither is called for an instance no session is mapped to.
func readSessionsEnded(workspaceRoot, instancePath string, mappings []workspace.SessionMapping, jobsRoot func() (string, error), processes func() *removal.Listing, at time.Time) endedReading {
	mapped := mappingsByInstance(mappings)[filepath.Clean(instancePath)]
	if len(mapped) == 0 {
		return endedReading{}
	}
	unread := func(why string) endedReading {
		return endedReading{Why: why, Answer: clidoc.AnswerCouldNotCheck}
	}
	jobsDir, err := jobsRoot()
	if err != nil {
		return unread("the jobs root can't be resolved: " + err.Error())
	}
	first := mapped[0]
	t := reapTarget{SessionID: first.SessionID, InstancePath: instancePath, Agent: first.Agent, Mapping: first}
	liveness, why := stoppedLivenessOf(workspaceRoot, t, mappings, jobsDir, at)
	ids := make([]string, 0, len(mapped))
	for _, m := range mapped {
		ids = append(ids, m.SessionID)
	}
	if !sessionsEnded(liveness, ids, true) {
		if liveness == removal.LivenessLive {
			return endedReading{Why: namedReason(why), Answer: clidoc.AnswerHeld}
		}
		return unread(why)
	}
	if processes != nil {
		listing := processes()
		if listing == nil || listing.Err != nil {
			return unread("the process listing couldn't be read")
		}
		if procs := listing.Within(instancePath); len(procs) > 0 {
			return endedReading{Why: fmt.Sprintf("process %d is still using the instance", procs[0].PID), Answer: clidoc.AnswerHeld}
		}
	}
	return endedReading{Ended: true}
}

// withheldReason is what a refusal adds when the pre-removal command refused
// without hearing that the sessions ended: an unfinished run may be all that
// keeps the instance, and this is what to settle first.
func withheldReason(r endedReading) string {
	return "the command wasn't told its sessions have ended: " + removal.ScrubEvidence(r.Why, unitEvidenceMax)
}
