package niwa_test

import (
	"bytes"
	"context"
	"encoding/gob"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// prepareHere is a fixture this process can call the library on: its
// environment is the fixture's until the test ends, and no agent is above it.
func prepareHere(t *testing.T) (*launchFixture, niwa.PrepareOptions) {
	t.Helper()
	w := newLaunchFixture(t, buildNiwa(t), buildTool(t, "./test/standin/agent"), recordedKind{name: "skips"})
	before := os.Environ()
	set := func(env []string) {
		os.Clearenv()
		for _, kv := range env {
			name, value, _ := strings.Cut(kv, "=")
			must(t, os.Setenv(name, value))
		}
	}
	// The caller key of the fixture's own sessions counts as an agent's.
	set(slices.DeleteFunc(slices.Clone(w.env), func(kv string) bool { return strings.HasPrefix(kv, "NIWA_REAP_KEY=") }))
	t.Cleanup(func() { set(before) })
	t.Cleanup(callerplace.StubAncestry(func() callerplace.AncestryVerdict { return callerplace.AncestryVerdict{} }))
	return w, niwa.PrepareOptions{
		WorkspaceRoot: w.root, NiwaPath: w.niwa, Env: os.Environ(),
		Request: niwa.LaunchRequest{Task: w.task, Name: "Fix It"},
	}
}

// silent calls f and fails the test if it writes to standard output or error.
func silent(t *testing.T, f func()) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "printed")
	file, err := os.Create(path)
	must(t, err)
	defer file.Close()
	stdout, stderr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = file, file
	defer func() { os.Stdout, os.Stderr = stdout, stderr }()
	f()
	if said := contents(t, path); len(said) > 0 {
		t.Errorf("the call printed %q", said)
	}
}

func sameFile(a, b fileState) bool { return a.mode == b.mode && bytes.Equal(a.data, b.data) }

// An instance is made, marked as waiting for a session from the end of the
// call, with hooks that run the niwa the caller named.
func TestPrepareInstance(t *testing.T) {
	w, opts := prepareHere(t)
	end := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
	marked := 0
	clock := launchreg.MarkerClock
	t.Cleanup(func() { launchreg.MarkerClock = clock })
	launchreg.MarkerClock = func() time.Time {
		marked++
		return end.Add(time.Duration(marked-2) * time.Hour)
	}

	var inst *niwa.PreparedInstance
	var err error
	silent(t, func() { inst, err = niwa.PrepareInstance(t.Context(), opts) })
	must(t, err)
	if !regexp.MustCompile(`^work\+fix_it-[0-9a-f]{8}$`).MatchString(inst.Name) || inst.Path != filepath.Join(w.root, inst.Name) {
		t.Errorf("the instance is %q at %q", inst.Name, inst.Path)
	}
	if inst.PermissionMode != "bypassPermissions" || inst.PermissionModeFrom != "workspace" {
		t.Errorf("the mode is %q from %q", inst.PermissionMode, inst.PermissionModeFrom)
	}
	// The fixture's workspace has no remote and isn't trusted.
	if len(inst.Warnings) != 2 || !strings.Contains(inst.Warnings[0], "no git remotes") || !strings.Contains(inst.Warnings[1], "is untrusted in Claude Code") {
		t.Errorf("the call warned %q", inst.Warnings)
	}
	if len(inst.StepFailures) > 0 {
		t.Errorf("the call had the failures %v", inst.StepFailures)
	}
	state, err := workspace.LoadState(inst.Path)
	must(t, err)
	if state.EffectiveLifecycle() != workspace.LifecycleReady || !state.HookNiwa {
		t.Errorf("the state is %+v", state)
	}
	if got := strings.TrimSpace(string(contents(t, filepath.Join(inst.Path, removal.DispatchPendingMarker)))); marked != 2 || got != end.Format(time.RFC3339) {
		t.Errorf("the marker was written %d times and says %s, want 2 and %s", marked, got, end.Format(time.RFC3339))
	}
	link := workspace.HookNiwaLink(w.root, inst.Name)
	if target, err := os.Readlink(link); err != nil || target != w.niwa {
		t.Errorf("the hooks' niwa is %q, %v", target, err)
	}
	if !strings.Contains(string(contents(t, filepath.Join(inst.Path, ".claude", "settings.json"))), link) {
		t.Error("the instance's settings don't name the hooks' link")
	}
	for path, f := range w.files(t) {
		if bytes.Contains(f.data, []byte("first line")) {
			t.Errorf("%s holds the task", path)
		}
	}
}

// A call that is given up once the instance is made removes it and its link.
func TestPrepareInstanceTakesBackWhatItMade(t *testing.T) {
	w, opts := prepareHere(t)
	// The fixture's remotes are on this disk.
	newEnv := removalpass.NewRemovalEnv
	t.Cleanup(func() { removalpass.NewRemovalEnv = newEnv })
	removalpass.NewRemovalEnv = func(root, home, path string) *removal.Env {
		return removal.NewEnv(root, home, path, removal.WithFileRemotes())
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	clock := launchreg.MarkerClock
	t.Cleanup(func() { launchreg.MarkerClock = clock })
	marked := 0
	launchreg.MarkerClock = func() time.Time {
		if marked++; marked == 2 {
			cancel()
		}
		return time.Now()
	}

	var err error
	silent(t, func() { _, err = niwa.PrepareInstance(ctx, opts) })
	if !errors.Is(err, context.Canceled) || marked != 2 {
		t.Errorf("the call gave %v, having marked the instance %d times", err, marked)
	}
	for _, pattern := range []string{filepath.Join(w.root, "work+*"), filepath.Dir(workspace.HookNiwaLink(w.root, "*"))} {
		left, globErr := filepath.Glob(pattern)
		must(t, globErr)
		if len(left) > 0 {
			t.Errorf("the call left %q: %v", left, err)
		}
	}
}

// A variable that differs from the program's own is refused by its name before
// anything is written, and nothing the call takes shows a value or the task.
func TestPrepareInstanceRefuses(t *testing.T) {
	w, opts := prepareHere(t)
	opts.Env = append(opts.Env, "NOT_MENTIONED=planted-value")
	before := w.files(t)
	var err error
	silent(t, func() { _, err = niwa.PrepareInstance(t.Context(), opts) })
	var refused *niwa.Error
	var variable *niwa.VariableError
	if !errors.As(err, &refused) || refused.Reason != "environment-mismatch" || !errors.As(err, &variable) || variable.Name != "NOT_MENTIONED" {
		t.Errorf("the call gave %#v", err)
	}
	if after := w.files(t); !maps.EqualFunc(before, after, sameFile) {
		t.Errorf("the refusal wrote something: %v before, %v after", slices.Sorted(maps.Keys(before)), slices.Sorted(maps.Keys(after)))
	}

	shown := map[string]string{"the error": err.Error()}
	type holder struct{ Value, Pointer any }
	for name, v := range map[string]any{"PrepareOptions": opts, "LaunchRequest": opts.Request} {
		in := holder{v, &opts}
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%d", "%x"} {
			shown[name+" with "+verb] = fmt.Sprintf(verb+verb, v, in)
		}
		asJSON, err := json.Marshal(in)
		must(t, err)
		shown[name+" as JSON"] = string(asJSON)
		asXML, err := xml.Marshal(v)
		must(t, err)
		shown[name+" as XML"] = string(asXML)
		var asGob, logged bytes.Buffer
		must(t, gob.NewEncoder(&asGob).Encode(v))
		shown[name+" as gob"] = asGob.String()
		slog.New(slog.NewTextHandler(&logged, nil)).Info("", "value", v, "holder", in)
		slog.New(slog.NewJSONHandler(&logged, nil)).Info("", "value", v, "holder", in)
		shown[name+" logged"] = logged.String()
	}
	for form, text := range shown {
		if strings.Contains(text, "planted-value") || strings.Contains(text, "first line") {
			t.Errorf("%s shows a value or the task: %s", form, text)
		}
	}
}
