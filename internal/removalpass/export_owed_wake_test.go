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

// SetStateIDs has the owed wakes list the watcher's state files with list until t
// ends. list gets the real listing to go on with.
func SetStateIDs(t *testing.T, list func(home string, next func(home string) ([]string, error)) ([]string, error)) {
	prev := stateIDsFunc
	t.Cleanup(func() { stateIDsFunc = prev })
	stateIDsFunc = func(home string) ([]string, error) { return list(home, prev) }
}

// SetReadState has the owed wakes read a session's state file with read until t
// ends. read gets the real reading to go on with.
func SetReadState(t *testing.T, read func(home, id string, next func(home, id string) (observe.UnstickState, error)) (observe.UnstickState, error)) {
	prev := readStateFunc
	t.Cleanup(func() { readStateFunc = prev })
	readStateFunc = func(home, id string) (observe.UnstickState, error) { return read(home, id, prev) }
}

// SetReadTurnEnd has the owed wakes read how a transcript's last turn ended with
// read until t ends.
func SetReadTurnEnd(t *testing.T, read func(path string, refuse ...string) (sources.TurnEnd, error)) {
	prev := readTurnEndFunc
	t.Cleanup(func() { readTurnEndFunc = prev })
	readTurnEndFunc = read
}
