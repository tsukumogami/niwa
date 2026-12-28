package removalpass

import (
	"testing"

	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/observe/sources"
)

// SetReadMarkers has the owed wakes read the watcher's markers with read until
// t ends.
func SetReadMarkers(t *testing.T, read func(watchedDir string) ([]observe.Marker, []error)) {
	prev := readMarkersFunc
	t.Cleanup(func() { readMarkersFunc = prev })
	readMarkersFunc = read
}

// SetReadTurnEnd has the owed wakes read how a transcript's last turn ended with
// read until t ends.
func SetReadTurnEnd(t *testing.T, read func(path string, refuse ...string) (sources.TurnEnd, error)) {
	prev := readTurnEndFunc
	t.Cleanup(func() { readTurnEndFunc = prev })
	readTurnEndFunc = read
}
