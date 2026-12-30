package niwa_test

import (
	"bytes"
	"context"
	"encoding/gob"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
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
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// prepareHere is a fixture this process can call the library on: until the
// test ends its environment is the fixture's, no agent is above it, and it runs
// in the fixture's folder, since the checkout can be in an instance of niwa's.
func prepareHere(t *testing.T) (*launchFixture, niwa.PrepareOptions) {
	t.Helper()
	return prepareKind(t, recordedKind{name: "skips"})
}

// prepareKind is prepareHere on a workspace of kind.
func prepareKind(t *testing.T, kind recordedKind) (*launchFixture, niwa.PrepareOptions) {
	t.Helper()
	w := newLaunchFixture(t, buildNiwa(t), buildStandIn(t), kind)
	t.Chdir(w.base)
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

// silent calls f and fails the test if it writes to standard output or error,
// or leaves this process's environment or working folder changed.
func silent(t *testing.T, f func()) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "printed")
	file, err := os.Create(path)
	must(t, err)
	// A caller compares the files of its fixture, and this is among them.
	defer os.Remove(path)
	defer file.Close()
	where := func() []string {
		dir, err := os.Getwd()
		must(t, err)
		return append(os.Environ(), dir)
	}
	stdout, stderr, before := os.Stdout, os.Stderr, where()
	os.Stdout, os.Stderr = file, file
	func() {
		defer func() { os.Stdout, os.Stderr = stdout, stderr }()
		f()
	}()
	if !slices.Equal(before, where()) {
		t.Error("the call changed the process's environment or its working folder")
	}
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
	onMarker(t, func() time.Time {
		marked++
		return end.Add(time.Duration(marked-2) * time.Hour)
	})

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
	fileRemotes(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	marked := 0
	onMarker(t, func() time.Time {
		if marked++; marked == 2 {
			cancel()
		}
		return time.Now()
	})

	var err error
	silent(t, func() { _, err = niwa.PrepareInstance(ctx, opts) })
	if !errors.Is(err, context.Canceled) || marked != 2 {
		t.Errorf("the call gave %v, having marked the instance %d times", err, marked)
	}
	if left := append(w.instances(t), w.links(t)...); len(left) > 0 {
		t.Errorf("the call left %q: %v", left, err)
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

// fileRemotes lets the removal rule read the fixture's repositories, which are
// on this disk, until the test ends.
func fileRemotes(t *testing.T) {
	t.Helper()
	newEnv := removalpass.NewRemovalEnv
	t.Cleanup(func() { removalpass.NewRemovalEnv = newEnv })
	removalpass.NewRemovalEnv = func(root, home, path string, opts ...removal.EnvOption) *removal.Env {
		return removal.NewEnv(root, home, path, append(opts, removal.WithFileRemotes())...)
	}
}

// onMarker sets the clock the pending marker is written by until the test
// ends. A create asks it twice: first and last.
func onMarker(t *testing.T, clock func() time.Time) {
	t.Helper()
	before := launchreg.MarkerClock
	t.Cleanup(func() { launchreg.MarkerClock = before })
	launchreg.MarkerClock = clock
}

// The hooks' niwa can be reached as a package manager and the system lay links:
// one into another folder, one in the place of a folder, through folders their
// group can write to and below one like the system's folder for temporary files.
// Its group can write to the file too, and root owns one of the folders.
func TestPrepareInstanceTakesALinkedNiwa(t *testing.T) {
	fileRemotes(t)
	w, opts := prepareHere(t)
	w.write(t, "store/niwa-1/bin/niwa", "#!/bin/sh\n", 0o755)
	must(t, os.Chmod(filepath.Join(w.base, "store", "niwa-1", "bin"), 0o775))
	must(t, os.Chmod(filepath.Join(w.base, "store", "niwa-1", "bin", "niwa"), 0o775))
	defer niwa.StubOwner(0, filepath.Join(w.base, "store"))()
	must(t, os.Symlink("niwa-1", filepath.Join(w.base, "store", "current")))
	linked := filepath.Join(w.base, "shared", "bin")
	must(t, os.MkdirAll(linked, 0o775))
	must(t, os.Chmod(linked, 0o775))
	must(t, os.Chmod(filepath.Dir(linked), 0o777|os.ModeSticky))
	must(t, os.Symlink("../../store/current/bin/niwa", filepath.Join(linked, "niwa")))
	opts.NiwaPath = filepath.Join(linked, "niwa")
	inst, err := niwa.PrepareInstance(t.Context(), opts)
	must(t, err)
	if target, err := os.Readlink(workspace.HookNiwaLink(w.root, inst.Name)); err != nil || target != opts.NiwaPath {
		t.Errorf("the hooks' niwa is %q, %v", target, err)
	}
}

// instances is the instance folders in the workspace, and links the folders of
// the links their hooks run, one for each instance and of its name.
func (w *launchFixture) instances(t *testing.T) []string {
	t.Helper()
	found, err := filepath.Glob(filepath.Join(w.root, "work+*"))
	must(t, err)
	return found
}

func (w *launchFixture) links(t *testing.T) []string {
	t.Helper()
	found, err := filepath.Glob(filepath.Dir(workspace.HookNiwaLink(w.root, "*")))
	must(t, err)
	return found
}

// clear removes every instance and its link.
func (w *launchFixture) clear(t *testing.T) {
	t.Helper()
	for _, path := range append(w.instances(t), w.links(t)...) {
		must(t, os.RemoveAll(path))
	}
}

// setup gives the workspace's repository a setup script that runs in the clone
// with i set to the instance's folder.
func (w *launchFixture) setup(t *testing.T, script string) {
	t.Helper()
	w.app(t, map[string]string{"README.md": "app\n", "scripts/setup/01-ready.sh": "#!/bin/sh\ni=$(cd \"$PWD/../..\" && pwd)\n" + script})
}

// app replaces the workspace's repository with one that holds files.
func (w *launchFixture) app(t *testing.T, files map[string]string) {
	t.Helper()
	must(t, os.RemoveAll(filepath.Join(w.base, "app.git")))
	w.repository(t, "app", files)
}

// pass runs a removal pass on the workspace as one at that time would, and
// returns what it said.
func (w *launchFixture) pass(t *testing.T, at time.Time) string {
	t.Helper()
	jobs := filepath.Join(w.home, ".claude", "jobs")
	must(t, os.MkdirAll(jobs, 0o700))
	var out bytes.Buffer
	_, err := removalpass.Run(t.Context(), w.root, removalpass.PassActAll, removalpass.PassScope{
		JobsDir: jobs, Now: at, Out: &out, Grace: &sessionlist.GraceWarning{Out: &out},
	})
	must(t, err)
	return out.String()
}

func isThere(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// eventually waits for path to be there.
func eventually(t *testing.T, path string) {
	t.Helper()
	for deadline := time.Now().Add(time.Minute); !isThere(path); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%s never appeared", path)
		}
	}
}

// reasonOf is the reason of an error of PrepareInstance, which has to be a
// *niwa.Error with a reason its documentation names.
func reasonOf(t *testing.T, err error) string {
	t.Helper()
	var e *niwa.Error
	if !errors.As(err, &e) {
		t.Fatalf("the call gave %v, want a *niwa.Error", err)
	}
	if !slices.Contains(documentedReasons(t), e.Reason) {
		t.Errorf("the call gave the reason %s, which its documentation doesn't name", e.Reason)
	}
	return e.Reason
}

// documentedReasons is the reasons in the documentation of PrepareInstance,
// sorted.
func documentedReasons(t *testing.T) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(niwa.Checkout, "prepare.go"), nil, parser.ParseComments|parser.SkipObjectResolution)
	must(t, err)
	for _, d := range f.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok && fn.Name.Name == "PrepareInstance" {
			_, list, _ := strings.Cut(fn.Doc.Text(), "reasons of its error are")
			list, _, _ = strings.Cut(list, ".\n")
			list = regexp.MustCompile(`\([^)]*\)`).ReplaceAllString(list, ",")
			var reasons []string
			for _, r := range regexp.MustCompile(`,|\band\b`).Split(list, -1) {
				if r = strings.TrimSpace(r); r != "" {
					reasons = append(reasons, r)
				}
			}
			slices.Sort(reasons)
			return reasons
		}
	}
	t.Fatal("no function PrepareInstance")
	return nil
}
