package cli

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

// unitJobDirs is the job directories a pass judges for one unit.
type unitJobDirs struct {
	// own is the directory in the unit's JobDir, judged with the instance.
	// It is set only for a marked unit, whose checks name the session.
	own doomedJobDir
	// ownBefore is what own keeps for when judged without the instance,
	// read before the rule judged the unit. A link to the instance keeps
	// there and not in the rule, so recheckJobDirs looks only for what is new.
	ownBefore []removal.Check
	// alone is every other mapped session's, each judged without the
	// instance.
	alone []doomedJobDir
	// keeps is why the directories couldn't all be found, which keeps the
	// unit.
	keeps []removal.Check
}

// placeJobDirs finds the job directories of the unit's sessions and sets the
// unit's own, with the session it belongs to. It reads every mapped Claude
// session, not only those Claude Code lists, so a session listed later in the
// pass has had its directory judged. With no directory to set, the unit keeps
// the session it was taken for. It also keeps what FindJobDir said of its
// directory, unless the jobs root can't be listed, since an unread root
// doesn't show that a directory is gone.
//
// It lists the jobs root itself, since jobDirFor's empty answer means either
// no directory or a root it couldn't list. A root that isn't there leaves an
// unmarked unit nothing to judge. A marked unit has a stopped session, whose
// entry is under that root, so there a missing root is one that couldn't be
// read.
func (a *passActor) placeJobDirs(t passUnit, unit *removal.Unit) unitJobDirs {
	if t.SessionID == "" || !observedAgentMapping(t.Agent) {
		return unitJobDirs{}
	}
	unit.JobDir = ""
	entries, err := listJobsRoot(a.jobsDir)
	if err != nil {
		unit.JobDirGone = false
		if !unit.Marked && errors.Is(err, fs.ErrNotExist) {
			return unitJobDirs{}
		}
		return unitJobDirs{keeps: []removal.Check{jobDirsUnread((&jobsRootUnlistedError{root: a.jobsDir, err: err}).Error())}}
	}
	if !unit.Marked {
		if names := sessionJobDirs(entries, t.SessionID); len(names) > 0 {
			name := names[0]
			if slices.Contains(names, t.SessionID) {
				name = t.SessionID
			}
			unit.JobDir, unit.JobDirGone = filepath.Join(a.jobsDir, name), false
		}
		return unitJobDirs{}
	}

	var dirs unitJobDirs
	ids := []string{t.SessionID}
	mappings, err := workspace.ListSessionMappings(a.root)
	if err != nil {
		dirs.keeps = append(dirs.keeps, jobDirsUnread("the session store can't be read, so which job directories go with the instance is unknown: "+err.Error()))
	}
	for _, m := range claudeOwners(mappings, []string{t.InstancePath}) {
		if !slices.Contains(ids, m.SessionID) {
			ids = append(ids, m.SessionID)
		}
	}
	var jobs []doomedJobDir
	for _, id := range ids {
		names := sessionJobDirs(entries, id)
		if len(names) > 1 {
			dirs.keeps = append(dirs.keeps, jobDirsUnread(fmt.Sprintf("more than one job directory in %s matches session %s (%s)", a.jobsDir, id, strings.Join(names, ", "))))
		}
		for _, name := range names {
			jobs = append(jobs, doomedJobDir{session: mappedSessionRow(id), dir: filepath.Join(a.jobsDir, name)})
		}
	}
	own, keep := keepRecordJobDir(unit.InstancePath, jobs)
	if keep != nil {
		dirs.keeps = append(dirs.keeps, *keep)
	}
	if own < 0 {
		own = slices.IndexFunc(jobs, func(j doomedJobDir) bool { return j.session.SessionID == t.SessionID })
	}
	for i, j := range jobs {
		if i == own {
			dirs.own = j
		} else {
			dirs.alone = append(dirs.alone, j)
		}
	}
	if dirs.own.dir != "" {
		// The rule counts a discard's job: path only for the unit's session.
		// The same path in another session's directory is another file.
		unit.JobDir, unit.JobDirGone, unit.SessionID = dirs.own.dir, false, dirs.own.session.SessionID
	}
	return dirs
}

// sessionJobDirs is the names among entries, a listing of the jobs root, that
// are session id's job directory by the vet's match: the id, or a leading
// slice of it at least 8 characters long.
func sessionJobDirs(entries []os.DirEntry, id string) []string {
	var names []string
	for _, e := range entries {
		if name := e.Name(); name == id || len(name) >= 8 && strings.HasPrefix(id, name) {
			names = append(names, name)
		}
	}
	return names
}

// mappedSessionRow is a mapped session as the listing would name it.
func mappedSessionRow(id string) claudeSessionRow {
	return claudeSessionRow{ID: id[:min(len(id), 8)], SessionID: id}
}

// jobDirsUnread is the keep for job directories that couldn't be told.
func jobDirsUnread(evidence string) removal.Check {
	return removal.Check{Name: removal.CheckOutside, Class: removal.KeepCouldNotCheck,
		Paths: []string{jobPathPrefix}, Evidence: removal.ScrubEvidence(evidence, verdictEvidenceMax)}
}

// keepRecordJobDir is the index in jobs of the directory the instance's keep
// record names files in, so the rule checks them, and the pass moves them,
// where they are. The record names no session, and its hashes say whether a
// file found is the one it means. It is -1 when no directory has any of them,
// with a keep when the files aren't all in one: niwa can't tell then which
// session's the record means. A path that can't be read counts as there, and
// the rule keeps the unit for it.
func keepRecordJobDir(instancePath string, jobs []doomedJobDir) (int, *removal.Check) {
	own := -1
	for _, f := range removal.ReadKeep(removal.Base{Instance: instancePath}).Files {
		if !strings.HasPrefix(f.Path, jobPathPrefix) {
			continue
		}
		for i, j := range jobs {
			if _, err := removal.ResolveRecorded(removal.Base{JobDir: j.dir}, f.Path); errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if own >= 0 && own != i {
				return -1, &removal.Check{Name: removal.CheckNamedFiles, Class: removal.KeepHeld, Paths: []string{f.Path},
					Evidence: fmt.Sprintf("the keep record names files in a job directory and niwa can't tell which session's it means: they are in both %s and %s", jobs[own].dir, j.dir)}
			}
			own = i
		}
	}
	return own, nil
}

// withJobDirs adds to v, the rule's verdict on the unit, what dirs adds: the
// session each check in the unit's own job directory is about, the verdict of
// every directory judged alone, and why any couldn't be found.
func (a *passActor) withJobDirs(v removal.Verdict, unit removal.Unit, dirs unitJobDirs) removal.Verdict {
	if dirs.own.dir != "" {
		v = labelJobChecks(v, dirs.own, false)
	}
	if unit.Marked && len(dirs.keeps) > 0 {
		// First, so it is the reason printed: what the rule says of a
		// recorded file in the wrong directory would mislead.
		v.Checks = append(slices.Clone(dirs.keeps), v.Checks...)
	} else {
		v.Checks = append(v.Checks, dirs.keeps...)
	}
	v = addJobVerdict(v, removal.Verdict{})
	for _, j := range dirs.alone {
		v = addJobVerdict(v, judgeJobDir(a.ctx, unit, a.policy, j))
	}
	return v
}

// recheckJobDirs is the last read of the job directories before the first
// removal. The re-read and the check after the flip cover only repositories
// the rule found, so it judges every directory again, for work put there since
// (while the gate ran, say). It also checks that the directory of every
// session in chosen, the ones claude rm is about to be given, was judged: a
// session can be mapped, or its mapping become readable, after the unit was.
func (a *passActor) recheckJobDirs(unit removal.Unit, dirs unitJobDirs, chosen []claudeSessionRow, letGo []release.LetGo) keepWhy {
	again := dirs.alone
	if dirs.own.dir != "" {
		again = append([]doomedJobDir{dirs.own}, again...)
	}
	if len(chosen) == 0 && len(again) == 0 {
		return keepWhy{}
	}
	entries, err := listJobsRoot(a.jobsDir)
	if err != nil {
		return failedWhy((&jobsRootUnlistedError{root: a.jobsDir, err: err}).Error())
	}
	judged := map[string]bool{}
	for _, j := range again {
		judged[j.dir] = true
	}
	for _, s := range chosen {
		for _, name := range sessionJobDirs(entries, s.SessionID) {
			if j := (doomedJobDir{session: s, dir: filepath.Join(a.jobsDir, name)}); !judged[j.dir] {
				return heldWhy(j.label() + "it wasn't judged with the instance: the session or its directory appeared during the pass")
			}
		}
	}
	for _, j := range again {
		v := judgeJobDir(a.ctx, unit, a.policy, j)
		if j == dirs.own {
			v.Checks = slices.DeleteFunc(v.Checks, func(c removal.Check) bool {
				return slices.ContainsFunc(dirs.ownBefore, func(b removal.Check) bool { return reflect.DeepEqual(b, c) })
			})
		}
		if c, ok := v.First(); ok {
			return keepWhy{Reason: "changed during the pass: " + c.Evidence, Answer: verdictAnswer(v)}
		}
		for _, c := range v.LetGo {
			if !slices.ContainsFunc(letGo, func(l release.LetGo) bool { return l.Commit == c.Commit }) {
				return heldWhy("changed during the pass: " + j.label() + "a commit was left behind in it, which the removal record wouldn't list")
			}
		}
	}
	return keepWhy{}
}
