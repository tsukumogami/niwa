package removalpass

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const (
	wakeOriginal = "11111111-1111-4111-8111-111111111111"
	wakeResumed  = "22222222-2222-4222-8222-222222222222"
	wakeOther    = "33333333-3333-4333-8333-333333333333"
)

// wakeRecords is a workspace with one dispatched session, and a home with the
// agent's job folders.
type wakeRecords struct{ root, instance, jobs string }

func newWakeRecords(t *testing.T) wakeRecords {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	prev := CallerRecordsHome
	CallerRecordsHome = func() string { return home }
	t.Cleanup(func() { CallerRecordsHome = prev })
	w := wakeRecords{root, filepath.Join(root, "ws-1"), filepath.Join(home, ".claude", "jobs")}
	writeFile(t, filepath.Join(w.instance, "README"), "")
	writeFile(t, filepath.Join(root, ".niwa", "workspace.toml"), "[workspace]\nname = \"ws\"\n")
	w.mapping(t, workspace.SessionMapping{SessionID: wakeOriginal, InstancePath: w.instance, Origin: workspace.MappingOriginDispatch})
	return w
}

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (w wakeRecords) mappingFile() string {
	return filepath.Join(w.root, workspace.StateDir, "sessions", wakeOriginal+".json")
}

func (w wakeRecords) mapping(t *testing.T, m workspace.SessionMapping) {
	t.Helper()
	if err := workspace.WriteSessionMapping(w.root, m); err != nil {
		t.Fatal(err)
	}
}

func (w wakeRecords) file(folder string) string { return filepath.Join(w.jobs, folder, "state.json") }

func (w wakeRecords) job(t *testing.T, folder, id, resume, cwd string) {
	t.Helper()
	doc, err := json.Marshal(map[string]string{"sessionId": id, "resumeSessionId": resume, "cwd": cwd})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, w.file(folder), string(doc))
}

// A wake goes on when a record is gone, and refuses when the records contradict
// each other or the session's own can't be read. The refusal names the file.
func TestWakeRunningID(t *testing.T) {
	good := func(t *testing.T, w wakeRecords) { w.job(t, "11111111", wakeOriginal, wakeResumed, w.instance) }
	for name, c := range map[string]struct {
		set   func(t *testing.T, w wakeRecords)
		want  string
		names string // the folder or file the refusal has to name
	}{
		"no jobs folder":         {func(*testing.T, wakeRecords) {}, wakeOriginal, ""},
		"a folder with no state": {func(t *testing.T, w wakeRecords) { writeFile(t, filepath.Join(w.jobs, "11111111", "x"), "") }, wakeOriginal, ""},
		"no other id":            {func(t *testing.T, w wakeRecords) { w.job(t, "11111111", wakeOriginal, "", w.instance) }, wakeOriginal, ""},
		"another id":             {good, wakeResumed, ""},
		"another id, and niwa's record is gone": {func(t *testing.T, w wakeRecords) {
			good(t, w)
			if err := os.Remove(w.mappingFile()); err != nil {
				t.Fatal(err)
			}
		}, wakeResumed, ""},
		"another id, and a damaged record of another session": {func(t *testing.T, w wakeRecords) {
			good(t, w)
			writeFile(t, w.file("33333333"), "{")
		}, wakeResumed, ""},
		"only a damaged record of another session":     {func(t *testing.T, w wakeRecords) { writeFile(t, w.file("33333333"), "{") }, wakeOriginal, ""},
		"its own record is damaged":                    {func(t *testing.T, w wakeRecords) { writeFile(t, w.file("11111111"), "{") }, "", "11111111"},
		"a damaged one beside its own, which is there": {func(t *testing.T, w wakeRecords) { good(t, w); writeFile(t, w.file(wakeOriginal), "{") }, wakeResumed, ""},
		"two records with an id each": {func(t *testing.T, w wakeRecords) {
			good(t, w)
			w.job(t, "copy", wakeOriginal, wakeOther, w.instance)
		}, "", "copy"},
		"another session's record names the same id": {func(t *testing.T, w wakeRecords) {
			good(t, w)
			w.job(t, "33333333", wakeOther, wakeResumed, w.instance)
		}, "", "33333333"},
		"what it names is no id": {func(t *testing.T, w wakeRecords) { w.job(t, "11111111", wakeOriginal, "../x", w.instance) }, "", "11111111"},
		"it works elsewhere":     {func(t *testing.T, w wakeRecords) { w.job(t, "11111111", wakeOriginal, wakeResumed, w.root) }, "", "11111111"},
		"niwa's record can't be read": {func(t *testing.T, w wakeRecords) {
			good(t, w)
			writeFile(t, w.mappingFile(), "{")
		}, "", wakeOriginal + ".json"},
		"niwa's record names another instance": {func(t *testing.T, w wakeRecords) {
			good(t, w)
			w.mapping(t, workspace.SessionMapping{SessionID: wakeOriginal, InstancePath: filepath.Join(w.root, "ws-2"), Origin: workspace.MappingOriginDispatch})
		}, "", wakeOriginal + ".json"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWakeRecords(t)
			c.set(t, w)
			got, err := WakeRunningID(wakeOriginal, w.instance, w.root)
			if got != c.want || (err != nil) != (c.names != "") {
				t.Fatalf("WakeRunningID = %q, %v; want %q, error %v", got, err, c.want, c.names != "")
			}
			if err != nil && !strings.Contains(err.Error(), c.names) {
				t.Errorf("the refusal %q doesn't name %s", err, c.names)
			}
		})
	}
}

// A registration is told of each record that names its session, under either id,
// and a damaged one or a missing folder is no obstacle to it.
func TestAgentRecordsNaming(t *testing.T) {
	w := newWakeRecords(t)
	want := func(when string, want ...launchreg.AgentRecord) {
		t.Helper()
		if got, err := AgentRecordsNaming(wakeResumed); err != nil || !slices.Equal(got, want) {
			t.Errorf("%s: %+v, %v; want %+v", when, got, err, want)
		}
	}
	want("no jobs folder")
	w.job(t, "11111111", wakeOriginal, wakeResumed, w.instance)
	w.job(t, "22222222", wakeResumed, "", w.root)
	w.job(t, "33333333", wakeOther, "", w.root)
	writeFile(t, w.file("44444444"), "{")
	want("beside a damaged one", launchreg.AgentRecord{SessionID: wakeOriginal, Cwd: w.instance}, launchreg.AgentRecord{SessionID: wakeResumed, Cwd: w.root})
}
