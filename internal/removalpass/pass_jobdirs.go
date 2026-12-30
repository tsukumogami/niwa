package removalpass

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A reap on a mark runs claude rm for every stopped session of the unit, and
// each call deletes that session's job directory. The rule's unit holds one,
// so the pass judges the others alone, as destroy and cleanup do
// (hand_jobdir.go). A reap of an unmarked unit runs no claude rm, and judges
// the one directory of the session it was taken for.

// UnitJobDirs is the job directories a pass judges for one unit.
type UnitJobDirs struct {
	// own is the directory in the unit's JobDir, judged with the instance.
	// It is set only for a marked unit, whose checks name the session.
	own DoomedJobDir
	// ownBefore is what own keeps for when judged without the instance,
	// read before the rule judged the unit. A link to the instance keeps
	// there and not in the rule, so RecheckJobDirs looks only for what is new.
	// TakeUnit fills it for an unmarked unit's left directory too, where own
	// stays empty and only the finisher reads it.
	ownBefore []removal.Check
	// alone is every other mapped session's, each judged without the
	// instance.
	alone []DoomedJobDir
	// keeps is why the directories couldn't all be found, which keeps the
	// unit.
	Keeps []removal.Check
}

// placeJobDirs finds the job directories of the unit's sessions and sets the
// unit's own, with the session it belongs to. It reads every mapped Claude
// session, not only those Claude Code lists, so a session listed later in the
// pass has had its directory judged. With no directory to set, the unit keeps
// the session it was taken for. It also keeps what FindJobDir said of its
// directory, unless the jobs root can't be listed, since an unread root
// doesn't show that a directory is gone.
//
// It lists the jobs root itself, since JobDirFor's empty answer means either
// no directory or a root it couldn't list. A root that isn't there leaves an
// unmarked unit nothing to judge. A marked unit has a stopped session, whose
// entry is under that root, so there a missing root is one that couldn't be
// read.
func (a *PassActor) PlaceJobDirs(t PassUnit, unit *removal.Unit) UnitJobDirs {
	if t.SessionID == "" || !ObservedAgentMapping(t.Agent) {
		return UnitJobDirs{}
	}
	unit.JobDir = ""
	entries, err := ListJobsRoot(a.JobsDir)
	if err != nil {
		unit.JobDirGone = false
		if !unit.Marked && errors.Is(err, fs.ErrNotExist) {
			return UnitJobDirs{}
		}
		return UnitJobDirs{Keeps: []removal.Check{jobDirsUnread((&JobsRootUnlistedError{Root: a.JobsDir, Err: err}).Error())}}
	}
	if !unit.Marked {
		if names := SessionJobDirs(entries, t.SessionID); len(names) > 0 {
			name := names[0]
			if slices.Contains(names, t.SessionID) {
				name = t.SessionID
			}
			unit.JobDir, unit.JobDirGone = filepath.Join(a.JobsDir, name), false
		}
		return UnitJobDirs{}
	}

	var dirs UnitJobDirs
	ids := []string{t.SessionID}
	mappings, err := workspace.ListSessionMappings(a.Root)
	if err != nil {
		a.storeFailed(t.InstancePath)
		dirs.Keeps = append(dirs.Keeps, jobDirsUnread("the session store can't be read, so which job directories go with the instance is unknown: "+err.Error()))
	}
	for _, m := range ClaudeOwners(mappings, []string{t.InstancePath}) {
		if !slices.Contains(ids, m.SessionID) {
			ids = append(ids, m.SessionID)
		}
	}
	var jobs []DoomedJobDir
	for _, id := range ids {
		names := SessionJobDirs(entries, id)
		if len(names) > 1 {
			dirs.Keeps = append(dirs.Keeps, jobDirsUnread(fmt.Sprintf("more than one job directory in %s matches session %s (%s)", a.JobsDir, id, strings.Join(names, ", "))))
		}
		for _, name := range names {
			jobs = append(jobs, DoomedJobDir{Session: MappedSessionRow(id), Dir: filepath.Join(a.JobsDir, name)})
		}
	}
	own, keep := keepRecordJobDir(unit.InstancePath, jobs)
	if keep != nil {
		dirs.Keeps = append(dirs.Keeps, *keep)
	}
	if own < 0 {
		own = slices.IndexFunc(jobs, func(j DoomedJobDir) bool { return j.Session.SessionID == t.SessionID })
	}
	for i, j := range jobs {
		if i == own {
			dirs.own = j
		} else {
			dirs.alone = append(dirs.alone, j)
		}
	}
	if dirs.own.Dir != "" {
		// The rule counts a discard's job: path only for the unit's session.
		// The same path in another session's directory is another file.
		unit.JobDir, unit.JobDirGone, unit.SessionID = dirs.own.Dir, false, dirs.own.Session.SessionID
	}
	return dirs
}

// SessionJobDirs is the names among entries, a listing of the jobs root, that
// are session id's job directory by the vet's match: the id, or a leading
// slice of it at least 8 characters long.
func SessionJobDirs(entries []os.DirEntry, id string) []string {
	var names []string
	for _, e := range entries {
		if name := e.Name(); name == id || len(name) >= 8 && strings.HasPrefix(id, name) {
			names = append(names, name)
		}
	}
	return names
}

// MappedSessionRow is a mapped session as the listing would name it.
func MappedSessionRow(id string) ClaudeSessionRow {
	return ClaudeSessionRow{ID: id[:min(len(id), 8)], SessionID: id}
}

// jobDirsUnread is the keep for job directories that couldn't be told.
func jobDirsUnread(evidence string) removal.Check {
	return removal.Check{Name: removal.CheckOutside, Class: removal.KeepCouldNotCheck,
		Paths: []string{JobPathPrefix}, Evidence: removal.ScrubEvidence(evidence, VerdictEvidenceMax)}
}

// keepRecordJobDir is the index in jobs of the directory the instance's keep
// record names files in, so the rule checks them, and the pass moves them,
// where they are. The record names no session, and its hashes say whether a
// file found is the one it means. It is -1 when no directory has any of them,
// with a keep when the files aren't all in one: niwa can't tell then which
// session's the record means. A path that can't be read counts as there, and
// the rule keeps the unit for it.
func keepRecordJobDir(instancePath string, jobs []DoomedJobDir) (int, *removal.Check) {
	own := -1
	for _, f := range removal.ReadKeep(removal.Base{Instance: instancePath}).Files {
		if !strings.HasPrefix(f.Path, JobPathPrefix) {
			continue
		}
		for i, j := range jobs {
			if _, err := removal.ResolveRecorded(removal.Base{JobDir: j.Dir}, f.Path); errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if own >= 0 && own != i {
				return -1, &removal.Check{Name: removal.CheckNamedFiles, Class: removal.KeepHeld, Paths: []string{f.Path},
					Evidence: fmt.Sprintf("the keep record names files in a job directory and niwa can't tell which session's it means: they are in both %s and %s", jobs[own].Dir, j.Dir)}
			}
			own = i
		}
	}
	return own, nil
}

// withJobDirs adds to v, the rule's verdict on the unit, what dirs adds: the
// session each check in the unit's own job directory is about, the verdict of
// every directory judged alone, why any couldn't be found, and, for a unit
// whose session is gone or stopped, any process of the pass's listing that
// uses one. An unmarked unit's own directory, which dirs doesn't hold, gets
// that look too.
func (a *PassActor) WithJobDirs(v removal.Verdict, unit removal.Unit, dirs UnitJobDirs) removal.Verdict {
	if dirs.own.Dir != "" {
		v = LabelJobChecks(v, dirs.own, false)
	}
	if unit.Marked && len(dirs.Keeps) > 0 {
		// First, so it is the reason printed: what the rule says of a
		// recorded file in the wrong directory would mislead.
		v.Checks = append(slices.Clone(dirs.Keeps), v.Checks...)
	} else {
		v.Checks = append(v.Checks, dirs.Keeps...)
	}
	v = AddJobVerdict(v, removal.Verdict{})
	for _, j := range dirs.alone {
		v = AddJobVerdict(v, JudgeJobDir(a.Ctx, unit, a.Policy, j))
	}
	if unit.Liveness != removal.LivenessGone && unit.Liveness != removal.LivenessStopped {
		// Such a unit stays, and the process found could be the session's own,
		// which nobody should be told to end.
		return v
	}
	used := dirs.alone
	if dirs.own.Dir != "" {
		used = append([]DoomedJobDir{dirs.own}, used...)
	} else if unit.JobDir != "" && unit.SessionID != "" {
		used = append([]DoomedJobDir{{Session: MappedSessionRow(unit.SessionID), Dir: unit.JobDir}}, used...)
	}
	for _, j := range used {
		v = AddJobVerdict(v, removal.Verdict{Checks: jobDirUseChecks(a.Policy.Processes, unit.Helpers, j)})
	}
	return v
}

// RecheckJobDirs is the last read of the job directories before the first
// removal. The re-read and the check after the flip cover only repositories
// the rule found, so it judges every directory again, for work put there since
// (while the gate ran, say), and looks in a listing taken now for a process
// that uses one. It also checks that the directory of every session in chosen,
// the ones claude rm is about to be given, was judged: a session can be
// mapped, or its mapping become readable, after the unit was.
func (a *PassActor) RecheckJobDirs(unit removal.Unit, dirs UnitJobDirs, chosen []ClaudeSessionRow, letGo []release.LetGo) KeepWhy {
	again := dirs.alone
	if dirs.own.Dir != "" {
		again = append([]DoomedJobDir{dirs.own}, again...)
	}
	if len(chosen) == 0 && len(again) == 0 {
		return KeepWhy{}
	}
	entries, err := ListJobsRoot(a.JobsDir)
	if err != nil {
		return FailedWhy((&JobsRootUnlistedError{Root: a.JobsDir, Err: err}).Error())
	}
	judged := map[string]bool{}
	for _, j := range again {
		judged[j.Dir] = true
	}
	for _, s := range chosen {
		for _, name := range SessionJobDirs(entries, s.SessionID) {
			if j := (DoomedJobDir{Session: s, Dir: filepath.Join(a.JobsDir, name)}); !judged[j.Dir] {
				return HeldWhy(j.Label() + "it wasn't judged with the instance: the session or its directory appeared during the pass")
			}
		}
	}
	procs := ListProcessesFunc(a.Ctx, a.env)
	for _, j := range again {
		if use := jobDirInUse(procs, unit.Helpers, j.Dir); use.Reason != "" {
			use.Reason = "changed during the pass: " + j.Label() + use.text()
			return use.KeepWhy
		}
		v := JudgeJobDir(a.Ctx, unit, a.Policy, j)
		if j == dirs.own {
			v.Checks = slices.DeleteFunc(v.Checks, func(c removal.Check) bool {
				return slices.ContainsFunc(dirs.ownBefore, func(b removal.Check) bool { return reflect.DeepEqual(b, c) })
			})
		}
		if c, ok := v.First(); ok {
			return KeepWhy{Reason: "changed during the pass: " + c.Evidence, Answer: VerdictAnswer(v)}
		}
		if len(LetGoNotIn(v.LetGo, letGo)) > 0 {
			return HeldWhy("changed during the pass: " + j.Label() + "a commit was left behind in it, which the removal record wouldn't list")
		}
	}
	return KeepWhy{}
}
