package launchreg

import (
	"os"
	"path/filepath"
	"time"

	"github.com/tsukumogami/niwa/internal/removal"
)

// MarkerClock gives the time WritePending writes. A test sets it.
var MarkerClock = time.Now

// WritePending writes the pending marker, removal.DispatchPendingMarker,
// holding an RFC3339 creation timestamp. It is dropped inside a dispatch's
// instance when the instance is made and removed only once the session mapping
// is durably written. It is a precision aid for the removal pass's age check,
// not what makes the instance eligible: the pass goes by the instance's name
// and falls back to the directory's modification time when the marker is
// absent, as after a kill before this write. The parent .niwa directory already
// exists in a provisioned instance, but MkdirAll keeps this working with a
// fake provisioner that only creates the instance dir.
func WritePending(instancePath string) error {
	marker := filepath.Join(instancePath, removal.DispatchPendingMarker)
	if err := os.MkdirAll(filepath.Dir(marker), 0o700); err != nil {
		return err
	}
	ts := MarkerClock().UTC().Format(time.RFC3339)
	return os.WriteFile(marker, []byte(ts+"\n"), 0o600)
}

// RemovePending removes the pending marker once the mapping is durable.
// A removal failure is non-fatal: the marker only matters to the reaper
// backstop, which also requires the mapping to be ABSENT, so a stale marker
// beside a written mapping is never acted on.
func RemovePending(instancePath string) {
	_ = os.Remove(filepath.Join(instancePath, removal.DispatchPendingMarker))
}
