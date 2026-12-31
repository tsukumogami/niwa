package removalpass

import (
	"errors"
	"fmt"
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/mounts"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/stagedremove"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The order every removal route follows, so a removal that stops can be
// finished by running it again:
//
//  1. the keep judgment, the hooks that can refuse and the look for a mount;
//  2. the flip: the marker's lifecycle becomes removing (BeginRemoval), and
//     the facts the judgment read are read again;
//  3. the removal record, then the agent entry's claude rm and the linked
//     worktrees, each route keeping its own relative order;
//  4. workspace.DestroyPlan.Remove: each clone and other top-level entry
//     through staging, the rest of .niwa/, instance.json, the directory;
//  5. the on-reap command, then the session record's deletion.
//
// A keep, a refusal by a hook and a failed flip each leave the marker as it
// was and delete nothing. A re-read after the flip that finds new work
// restores the marker; once the first deletion has run nothing restores,
// and a retry finishes. The marker is never an input to a keep rule.

// AtFlipFunc runs right before the flip, after the last judgment. A variable
// so a test can change the instance at the one point a change goes unseen by
// the checks before it and must be found by the re-read after it.
var AtFlipFunc = func(dir string) {}

// MarkRemovingFunc writes the flip. A variable so a test can make it fail.
var MarkRemovingFunc = workspace.MarkRemoving

// MountRefusal is nil when nothing is mounted in the instance at dir.
// Otherwise it is the refusal to remove it, which names the mount point or says
// that the mounts couldn't be read. No flag waives it: the files under a mount
// point may belong to another place. A mount made after the look isn't seen.
func MountRefusal(dir string) error {
	err := mounts.Under(dir)
	if err == nil {
		return nil
	}
	return WithAnswer(fmt.Errorf("nothing was removed: instance %s was kept: %s",
		removal.ScrubEvidence(filepath.Base(dir), 80), removal.ScrubEvidence(err.Error(), GateReasonMax)), DirectoryAnswer(err))
}

// DirectoryAnswer is the answer of a directory's removal that failed with err:
// held for a mount in it, and could-not-check for anything else.
func DirectoryAnswer(err error) string {
	var mounted *mounts.MountedError
	if errors.As(err, &mounted) {
		return clidoc.AnswerHeld
	}
	return clidoc.AnswerCouldNotCheck
}

// RestoreLifecycleFunc undoes the flip. A variable so a test can make it fail.
var RestoreLifecycleFunc = workspace.RestoreLifecycle

// MarkerLeftError is a rejudge's refusal whose marker couldn't be put back.
// Nothing was removed, but the instance reads as half-removed until the next
// removal of it. It answers for whatever Err does.
type MarkerLeftError struct {
	Err error
	// Left says what state the instance is in.
	Left string
}

func (e *MarkerLeftError) Error() string { return e.Err.Error() + "; " + e.Left }

func (e *MarkerLeftError) Unwrap() error { return e.Err }

// RefusalDetail is the detail of a --json document: Err's own, which can be
// shorter than its text, with the state the instance is in.
func (e *MarkerLeftError) RefusalDetail() string {
	detail := e.Err.Error()
	var d interface{ RefusalDetail() string }
	if errors.As(e.Err, &d) && d.RefusalDetail() != "" {
		detail = d.RefusalDetail()
	}
	return detail + "; " + e.Left
}

// BeginRemoval flips the marker of the instance at dir to removing, under the
// instance lock and after the route's last judgment, then runs rejudge: the
// re-read of everything the judgment read, which is the only guard against
// an unlocked writer (a hook, a shell) that added work in between. A flip
// that fails, or a rejudge that refuses, leaves the marker as it was and
// returns the error. When the marker can't be put back after a rejudge that
// refused, the error is a MarkerLeftError, which says so. On success it
// returns restore, which the route calls when it backs out before it has
// deleted anything: it writes the earlier lifecycle back and clears the
// worktree marks that were only pending. A marker that already read removing
// (a retry) is restored to removing, which changes nothing.
//
// A mount in the instance refuses before the flip (MountRefusal), forced or
// not. It can't wait for the directory's own removal: a forced destroy goes on
// past a worktree its walk won't remove, and by then others are gone.
//
// rejudge may be nil.
func BeginRemoval(dir string, rejudge func() error) (restore func(), err error) {
	if err := MountRefusal(dir); err != nil {
		return nil, err
	}
	AtFlipFunc(dir)
	prev, err := MarkRemovingFunc(dir)
	if err != nil {
		return nil, WithAnswer(fmt.Errorf("nothing was removed: instance %s was kept: its marker couldn't be written, so the removal couldn't begin: %v",
			removal.ScrubEvidence(filepath.Base(dir), 80), removal.ScrubEvidence(err.Error(), 200)), clidoc.AnswerCouldNotCheck)
	}
	putBack := func() error {
		_ = removal.ClearPendingMarks(dir)
		return RestoreLifecycleFunc(dir, prev)
	}
	if rejudge != nil {
		if err := rejudge(); err != nil {
			if back := putBack(); back != nil {
				return nil, &MarkerLeftError{Err: err, Left: fmt.Sprintf("its marker couldn't be put back, so it reads as half-removed though nothing in it was removed, and the next removal of it judges it again: %s",
					removal.ScrubEvidence(back.Error(), 200))}
			}
			return nil, err
		}
	}
	return func() { _ = putBack() }, nil
}

// RemovalPrelude is what a removal route does first, under the instance lock
// and before any judgment, hook or scan.
//
// Whatever the marker reads, stale temp files of marker writes are swept: a
// killed write leaves one, and it is niwa's own. When and only when the
// marker reads removing, the staging directory an earlier attempt left is
// deleted with the no-follow walk and no judgment (what is in it was judged
// and moved by that attempt), and every linked worktree an earlier attempt
// began removing is finished, while one it only marked is cleared and goes
// through the normal verdict. A prelude that fails stops the route before any
// judgment as a check that couldn't run; the next run starts it again. A mount
// in a half-removed instance, or an entry in the list of protected instances,
// stops it before anything but those temp files is deleted, and its answer is
// held. Every error carries its answer.
//
// A directory with no readable marker has no staging to speak of and is left
// to the route's own handling.
func RemovalPrelude(dir string) error {
	workspace.SweepStateTempsLocked(dir)
	state, err := workspace.LoadState(dir)
	if err != nil || state.EffectiveLifecycle() != workspace.LifecycleRemoving {
		return nil
	}
	if err := workspace.CheckProtected(filepath.Dir(dir), dir); err != nil {
		return WithAnswer(err, ProtectedAnswer(err))
	}
	if err := MountRefusal(dir); err != nil {
		return err
	}
	name := removal.ScrubEvidence(filepath.Base(dir), 80)
	if err := stagedremove.RemoveStagingDir(dir); err != nil {
		return WithAnswer(fmt.Errorf("nothing was removed: instance %s was kept: the remains an earlier removal staged couldn't be deleted: %v; run the same command again",
			name, removal.ScrubEvidence(err.Error(), 300)), clidoc.AnswerCouldNotCheck)
	}
	if _, err := removal.FinishMarkedWorktrees(dir); err != nil {
		return WithAnswer(fmt.Errorf("nothing more was removed: instance %s was kept: a worktree an earlier removal began couldn't be finished: %v; run the same command again once that is dealt with",
			name, removal.ScrubEvidence(err.Error(), 300)), clidoc.AnswerCouldNotCheck)
	}
	return nil
}

// StagedRemainsReason is why a judgment that runs no prelude must keep the
// instance at dir: its marker reads removing and an earlier removal left
// staged remains under .niwa/, which the rule's walk would read as work.
// It returns "" when there is nothing to keep it for. The instance is kept as
// a check that couldn't run, naming the command that finishes it.
func StagedRemainsReason(dir string) string {
	state, err := workspace.LoadState(dir)
	if err != nil || state.EffectiveLifecycle() != workspace.LifecycleRemoving {
		return ""
	}
	if !stagedremove.HasStaging(dir) {
		return ""
	}
	base := filepath.Base(dir)
	return fmt.Sprintf("instance %s is half-removed and holds the remains of an earlier removal, which this command doesn't read; finish it with: %s", removal.ScrubEvidence(base, 80), DestroyWay(base))
}

// WithStagedRemains makes a verdict a judgment that ran no prelude can give
// for the instance at dir: when the marker reads removing and an earlier
// removal's staged remains are there, the instance is kept as a check that
// couldn't run, naming the command that finishes it, ahead of whatever the
// rule found. Otherwise the verdict is returned as it was.
func WithStagedRemains(v removal.Verdict, dir string) removal.Verdict {
	reason := StagedRemainsReason(dir)
	if reason == "" {
		return v
	}
	v.Kind = removal.Keep
	v.Trim = nil
	v.Checks = append([]removal.Check{{Name: removal.CheckRecords, Class: removal.KeepCouldNotCheck, Evidence: reason}}, v.Checks...)
	return v
}
