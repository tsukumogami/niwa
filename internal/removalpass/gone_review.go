package removalpass

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/sessionhold"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// GoneReviewHold is why the record of a staged review, whose instance is gone,
// has to stay where Claude Code's folder of process records is missing, so that
// OpenHold can't tell whether the review's session is open. An empty reason lets
// a person who asked for it remove the record all the same, and it takes all of
// these:
//
//   - the instance isn't there, and the folder it was in is,
//   - niwa owes the session no wake. wake is set when that is the reason,
//   - Claude Code's jobs folder can be listed,
//   - no entry in it is the session's, and niwa can use every entry,
//   - the folder of process records isn't there,
//   - nothing else OpenHold asks about holds the review or can't be told, a
//     record niwa can't read included,
//   - no other session's record names the instance.
//
// The wake counts because an owed one means the session's work isn't over, and
// where there are no process records little else would say so.
//
// entry is set beside a wake, and is why the session's job entry keeps the record
// too.
//
// q.Sessions is the review's session alone, by its recorded id. A caller asks
// once before it changes anything and once more right before the record goes.
func GoneReviewHold(q OpenQuestion) (why KeepWhy, wake bool, entry string) {
	own := q.Sessions[0].ID
	q.Records, q.recordsGone = nil, true
	if why := OpenHold(q); why.Reason != "" {
		return why, false, ""
	}
	sessions, _ := openSessions(q)
	for _, s := range sessions {
		if s.ID != own {
			return openUntold("a record of session " + s.ID + " names its instance too, so whether that one is in use can't be told; end that session and clear its record"), false, ""
		}
	}
	if there, err := goneForGood(q.Instance); there {
		return openUntold("something is at " + q.Instance + ", where its instance was; look what it is"), false, ""
	} else if err != nil {
		return openUntold("whether its instance is gone can't be told: " + removal.ScrubEvidence(err.Error(), 400)), false, ""
	}
	// The session's mapping may have gone with the instance, so the question is
	// asked with one made up for it. It comes before the job entry, whose reason
	// says when to remove the session. The instance was found gone above, so another
	// session's wake, for work in another folder that is gone, doesn't count: nothing
	// links it to this one.
	mappings, _, err := workspace.ReadSessionStore(q.Root)
	if err != nil {
		return FailedWhy("the session store can't be read, so whether niwa owes its session a wake can't be told: " + removal.ScrubEvidence(err.Error(), 400)), false, ""
	}
	why = itemsWhy(owedWakeItems(q.Root, append(mappings, workspace.SessionMapping{SessionID: own, InstancePath: q.Instance}), q.Instance, q.Instance, true))
	if why.Reason != "" {
		return why, true, jobEntryWhy(q.JobsDir, own)
	}
	if why := jobEntryWhy(q.JobsDir, own); why != "" {
		return openUntold(why), false, ""
	}
	records := sessionsDirOf(q.JobsDir)
	if there, err := goneForGood(records); there {
		return openUntold("Claude Code's folder of process records " + records + " is there now, and niwa found none when it looked; check that it can be listed"), false, ""
	} else if err != nil {
		return openUntold("whether Claude Code's folder of process records is missing can't be told: " + removal.ScrubEvidence(err.Error(), 400)), false, ""
	}
	return KeepWhy{}, false, ""
}

// jobEntryWhy is why Claude Code may still have a job entry of the session id,
// or empty when it has none.
func jobEntryWhy(jobsDir, id string) string {
	// The entry can be the session's by its name or by what it says.
	dir, gone := removal.FindJobDir(jobsDir, id)
	own, unreadable, err := sessionhold.JobEntryOf(jobsDir, id)
	if dir == "" && own != "" {
		dir = filepath.Join(jobsDir, own)
	}
	switch {
	case dir != "":
		return "remove session " + id + " in Claude Code's agent view only once its work is over and nobody has it open, and leave it when unsure: it still has the job entry " + dir
	case err != nil || !gone:
		return "Claude Code's folder " + jobsDir + " can't be listed; check that CLAUDE_CONFIG_DIR is the one Claude Code runs with"
	case unreadable != "":
		return jobEntryStep(jobsDir, unreadable)
	}
	return ""
}

// goneForGood reports whether something is at path, a link included. When
// nothing is, an error means the folder path was in can't be listed: one that is
// missing too, as on a disk that isn't mounted, says nothing about what was in it.
func goneForGood(path string) (there bool, err error) {
	if _, err := os.Lstat(path); err == nil {
		return true, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	_, err = os.ReadDir(filepath.Dir(path))
	return false, err
}
