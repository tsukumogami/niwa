package removal

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/jobstate"
)

// This file is the liveness reading reap's sweep uses, moved here from
// package cli so the session watcher reads the same verdict through the same
// entry point, ReadLiveness. Its meaning is the reap's, unchanged: a session
// is gone only when the launching agent's own records prove it, and no worker
// is rooted in the instance by any reading niwa has.

// LivenessEnv is what a liveness reading needs from its caller: where Claude
// Code's job entries sit, the home directory and environment an agent's
// record store resolves against, and the activity rule's grace period and
// clock.
type LivenessEnv struct {
	// JobsDir is Claude Code's jobs directory (~/.claude/jobs); empty when
	// HOME couldn't be resolved, which reads as no job entry at all.
	JobsDir string
	// Home is the person's home directory, for an agent's record store.
	Home string
	// LookupEnv reads one environment variable, for an agent that lets the
	// person relocate its state directory.
	LookupEnv func(string) string
	// IdleGrace is how long a record nobody appended to still counts as a
	// session somebody is using.
	IdleGrace time.Duration
	// Now is the time the reading is as of.
	Now time.Time
	// GroupIsPrivate reports whether a group-writable jobs root's group is
	// one no account but the person's own can use; nil reads this host's
	// account files (GroupIsPrivate), the rule the vet before claude rm uses.
	GroupIsPrivate func(gid uint32) (bool, error)
}

// LivenessUnit is the session a reading is about and the instance it ran in.
type LivenessUnit struct {
	// Agent is the agent recorded on the session's mapping.
	Agent string
	// SessionID is the mapped session's id.
	SessionID string
	// InstancePath is the instance directory.
	InstancePath string
}

// Tree is what one process listing says about an instance's process tree:
// whether any live process has its working directory in the instance.
type Tree uint8

const (
	// TreeUnread is the zero value: no listing was given to the reading.
	TreeUnread Tree = iota
	// TreeQuiet means the listing was read and no process has its working
	// directory in the instance.
	TreeQuiet
	// TreeBusy means at least one does.
	TreeBusy
	// TreeUnreadable means the listing failed, so no process can be said to
	// be absent.
	TreeUnreadable
)

func (t Tree) String() string {
	switch t {
	case TreeQuiet:
		return "quiet"
	case TreeBusy:
		return "busy"
	case TreeUnreadable:
		return "unreadable"
	default:
		return "unread"
	}
}

// LivenessReading is one unit's liveness: the session verdict the reap acts
// on, with its reason when it isn't gone, and, when the caller gave a process
// listing, the instance's tree and the evidence for it.
type LivenessReading struct {
	Liveness Liveness
	Reason   string
	// Tree is TreeUnread when no listing was given.
	Tree Tree
	// TreeEvidence is one Check per process keeping the tree busy, worded as
	// the rule's liveness check words it, or the one reason the tree is
	// unreadable.
	TreeEvidence []Check
}

// ReadLiveness reads one unit's liveness: the session verdict from the
// agent's own records, then, for a session that is gone, whether a worker is
// still rooted in the instance by either reading niwa has (an agent's
// session record or a Claude Code job entry under it). A gone session with a
// rooted worker reads live.
//
// procs is a process listing taken once per pass and shared by every unit,
// or nil. With one, the reading also says whether the instance's tree is
// quiet. The tree is read on its own, apart from the verdict: a session that
// stopped and is still listed by its runner reads live here and can still
// have a quiet tree. No lock is taken and no file inside the instance is
// opened.
func ReadLiveness(_ context.Context, env LivenessEnv, u LivenessUnit, procs *Listing) LivenessReading {
	var r LivenessReading
	verdict, reason := SessionState(env, u.Agent, u.SessionID, u.InstancePath)
	switch verdict {
	case SessionGone:
		r.Liveness = LivenessGone
		if InstanceHasLiveJob(env.JobsDir, u.InstancePath) {
			r.Liveness, r.Reason = LivenessLive, RootedReason("")
		} else if why, recorded := InstanceHasRecordedSession(env.Home, env.LookupEnv, env.IdleGrace, u.InstancePath, env.Now); recorded {
			r.Liveness, r.Reason = LivenessLive, RootedReason(why)
		}
	case SessionLive:
		r.Liveness = LivenessLive
	default:
		r.Liveness, r.Reason = LivenessUnreadable, reason
	}
	if procs != nil {
		r.Tree, r.TreeEvidence = readTree(procs, u.InstancePath)
	}
	return r
}

// RootedReason is the reason a unit is kept live because a worker may be
// rooted in its instance: the records guard's own reason when it gave one --
// an agent's store niwa can't find, or an agent whose records can't say a
// session is over -- and the plain rooted worker otherwise. Without it, a
// unit kept on a store niwa can't read would claim a worker it never saw.
func RootedReason(guardReason string) string {
	if guardReason != "" {
		return guardReason
	}
	return "a worker is still rooted in the instance"
}

// readTree reads an instance's tree from one listing. The removal rule's
// liveness check words its keeping checks through this too, so a tree the
// watcher calls busy and a unit the reap keeps for a live process carry the
// same evidence.
func readTree(procs *Listing, instancePath string) (Tree, []Check) {
	if procs == nil {
		return TreeUnreadable, []Check{{Class: KeepCouldNotCheck, Evidence: "no process listing was taken"}}
	}
	if procs.Err != nil {
		return TreeUnreadable, []Check{{Class: KeepCouldNotCheck, Evidence: "the process listing failed: " + procs.Err.Error()}}
	}
	var busy []Check
	for _, pr := range procs.CwdWithin(instancePath) {
		busy = append(busy, Check{
			Class:    KeepHeld,
			Paths:    []string{relOrSelf(instancePath, pr.Cwd)},
			Evidence: fmt.Sprintf("a live process has its working directory in the instance: pid %d in %s", pr.PID, relOrSelf(instancePath, pr.Cwd)),
		})
	}
	if len(busy) > 0 {
		return TreeBusy, busy
	}
	return TreeQuiet, nil
}

// SessionVerdict is what a reading concluded about the session behind a
// mapping. Three answers, and the third is not a shade of the second: an
// instance whose session is gone is reclaimed, and one whose session cannot be
// read is left alone.
type SessionVerdict uint8

const (
	// SessionLive means the session is still there -- running, between
	// turns, or waiting to be come back to.
	SessionLive SessionVerdict = iota + 1

	// SessionGone means the session has been proven finished with.
	SessionGone

	// SessionUnreadable means no conclusion was reached.
	SessionUnreadable
)

// SessionState decides which of the three a mapping is in, by asking the
// launching agent's own declaration what proves a session is still there.
//
// The rule is the declaration's, not this function's, and that is the whole
// shape: a second agent arrives answered by whichever kind it declares, and an
// agent declaring a kind this build does not know is unreadable rather than
// silently reclaimed. Three shapes never get as far as a kind at all -- a
// mapping written by something this build does not recognize, an agent niwa
// launches no worker for and so keeps no records of, and an agent that declares
// no readable signal -- and all three mean the same thing here.
func SessionState(env LivenessEnv, recorded, sessionID, instancePath string) (SessionVerdict, string) {
	ag, err := agent.ParseAgent(recorded)
	if err != nil {
		return SessionUnreadable, fmt.Sprintf("its mapping records agent %q, which this build does not recognize", recorded)
	}
	spec, ok := agentplan.For(ag).LaunchSpec()
	if !ok {
		return SessionUnreadable, fmt.Sprintf("niwa launches no background worker for %s, so there are no session records to read", ag)
	}

	switch spec.Records.Liveness {
	case agentplan.LivenessRecordPresence:
		// The record is removed when the session is deleted, so its presence
		// is the answer and nothing else has to be read. Only a missing entry
		// under a root niwa trusts is gone: an entry that can't be read, or a
		// root that is missing or can't be trusted, says nothing about this
		// session (#1409).
		return presenceVerdict(env, spec.Records, ag, sessionID)

	case agentplan.LivenessRecordActivity:
		// The record outlives the session, so presence says nothing. What
		// answers instead is whether anybody has worked in it lately and
		// whether a writer is attached right now.
		rec, ok := RecordForInstance(spec.Records, env.Home, env.LookupEnv, instancePath, sessionID)
		if !ok {
			// The mapping names a session of this agent's and the store has no
			// record of it rooted here. That is a store this sweep cannot
			// reason about rather than a session it may declare gone.
			return SessionUnreadable, fmt.Sprintf("its mapping names a %s session that agent's own records do not describe as having run there", ag)
		}
		live, known := RecordActivityLive(spec.Records, rec, env.Home, env.LookupEnv, env.Now, env.IdleGrace)
		switch {
		case !known:
			return SessionUnreadable, fmt.Sprintf("niwa could not read whether its %s session is still being worked in", ag)
		case live:
			return SessionLive, ""
		default:
			// The one reclamation nobody asked for, so it is the one that has
			// to explain itself. The reason travels with the verdict and is
			// printed when the instance actually goes.
			return SessionGone, fmt.Sprintf("its %s session had gone %s without being worked in, and nothing was writing to it", ag, env.IdleGrace)
		}

	default:
		return SessionUnreadable, fmt.Sprintf("%s never removes a session's record, so its presence cannot tell a live session from a deleted one", ag)
	}
}

// presenceVerdict reads a session of an agent whose records go with the
// session, under jobstate.CheckPresence's rules. The reason for an unreadable
// answer names what failed: the entry and why, or the root, what is wrong with
// it and the way out, which is to fix the root or the variable that moves it,
// or to destroy an instance the person knows is finished. Every root fault
// gives what is wrong and the path first (a mode fault's path inside its
// chmod), then the way out, and what explains it last, so the kept line,
// which cuts a reason at 200 characters, keeps the fault, the path and the
// way out (rootFaultReason). An entry's reason ends with the jobs root.
func presenceVerdict(env LivenessEnv, records agentplan.SessionRecords, ag agent.Agent, sessionID string) (SessionVerdict, string) {
	destroy := "run niwa destroy <name> if the instance is finished"
	setVar := ""
	if records.HomeEnv != "" {
		setVar = "set " + records.HomeEnv + " to the directory Claude Code uses"
	}
	wayOut := destroy
	if setVar != "" {
		wayOut = "fix it or " + setVar + ", or " + destroy
	}
	if env.JobsDir == "" {
		why := "the home directory can't be resolved"
		if env.LookupEnv != nil && HomeOverrideRefused(records, env.LookupEnv) {
			why = records.HomeEnv + " is set to a path that isn't absolute"
		}
		return SessionUnreadable, fmt.Sprintf("niwa can't find Claude Code's jobs directory (%s), so it can't tell whether the %s session was deleted; %s", why, ag, wayOut)
	}
	groupPrivate := env.GroupIsPrivate
	if groupPrivate == nil {
		groupPrivate = GroupIsPrivate
	}
	p, err := jobstate.CheckPresence(env.JobsDir, sessionID, currentUID(), groupPrivate, ClosedOnTheWay(env.Home, groupPrivate))
	switch p {
	case jobstate.PresencePresent:
		return SessionLive, ""
	case jobstate.PresenceAbsent:
		return SessionGone, ""
	}
	var root *jobstate.RootError
	if errors.As(err, &root) {
		return SessionUnreadable, rootFaultReason(root, destroy, records.HomeEnv, ag)
	}
	why := "it can't be read"
	if err != nil {
		// Named from the jobs root, which goes last, so a reason cut short
		// still says what is wrong with the entry.
		why = strings.ReplaceAll(err.Error(), env.JobsDir+string(filepath.Separator), "")
		if strings.HasPrefix(why, "job directory ") {
			why = "the " + why
		}
	}
	return SessionUnreadable, fmt.Sprintf("the %s session's job record exists and can't be read (%s), so niwa can't tell whether the session was deleted; it is under %s", ag, why, env.JobsDir)
}

// rootFaultReason is the reason for a jobs root niwa won't trust. The way out
// comes straight after the fault, with the path; the explanation goes last,
// where a cut costs least. The kept line cuts a reason at 200 characters, and
// the way out is kept short (the variable is named, not explained) so that
// under a jobs directory of normal length it survives the cut whole.
func rootFaultReason(root *jobstate.RootError, destroy, homeEnv string, ag agent.Agent) string {
	alt := destroy
	if homeEnv != "" {
		alt = "set " + homeEnv + ", or " + destroy
	}
	if root.Fix != "" {
		// A mode fault names its fix ready to copy, path included.
		reason := fmt.Sprintf("Claude Code's jobs directory %s; fix it with %s %s, %s; niwa can't tell whether the %s session was deleted", root.Why, root.Fix, root.Dir, alt, ag)
		if root.Detail != "" {
			reason += " (" + root.Detail + ")"
		}
		return reason
	}
	// Any other fault has no one command that clears it, so the path goes
	// first, with the fault.
	return fmt.Sprintf("Claude Code's jobs directory %s %s; fix it, %s; niwa can't tell whether the %s session was deleted", root.Dir, root.Why, alt, ag)
}

// SessionListed reports whether the session identified by sessionID still
// exists as a Claude Code background session: a session is live exactly while
// its job ENTRY at <jobsDir>/<session-id>/state.json is present and decodes.
// It is the lenient read for callers that only want a yes; a caller deciding a
// removal uses SessionState, whose presence read tells a deleted session from
// an entry or a jobs root it can't trust (#1409).
//
// Entry-present is a faithful proxy for "the session still exists in the Agent
// View" -- it covers both a running session and an idle-but-resumable one (it
// finished a task or was suspended but is still listed and re-openable). Entry-
// gone is a faithful proxy for "the developer deleted the session." Liveness
// deliberately does NOT look at the job `state`, at `firstTerminalAt`, or at an
// idle TTL: each of those is true of a live idle-but-resumable session, so
// keying on any of them would reap an instance whose session is still
// resumable.
//
// A session is live when a job-state file for it exists and decodes, and its
// sessionId (when recorded) matches sessionID. It is dead when the job entry
// is gone or the recorded sessionId is for a different session. An empty
// jobsDir (HOME unresolved) yields false: without a jobs dir there is no
// liveness evidence, so the caller falls back to the ephemeral-marker-only
// safety (it still never reaps a non-ephemeral instance).
func SessionListed(jobsDir, sessionID string) bool {
	if jobsDir == "" {
		return false
	}
	js, ok := jobstate.Find(jobsDir, sessionID)
	if !ok {
		// Job entry gone: the session was deleted, so it is dead.
		return false
	}
	// The dir is keyed by the session-id prefix, so confirm the full id inside
	// matches before trusting it -- a colliding prefix must not be mistaken for
	// this session.
	return js.SessionID == "" || js.SessionID == sessionID
}

// InstanceHasLiveJob reports whether any present Claude Code job is rooted
// inside instancePath -- i.e. a live session is currently working there. It is
// the reaper's mapping-INDEPENDENT liveness guard, distinct from SessionListed
// (which keys on a mapping's session id): the backstop acts on UNMAPPED
// instances, so it has no session id to look up, yet an unmapped instance can
// still be alive (a long-lived worker, or one whose mapping is absent). A
// dispatched worker launches with its instance as its working directory, so
// its job-state cwd records exactly that path; this scans every job entry and
// returns true when any job's cwd equals instancePath or is nested under it,
// both canonical, so a cwd recorded under another spelling still counts.
//
// An empty jobsDir (HOME unresolved) or an unreadable jobs tree yields false:
// with no evidence of a live job the guard does not spare, so the caller falls
// back to its other eligibility gates (name, TTL, mapping) -- it never widens
// what is reaped, only narrows it.
func InstanceHasLiveJob(jobsDir, instancePath string) bool {
	if jobsDir == "" || instancePath == "" {
		return false
	}
	instance := NormalizePath(instancePath)

	entries, err := os.ReadDir(jobsDir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		js, ok := jobstate.Decode(filepath.Join(jobsDir, e.Name(), "state.json"))
		if !ok || js.Cwd == "" {
			continue
		}
		if PathWithin(NormalizePath(js.Cwd), instance) {
			return true
		}
	}
	return false
}

// InstanceHasJobBesides reports whether a Claude Code job rooted inside
// instancePath belongs to a session other than the stopped ones named, and
// gives the reason when one does. It is InstanceHasLiveJob for a unit whose
// own stopped sessions keep their job entries: their jobs are expected, and
// any other job there is a worker still rooted in the instance. A job entry
// that records no session id is matched to a named session by its
// directory's name, the leading slice of the id Claude Code names it by.
//
// An empty jobsDir or instancePath, or a jobs tree that can't be read, finds
// none, as InstanceHasLiveJob does; the caller has read each named session's
// own entry already.
func InstanceHasJobBesides(jobsDir, instancePath string, stopped []string) bool {
	_, _, found := InstanceJobBesides(jobsDir, instancePath, stopped)
	return found
}

// InstanceJobBesides is InstanceHasJobBesides that also returns the first such
// job's entry, the name of its directory in jobsDir, and the session it records,
// "" when it records none.
func InstanceJobBesides(jobsDir, instancePath string, stopped []string) (entry, session string, found bool) {
	if jobsDir == "" || instancePath == "" {
		return "", "", false
	}
	instance := NormalizePath(instancePath)
	entries, err := os.ReadDir(jobsDir)
	if err != nil {
		return "", "", false
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		js, ok := jobstate.Decode(filepath.Join(jobsDir, e.Name(), "state.json"))
		if !ok || js.Cwd == "" || !PathWithin(NormalizePath(js.Cwd), instance) {
			continue
		}
		if !jobOfAny(e.Name(), js.SessionID, stopped) {
			return e.Name(), js.SessionID, true
		}
	}
	return "", "", false
}

// jobOfAny reports whether the job entry in directory dir, recording
// session id recorded (possibly empty), is the job of one of ids.
func jobOfAny(dir, recorded string, ids []string) bool {
	for _, id := range ids {
		switch {
		case recorded != "":
			if recorded == id {
				return true
			}
		case dir != "" && strings.HasPrefix(id, dir):
			return true
		}
	}
	return false
}

// NewProcessEnv is an Env that can take a process listing and nothing else:
// the filtered PATH and lsof resolved as NewEnv resolves them, with no git, no
// scratch directory and no credential read. The session watcher takes its
// one listing a pass through it.
func NewProcessEnv(pathEnv, root string) *Env {
	canonRoot := canonical(root)
	return &Env{
		Root: canonRoot,
		PATH: FilteredPATH(pathEnv, root),
		Lsof: findLsof(filterPATH(pathEnv, canonRoot), canonRoot),
	}
}

// FilteredPATH is pathEnv as the removal pass searches it for root: every
// entry filterPATH keeps, against root canonicalized as NewProcessEnv does,
// joined with the list separator. It is empty when no entry survives.
//
// The workspace's configured commands ([session.on_reap] and
// [session.before_remove]) take their PATH from here too, so a program the
// pass wouldn't start can't stand in for one a command names, and a later
// change to the filter reaches both.
func FilteredPATH(pathEnv, root string) string {
	return strings.Join(filterPATH(pathEnv, canonical(root)), string(os.PathListSeparator))
}
