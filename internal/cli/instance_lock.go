package cli

import (
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// instanceLockWait bounds how long takeInstanceLockWait waits for a held lock,
// and instanceLockPoll is the pause between its tries. Variables so a test can
// shorten them.
var (
	instanceLockWait = 20 * time.Second
	instanceLockPoll = 50 * time.Millisecond
)

// takeInstanceLockWait is instancelock.Take for a command that writes into the
// instance: while another niwa command holds the lock it repeats the try every
// instanceLockPoll until the lock is free or instanceLockWait has passed, then
// returns the last try's error (a held lock, wrapping workspace.ErrLockHeld,
// names its holder). Any error but a held lock returns at once. It is the
// command's to call, never a helper's, for the reason package instancelock gives.
func takeInstanceLockWait(instancePath, command string) (func(), error) {
	deadline := time.Now().Add(instanceLockWait)
	for {
		release, err := instancelock.Take(instancePath, command)
		if err == nil {
			return release, nil
		}
		if !errors.Is(err, workspace.ErrLockHeld) {
			return nil, err
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return nil, err
		}
		time.Sleep(min(instanceLockPoll, remaining))
	}
}

// busyInstanceError is the refusal of a command that waited for an instance's
// lock and didn't get it. It names the removal only when the marker already
// says removing, because the lock can't say who holds it.
func busyInstanceError(instancePath string, lockErr error) error {
	name := removal.ScrubEvidence(filepath.Base(instancePath), 80)
	why := "is busy (removal or apply in progress)"
	if st, err := workspace.LoadState(instancePath); err == nil && st.EffectiveLifecycle() == workspace.LifecycleRemoving {
		why = "is being removed (a removal is in progress)"
	}
	return fmt.Errorf("instance %s %s: %s", name, why, removal.ScrubEvidence(instancelock.Reason(lockErr), 200))
}

// notReadyInstanceError is the refusal of a command that reads an instance's
// marker, under the lock, and finds it isn't ready. The way out is `niwa
// destroy`, which judges the directory by the keep rules like any other and
// finishes it; there is no flag to skip them.
//
// The command takes the directory's own name, as removalpass.DestroyWay writes it; the
// name the message shows is scrubbed, and a command made from that could
// name another instance.
func notReadyInstanceError(instancePath string, state *workspace.InstanceState) error {
	base := filepath.Base(instancePath)
	name := removal.ScrubEvidence(base, 80)
	switch state.EffectiveLifecycle() {
	case workspace.LifecycleProvisioning:
		return fmt.Errorf("instance %s is half-made: the create that began it stopped before it finished, so nothing is applied to it; finish it by removing it with: %s", name, removalpass.DestroyWay(base))
	case workspace.LifecycleRemoving:
		return fmt.Errorf("instance %s is half-removed: a removal began and stopped, so nothing is applied to it; finish it with: %s", name, removalpass.DestroyWay(base))
	}
	return fmt.Errorf("instance %s is in a state this niwa doesn't know (%s), so nothing is applied to it; remove it with: %s", name, removal.ScrubEvidence(state.Lifecycle, 40), removalpass.DestroyWay(base))
}

// stagedInstanceError is the refusal to apply to, or retry a clone in, an
// instance niwa watch staged a session in. Writing its settings again would
// put the model credential back into it, and the session could no longer be
// woken or opened.
func stagedInstanceError(instancePath string) error {
	return fmt.Errorf("niwa watch staged a session in instance %s, which runs with the settings it was staged with, so nothing is applied to it; to be rid of the session, have a person run niwa watch discard from a terminal",
		removal.ScrubEvidence(filepath.Base(instancePath), 80))
}
