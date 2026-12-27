package cli

import (
	"fmt"
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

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
