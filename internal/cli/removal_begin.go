package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/stagedremove"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The order every removal route follows, so a removal that stops can be
// finished by running it again:
//
//  1. the keep judgment, and the hooks that can refuse;
//  2. the flip: the marker's lifecycle becomes removing (beginRemoval), and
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

// atFlipFunc runs right before the flip, after the last judgment. A variable
// so a test can change the instance at the one point a change goes unseen by
// the checks before it and must be found by the re-read after it.
var atFlipFunc = func(dir string) {}

// markRemovingFunc writes the flip. A variable so a test can make it fail.
var markRemovingFunc = workspace.MarkRemoving

// beginRemoval flips the marker of the instance at dir to removing, under the
// instance lock and after the route's last judgment, then runs rejudge: the
// re-read of everything the judgment read, which is the only guard against
// an unlocked writer (a hook, a shell) that added work in between. A flip
// that fails, or a rejudge that refuses, leaves the marker as it was and
// returns the error. On success it returns restore, which the route calls
// when it backs out before it has deleted anything: it writes the earlier
// lifecycle back and clears the worktree marks that were only pending. A
// marker that already read removing (a retry) is restored to removing, which
// changes nothing.
//
// rejudge may be nil.
func beginRemoval(dir string, rejudge func() error) (restore func(), err error) {
	atFlipFunc(dir)
	prev, err := markRemovingFunc(dir)
	if err != nil {
		return nil, withAnswer(fmt.Errorf("nothing was removed: instance %s was kept: its marker couldn't be written, so the removal couldn't begin: %v",
			removal.ScrubEvidence(filepath.Base(dir), 80), removal.ScrubEvidence(err.Error(), 200)), clidoc.AnswerCouldNotCheck)
	}
	restore = func() {
		_ = removal.ClearPendingMarks(dir)
		_ = workspace.RestoreLifecycle(dir, prev)
	}
	if rejudge != nil {
		if err := rejudge(); err != nil {
			restore()
			return nil, err
		}
	}
	return restore, nil
}

// removalPrelude is what a removal route does first, under the instance lock
// and before any judgment, hook or scan.
//
// Whatever the marker reads, stale temp files of marker writes are swept: a
// killed write leaves one, and it is niwa's own. When and only when the
// marker reads removing, the staging directory an earlier attempt left is
// deleted with the no-follow walk and no judgment (what is in it was judged
// and moved by that attempt), and every linked worktree an earlier attempt
// began removing is finished, while one it only marked is cleared and goes
// through the normal verdict. A prelude that fails stops the route before any
// judgment as a check that couldn't run; the next run starts it again.
//
// A directory with no readable marker has no staging to speak of and is left
// to the route's own handling.
func removalPrelude(dir string) error {
	workspace.SweepStateTempsLocked(dir)
	state, err := workspace.LoadState(dir)
	if err != nil || state.EffectiveLifecycle() != workspace.LifecycleRemoving {
		return nil
	}
	name := removal.ScrubEvidence(filepath.Base(dir), 80)
	if err := stagedremove.RemoveStagingDir(dir); err != nil {
		return withAnswer(fmt.Errorf("nothing was removed: instance %s was kept: the remains an earlier removal staged couldn't be deleted: %v; run the same command again",
			name, removal.ScrubEvidence(err.Error(), 300)), clidoc.AnswerCouldNotCheck)
	}
	if _, err := removal.FinishMarkedWorktrees(dir); err != nil {
		return withAnswer(fmt.Errorf("nothing more was removed: instance %s was kept: a worktree an earlier removal began couldn't be finished: %v; run the same command again once that is dealt with",
			name, removal.ScrubEvidence(err.Error(), 300)), clidoc.AnswerCouldNotCheck)
	}
	return nil
}

// stagedRemainsReason is why a judgment that runs no prelude must keep the
// instance at dir: its marker reads removing and an earlier removal left
// staged remains under .niwa/, which the rule's walk would read as work.
// It returns "" when there is nothing to keep it for. The instance is kept as
// a check that couldn't run, naming the command that finishes it.
func stagedRemainsReason(dir string) string {
	state, err := workspace.LoadState(dir)
	if err != nil || state.EffectiveLifecycle() != workspace.LifecycleRemoving {
		return ""
	}
	if !stagedremove.HasStaging(dir) {
		return ""
	}
	name := removal.ScrubEvidence(filepath.Base(dir), 80)
	return fmt.Sprintf("instance %s is half-removed and holds the remains of an earlier removal, which this command doesn't read; finish it with: niwa destroy %s", name, name)
}

// markerUnreadableError is the refusal for a directory whose marker, or the
// .niwa/ it lives in, can't be used: a marker that can't be read can't be
// flipped, and a link in either place is never followed. It names what can't
// be read and the way out, which is by hand: copy out what is needed, then
// remove the directory. It returns nil for a directory whose marker reads,
// and for one with no marker at all (a half-removed leftover).
func markerUnreadableError(dir string) error {
	name := removal.ScrubEvidence(filepath.Base(dir), 80)
	for _, p := range []string{filepath.Join(dir, workspace.StateDir), filepath.Join(dir, workspace.StateDir, workspace.StateFile)} {
		if info, err := os.Lstat(p); err == nil && info.Mode()&fs.ModeSymlink != 0 {
			return withAnswer(fmt.Errorf("nothing was removed: instance %s was kept: %s is a symbolic link, which niwa doesn't follow; copy out anything you need from the directory, then remove it by hand",
				name, removal.ScrubEvidence(filepath.Base(p), 40)), clidoc.AnswerCouldNotCheck)
		}
	}
	if _, err := os.Lstat(filepath.Join(dir, workspace.StateDir, workspace.StateFile)); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return withAnswer(fmt.Errorf("nothing was removed: instance %s was kept: its marker can't be read: %v; copy out anything you need from the directory, then remove it by hand",
			name, removal.ScrubEvidence(errText(err), 200)), clidoc.AnswerCouldNotCheck)
	}
	if _, err := workspace.LoadState(dir); err != nil {
		return withAnswer(fmt.Errorf("nothing was removed: instance %s was kept: its marker can't be read: %v; copy out anything you need from the directory, then remove it by hand",
			name, removal.ScrubEvidence(err.Error(), 200)), clidoc.AnswerCouldNotCheck)
	}
	return nil
}

// withStagedRemains makes a verdict a judgment that ran no prelude can give
// for the instance at dir: when the marker reads removing and an earlier
// removal's staged remains are there, the instance is kept as a check that
// couldn't run, naming the command that finishes it, ahead of whatever the
// rule found. Otherwise the verdict is returned as it was.
func withStagedRemains(v removal.Verdict, dir string) removal.Verdict {
	reason := stagedRemainsReason(dir)
	if reason == "" {
		return v
	}
	v.Kind = removal.Keep
	v.Trim = nil
	v.Checks = append([]removal.Check{{Name: removal.CheckRecords, Class: removal.KeepCouldNotCheck, Evidence: reason}}, v.Checks...)
	return v
}
