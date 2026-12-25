package cli

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/tsukumogami/niwa/internal/watch"
)

// testReadPlaces is the read list of a sandboxed review at inst, with nothing
// of the machine the test runs on but the top of its file system. For an inst
// that isn't on disk it is written out, since the list is built from folders
// that are there.
func testReadPlaces(inst string) *watch.ReadPlaces {
	if _, err := os.Stat(inst); err != nil {
		return &watch.ReadPlaces{Allow: []string{inst}, Refuse: []string{inst + "/.claude/settings.json"}, Closed: []string{"/home"}}
	}
	return mustReadPlaces(watch.ReadPlacesInput{Instance: inst})
}

// testDocumentPlaces is testReadPlaces for a document session.
func testDocumentPlaces(inst string, store watch.KotoStore) *watch.ReadPlaces {
	return mustReadPlaces(watch.ReadPlacesInput{Instance: inst, Store: &store, PluginDir: inst})
}

func mustReadPlaces(in watch.ReadPlacesInput) *watch.ReadPlaces {
	in.Home, in.WorkspaceRoot, in.Sandbox = "/no-such-home", "/no-such-home/ws", true
	in.Getenv = func(string) string { return "" }
	p, err := watch.NewReadPlaces(in)
	if err != nil {
		panic(err)
	}
	p.Closed = slices.DeleteFunc(p.Closed, func(path string) bool { return path == placesLeaveOut })
	return p
}

// placesLeaveOut is an entry at the top of the file system the lists above
// leave out, as if it came after the session was staged (stageWithoutTop).
var placesLeaveOut string

func stageWithoutTop(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); err != nil {
		t.Skipf("this machine has no %s for the list to miss", path)
	}
	placesLeaveOut = path
	t.Cleanup(func() { placesLeaveOut = "" })
}

// recordedPlaces is the read list the staged record for the instance at inst
// holds, or testReadPlaces where no record names it.
func recordedPlaces(t *testing.T, inst string) *watch.ReadPlaces {
	t.Helper()
	root := filepath.Dir(inst)
	handles, err := watch.ListStagedHandles(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range handles {
		rec, err := watch.LoadStagedRecord(root, h)
		if err != nil {
			t.Fatal(err)
		}
		if rec.InstancePath == inst {
			return rec.ReadPlaces
		}
	}
	return testReadPlaces(inst)
}
