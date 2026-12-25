package niwa_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tsukumogami/niwa"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
)

// nameSuffix is the random end of a session's name.
var nameSuffix = regexp.MustCompile(`\b([a-z0-9_]+)-[0-9a-f]{8}\b`)

// setEnviron makes env this process's whole environment until the test ends.
func setEnviron(t *testing.T, env []string) {
	t.Helper()
	before := os.Environ()
	set := func(env []string) {
		os.Clearenv()
		for _, kv := range env {
			name, value, _ := strings.Cut(kv, "=")
			must(t, os.Setenv(name, value))
		}
	}
	set(env)
	t.Cleanup(func() { set(before) })
}

// launchHere is a fixture this process can call the library on: its
// environment is the fixture's.
func launchHere(t *testing.T, kind recordedKind) *launchFixture {
	t.Helper()
	p := launchPrograms(t)
	w := newLaunchFixture(t, p.niwa, p.agent, kind)
	setEnviron(t, w.env)
	return w
}

// options is what a program asks for on w, with nothing wrong in it.
func (w *launchFixture) options() niwa.PrepareOptions {
	return niwa.PrepareOptions{
		WorkspaceRoot: w.root, NiwaPath: w.niwa, Shell: theShell,
		Env: slices.DeleteFunc(os.Environ(), func(kv string) bool {
			return strings.HasPrefix(kv, "OTEL_RESOURCE_ATTRIBUTES=")
		}),
		Request: niwa.LaunchRequest{Task: w.task},
	}
}

var example = niwa.Holder{Program: "example-host", CopyID: "copy-1"}

func (w *launchFixture) prepare(t *testing.T) *niwa.PreparedInstance {
	t.Helper()
	inst, err := niwa.PrepareInstance(t.Context(), w.options())
	must(t, err)
	return inst
}

// fileRemotes lets the removal rule read the fixture's repositories, which are
// on this disk, until the function it returns is called.
func fileRemotes() func() {
	newEnv := removalpass.NewRemovalEnv
	removalpass.NewRemovalEnv = func(root, home, path string) *removal.Env {
		return removal.NewEnv(root, home, path, removal.WithFileRemotes())
	}
	return func() { removalpass.NewRemovalEnv = newEnv }
}

// pass runs a removal pass on the workspace as one after so much time would.
func (w *launchFixture) pass(t *testing.T, after time.Duration) string {
	t.Helper()
	setEnviron(t, w.env)
	jobs := filepath.Join(w.home, ".claude", "jobs")
	must(t, os.MkdirAll(jobs, 0o700))
	defer fileRemotes()()
	var out bytes.Buffer
	_, err := removalpass.Run(t.Context(), w.root, removalpass.PassActAll, removalpass.PassScope{
		JobsDir: jobs, Now: time.Now().Add(after),
		Out: &out, Grace: &sessionlist.GraceWarning{Out: &out},
	})
	must(t, err)
	return out.String()
}

// instances is the instance folders in the workspace.
func (w *launchFixture) instances(t *testing.T) []string {
	t.Helper()
	found, err := filepath.Glob(filepath.Join(w.root, "work+*"))
	must(t, err)
	return found
}

func isThere(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// reasonOf is the reason of an error of the named call, which has to be a
// *niwa.Error whose reason the call's documentation names.
func reasonOf(t *testing.T, call string, err error) string {
	t.Helper()
	var e *niwa.Error
	if !errors.As(err, &e) {
		t.Fatalf("%s gave %v, want a *niwa.Error", call, err)
	}
	if !slices.Contains(documentedReasons(t, call), e.Reason) {
		t.Errorf("%s gave the reason %s, which its documentation doesn't name", call, e.Reason)
	}
	return e.Reason
}

// documentedReasons is the words of the reason list in a call's documentation.
func documentedReasons(t *testing.T, call string) []string {
	t.Helper()
	for path := range parseDir(t, ".", false) {
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ParseComments|parser.SkipObjectResolution)
		must(t, err)
		for _, d := range f.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Name.Name == call {
				_, reasons, ok := strings.Cut(fn.Doc.Text(), "reasons of its error are")
				if !ok {
					t.Fatalf("the documentation of %s doesn't list its reasons", call)
				}
				return strings.FieldsFunc(reasons, func(r rune) bool { return !strings.ContainsRune("abcdefghijklmnopqrstuvwxyz-", r) })
			}
		}
	}
	t.Fatalf("no function %s", call)
	return nil
}

// Each request prepare can't take is refused with its own reason before
// anything is written, and the same request put right is accepted.
func TestPrepareRefuses(t *testing.T) {
	type change func(t *testing.T, w *launchFixture, o *niwa.PrepareOptions)
	ask := func(f func(r *niwa.LaunchRequest)) change {
		return func(_ *testing.T, _ *launchFixture, o *niwa.PrepareOptions) { f(&o.Request) }
	}
	without := func(name string) change {
		return func(_ *testing.T, _ *launchFixture, o *niwa.PrepareOptions) {
			o.Env = slices.DeleteFunc(o.Env, func(kv string) bool { return strings.HasPrefix(kv, name+"=") })
		}
	}
	niwaAt := func(name string, mode fs.FileMode) change {
		return func(t *testing.T, w *launchFixture, o *niwa.PrepareOptions) {
			w.write(t, name, "#!/bin/sh\n", mode)
			o.NiwaPath = filepath.Join(w.base, name)
		}
	}
	configured := func(text string) change {
		return func(t *testing.T, w *launchFixture, _ *niwa.PrepareOptions) {
			w.write(t, "work/.niwa/workspace.toml", text, 0o644)
		}
	}
	yes := true
	for _, c := range []struct {
		name, reason string
		change       change
	}{
		{"no niwa path", "niwa-path-missing", func(_ *testing.T, _ *launchFixture, o *niwa.PrepareOptions) { o.NiwaPath = "" }},
		{"a relative niwa path", "niwa-path-invalid", func(_ *testing.T, _ *launchFixture, o *niwa.PrepareOptions) { o.NiwaPath = "niwa" }},
		{"a niwa that isn't there", "niwa-path-invalid", func(_ *testing.T, w *launchFixture, o *niwa.PrepareOptions) {
			o.NiwaPath = filepath.Join(w.base, "nothing")
		}},
		{"a niwa that can't run", "niwa-path-invalid", niwaAt("other/niwa", 0o644)},
		{"a niwa path with a quote", "niwa-path-invalid", niwaAt("it's/niwa", 0o755)},
		{"a niwa anyone can replace", "niwa-path-invalid", func(t *testing.T, w *launchFixture, o *niwa.PrepareOptions) {
			niwaAt("open/niwa", 0o755)(t, w, o)
			must(t, os.Chmod(filepath.Join(w.base, "open"), 0o777))
		}},
		{"a root with a quote", "request-invalid", func(t *testing.T, w *launchFixture, o *niwa.PrepareOptions) {
			w.write(t, "it's/.niwa/workspace.toml", w.workspace(), 0o644)
			o.WorkspaceRoot = filepath.Join(w.base, "it's")
		}},
		{"a root with a control character", "request-invalid", func(t *testing.T, w *launchFixture, o *niwa.PrepareOptions) {
			w.write(t, "a\tb/.niwa/workspace.toml", w.workspace(), 0o644)
			o.WorkspaceRoot = filepath.Join(w.base, "a\tb")
		}},
		{"a relative root", "request-invalid", func(_ *testing.T, _ *launchFixture, o *niwa.PrepareOptions) { o.WorkspaceRoot = "work" }},
		{"a root that isn't there", "folder-missing", func(_ *testing.T, w *launchFixture, o *niwa.PrepareOptions) {
			o.WorkspaceRoot = filepath.Join(w.base, "nothing")
		}},
		{"a folder with no configuration", "not-workspace-root", func(_ *testing.T, w *launchFixture, o *niwa.PrepareOptions) { o.WorkspaceRoot = w.home }},
		{"a configuration that doesn't parse", "config-syntax", configured("[workspace\n")},
		{"a configuration niwa refuses", "config-invalid", configured("[workspace]\nname = \"../up\"\n")},
		// Neither parses, so the reason shows that niwa checks its limits first.
		{"a configuration nested too deeply", "config-invalid", configured("a = " + strings.Repeat("[", 64))},
		{"a configuration that is too large", "config-invalid", configured("[workspace\n#" + strings.Repeat("x", 16<<20))},
		{"a machine's configuration that doesn't parse", "global-config-invalid", func(t *testing.T, w *launchFixture, _ *niwa.PrepareOptions) {
			w.write(t, "home/.config/niwa/config.toml", "[global\n", 0o600)
		}},
		{"a full disk", "disk-floor", func(t *testing.T, w *launchFixture, _ *niwa.PrepareOptions) {
			w.write(t, "home/.config/niwa/config.toml", "[global.admission]\ndisk_floor_gib = 1000000000\n", 0o600)
		}},
		{"no Claude Code on the PATH", "claude-not-found", func(t *testing.T, w *launchFixture, o *niwa.PrepareOptions) {
			must(t, os.Remove(filepath.Join(w.bin, "claude")))
		}},
		{"a level", "authority-unsupported", ask(func(r *niwa.LaunchRequest) { r.Authority.Level = "strict" })},
		{"a grant", "authority-unsupported", ask(func(r *niwa.LaunchRequest) { r.Authority.Grants = []string{"close-issue"} })},
		{"the mode auto", "permission-mode-unsupported", ask(func(r *niwa.LaunchRequest) { r.PermissionMode = "auto" })},
		{"a mode nobody knows", "request-invalid", ask(func(r *niwa.LaunchRequest) { r.PermissionMode = "yolo" })},
		{"a mode looser than the machine's", "permission-mode-too-loose", func(t *testing.T, w *launchFixture, o *niwa.PrepareOptions) {
			w.writeMachine(t, "dispatch_permission_mode = \"acceptEdits\"\n")
			o.Request.PermissionMode = "bypassPermissions"
		}},
		{"no mode where the machine says auto", "permission-mode-unsupported", func(t *testing.T, w *launchFixture, _ *niwa.PrepareOptions) {
			w.writeMachine(t, "dispatch_permission_mode = \"auto\"\n")
		}},
		{"any mode where the machine says dontAsk", "permission-mode-unsupported", func(t *testing.T, w *launchFixture, o *niwa.PrepareOptions) {
			w.writeMachine(t, "dispatch_permission_mode = \"dontAsk\"\n")
			o.Request.PermissionMode = "plan"
		}},
		{"a variable with another value", "environment-mismatch", func(_ *testing.T, _ *launchFixture, o *niwa.PrepareOptions) {
			o.Env = append(slices.Clone(o.Env), "NOT_MENTIONED=planted-other")
		}},
		{"a variable only the session has", "environment-mismatch", func(_ *testing.T, _ *launchFixture, o *niwa.PrepareOptions) {
			o.Env = append(slices.Clone(o.Env), "CLAUDE_CONFIG_DIR=/planted-other")
		}},
		{"a home only the program has", "environment-mismatch", without("HOME")},
		{"an entry with no name", "request-invalid", func(_ *testing.T, _ *launchFixture, o *niwa.PrepareOptions) {
			o.Env = append(slices.Clone(o.Env), "planted-other")
		}},
		{"telemetry attributes", "request-invalid", func(_ *testing.T, _ *launchFixture, o *niwa.PrepareOptions) { o.Env = os.Environ() }},
		{"a relative shell", "request-invalid", func(_ *testing.T, _ *launchFixture, o *niwa.PrepareOptions) { o.Shell = "sh" }},
		{"plugin folders", "request-invalid", func(_ *testing.T, w *launchFixture, o *niwa.PrepareOptions) {
			o.PluginDirs = []string{filepath.Join(w.base, "carried")}
		}},
		{"a purpose", "request-invalid", ask(func(r *niwa.LaunchRequest) { r.Purpose = "evaluation" })},
		{"a skill", "request-invalid", ask(func(r *niwa.LaunchRequest) { r.Skill = "demo:check" })},
		{"a brief", "request-invalid", ask(func(r *niwa.LaunchRequest) { r.Brief = "brief" })},
		{"a profile", "request-invalid", ask(func(r *niwa.LaunchRequest) { r.Profile = "narrow" })},
		{"interactive", "request-invalid", ask(func(r *niwa.LaunchRequest) { r.Interactive = true })},
		{"accepting messages", "request-invalid", ask(func(r *niwa.LaunchRequest) { r.AcceptMessages = &yes })},
		{"a model that is a flag", "request-invalid", ask(func(r *niwa.LaunchRequest) { r.Model = "--model" })},
		{"a model that is a flag after a space", "request-invalid", ask(func(r *niwa.LaunchRequest) { r.Model = " -x" })},
		{"a model of two words", "request-invalid", ask(func(r *niwa.LaunchRequest) { r.Model = "opus latest" })},
		{"a model too long to resume", "request-invalid", ask(func(r *niwa.LaunchRequest) { r.Model = strings.Repeat("m", 129) })},
		{"a machine's configuration nested too deeply", "global-config-invalid", func(t *testing.T, w *launchFixture, _ *niwa.PrepareOptions) {
			w.write(t, "home/.config/niwa/config.toml", "a = "+strings.Repeat("[", 64)+strings.Repeat("]", 64)+"\n", 0o600)
		}},
		{"a machine's model of two words", "global-config-invalid", func(t *testing.T, w *launchFixture, _ *niwa.PrepareOptions) {
			w.writeMachine(t, "dispatch_model = \"opus latest\"\n")
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := launchHere(t, recordedKind{name: "skips"})
			o := w.options()
			c.change(t, w, &o)
			before := w.files(t)
			var inst *niwa.PreparedInstance
			var err error
			quietly(t, func() { inst, err = niwa.PrepareInstance(t.Context(), o) })
			if inst != nil || err == nil {
				t.Fatalf("prepare accepted it: %v", inst)
			}
			if reason := reasonOf(t, "PrepareInstance", err); reason != c.reason {
				t.Errorf("the reason is %s, want %s: %v", reason, c.reason, err)
			}
			if after := w.files(t); !maps.EqualFunc(before, after, func(a, b fileState) bool { return a.mode == b.mode && bytes.Equal(a.data, b.data) }) {
				t.Errorf("the refusal wrote something: %v before, %v after", slices.Sorted(maps.Keys(before)), slices.Sorted(maps.Keys(after)))
			}
			for _, planted := range []string{"planted-other", "first line", "recorded"} {
				if strings.Contains(err.Error(), planted) {
					t.Errorf("the message holds a variable's value or the task: %v", err)
				}
			}
			switch c.reason {
			case "disk-floor":
				var low *niwa.LowDiskError
				if !errors.As(err, &low) || low.AvailableBytes == 0 || low.NeededBytes != 1000000000<<30 || low.Path == "" {
					t.Errorf("the amounts are %+v", low)
				}
			case "environment-mismatch":
				var v *niwa.VariableError
				if !errors.As(err, &v) || !strings.Contains(err.Error(), v.Name) || v.Name == "" {
					t.Errorf("the variable is %+v", v)
				}
			case "permission-mode-unsupported", "permission-mode-too-loose":
				want := map[string][]string{
					"the mode auto":                           {"plan", "default", "acceptEdits", "bypassPermissions"},
					"a mode looser than the machine's":        {"plan", "default", "acceptEdits"},
					"no mode where the machine says auto":     {"plan", "default"},
					"any mode where the machine says dontAsk": nil,
				}
				var m *niwa.PermissionModeError
				if !errors.As(err, &m) || !slices.Equal(m.Allowed, want[c.name]) {
					t.Errorf("the modes a request may name are %+v, want %q", m, want[c.name])
				}
			}
		})
	}
	t.Run("nothing wrong", func(t *testing.T) {
		w := launchHere(t, recordedKind{name: "skips"})
		if inst := w.prepare(t); !isThere(inst.Path) {
			t.Error("prepare returned an instance that isn't there")
		}
		// A person's variables they may set only on their own side.
		w = launchHere(t, recordedKind{name: "auto", machine: "dispatch_permission_mode = \"auto\"\n"})
		for _, mode := range []string{"plan", "default"} {
			o := w.options()
			o.Request.PermissionMode = mode
			_, err := niwa.PrepareInstance(t.Context(), o)
			must(t, err)
		}
	})
}

// quietly runs f, and fails the test when it printed anything or left this
// process's environment or working folder changed.
func quietly(t *testing.T, f func()) {
	t.Helper()
	out, err := os.CreateTemp(t.TempDir(), "printed")
	must(t, err)
	// A caller may compare the files under its own temporary folder.
	defer os.Remove(out.Name())
	defer out.Close()
	env, dir := os.Environ(), workingFolder(t)
	stdout, stderr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = out, out
	func() {
		defer func() { os.Stdout, os.Stderr = stdout, stderr }()
		f()
	}()
	if printed := contents(t, out.Name()); len(printed) > 0 {
		t.Errorf("a call printed\n%s", printed)
	}
	if !slices.Equal(env, os.Environ()) || dir != workingFolder(t) {
		t.Error("a call changed the process's environment or working folder")
	}
}

func workingFolder(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	must(t, err)
	return dir
}

// setup gives the workspace's repository a setup script.
func (w *launchFixture) setup(t *testing.T, script string) {
	t.Helper()
	must(t, os.RemoveAll(filepath.Join(w.base, "app.git")))
	w.repository(t, "app", map[string]string{"README.md": "app\n", "scripts/setup/01-ready.sh": "#!/bin/sh\n" + script})
}

// A create that fails, wherever it does, leaves no folder, no link and no
// trust entry, and one whose setup script fails leaves the instance and says
// so. What a program printed is in no message.
func TestPrepareFailures(t *testing.T) {
	const instance = `$(cd "$PWD/../.." && pwd)`
	for _, c := range []struct {
		name  string
		setup func(t *testing.T, w *launchFixture)
		step  bool // a child process failed
	}{
		{"cloning", func(t *testing.T, w *launchFixture) {
			must(t, os.RemoveAll(filepath.Join(w.base, "app.git")))
		}, true},
		{"writing settings", func(t *testing.T, w *launchFixture) {
			must(t, os.RemoveAll(filepath.Join(w.base, "app.git")))
			w.repository(t, "app", map[string]string{".claude": "a file where niwa's folder goes\n"})
		}, false},
		{"saving the state", func(t *testing.T, w *launchFixture) {
			w.setup(t, "i="+instance+"; rm \"$i/.niwa/instance.json\" && mkdir -p \"$i/.niwa/instance.json/full\"\n")
		}, false},
		{"delivering niwa's plugin", func(t *testing.T, w *launchFixture) {
			w.write(t, "work/.niwa/taken.txt", "a file where the skills folder goes\n", 0o644)
			config := string(contents(t, filepath.Join(w.root, ".niwa", "workspace.toml")))
			w.write(t, "work/.niwa/workspace.toml", config+"\n[instance.files]\n\"taken.txt\" = \".codex/skills\"\n", 0o644)
		}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := launchHere(t, recordedKind{name: "skips"})
			config := strings.Replace(w.workspace(), "[claude]\n", "[claude]\ntrust_instances = true\n", 1)
			w.write(t, "work/.niwa/workspace.toml", config, 0o644)
			w.write(t, "home/.claude.json", "{}\n", 0o600)
			// The same workspace, before it's broken, gives an instance and an
			// entry for it.
			kept := w.prepare(t)
			trusted := func() []string {
				var doc struct {
					Projects map[string]any `json:"projects"`
				}
				must(t, json.Unmarshal(contents(t, filepath.Join(w.home, ".claude.json")), &doc))
				return slices.Sorted(maps.Keys(doc.Projects))
			}
			before := trusted()
			if !slices.Contains(before, kept.Path) {
				t.Fatalf("an instance that was made isn't trusted: %q", before)
			}

			c.setup(t, w)
			var err error
			quietly(t, func() { _, err = niwa.PrepareInstance(t.Context(), w.options()) })
			if reason := reasonOf(t, "PrepareInstance", err); reason != "failed" {
				t.Errorf("the reason is %s: %v", reason, err)
			}
			t.Logf("the error: %v", err)
			if got := w.instances(t); !slices.Equal(got, []string{kept.Path}) {
				t.Errorf("the workspace has the instances %q, want only %s", got, kept.Path)
			}
			if links, _ := os.ReadDir(filepath.Join(w.root, ".niwa-launch", "hook-niwa")); len(links) != 1 {
				t.Errorf("the links %v are left", links)
			}
			if after := trusted(); !slices.Equal(before, after) {
				t.Errorf("Claude Code's trust entries went from %q to %q", before, after)
			}
			var step *niwa.StepError
			if errors.As(err, &step) != c.step {
				t.Fatalf("the error has a failed child process: %v", step)
			}
			if c.step {
				if step.Step == "" || step.Program != "git" || step.ExitStatus <= 0 || step.Output() == "" {
					t.Errorf("the step is %+v, and it printed %q", step, step.Output())
				}
				if !strings.Contains(err.Error(), step.Program) {
					t.Errorf("the message doesn't name the program: %v", err)
				}
				leavesOut(t, err, "does not appear to be")
				leavesOut(t, step, "does not appear to be")
				if !strings.Contains(step.Output(), "does not appear to be") {
					t.Errorf("git's output has changed, and this test looks for a text it doesn't have: %q", step.Output())
				}
			}
		})
	}

	t.Run("a setup script", func(t *testing.T) {
		w := launchHere(t, recordedKind{name: "skips"})
		w.setup(t, "echo planted-output; echo planted-output >&2; exit 7\n")
		var inst *niwa.PreparedInstance
		var err error
		quietly(t, func() { inst, err = niwa.PrepareInstance(t.Context(), w.options()) })
		must(t, err)
		if !isThere(inst.Path) || len(inst.StepFailures) != 1 {
			t.Fatalf("the instance is there: %v, with the failures %v", isThere(inst.Path), inst.StepFailures)
		}
		f := inst.StepFailures[0]
		if f.ExitStatus != 7 || !strings.Contains(f.Step+f.Program, "01-ready.sh") || strings.Count(f.Output(), "planted-output") != 2 {
			t.Errorf("the failure is %+v with the output %q", f, f.Output())
		}
		if !slices.ContainsFunc(inst.Warnings, func(w string) bool { return strings.Contains(w, "01-ready.sh") }) {
			t.Errorf("no warning names the script: %q", inst.Warnings)
		}
		leavesOut(t, f, "planted-output")
		leavesOut(t, inst, "planted-output")
		leavesOut(t, *inst, "planted-output")
	})
}

// A prepare that fails after its create takes the instance back, unless a setup
// script left work in it. Then the folder and its marker stay, the error says
// so, and a pass past the wait judges the folder as it does any prepared one.
func TestPrepareFailsAfterItsCreate(t *testing.T) {
	defer fileRemotes()()
	const git = "/usr/bin/git -c user.name=a -c user.email=a@example.com "
	for _, c := range []struct{ name, script, kept string }{
		{"nothing to keep", "exit 0\n", ""},
		{"a commit only the clone has", "echo mine > new.go\n" + git + "add new.go\n" + git + "commit --quiet -m work\n", "all/app: commits the clone URL does not show"},
		{"a file of someone's", "echo mine > notes.txt\n", "all/app: untracked files: notes.txt"},
	} {
		t.Run(c.name, func(t *testing.T) {
			// The program's launch can't be given a plugin no marketplace has,
			// and that shows only once the instance is there.
			w := launchHere(t, recordedKind{name: "asks", asks: true})
			w.setup(t, c.script)
			config := strings.Replace(w.workspace(), `plugins = ["demo@market"]`, `plugins = ["demo@market", "missing@market"]`, 1)
			w.write(t, "work/.niwa/workspace.toml", config, 0o644)

			var err error
			quietly(t, func() { _, err = niwa.PrepareInstance(t.Context(), w.options()) })
			t.Logf("the error: %v", err)
			if reason := reasonOf(t, "PrepareInstance", err); reason != "failed" || !strings.Contains(err.Error(), "missing") {
				t.Errorf("the reason is %s: %v", reason, err)
			}
			left := w.instances(t)
			links, _ := os.ReadDir(filepath.Join(w.root, ".niwa-launch", "hook-niwa"))
			if c.kept == "" {
				if len(left) > 0 || len(links) > 0 {
					t.Errorf("the call left the folders %q and the links %v", left, links)
				}
				return
			}
			if len(left) != 1 || !strings.Contains(err.Error(), left[0]) || !strings.Contains(err.Error(), c.kept) {
				t.Fatalf("the call left %q, and its error doesn't name the folder and %q: %v", left, c.kept, err)
			}
			if _, _, ok := removal.ReadPrepared(left[0]); !ok {
				t.Error("the folder has lost its pending marker")
			}
			said := w.pass(t, removalpass.DispatchBackstopTTL+time.Minute)
			if !isThere(left[0]) || !strings.Contains(said, c.kept) {
				t.Errorf("a pass past the wait left the folder: %v, and said\n%s", isThere(left[0]), said)
			}
			// With the work saved elsewhere the same pass takes it.
			clone := filepath.Join(left[0], "all", "app")
			if push := run(t, clone, w.env, "/usr/bin/git", "push", "--quiet", "origin", "HEAD:refs/heads/saved"); push.exit != 0 {
				t.Fatalf("pushing exits %d: %s", push.exit, push.stderr)
			}
			must(t, os.RemoveAll(filepath.Join(clone, "notes.txt")))
			if said = w.pass(t, removalpass.DispatchBackstopTTL+time.Minute); isThere(left[0]) {
				t.Errorf("with the work saved, a pass left the folder:\n%s", said)
			}
		})
	}
}

// leavesOut fails when v shows any of the planted texts in a form a program
// might print, encode or log it in, on its own or inside another value. %p, and
// %w with something that isn't an error, are left out: fmt prints those without
// asking the value how, and the guide says so.
func leavesOut(t *testing.T, v any, planted ...string) {
	t.Helper()
	for i, held := range []any{v, []any{v}, map[string]any{"k": v}, struct{ V any }{v}, &struct{ V any }{v}} {
		shown := map[string]string{
			"Sprint": fmt.Sprint(held), "Sprintln": fmt.Sprintln(held),
			"Errorf": fmt.Errorf("%w %v", errors.New("it"), held).Error(),
		}
		for _, verb := range "vTtbcdoOqxXUeEfFgGs" {
			for _, flags := range []string{"", "+", "#", "-", " ", "0", "20", ".3", "+#"} {
				format := "%" + flags + string(verb)
				shown[format] = fmt.Sprintf(format, held)
			}
		}
		if data, err := json.Marshal(held); err != nil {
			t.Errorf("%T can't be encoded: %v", v, err)
		} else {
			shown["json"] = string(data)
		}
		for name, handler := range map[string]func(*bytes.Buffer) slog.Handler{
			"slog text": func(b *bytes.Buffer) slog.Handler { return slog.NewTextHandler(b, nil) },
			"slog JSON": func(b *bytes.Buffer) slog.Handler { return slog.NewJSONHandler(b, nil) },
		} {
			var b bytes.Buffer
			slog.New(handler(&b)).With("with", held).Info("it", "value", held, slog.Group("group", "value", held))
			shown[name] = b.String()
		}
		for form, text := range shown {
			for _, p := range planted {
				// %x, %q and %d write a text's bytes another way.
				if strings.Contains(text, p) || strings.Contains(text, fmt.Sprintf("%x", p)) || strings.Contains(text, fmt.Sprintf("%X", p)) ||
					strings.Contains(text, strings.Trim(fmt.Sprintf("%d", []byte(p)), "[]")) || strings.Contains(text, strings.Trim(fmt.Sprintf("%q", p), `"`)) {
					t.Errorf("%T, held in form %d, shows %q as %s:\n%s", v, i, p, form, text)
				}
			}
		}
	}
}

// The caller's variables and the task are in no form of any value a program
// gets or gives, and in no file, except the launch's own two fields. A value
// only the program's process has is nowhere.
func TestPlantedValuesStayOut(t *testing.T) {
	w := launchHere(t, recordedKind{name: "skips"})
	w.task = "planted-task\n" + launchTask
	must(t, os.Setenv("THEIRS", "planted-variable"))
	must(t, os.Setenv("ONLY_THE_PROGRAMS", "planted-in-the-program"))
	planted := []string{"planted-task", "planted-variable", "planted-in-the-program"}
	o := w.options()
	o.Env = slices.DeleteFunc(o.Env, func(kv string) bool { return strings.HasPrefix(kv, "ONLY_THE_PROGRAMS=") })
	o.Env = append(o.Env[:len(o.Env):len(o.Env)], "CLAUDE_CODE_SIMPLE=1")
	must(t, os.Setenv("CLAUDE_CODE_SIMPLE", "1"))
	// One a program started from another session inherits.
	const inherited = "NIWA_BIN=/another/session's/niwa"
	o.Env = append(o.Env, inherited)
	must(t, os.Setenv("NIWA_BIN", strings.TrimPrefix(inherited, "NIWA_BIN=")))

	var inst *niwa.PreparedInstance
	var reg *niwa.Registration
	var l *niwa.Launch
	quietly(t, func() {
		var err error
		inst, err = niwa.PrepareInstance(t.Context(), o)
		must(t, err)
		reg, err = niwa.RegisterSession(t.Context(), inst, niwa.RegisterOptions{SessionID: heldSession, Holder: example})
		must(t, err)
		l, err = niwa.ComposeLaunch(t.Context(), reg)
		must(t, err)
	})
	if l.FirstMessage != w.task || !slices.Contains(l.Env, "THEIRS=planted-variable") {
		t.Errorf("the launch lost the task or a variable")
	}
	if slices.ContainsFunc(l.Env, func(kv string) bool {
		return strings.Contains(kv, "planted-in-the-program") || strings.HasPrefix(kv, "CLAUDE_CODE_SIMPLE=")
	}) {
		t.Error("the launch's variables hold one they shouldn't")
	}
	if slices.ContainsFunc(l.Env, func(kv string) bool { return strings.HasPrefix(kv, "NIWA_BIN=") }) {
		t.Error("the launch passes on another session's NIWA_BIN")
	}
	if !slices.ContainsFunc(l.Warnings, func(s string) bool { return strings.Contains(s, "CLAUDE_CODE_SIMPLE") }) {
		t.Errorf("no warning names the variable left out: %q", l.Warnings)
	}
	for _, v := range []any{o, &o, o.Request, &o.Request, *inst, inst, *reg, reg, *l, l} {
		leavesOut(t, v, planted...)
		if _, err := json.Marshal(v); err != nil {
			t.Error(err)
		}
		if text := fmt.Sprintf("%v", v); len(text) < 20 {
			t.Errorf("%T shows nothing at all: %q", v, text)
		}
	}
	for path, f := range w.files(t) {
		for _, p := range planted {
			if bytes.Contains(f.data, []byte(p)) && path != "bin/runs.jsonl" {
				t.Errorf("%s holds %q", path, p)
			}
		}
	}
	// runs.jsonl is the stand-in's own record of the version question, which
	// niwa asks with the process's variables.
}

// Registering again gives the same session, and anything else that would give
// two sessions or two programs one record is refused.
func TestRegisterSession(t *testing.T) {
	w := launchHere(t, recordedKind{name: "skips"})
	register := func(inst *niwa.PreparedInstance, id string, h niwa.Holder) (*niwa.Registration, error) {
		return niwa.RegisterSession(t.Context(), inst, niwa.RegisterOptions{SessionID: id, Holder: h})
	}
	refused := func(what, want string, inst *niwa.PreparedInstance, id string, h niwa.Holder) {
		t.Helper()
		var reg *niwa.Registration
		var err error
		quietly(t, func() { reg, err = register(inst, id, h) })
		if err == nil || reg != nil {
			t.Errorf("%s was registered", what)
			return
		}
		if reason := reasonOf(t, "RegisterSession", err); reason != want {
			t.Errorf("%s: the reason is %s, want %s: %v", what, reason, want, err)
		}
	}
	const other = "88888888-8888-4888-8888-888888888888"
	one, two := w.prepare(t), w.prepare(t)

	refused("a malformed id", "session-id-invalid", one, strings.ToUpper("aaaaaaaa")+heldSession[8:], example)
	refused("a program's name with a space", "holder-name-invalid", one, heldSession, niwa.Holder{Program: "a host", CopyID: "1"})
	refused("no copy id", "holder-name-invalid", one, heldSession, niwa.Holder{Program: "host"})
	refused("no instance", "instance-gone", nil, heldSession, example)
	refused("an instance nobody prepared", "instance-gone", &niwa.PreparedInstance{Path: one.Path, Name: one.Name}, heldSession, example)

	first, err := register(one, heldSession, example)
	must(t, err)
	records := w.files(t)
	again, err := register(one, heldSession, example)
	must(t, err)
	if again.DispatchID != first.DispatchID || again.InstancePath != one.Path || again.SessionID != heldSession {
		t.Errorf("registering again gave %v, first %v", again, first)
	}
	refused("the id with another instance", "session-id-in-use", two, heldSession, example)
	refused("the id with another copy", "session-id-in-use", one, heldSession, niwa.Holder{Program: example.Program, CopyID: "copy-2"})
	refused("the instance with another id", "instance-in-use", one, other, example)
	for path, f := range w.files(t) {
		if old, ok := records[path]; !ok || !bytes.Equal(old.data, f.data) {
			t.Errorf("a refusal changed %s", path)
		}
	}

	// A conversation has this id already.
	project := filepath.Join(w.home, ".claude", "projects", "elsewhere")
	must(t, os.MkdirAll(project, 0o700))
	must(t, os.WriteFile(filepath.Join(project, other+".jsonl"), []byte("{}\n"), 0o600))
	refused("an id a conversation has", "session-id-in-use", two, other, example)

	// Two at once for one id: one wins.
	const contested = "77777777-7777-4777-8777-777777777777"
	three := w.prepare(t)
	var errs [2]error
	var wg sync.WaitGroup
	for i, inst := range []*niwa.PreparedInstance{two, three} {
		wg.Go(func() { _, errs[i] = register(inst, contested, example) })
	}
	wg.Wait()
	if (errs[0] == nil) == (errs[1] == nil) {
		t.Errorf("two registrations of one id at once gave %v and %v", errs[0], errs[1])
	}
	for _, err := range errs {
		if err != nil {
			if reason := reasonOf(t, "RegisterSession", err); reason != "session-id-in-use" && reason != "instance-locked" {
				t.Errorf("the loser's reason is %s: %v", reason, err)
			}
		}
	}
}

// changed is the files that aren't the same in both, by path.
func changed(before, after map[string]fileState) []string {
	var paths []string
	for path, b := range before {
		if a, ok := after[path]; !ok || a.mode != b.mode || !bytes.Equal(a.data, b.data) {
			paths = append(paths, path)
		}
	}
	for path := range after {
		if _, ok := before[path]; !ok {
			paths = append(paths, path)
		}
	}
	slices.Sort(paths)
	return paths
}

// No refusal of RegisterSession or ComposeLaunch repeats the task or a
// variable's value, though both calls hold them.
func TestRefusalsHoldNoPlantedValue(t *testing.T) {
	w := launchHere(t, recordedKind{name: "skips"})
	w.task = "planted-task\n" + launchTask
	must(t, os.Setenv("THEIRS", "planted-variable"))
	inst := w.prepare(t)
	const other = "88888888-8888-4888-8888-888888888888"
	refused := func(call, want string, f func() error) {
		t.Helper()
		var err error
		quietly(t, func() { err = f() })
		if err == nil {
			t.Fatalf("%s wasn't refused with %s", call, want)
		}
		if reason := reasonOf(t, call, err); reason != want {
			t.Errorf("%s: the reason is %s, want %s: %v", call, reason, want, err)
		}
		if strings.Contains(err.Error(), "planted-") {
			t.Errorf("%s: the %s message holds the task or a variable's value: %v", call, want, err)
		}
	}
	register := func(id string, h niwa.Holder) func() error {
		return func() error {
			_, err := niwa.RegisterSession(t.Context(), inst, niwa.RegisterOptions{SessionID: id, Holder: h})
			return err
		}
	}
	refused("RegisterSession", "session-id-invalid", register("not-an-id", example))
	refused("RegisterSession", "holder-name-invalid", register(heldSession, niwa.Holder{Program: "a host", CopyID: "1"}))
	release, err := launchreg.Lock(inst.Path, "destroy")
	must(t, err)
	refused("RegisterSession", "instance-locked", register(heldSession, example))
	release()

	reg, err := niwa.RegisterSession(t.Context(), inst, niwa.RegisterOptions{SessionID: heldSession, Holder: example})
	must(t, err)
	refused("RegisterSession", "session-id-in-use", register(heldSession, niwa.Holder{Program: example.Program, CopyID: "copy-2"}))
	refused("RegisterSession", "instance-in-use", register(other, example))
	compose := func(reg *niwa.Registration) func() error {
		return func() error {
			_, err := niwa.ComposeLaunch(t.Context(), reg)
			return err
		}
	}
	refused("ComposeLaunch", "session-not-registered", compose(nil))
	must(t, os.Rename(inst.Path, inst.Path+"-moved"))
	refused("ComposeLaunch", "instance-gone", compose(reg))
	refused("RegisterSession", "instance-gone", register(heldSession, example))
}

// While another command holds the instance's lock a registration is refused and
// writes nothing. Once the lock is free, the same call registers.
func TestRegisterSessionLocked(t *testing.T) {
	w := launchHere(t, recordedKind{name: "skips"})
	inst := w.prepare(t)
	release, err := launchreg.Lock(inst.Path, "destroy")
	must(t, err)
	before := w.files(t)
	o := niwa.RegisterOptions{SessionID: heldSession, Holder: example}
	_, err = niwa.RegisterSession(t.Context(), inst, o)
	if reason := reasonOf(t, "RegisterSession", err); reason != "instance-locked" {
		t.Errorf("the reason is %s: %v", reason, err)
	}
	if paths := changed(before, w.files(t)); len(paths) > 0 {
		t.Errorf("the refusal changed %q", paths)
	}
	release()
	_, err = niwa.RegisterSession(t.Context(), inst, o)
	must(t, err)
}

// An unregistered instance outlives a pass inside the wait and is gone after
// one past it, and a registered one stays. A call with an instance that's gone
// says so.
func TestAnUnregisteredInstanceIsTakenBack(t *testing.T) {
	w := launchHere(t, recordedKind{name: "skips"})
	held, abandoned := w.prepare(t), w.prepare(t)
	reg, err := niwa.RegisterSession(t.Context(), held, niwa.RegisterOptions{SessionID: heldSession, Holder: example})
	must(t, err)

	said := w.pass(t, removalpass.DispatchBackstopTTL-time.Minute)
	if !isThere(abandoned.Path) || !isThere(held.Path) {
		t.Fatalf("a pass inside the wait took an instance:\n%s", said)
	}
	said = w.pass(t, removalpass.DispatchBackstopTTL+time.Minute)
	if isThere(abandoned.Path) || !isThere(held.Path) {
		t.Fatalf("a pass past the wait left the unregistered instance (%v) or took the held one (%v):\n%s", isThere(abandoned.Path), !isThere(held.Path), said)
	}
	_, err = niwa.RegisterSession(t.Context(), abandoned, niwa.RegisterOptions{SessionID: "88888888-8888-4888-8888-888888888888", Holder: example})
	if reason := reasonOf(t, "RegisterSession", err); reason != "instance-gone" {
		t.Errorf("registering an instance a pass took gave %v", err)
	}
	_, err = niwa.ComposeLaunch(t.Context(), reg)
	must(t, err)

	// With the hold ended and the conversation over, the settings file is no
	// reason to keep the folder.
	must(t, os.Remove(filepath.Join(held.Path, ".niwa", "dispatch-retain")))
	if said = w.pass(t, 25*time.Hour); isThere(held.Path) {
		t.Errorf("a pass left the folder of a session that's over and no longer held:\n%s", said)
	}
	quietly(t, func() { _, err = niwa.ComposeLaunch(t.Context(), reg) })
	if reason := reasonOf(t, "ComposeLaunch", err); reason != "instance-gone" {
		t.Errorf("composing for a folder that's gone gave %v", err)
	}
	quietly(t, func() { _, err = niwa.ComposeLaunch(t.Context(), nil) })
	if reason := reasonOf(t, "ComposeLaunch", err); reason != "session-not-registered" {
		t.Errorf("composing with no registration gave %v", err)
	}
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := niwa.PrepareInstance(ended, w.options()); !errors.Is(err, context.Canceled) || reasonOf(t, "PrepareInstance", err) != "failed" {
		t.Errorf("a call whose context ended gave %v", err)
	}
}

// Each compose has a start id of its own and the same dispatch id, and the
// session holds no authority whatever the workspace's root holds.
func TestComposeLaunch(t *testing.T) {
	w := launchHere(t, recordedKind{name: "skips"})
	config := strings.Replace(w.workspace(), "[authority.roles.closer]", "[authority.root]\ngrant = [\"close-issue\"]\nlevel = \"autonomous\"\n\n[authority.roles.closer]", 1)
	w.write(t, "work/.niwa/workspace.toml", config, 0o644)
	inst := w.prepare(t)
	reg, err := niwa.RegisterSession(t.Context(), inst, niwa.RegisterOptions{SessionID: heldSession, Holder: example})
	must(t, err)
	one, err := niwa.ComposeLaunch(t.Context(), reg)
	must(t, err)
	two, err := niwa.ComposeLaunch(t.Context(), reg)
	must(t, err)
	if one.StartID == two.StartID || one.StartID == "" || one.DispatchID != two.DispatchID || one.DispatchID != reg.DispatchID {
		t.Errorf("two launches have the start ids %q and %q and the dispatch ids %q and %q", one.StartID, two.StartID, one.DispatchID, two.DispatchID)
	}
	if !slices.Equal(one.Args, two.Args) || slices.Contains(one.Args, "--") {
		t.Errorf("the arguments are %q and then %q", one.Args, two.Args)
	}

	env := append(slices.Clone(one.Env), "CLAUDECODE=1", "CLAUDE_CODE_SESSION_ID="+heldSession, "CLAUDE_CODE_ENTRYPOINT=cli")
	check := run(t, one.Dir, env, w.niwa, "authority", "check", "--json", "--session", heldSession, "-C", one.Dir)
	var answer struct {
		State string   `json:"state"`
		Level string   `json:"level"`
		Grant []string `json:"grant"`
	}
	if err := json.Unmarshal([]byte(check.stdout), &answer); err != nil || answer.State != "bound" || answer.Level != "strict" || len(answer.Grant) > 0 {
		t.Errorf("the session's authority check exits %d and says\n%s%s", check.exit, check.stdout, check.stderr)
	}
	t.Logf("the authority check:\n%s", check.stdout)
	before := w.instances(t)
	child := run(t, one.Dir, env, w.niwa, "dispatch", "--detach", "more work")
	if child.exit == 0 || !slices.Equal(before, w.instances(t)) || !strings.Contains(child.stderr, "the dispatching session's share leaves out dispatching") {
		t.Errorf("dispatching from the session exits %d:\n%s%s", child.exit, child.stdout, child.stderr)
	}
	t.Logf("dispatching from the session: %s", child.stderr)
}

// A prepare killed part of the way leaves its folder, and a pass inside the
// wait leaves it alone. One past the wait takes it, unless it holds something
// niwa didn't write: a file, a change to one of niwa's, or work in a clone.
func TestAKilledPrepareIsTakenBack(t *testing.T) {
	writes := func(name string) func(*testing.T, string) {
		return func(t *testing.T, folder string) {
			path := filepath.Join(folder, name)
			must(t, os.MkdirAll(filepath.Dir(path), 0o755))
			must(t, os.WriteFile(path, []byte("someone's\n"), 0o644))
		}
	}
	// inApp runs git commands in the clone, one per line.
	inApp := func(t *testing.T, folder string, commands ...string) {
		t.Helper()
		for _, c := range commands {
			args := append([]string{"-C", filepath.Join(folder, "all", "app"), "-c", "user.name=a", "-c", "user.email=a@example.com"}, strings.Fields(c)...)
			if out, err := exec.Command("/usr/bin/git", args...).CombinedOutput(); err != nil {
				t.Fatalf("git %s: %v\n%s", c, err, out)
			}
		}
	}
	type work struct {
		name string
		put  func(t *testing.T, folder string)
		// kept is what the pass says kept the folder, none for one it takes.
		kept string
	}
	nothing := work{"", nil, ""}
	aFile := work{", with a file of someone's", writes("notes.txt"), "files outside every repository: notes.txt"}
	for _, c := range []struct {
		name  string
		setup func(t *testing.T, w *launchFixture)
		works []work
	}{
		// What git leaves when it's killed while it fetches: a repository with
		// no commit and part of a pack.
		{"while cloning", func(t *testing.T, w *launchFixture) {
			w.write(t, "bin/git", `#!/bin/sh
for last; do :; done
case " $* " in
*" clone "*)
	case "$last" in "$BASE"/work/work+*)
		/usr/bin/git init --quiet "$last" && printf PACK > "$last/.git/objects/pack/tmp_pack_x"
		: > "$BASE/reached"
		exec sleep 600 ;;
	esac ;;
esac
exec /usr/bin/git "$@"
`, 0o755)
		}, []work{nothing, aFile}},
		{"after niwa's files were written", func(t *testing.T, w *launchFixture) {
			w.setup(t, ": > "+w.base+"/reached\nexec sleep 600\n")
		}, []work{
			nothing, aFile,
			{", with the tool servers' file changed", writes(".mcp.json"), "files outside every repository: .mcp.json"},
			{", with a context file changed", writes("workspace-context.md"), "files outside every repository: workspace-context.md"},
			{", with a command of someone's", writes(".claude/commands/mine.md"), "files outside every repository: .claude/commands/mine.md"},
			{", with a file in a clone", writes("all/app/new.go"), "all/app: untracked files: new.go"},
			{", with a commit in a clone", func(t *testing.T, folder string) {
				writes("all/app/new.go")(t, folder)
				inApp(t, folder, "add new.go", "commit --quiet -m work")
			}, "all/app: commits the clone URL does not show"},
			// No branch, tag or remote has the commit: only the log of HEAD
			// does. The same steps without the commit keep nothing.
			{", with a commit in a clone that only git's logs know", func(t *testing.T, folder string) {
				writes("all/app/new.go")(t, folder)
				inApp(t, folder, "checkout --quiet --detach", "add new.go", "commit --quiet -m work", "checkout --quiet -")
			}, `"work" is on no branch, tag, stash or remote`},
			{", with HEAD detached in a clone and put back", func(t *testing.T, folder string) {
				inApp(t, folder, "checkout --quiet --detach", "checkout --quiet -")
			}, ""},
		}},
	} {
		for _, some := range c.works {
			t.Run(c.name+some.name, func(t *testing.T) {
				p := outsideProgram(t)
				w := launchHere(t, recordedKind{name: "skips"})
				w.env = append(w.env, "BASE="+w.base)
				c.setup(t, w)
				run := w.detached(t, p.outside, "-launch", w.request(t, map[string]any{}))
				for deadline := time.Now().Add(time.Minute); !isThere(filepath.Join(w.base, "reached")); time.Sleep(20 * time.Millisecond) {
					if time.Now().After(deadline) {
						t.Fatal("prepare never got to where it is killed")
					}
				}
				run.kill()
				_ = os.Remove(filepath.Join(w.bin, "git"))

				left := w.instances(t)
				if len(left) != 1 {
					t.Fatalf("the killed prepare left %q", left)
				}
				for path := range w.files(t) {
					if strings.HasPrefix(path, "work/work+") && !strings.Contains(path, "/.git/") {
						t.Logf("left behind: %s", path)
					}
				}
				if some.put != nil {
					some.put(t, left[0])
				}
				before := w.files(t)
				said := w.pass(t, removalpass.DispatchBackstopTTL-time.Minute)
				if !isThere(left[0]) {
					t.Fatalf("a pass inside the wait took it:\n%s", said)
				}
				said = w.pass(t, removalpass.DispatchBackstopTTL+time.Minute)
				t.Logf("the pass said:\n%s", said)
				if some.kept == "" {
					if isThere(left[0]) {
						t.Error("a pass past the wait left the folder")
					}
					return
				}
				if !strings.Contains(said, some.kept) {
					t.Errorf("the pass doesn't name %q", some.kept)
				}
				after := w.files(t)
				for path := range before {
					if _, ok := after[path]; !ok {
						t.Errorf("%s is gone", path)
					}
				}
			})
		}
	}
}

// A prepare that takes longer than the wait keeps its folder: while it runs it
// has the lock, and when it returns the wait begins. A pass once that is over
// takes the folder.
func TestASlowPrepareKeepsItsFolder(t *testing.T) {
	const wait = removalpass.DispatchBackstopTTL
	w := launchHere(t, recordedKind{name: "skips"})
	reached, goOn := filepath.Join(w.base, "reached"), filepath.Join(w.base, "go-on")
	w.setup(t, ": > "+reached+"\nwhile [ ! -e "+goOn+" ]; do sleep 0.02; done\n")
	began := time.Now()
	t.Cleanup(niwa.SetClock(func() time.Time {
		if isThere(reached) {
			return began.Add(wait + 15*time.Minute)
		}
		return began
	}))
	type answer struct {
		inst *niwa.PreparedInstance
		err  error
	}
	opts, done := w.options(), make(chan answer, 1)
	go func() {
		inst, err := niwa.PrepareInstance(t.Context(), opts)
		done <- answer{inst, err}
	}()
	for deadline := time.Now().Add(time.Minute); !isThere(reached); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("prepare never got to its setup script")
		}
	}
	during := w.pass(t, wait+15*time.Minute)
	running := w.instances(t)
	must(t, os.WriteFile(goOn, nil, 0o600))
	a := <-done
	must(t, a.err)
	if len(running) != 1 || running[0] != a.inst.Path {
		t.Fatalf("a pass during the prepare left %q:\n%s", running, during)
	}
	for _, c := range []struct {
		after time.Duration
		stays bool
	}{{wait + 16*time.Minute, true}, {2*wait + 14*time.Minute, true}, {2*wait + 16*time.Minute, false}} {
		said := w.pass(t, c.after)
		if isThere(a.inst.Path) != c.stays {
			t.Fatalf("%s after the prepare began, the folder is there: %v, want %v:\n%s", c.after, !c.stays, c.stays, said)
		}
	}
}

// A program in an agent's session, or one niwa can't place, prepares nothing,
// and the same call from anywhere else does.
func TestPrepareInsideAnAgent(t *testing.T) {
	verdict := func(v callerplace.Verdict) callerplace.AncestryVerdict {
		return callerplace.AncestryVerdict{Verdict: v, Detail: "process 7 of the test"}
	}
	for _, c := range []struct {
		name, variable string
		above          callerplace.Verdict
		reason, says   string
	}{
		{"nothing of an agent's", "", callerplace.AncestryNone, "", ""},
		{"a variable of Claude Code's", "CLAUDECODE", callerplace.AncestryNone, "inside-agent-session", "CLAUDECODE"},
		{"a caller key", "NIWA_CALLER_KEY", callerplace.AncestryNone, "inside-agent-session", "NIWA_CALLER_KEY"},
		{"an agent above", "", callerplace.AncestryAgent, "inside-agent-session", "process 7"},
		{"a process above that can't be read", "", callerplace.AncestryUnknown, "caller-unplaced", "process 7"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := launchHere(t, recordedKind{name: "skips"})
			t.Cleanup(callerplace.StubAncestry(func() callerplace.AncestryVerdict { return verdict(c.above) }))
			o := w.options()
			if c.variable != "" {
				must(t, os.Setenv(c.variable, "planted-value"))
			}
			before := w.files(t)
			_, err := niwa.PrepareInstance(t.Context(), o)
			if c.reason == "" {
				must(t, err)
				return
			}
			if reason := reasonOf(t, "PrepareInstance", err); reason != c.reason {
				t.Errorf("the reason is %s, want %s: %v", reason, c.reason, err)
			}
			if !strings.Contains(err.Error(), c.says) || strings.Contains(err.Error(), "planted-value") {
				t.Errorf("the message is %v", err)
			}
			if after := w.files(t); len(after) != len(before) {
				t.Errorf("the refusal left %d files, and %d were there", len(after), len(before))
			}
		})
	}
}

// Started below this test with an agent's variable, the program a caller builds
// is refused as well, and started detached without one it isn't.
func TestTheOutsideProgramInsideAnAgent(t *testing.T) {
	p := outsideProgram(t)
	for _, inside := range []bool{false, true} {
		w := newLaunchFixture(t, p.niwa, p.agent, recordedKind{name: "skips"})
		if inside {
			w.env = append(w.env, "CLAUDECODE=1")
		}
		out := w.detached(t, p.outside, "-launch", w.request(t, map[string]any{})).wait(t)
		if refused := strings.Contains(out.stderr, "agent's session"); refused != inside || (out.exit != 0) != inside {
			t.Errorf("with an agent's variable: %v, it exits %d:\n%s", inside, out.exit, out.stderr)
		}
	}
}

// The guide's table and the design's have each call's reasons, as its documentation does.
// Every reason that is the library's own is there or in the guide's table of the other calls'.
func TestTheGuideListsEveryReason(t *testing.T) {
	designed := designedReasons(t)
	_, section, _ := strings.Cut(string(contents(t, "docs/guides/library.md")), "### Why a call refused")
	section, _, _ = strings.Cut(section, "\n### ")
	listed := map[string][]string{}
	for _, m := range regexp.MustCompile("(?m)^\\| `([a-z-]+)` \\| ([a-z, ]+) \\|").FindAllStringSubmatch(section, -1) {
		for _, call := range strings.Split(m[2], ", ") {
			listed[call] = append(listed[call], m[1])
		}
	}
	named := map[string]bool{}
	_, others, _ := strings.Cut(string(contents(t, "docs/guides/library.md")), "\n## Errors and warnings\n")
	others, _, _ = strings.Cut(others, "\n## ")
	for _, m := range regexp.MustCompile("(?m)^\\| `([a-z-]+)` \\|").FindAllStringSubmatch(others, -1) {
		named[m[1]] = true
	}
	for short, call := range map[string]string{"prepare": "PrepareInstance", "register": "RegisterSession", "compose": "ComposeLaunch", "resume": "ComposeResume", "confirm": "ConfirmHooks", "end hold": "EndHold"} {
		words := slices.DeleteFunc(documentedReasons(t, call), func(w string) bool { return clidoc.LibraryReasonWord(w) != w })
		slices.Sort(words)
		slices.Sort(listed[short])
		// A word of the sentence that is also a reason would be there twice.
		if words = slices.Compact(words); len(words) == 0 || !slices.Equal(words, listed[short]) {
			t.Errorf("%s documents the reasons %q, and the guide lists %q", call, words, listed[short])
		}
		if !slices.Equal(words, designed[short]) {
			t.Errorf("%s documents the reasons %q, and the design's table gives it %q", call, words, designed[short])
		}
		for _, w := range words {
			named[w] = true
		}
	}
	for _, w := range clidoc.LibraryReasons() {
		if !named[w] {
			t.Errorf("neither a call's documentation nor the guide has the reason %s", w)
		}
	}
}

// designedReasons reads the design's table of reasons: the words each built
// call has a cross for, and those of ConfirmHooks and EndHold from the sentences
// under the table, sorted. A design that is done moves to a folder of its own under
// docs/designs.
func designedReasons(t *testing.T) map[string][]string {
	t.Helper()
	const name = "DESIGN-niwa-composed-launch.md"
	var data []byte
	for _, dir := range []string{"docs/designs", "docs/designs/current"} {
		if b, err := os.ReadFile(filepath.Join(dir, name)); err == nil {
			data = b
		}
	}
	_, section, ok := strings.Cut(string(data), "\n### Reasons\n")
	if !ok {
		t.Fatalf("no table of reasons in %s", name)
	}
	section, _, _ = strings.Cut(section, "\n### ")
	words := map[string][]string{}
	for _, row := range regexp.MustCompile(`(?m)^\| ([^|]*`+"`"+`[^|]*) \|([^|]*)\|([^|]*)\|([^|]*)\|([^|]*)\|`).FindAllStringSubmatch(section, -1) {
		for i, call := range []string{"prepare", "register", "compose", "resume"} {
			if strings.TrimSpace(row[i+2]) != "x" {
				continue
			}
			for _, w := range regexp.MustCompile("`([a-z-]+)`").FindAllStringSubmatch(row[1], -1) {
				words[call] = append(words[call], w[1])
			}
		}
	}
	_, confirm, _ := strings.Cut(section, "\n`ConfirmHooks` has two: ")
	confirm, _, _ = strings.Cut(confirm, "\n")
	for _, w := range regexp.MustCompile("`([a-z-]+)`").FindAllStringSubmatch(confirm, -1) {
		words["confirm"] = append(words["confirm"], w[1])
	}
	_, end, _ := strings.Cut(section, "\n`EndHold` has these: ")
	end, _, _ = strings.Cut(end, ".\n")
	for _, w := range regexp.MustCompile("`([a-z-]+)`").FindAllStringSubmatch(end, -1) {
		words["end hold"] = append(words["end hold"], w[1])
	}
	for _, w := range words {
		slices.Sort(w)
	}
	return words
}

// A setting the trial doesn't apply is named in a warning.
func TestPrepareNamesTheSettingsItSkips(t *testing.T) {
	const profile, messages = "usual", "accept_session_messages_on_dispatch"
	for _, set := range []bool{false, true} {
		kind := recordedKind{name: "skips", profile: set}
		if set {
			kind.machine = messages + " = true\n"
		}
		w := launchHere(t, kind)
		text := strings.Join(w.prepare(t).Warnings, "\n")
		if strings.Contains(text, profile) != set || strings.Contains(text, messages) != set {
			t.Errorf("with the two settings there: %v, the warnings are %q", set, text)
		}
	}
}
