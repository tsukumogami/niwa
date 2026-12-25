package launchreg

import (
	"os"
	"path/filepath"
	"time"

	"github.com/tsukumogami/niwa/internal/removal"
)

// WritePending writes the pending marker, removal.DispatchPendingMarker,
// holding an RFC3339 creation timestamp. It is dropped inside a dispatch's
// instance when the instance is made and removed only once the session mapping
// is durably written. For a dispatch it is a precision aid for the removal pass's age check,
// not what makes the instance eligible: the pass goes by the instance's name
// and falls back to the directory's modification time when the marker is
// absent, as after a kill before this write. The parent .niwa directory already
// exists in a provisioned instance, but MkdirAll keeps this robust against a
// fake provisioner that only creates the instance dir.
func WritePending(instancePath string) error {
	return writePending(instancePath, time.Now(), "")
}

// WritePrepared writes the pending marker of an instance a program that hosts
// Claude Code had prepared, with the dispatch id its registration will use.
func WritePrepared(instancePath, dispatchID string, at time.Time) error {
	return writePending(instancePath, at, dispatchID)
}

func writePending(instancePath string, at time.Time, dispatchID string) error {
	marker := filepath.Join(instancePath, removal.DispatchPendingMarker)
	if err := os.MkdirAll(filepath.Dir(marker), 0o700); err != nil {
		return err
	}
	return os.WriteFile(marker, []byte(removal.PendingText(at, dispatchID)), 0o600)
}

// RemovePending removes the pending-marker once the mapping is durable.
// A removal failure is non-fatal to a dispatch: its marker only matters to the
// reaper backstop, which also requires the mapping to be ABSENT, so a stale
// marker beside a written mapping is never acted on. A prepared instance's
// marker decides more: registration and the pass read its dispatch id and time.
func RemovePending(instancePath string) {
	_ = os.Remove(filepath.Join(instancePath, removal.DispatchPendingMarker))
}
