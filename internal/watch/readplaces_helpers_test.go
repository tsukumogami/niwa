package watch

// testReadPlaces is the read list of a sandboxed review at inst, with nothing
// of the machine the test runs on but the top of its file system.
func testReadPlaces(inst string) *ReadPlaces {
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
