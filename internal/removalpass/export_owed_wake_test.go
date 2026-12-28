package removalpass

import (
	"testing"

	"github.com/tsukumogami/niwa/internal/observe"
)

// SetReadMarkers has the owed wakes read the watcher's markers with read until
// t ends.
func SetReadMarkers(t *testing.T, read func(watchedDir string) ([]observe.Marker, []error)) {
	prev := readMarkersFunc
	t.Cleanup(func() { readMarkersFunc = prev })
	readMarkersFunc = read
}
