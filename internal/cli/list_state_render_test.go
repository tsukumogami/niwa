package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// renderList runs the real list command from root and returns its output, in
// text or JSON.
func renderList(t *testing.T, root string, asJSON bool) string {
	t.Helper()
	chdir(t, root)
	var out bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&out)
	prev := listJSON
	listJSON = asJSON
	t.Cleanup(func() { listJSON = prev })
	if err := runList(cmd, nil); err != nil {
		t.Fatalf("runList: %v", err)
	}
	return out.String()
}

// textLine returns the output line that starts with name.
func textLine(t *testing.T, out, name string) string {
	t.Helper()
	for _, l := range strings.Split(out, "\n") {
		if l == name || strings.HasPrefix(l, name+" ") {
			return l
		}
	}
	t.Fatalf("no line for %s in:\n%s", name, out)
	return ""
}

// niwa list shows a half-made instance, a being-made one, and a completed
// create in its text and JSON output: the first two carry the state, and a
// completed create is indistinguishable from an instance made before the
// marker existed.
func TestRunList_RendersCreateStates(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := setupDispatchWorkspace(t)
	half := seedInstance(t, root, "half", 1)
	held := seedInstance(t, root, "held", 2)
	seedInstance(t, root, "legacy", 3)
	made := seedInstance(t, root, "made", 4)
	setLifecycle(t, half, workspace.LifecycleProvisioning)
	setLifecycle(t, held, workspace.LifecycleProvisioning)
	setLifecycle(t, made, workspace.LifecycleReady)

	hold, err := instancelock.Take(held, "create")
	if err != nil {
		t.Fatal(err)
	}
	defer hold()

	text := renderList(t, root, false)
	if got := textLine(t, text, "half"); got != "half (half-made)" {
		t.Errorf("half-made text line = %q", got)
	}
	if got := textLine(t, text, "held"); got != "held (being made)" {
		t.Errorf("being-made text line = %q", got)
	}
	if got := textLine(t, text, "legacy"); got != "legacy" {
		t.Errorf("existing instance text line = %q", got)
	}
	if got := textLine(t, text, "made"); got != "made" {
		t.Errorf("completed create text line = %q, want no label like an existing instance", got)
	}

	var recs []map[string]any
	if err := json.Unmarshal([]byte(renderList(t, root, true)), &recs); err != nil {
		t.Fatalf("list JSON: %v", err)
	}
	byName := map[string]map[string]any{}
	for _, r := range recs {
		byName[r["name"].(string)] = r
	}
	for name, want := range map[string]string{"half": "half-made", "held": "being-made"} {
		if got, _ := byName[name]["state"].(string); got != want {
			t.Errorf("%s JSON state = %q, want %q", name, got, want)
		}
	}
	for _, name := range []string{"legacy", "made"} {
		if _, has := byName[name]["state"]; has {
			t.Errorf("%s JSON carries a state: %v", name, byName[name]["state"])
		}
	}
	// Same keys: a completed create's record has the shape of an existing one.
	for k := range byName["legacy"] {
		if _, ok := byName["made"][k]; !ok {
			t.Errorf("completed create's JSON lacks key %q that an existing instance has", k)
		}
	}
	for k := range byName["made"] {
		if _, ok := byName["legacy"][k]; !ok {
			t.Errorf("completed create's JSON has key %q that an existing instance lacks", k)
		}
	}
}

// A directory with clones and no marker is not an instance: niwa list shows
// nothing for it, in text or JSON.
func TestRunList_OmitsADirectoryWithNoMarker(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := setupDispatchWorkspace(t)
	seedInstance(t, root, "real", 1)
	if err := os.MkdirAll(filepath.Join(root, "markerless", "app", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}

	if text := renderList(t, root, false); strings.Contains(text, "markerless") || !strings.Contains(text, "real") {
		t.Errorf("text list = %q, want real and not markerless", text)
	}
	if js := renderList(t, root, true); strings.Contains(js, "markerless") || !strings.Contains(js, `"real"`) {
		t.Errorf("JSON list = %q, want real and not markerless", js)
	}
}
