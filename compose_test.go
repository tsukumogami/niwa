package niwa_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

var registeredHolder = niwa.Holder{Program: "a.program", CopyID: "copy-1"}

// registerHere prepares an instance with a shell and registers
// registeredSession in it.
func registerHere(t *testing.T, opts niwa.PrepareOptions) (*niwa.PreparedInstance, *niwa.Registration) {
	t.Helper()
	opts.Shell = "/opt/their/shell"
	inst, err := niwa.PrepareInstance(t.Context(), opts)
	must(t, err)
	reg, err := niwa.RegisterSession(t.Context(), inst, niwa.RegisterOptions{SessionID: registeredSession, Holder: registeredHolder})
	must(t, err)
	return inst, reg
}

// Two launches of a session have start ids of their own and are otherwise one
// launch. The session holds the strictest level and no grant, whatever the
// workspace's root gives a dispatch, and its telemetry says so. Once the hold
// has ended, a pass removes the instance, with the launch's settings file and
// what a killed write of it left.
func TestComposeLaunch(t *testing.T) {
	w, opts := prepareHere(t)
	fileRemotes(t)
	w.write(t, "work/.niwa/workspace.toml", strings.Replace(w.workspace(), "[authority.roles.closer]",
		"[authority.root]\ngrant = [\"close-issue\"]\nlevel = \"autonomous\"\n\n[authority.roles.closer]", 1), 0o644)
	inst, reg := registerHere(t, opts)
	var launches [2]*niwa.Launch
	for i := range launches {
		var err error
		silent(t, func() { launches[i], err = niwa.ComposeLaunch(t.Context(), reg) })
		must(t, err)
	}
	one, two := *launches[0], *launches[1]
	if one.StartID == two.StartID || one.DispatchID != reg.DispatchID {
		t.Errorf("the start ids are %q and %q, and the dispatch id %q", one.StartID, two.StartID, one.DispatchID)
	}
	two.Env = slices.Clone(two.Env)
	for i, kv := range two.Env {
		if kv == config.StartIDEnv+"="+two.StartID {
			two.Env[i] = config.StartIDEnv + "=" + one.StartID
		}
	}
	two.StartID = one.StartID
	if launchDocument(t, one) != launchDocument(t, two) {
		t.Error("two launches differ in more than their start ids")
	}

	if !slices.ContainsFunc(one.Env, func(kv string) bool {
		attributes, ok := strings.CutPrefix(kv, launchplan.ResourceAttributes+"=")
		return ok && slices.Contains(strings.Split(attributes, ","), "niwa.authority.level=strict")
	}) {
		t.Error("the launch's attributes don't give the strictest level")
	}

	env := append(slices.Clone(one.Env), "CLAUDECODE=1", "CLAUDE_CODE_SESSION_ID="+registeredSession, "CLAUDE_CODE_ENTRYPOINT=cli")
	check := run(t, one.Dir, env, w.niwa, "authority", "check", "--json", "--session", registeredSession, "-C", one.Dir)
	var answer struct {
		State, Level string
		Grant        []string
	}
	if err := json.Unmarshal([]byte(check.stdout), &answer); err != nil || answer.State != "bound" || answer.Level != "strict" || len(answer.Grant) > 0 {
		t.Errorf("the session's authority check exits %d and says\n%s%s", check.exit, check.stdout, check.stderr)
	}
	before := w.instances(t)
	child := run(t, one.Dir, env, w.niwa, "dispatch", "--detach", "more work")
	if child.exit == 0 || !slices.Equal(before, w.instances(t)) || !strings.Contains(child.stderr, "the dispatching session's share leaves out dispatching") {
		t.Errorf("dispatching from the session exits %d:\n%s%s", child.exit, child.stdout, child.stderr)
	}

	must(t, os.WriteFile(one.Settings+".123456789.tmp", []byte("{"), 0o600))
	late := time.Now().Add(removalpass.DispatchBackstopTTL + time.Hour)
	if said := w.pass(t, late); !isThere(one.Settings) {
		t.Fatalf("a pass took a held instance:\n%s", said)
	}
	must(t, niwa.EndHold(t.Context(), niwa.EndHoldOptions{InstancePath: inst.Path, SessionID: registeredSession, Holder: registeredHolder}))
	if said := w.pass(t, late); isThere(inst.Path) {
		t.Errorf("once the hold ended the instance is still there:\n%s", said)
	}
}

// launchDocument is every field of l, with those its guards leave out.
func launchDocument(t *testing.T, l niwa.Launch) string {
	t.Helper()
	fields := map[string]any{"Env": l.Env, "FirstMessage": l.FirstMessage}
	data, err := json.Marshal(l)
	must(t, err)
	must(t, json.Unmarshal(data, &fields))
	all, err := json.Marshal(fields)
	must(t, err)
	return string(all)
}

// The task and the values of the caller's variables are in the launch's own two
// fields and nowhere else: in no warning, no file, and no form in which a
// program might print a value it gave or got. That goes for a variable the
// workspace passes through too. A variable the program leaves out of Env isn't
// in the launch, and neither is one that would switch niwa off in the session or
// run another session's niwa.
func TestComposeLaunchKeepsPlantedValuesOut(t *testing.T) {
	w, opts := prepareHere(t)
	for name, value := range map[string]string{
		"THEIRS": "planted-variable", "PASSED_THROUGH": "planted-and-passed",
		"ONLY_THE_PROGRAMS": "planted-in-the-program", "NIWA_BIN": "/planted-session/niwa",
		// Left out by name, so an empty value goes too.
		"CLAUDE_CODE_SIMPLE": "1", "CLAUDE_CODE_SAFE_MODE": "",
	} {
		must(t, os.Setenv(name, value))
	}
	opts.Request.Task = "planted-task\n" + w.task
	opts.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "ONLY_THE_PROGRAMS=") })
	inst, reg := registerHere(t, opts)
	var l *niwa.Launch
	var err error
	silent(t, func() { l, err = niwa.ComposeLaunch(t.Context(), reg) })
	must(t, err)

	if l.FirstMessage != opts.Request.Task || !slices.Contains(l.Env, "THEIRS=planted-variable") ||
		!slices.Contains(l.Env, "PASSED_THROUGH=planted-and-passed") {
		t.Error("the launch lost the task or a variable")
	}
	for _, kv := range l.Env {
		for _, name := range []string{"ONLY_THE_PROGRAMS", "CLAUDE_CODE_SIMPLE", "CLAUDE_CODE_SAFE_MODE", "NIWA_BIN"} {
			if strings.HasPrefix(kv, name+"=") {
				t.Errorf("the launch has the variable %s", name)
			}
		}
	}
	for name, says := range map[string]string{
		"CLAUDE_CODE_SIMPLE":    "it turns off Claude Code's hooks, niwa's with them",
		"CLAUDE_CODE_SAFE_MODE": "so the session doesn't run in safe mode, which turns off Claude Code's hooks, niwa's with them",
	} {
		if !slices.ContainsFunc(l.Warnings, func(s string) bool { return strings.HasPrefix(s, name+" ") && strings.Contains(s, says) }) {
			t.Errorf("no warning says that %s is left out and %q: %q", name, says, l.Warnings)
		}
	}
	for _, v := range []any{opts, opts.Request, inst, *inst, reg, *reg, l, *l} {
		leavesOut(t, v, "planted")
	}
	for path, f := range w.files(t) {
		// The stand-in's own record of the version question, which niwa asks with
		// the process's variables.
		if path != "bin/runs.jsonl" && bytes.Contains(f.data, []byte("planted")) {
			t.Errorf("%s holds a planted value", path)
		}
	}
}

// What the launch leaves out, or can't give, has a warning.
func TestComposeLaunchWarns(t *testing.T) {
	w, opts := prepareHere(t)
	long := strings.Repeat("w", 129)
	w.write(t, "work/.niwa/workspace.toml", strings.NewReplacer(
		`name = "work"`, `name = "`+long+`"`,
		"[mcp.servers.first]", "[mcp.servers.\"two words\"]\ncommand = \"third-server\"\n\n[mcp.servers.first]",
	).Replace(w.workspace()), 0o644)
	w.writeMachine(t, "accept_session_messages_on_dispatch = true\n")
	inst, reg := registerHere(t, opts)
	var l *niwa.Launch
	var err error
	silent(t, func() { l, err = niwa.ComposeLaunch(t.Context(), reg) })
	must(t, err)
	for _, want := range []string{
		"accept_session_messages_on_dispatch isn't applied",
		`MCP server "two words" left out`,
		"NIWA_WORKSPACE left out",
		"OTEL_RESOURCE_ATTRIBUTES in Env isn't carried in full",
	} {
		if !slices.ContainsFunc(l.Warnings, func(s string) bool { return strings.Contains(s, want) }) {
			t.Errorf("no warning says %q: %q", want, l.Warnings)
		}
	}
	settings := string(contents(t, launchreg.SettingsPath(inst.Path)))
	if !strings.Contains(settings, `"first"`) || strings.Contains(settings, "two words") {
		t.Error("the launch approves the server it left out, or not the others")
	}
	for _, kv := range l.Env {
		if strings.HasPrefix(kv, "NIWA_WORKSPACE=") || strings.HasPrefix(kv, "OTEL_RESOURCE_ATTRIBUTES=") && strings.Contains(kv, "shell=recorded") {
			t.Errorf("the launch has %s", kv)
		}
	}
}

// With a settings file of the person's that niwa can't read, a launch carries no
// attribute of niwa's and says so.
func TestComposeLaunchWithUnreadableAttributes(t *testing.T) {
	w, opts := prepareHere(t)
	must(t, os.Unsetenv("OTEL_RESOURCE_ATTRIBUTES"))
	opts.Env = os.Environ()
	w.write(t, "home/.claude/settings.json", "{", 0o600)
	inst, reg := registerHere(t, opts)
	l, err := niwa.ComposeLaunch(t.Context(), reg)
	must(t, err)
	if !slices.ContainsFunc(l.Warnings, func(s string) bool { return strings.Contains(s, "isn't valid JSON") }) {
		t.Errorf("the warnings are %q", l.Warnings)
	}
	inEnv := slices.ContainsFunc(l.Env, func(kv string) bool { return strings.HasPrefix(kv, "OTEL_RESOURCE_ATTRIBUTES=") })
	if inEnv || strings.Contains(string(contents(t, launchreg.SettingsPath(inst.Path))), "OTEL_RESOURCE_ATTRIBUTES") {
		t.Error("the launch has attributes")
	}
}

// Each refusal has its reason, repeats neither the task nor a variable's value,
// and writes nothing.
func TestComposeLaunchRefuses(t *testing.T) {
	w, opts := prepareHere(t)
	fileRemotes(t)
	must(t, os.Setenv("THEIRS", "planted-variable"))
	opts.Env, opts.Request.Task = os.Environ(), "planted-task"
	given := map[string]bool{}
	refused := func(ctx context.Context, reg *niwa.Registration, reason string) {
		t.Helper()
		before := w.files(t)
		var l *niwa.Launch
		var err error
		silent(t, func() { l, err = niwa.ComposeLaunch(ctx, reg) })
		if l != nil {
			t.Error("a refused call gave a launch")
		}
		if reason == "" {
			if !errors.Is(err, niwa.ErrLockHeld) {
				t.Errorf("the call gave %v, want the lock's error", err)
			}
		} else {
			reasonIs(t, err, reason)
			given[reason] = true
		}
		leavesOut(t, err, "planted")
		if !maps.EqualFunc(before, w.files(t), sameFile) {
			t.Errorf("the refusal %s changed a file", reason)
		}
	}

	refused(t.Context(), nil, "session-not-registered")
	refused(t.Context(), &niwa.Registration{SessionID: registeredSession}, "session-not-registered")

	// Prepared without a shell, everything but the launch works as before.
	inst, err := niwa.PrepareInstance(t.Context(), opts)
	must(t, err)
	ending := niwa.EndHoldOptions{InstancePath: inst.Path, SessionID: registeredSession, Holder: registeredHolder}
	reg, err := niwa.RegisterSession(t.Context(), inst, niwa.RegisterOptions{SessionID: registeredSession, Holder: registeredHolder})
	must(t, err)
	refused(t.Context(), reg, "shell-missing")
	must(t, niwa.EndHold(t.Context(), ending))

	inst, reg = registerHere(t, opts)
	ending.InstancePath = inst.Path
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	refused(ended, reg, "failed")
	release, err := instancelock.Take(inst.Path, "a test")
	must(t, err)
	refused(t.Context(), reg, "")
	release()
	try := instancelock.TryFunc
	instancelock.TryFunc = func(string, string) (func(), error) { return nil, filelock.ErrLockUnsupported }
	_, err = niwa.ComposeLaunch(t.Context(), reg)
	instancelock.TryFunc = try
	if !errors.Is(err, niwa.ErrLockUnsupported) {
		t.Errorf("without locks on the platform the call gave %v", err)
	}
	record := filepath.Join(workspace.LaunchDir(w.root), launchreg.HolderDirName, registeredSession+".json")
	held := contents(t, record)
	must(t, os.WriteFile(record, []byte("{"), 0o600))
	refused(t.Context(), reg, "hold-unreadable")
	must(t, os.WriteFile(record, held, 0o600))
	must(t, workspace.WriteLaunchRecord(w.root, workspace.LaunchRecord{
		DispatchID: reg.DispatchID, SessionID: "22222222-2222-4222-8222-222222222222", Agent: "claude", InstanceName: filepath.Base(inst.Path),
	}))
	refused(t.Context(), reg, "instance-used")
	must(t, workspace.RemoveLaunchRecord(w.root, reg.DispatchID))
	must(t, workspace.RestoreLifecycle(inst.Path, workspace.LifecycleRemoving))
	refused(t.Context(), reg, "instance-removing")
	must(t, workspace.RestoreLifecycle(inst.Path, workspace.LifecycleReady))
	must(t, niwa.EndHold(t.Context(), ending))
	refused(t.Context(), reg, "hold-ended")
	must(t, os.Rename(inst.Path, filepath.Join(w.base, "away")))
	refused(t.Context(), reg, "instance-gone")

	reasons := slices.Sorted(maps.Keys(given))
	if documented := reasonsIn(t, "compose.go", "ComposeLaunch"); !slices.Equal(reasons, documented) {
		t.Errorf("the call gave the reasons %q, and its documentation lists %q", reasons, documented)
	}
	if listed := listedReasons(string(contents(t, filepath.Join(niwa.Checkout, libraryPage))), "ComposeLaunch"); !slices.Equal(reasons, listed) {
		t.Errorf("the call gave the reasons %q, and the guide lists %q", reasons, listed)
	}
}

// reasonsIn is the reasons in the documentation of call in file, sorted.
func reasonsIn(t *testing.T, file, call string) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(niwa.Checkout, file), nil, parser.ParseComments|parser.SkipObjectResolution)
	must(t, err)
	for _, d := range f.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok && fn.Name.Name == call {
			_, list, _ := strings.Cut(fn.Doc.Text(), "The reasons are")
			list, _, _ = strings.Cut(list, ".\n")
			list = regexp.MustCompile(`\([^)]*\)`).ReplaceAllString(list, "")
			reasons := regexp.MustCompile(`[a-z]+(-[a-z]+)+|failed`).FindAllString(list, -1)
			slices.Sort(reasons)
			return reasons
		}
	}
	t.Fatalf("%s isn't in %s", call, file)
	return nil
}
