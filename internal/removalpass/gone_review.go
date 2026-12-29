package removalpass

import (
	"errors"
	"fmt"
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
//   - Claude Code's jobs folder was read, and no entry in it is the session's or
//     can't be read,
//   - the folder of process records isn't there,
//   - nothing else OpenHold asks about holds the review or can't be told, a
//     record niwa can't read included,
//   - no other session's record names the instance.
//
// GoneReviewWake is the rest of the question. q.Sessions is the review's session alone. A caller asks once before it changes
// anything and once more right before the record goes.
func GoneReviewHold(q OpenQuestion) KeepWhy {
	if len(q.Sessions) != 1 || !workspace.ValidSessionID(q.Sessions[0].ID) {
		return openUntold("the review's record gives no session id to look for")
	}
	own := q.Sessions[0].ID
	q.Records, q.recordsGone = nil, true
	if why := OpenHold(q); why.Reason != "" {
		return why
	}
	sessions, _ := openSessions(q)
	for _, s := range sessions {
		if s.ID != own {
			return openUntold("a record of session " + s.ID + " names its instance too, so whether that one is in use can't be told; end that session and clear its record")
		}
	}
	if err := goneForGood(q.Instance); err != nil {
		return openUntold("whether its instance is gone can't be told: " + removal.ScrubEvidence(err.Error(), 400))
	}
	if _, gone := removal.FindJobDir(q.JobsDir, own); !gone || !sessionhold.NoJobEntry(q.JobsDir, own) {
		return openUntold("Claude Code's folder " + q.JobsDir + " can't be read, or has an entry that is session " + own + "'s or can't be read; remove that entry once nobody uses its session")
	}
	if err := goneForGood(sessionsDirOf(q.JobsDir)); err != nil {
		return openUntold("whether Claude Code's folder of process records is missing can't be told: " + removal.ScrubEvidence(err.Error(), 400))
	}
	return KeepWhy{}
}

// GoneReviewWake is why a wake niwa owes, or may owe, the session id keeps its
// review's record, once the review's instance is gone. The session's mapping may
// have gone with it, so the question is asked with one made up for it.
func GoneReviewWake(root, id, instance string) KeepWhy {
	mappings, _, err := workspace.ReadSessionStore(root)
	if err != nil {
		return FailedWhy("the session store can't be read, so whether niwa owes its session a wake can't be told: " + removal.ScrubEvidence(err.Error(), 400))
	}
	return itemsWhy(owedWakeItems(append(mappings, workspace.SessionMapping{SessionID: id, InstancePath: instance}), instance))
}

// goneForGood is nil when nothing is at path, a link included, in a folder that
// is there. A folder that is missing too, as on a disk that isn't mounted, says
// nothing about what was in it.
func goneForGood(path string) error {
	if _, err := os.Lstat(path); err == nil {
		return fmt.Errorf("%s is there", path)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	_, err := os.ReadDir(filepath.Dir(path))
	return err
}
