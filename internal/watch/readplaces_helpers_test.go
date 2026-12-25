package watch

import (
	"encoding/json"
	"maps"
	"os"
	"strings"
	"testing"
)

// testReadPlaces is the read list of a sandboxed review at inst, with nothing
// of the machine the test runs on but the top of its file system. For an inst
// that isn't on disk it is written out, since the list is built from folders
// that are there.
func testReadPlaces(inst string) *ReadPlaces {
	if _, err := os.Stat(inst); err != nil {
		return &ReadPlaces{Allow: []string{inst}, Refuse: []string{inst + "/.claude/settings.json"}, Closed: []string{"/home"}, Settings: "/no-such-home/settings.json", Guard: guardBinPath()}
	}
	return mustReadPlaces(ReadPlacesInput{Instance: inst, Sandbox: true})
}

// testPlainPlaces is testReadPlaces for a review without the sandbox.
func testPlainPlaces(inst string) *ReadPlaces {
	return mustReadPlaces(ReadPlacesInput{Instance: inst})
}

// testDocumentPlaces is testReadPlaces for a document session.
func testDocumentPlaces(inst string, store KotoStore) *ReadPlaces {
	return mustReadPlaces(ReadPlacesInput{Instance: inst, Store: &store, Plugin: "flow", Sandbox: true})
}

// mustReadPlaces makes the list with a home beside the instance. A settings
// file already there is taken as the one niwa wrote.
func mustReadPlaces(in ReadPlacesInput) *ReadPlaces {
	in.Home, in.WorkspaceRoot = in.Instance+"-home", in.Instance+"-home/ws"
	in.Getenv = func(string) string { return "" }
	if in.Store != nil && in.PluginDir == "" {
		in.PluginDir = in.Instance
	}
	p, err := NewReadPlaces(in)
	if err != nil {
		panic(err)
	}
	if data, err := os.ReadFile(p.Settings); err == nil {
		p.SettingsSum = settingsSum(data)
	}
	return p
}

// putLaunchText writes text as the settings file p names, as if niwa had, and
// returns its path.
func putLaunchText(t *testing.T, p *ReadPlaces, text string) string {
	t.Helper()
	if err := p.WriteLaunchSettings(map[string]any{}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.Settings, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	p.SettingsSum = settingsSum([]byte(text))
	return p.Settings
}

// putLaunchOption is opts with a settings document given as the --settings
// value written to the file p names and its path in the document's place.
func putLaunchOption(t *testing.T, p *ReadPlaces, opts []string) []string {
	t.Helper()
	out := append([]string(nil), opts...)
	for i, o := range out {
		if doc, ok := strings.CutPrefix(o, "--settings="); ok {
			out[i] = "--settings=" + putLaunchText(t, p, doc)
		} else if i > 0 && out[i-1] == "--settings" {
			out[i] = putLaunchText(t, p, o)
		}
	}
	return out
}

// testLaunchEnv is env with the names every session's settings file sets.
func testLaunchEnv(env map[string]any) map[string]any {
	out := map[string]any{AttachmentsOffEnv: "1"}
	maps.Copy(out, env)
	return out
}

// testLaunchText is the settings document niwa launches the session with, env
// as given with what every session's env has added.
func testLaunchText(inst, env string, store *KotoStore, p *ReadPlaces) string {
	doc := maps.Clone(ReviewLaunchSettings(inst, store, p))
	values := map[string]any{}
	if err := json.Unmarshal([]byte(env), &values); err != nil {
		panic(err)
	}
	doc["env"] = testLaunchEnv(values)
	b, err := json.Marshal(doc)
	if err != nil {
		panic(err)
	}
	return string(b)
}
