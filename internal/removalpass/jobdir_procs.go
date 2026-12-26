package removalpass

import (
	"context"
	"fmt"
	"os"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A process that outlives its session can still work in the session's job
// directory, which goes with the session. The instance's own process check
// doesn't see it, so every removal of a job directory asks here: the pass's
// judgment and its last read before the first removal step, the vet before the
// other removals' first step, the vet right before claude rm, and the finisher
// of a directory claude rm left.
//
// Every caller has refused a running session before it asks, so the session's
// own process needs no exception.

// jobDirInUse is why a process keeps the job directory at dir: one that works
// in it or holds a file in it open, or a listing that can't say. helpers are
// the registered helpers of the session's instance, which keep nothing once
// its session is over. The zero value is a directory no process uses.
func jobDirInUse(l *removal.Listing, helpers []removal.PidRecord, dir string) jobDirUse {
	if l == nil || l.Err != nil {
		reason := "the running processes could not be listed, so whether one uses it is unknown"
		if l != nil {
			reason += ": " + l.Err.Error()
		}
		return jobDirUse{KeepWhy: FailedWhy(reason)}
	}
	if in := l.WithoutHelpers(helpers).Within(dir); len(in) > 0 {
		pid := in[0].PID
		return jobDirUse{
			KeepWhy: HeldWhy(fmt.Sprintf("process %d works in it or holds a file in it open", pid)),
			remedy:  fmt.Sprintf("Wait for process %d to end, or end it", pid),
		}
	}
	return jobDirUse{}
}

// jobDirUse is what jobDirInUse found, and what a person can do about it:
// nothing to name when the processes couldn't be listed.
type jobDirUse struct {
	KeepWhy
	remedy string
}

// text is the reason with its way out, for a keep that has no other place to
// name one.
func (u jobDirUse) text() string {
	if u.remedy == "" {
		return u.Reason
	}
	return u.Reason + ". " + u.remedy
}

// jobDirUseChecks is jobDirInUse as the rule's checks on j. The name is the
// one the instance's live process gets.
func jobDirUseChecks(l *removal.Listing, helpers []removal.PidRecord, j DoomedJobDir) []removal.Check {
	why := jobDirInUse(l, helpers, j.Dir)
	if why.Reason == "" {
		return nil
	}
	class := removal.KeepHeld
	if why.Answer == clidoc.AnswerCouldNotCheck {
		class = removal.KeepCouldNotCheck
	}
	return []removal.Check{{
		Name: removal.CheckLiveness, Class: class, Paths: []string{JobPathPrefix},
		Evidence: j.Label() + removal.ScrubEvidence(why.text(), VerdictEvidenceMax),
	}}
}

// vetProcesses is the part of the vet that looks for a process in session
// sessionID's job directory, with a listing taken now. A session with no
// directory has none; a directory that can't be told refuses, since a process
// may use it.
func (cc *ClaudeCalls) vetProcesses(ctx context.Context, sessionID string) error {
	dir, gone := removal.FindJobDir(cc.JobsRoot, sessionID)
	if gone {
		return nil
	}
	if dir == "" {
		return removal.VetInUseError(cc.JobsRoot, "the session's job directory could not be found there, so whether a process uses it is unknown", "", true)
	}
	// A listing alone needs no scratch directory, and the environment the
	// claude calls run with doesn't always resolve what a listing needs.
	env := removal.NewProcessEnv(os.Getenv("PATH"), cc.Root)
	why := jobDirInUse(ListProcessesFunc(ctx, env), cc.helpers(sessionID), dir)
	if why.Reason == "" {
		return nil
	}
	return removal.VetInUseError(dir, why.Reason, why.remedy, why.Answer == clidoc.AnswerCouldNotCheck)
}

// helpers is the registered helpers of the instance sessionID is mapped to. A
// session with no record it can read has none, so a helper's process keeps. So
// does one whose instance is gone: the helper records are in the instance.
func (cc *ClaudeCalls) helpers(sessionID string) []removal.PidRecord {
	if cc.Root == "" {
		return nil
	}
	m, err := workspace.ReadSessionMapping(cc.Root, sessionID)
	if err != nil || m.InstancePath == "" {
		return nil
	}
	return readHelpers(cc.Root, m.InstancePath)
}

// readHelpers is the registered helpers of the instance at instancePath, in
// the workspace at root.
func readHelpers(root, instancePath string) []removal.PidRecord {
	return removal.ReadPidRecords(removal.NewLedgerStore(enginebase.HomeDir(), root), instancePath)
}
