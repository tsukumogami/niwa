package watch

import (
	"encoding/json"
	"os"
)

// testReadPlaces is the read list of a sandboxed review at inst, with nothing
// of the machine the test runs on but the top of its file system. For an inst
// that isn't on disk it is written out, since the list is built from folders
// that are there.
func testReadPlaces(inst string) *ReadPlaces {
	if _, err := os.Stat(inst); err != nil {
		return &ReadPlaces{Allow: []string{inst}, Refuse: []string{inst + "/.claude/settings.json"}, Closed: []string{"/home"}}
	}
	return mustReadPlaces(ReadPlacesInput{Instance: inst})
}

// testDocumentPlaces is testReadPlaces for a document session.
func testDocumentPlaces(inst string, store KotoStore) *ReadPlaces {
	return mustReadPlaces(ReadPlacesInput{Instance: inst, Store: &store})
}

func mustReadPlaces(in ReadPlacesInput) *ReadPlaces {
	in.Home, in.WorkspaceRoot, in.Sandbox = "/no-such-home", "/no-such-home/ws", true
	in.Getenv = func(string) string { return "" }
	if in.Store != nil && in.PluginDir == "" {
		in.PluginDir = in.Instance
	}
	p, err := NewReadPlaces(in)
	if err != nil {
		panic(err)
	}
	return p
}

// testLaunchDoc is the --settings document niwa launches a review at inst
// with, env as given.
func testLaunchDoc(inst, env string) string {
	doc := ReviewLaunchSettings(inst, true, nil, testReadPlaces(inst))
	doc["env"] = json.RawMessage(env)
	b, err := json.Marshal(doc)
	if err != nil {
		panic(err)
	}
	return string(b)
}
