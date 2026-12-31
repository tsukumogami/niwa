package cli

import (
	"fmt"
	"io"
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/provision"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// lockForUndo takes the lock of the instance a failed command made, before the
// command takes the instance back, and reads the workspace's list of protected
// instances under it. stays is true when the undo has to leave the instance
// and everything recorded about it: the list keeps it, or the lock wasn't to be
// had. A line on w then names the instance and says why.
//
// The lock is what orders an undo and a niwa protect of the same instance:
// whichever has it first finishes before the other looks. So the caller holds it
// until its last removal is done, and calls release in every case.
func lockForUndo(w io.Writer, root, instancePath, command string) (release func(), stays bool) {
	release, err := provision.TakeLock(instancePath, command)
	if err != nil {
		reportStays(w, instancePath, removalpass.FailedWhy(instancelock.Reason(err)))
		return func() {}, true
	}
	return release, protectedStays(w, root, instancePath)
}

// protectedStays reports whether the workspace's list keeps the instance at
// instancePath, with a line on w when it does.
func protectedStays(w io.Writer, root, instancePath string) bool {
	why := removalpass.ProtectedWhy(root, instancePath)
	if why.Reason == "" {
		return false
	}
	reportStays(w, instancePath, why)
	return true
}

// keptByList reports whether the workspace's list keeps the staged session rec
// describes, with its record and all that belongs to it, and says so on out.
// The caller holds the instance's lock.
func keptByList(out io.Writer, root, h string, rec watch.StagedRecord) bool {
	why := stagedProtected(root, rec)
	if why.Reason == "" {
		return false
	}
	fmt.Fprintf(out, "niwa watch: kept %s (handle %s): %s\n", stagedLabel(rec), h, why.Reason)
	return true
}

// stagedProtected is removalpass.ProtectedWhy for a staged record. One that names
// no instance has none to protect.
func stagedProtected(root string, rec watch.StagedRecord) removalpass.KeepWhy {
	if rec.InstancePath == "" {
		return removalpass.KeepWhy{}
	}
	return removalpass.ProtectedWhy(root, rec.InstancePath)
}

func reportStays(w io.Writer, instancePath string, why removalpass.KeepWhy) {
	reportKeptUnit(w, removalpass.KeptUnit{Name: filepath.Base(instancePath), Reason: why.Reason, Class: why.Answer})
}

// protectRefusal is the refusal of a command that would remove the instance at
// instanceDir, which the workspace's list keeps, or nil.
func protectRefusal(root, instanceDir, undone string) error {
	why := removalpass.ProtectedWhy(root, instanceDir)
	if why.Reason == "" {
		return nil
	}
	return removalpass.WithAnswer(destroyRefuse(clidoc.ReasonProtected, "%s: %s", undone, why.Reason), why.Answer)
}

// protectWorkspaceRefusal is the refusal to remove the workspace whole while it
// has a protected instance, naming each one, or nil.
func protectWorkspaceRefusal(root string) error {
	err := workspace.CheckWorkspaceProtected(root)
	if err == nil {
		return nil
	}
	return removalpass.WithAnswer(destroyRefuse(clidoc.ReasonProtected, "%s: %v", destroyUndone, err), removalpass.ProtectedAnswer(err))
}

// protectWorkerRefusal is protectRefusal for a command given a session. after
// ends the sentence and may be empty.
func protectWorkerRefusal(verb, target, root, instanceDir, after string) error {
	why := removalpass.ProtectedWhy(root, instanceDir)
	if why.Reason == "" {
		return nil
	}
	return removalpass.WithAnswer(workerRefuse(verb, target, clidoc.ReasonProtected, "%s%s", why.Reason, after), why.Answer)
}
