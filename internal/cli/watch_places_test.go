package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/watch"
)

// testReadPlaces is the read list of a sandboxed review at inst, with nothing
// of the machine the test runs on but the top of its file system. For an inst
// that isn't on disk it is written out, since the list is built from folders
// that are there.
func testReadPlaces(inst string) *watch.ReadPlaces { return testPlaces(inst, true) }

// testPlaces is testReadPlaces for a review with the sandbox or without it.
func testPlaces(inst string, sandbox bool) *watch.ReadPlaces {
	if _, err := os.Stat(inst); err != nil {
		return &watch.ReadPlaces{Allow: []string{inst}, Refuse: []string{inst + "/.claude/settings.json"}, Closed: []string{"/home"}, Settings: "/no-such-home/settings.json", Guard: watch.GuardPath(), Withheld: namesWithheldFromCommands(nil)}
	}
	return mustReadPlaces(watch.ReadPlacesInput{Instance: inst, Sandbox: sandbox})
}

// testDocumentPlaces is testReadPlaces for a document session.
func testDocumentPlaces(inst string, store watch.KotoStore) *watch.ReadPlaces {
	return mustReadPlaces(watch.ReadPlacesInput{Instance: inst, Store: &store, PluginDir: inst, Plugin: "flow", Sandbox: true})
}

// mustReadPlaces makes the list with a home beside the instance. A settings
// file already there is taken as the one niwa wrote.
func mustReadPlaces(in watch.ReadPlacesInput) *watch.ReadPlaces {
	in.Home, in.WorkspaceRoot = in.Instance+"-home", in.Instance+"-home/ws"
	in.Getenv = func(string) string { return "" }
	in.Withheld = namesWithheldFromCommands(nil)
	p, err := watch.NewReadPlaces(in)
	if err != nil {
		panic(err)
	}
	if data, err := os.ReadFile(p.Settings); err == nil {
		sum := sha256.Sum256(data)
		p.SettingsSum = hex.EncodeToString(sum[:])
	}
	p.Closed = slices.DeleteFunc(p.Closed, func(path string) bool { return path == placesLeaveOut })
	return p
}

// testReviewLaunch is the launch of a review with no model credential of its
// own. It writes the settings file places names, as a stage does.
func testReviewLaunch(inst, slug, prompt, model string, sandbox bool, places *watch.ReadPlaces, env launchplan.EnvShape) launchRequest {
	req, err := watchReviewLaunch(inst, slug, prompt, model, sandbox, places, nil, env)
	if err != nil {
		panic(err)
	}
	return req
}

// testDocumentLaunch is testReviewLaunch for a document session.
func testDocumentLaunch(inst, slug, prompt, model, pluginDir string, store watch.KotoStore, places *watch.ReadPlaces, env launchplan.EnvShape) launchRequest {
	req, err := watchDocumentLaunch(inst, slug, prompt, model, pluginDir, store, places, nil, env)
	if err != nil {
		panic(err)
	}
	return req
}

// launchedSettings is the text of the file a niwa watch launch's --settings
// names, or of the one its saved options name.
func launchedSettings(t *testing.T, opts []string) string {
	t.Helper()
	i := slices.Index(opts, "--settings")
	if i < 0 || i+1 >= len(opts) || !filepath.IsAbs(opts[i+1]) {
		t.Fatalf("no settings file is named in %q", opts)
	}
	return string(settingsText(t, opts[i+1]))
}

// settingsText is the settings document a --settings value gives: the text of
// the file it names, or the value itself.
func settingsText(t *testing.T, value string) []byte {
	t.Helper()
	if !filepath.IsAbs(value) {
		return []byte(value)
	}
	data, err := os.ReadFile(value)
	if err != nil {
		t.Fatal(err)
	}
	return data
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
