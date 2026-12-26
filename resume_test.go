package niwa_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// start registers a session on w and returns the launch of its first start,
// which nothing has run.
func (w *launchFixture) start(t *testing.T) *niwa.Launch {
	t.Helper()
	reg, err := niwa.RegisterSession(t.Context(), w.prepare(t), niwa.RegisterOptions{SessionID: heldSession, Holder: example})
	must(t, err)
	l, err := niwa.ComposeLaunch(t.Context(), reg)
	must(t, err)
	return l
}

// again is what a program passes to start l's session again.
func (w *launchFixture) again(l *niwa.Launch) niwa.ResumeOptions {
	return niwa.ResumeOptions{InstancePath: l.Dir, SessionID: heldSession, Env: w.options().Env, Shell: theShell}
}

// conversation is where Claude Code keeps the session's conversation when the
// session runs in dir.
func (w *launchFixture) conversation(dir string) string {
	return filepath.Join(claudeconfig.ProjectDir(filepath.Join(w.home, ".claude"), dir), heldSession+".jsonl")
}

// converse gives the session a conversation in dir.
func (w *launchFixture) converse(t *testing.T, dir string) {
	t.Helper()
	path := w.conversation(dir)
	must(t, os.MkdirAll(filepath.Dir(path), 0o700))
	line, err := json.Marshal(map[string]string{"type": "user", "cwd": dir, "timestamp": "2026-01-02T03:04:05Z"})
	must(t, err)
	must(t, os.WriteFile(path, append(line, '\n'), 0o600))
}

// store is the path of a file in the workspace's launch store.
func (w *launchFixture) store(names ...string) string {
	return filepath.Join(append([]string{w.root, ".niwa-launch"}, names...)...)
}

// sameLaunch fails when a session's first launch and a later one differ in
// anything but their start ids, the order of the variables and where the mode
// came from: the later one's is the record.
func sameLaunch(t *testing.T, one, two *niwa.Launch) {
	t.Helper()
	plain := func(l *niwa.Launch) (niwa.Launch, []string) {
		c := *l
		env := slices.DeleteFunc(slices.Clone(l.Env), func(kv string) bool {
			return strings.HasPrefix(kv, "NIWA_START_ID=")
		})
		slices.Sort(env)
		c.Env, c.StartID, c.PermissionModeFrom = nil, "", ""
		return c, env
	}
	a, aEnv := plain(one)
	b, bEnv := plain(two)
	if fmt.Sprintf("%+v", a) != fmt.Sprintf("%+v", b) || one.FirstMessage != two.FirstMessage {
		t.Errorf("the launches are\n%+v\nand\n%+v", a, b)
	}
	if !slices.Equal(aEnv, bEnv) {
		t.Errorf("the variables are\n%q\nand\n%q", aEnv, bEnv)
	}
	if one.PermissionModeFrom != "workspace" || two.PermissionModeFrom != "recorded" {
		t.Errorf("the mode is from %q and then %q, want workspace and recorded", one.PermissionModeFrom, two.PermissionModeFrom)
	}
	if one.StartID == two.StartID || two.StartID == "" {
		t.Errorf("the start ids are %q and %q", one.StartID, two.StartID)
	}
}

// TestComposedLaunchResume has one process of the outside program start a
// session and another start it again from nothing but the folder, the id, the
// shell and its variables, and compares the stand-in's two starts.
func TestComposedLaunchResume(t *testing.T) {
	built := outsideProgram(t)
	w := newLaunchFixture(t, built.niwa, built.agent, recordedKind{name: "resume", machine: "dispatch_model = \"opus\"\ndispatch_permission_mode = \"acceptEdits\"\n"})
	first, one, message := w.startOutside(t, built.outside, "-launch", w.request(t, map[string]any{"Name": "Recorded Task"}))
	if message != w.task {
		t.Fatalf("the first message is %q, want the task", message)
	}

	w.writeMachine(t, "dispatch_model = \"haiku\"\ndispatch_permission_mode = \"acceptEdits\"\n")
	w.write(t, "work/.niwa/workspace.toml", w.workspace()+"\n[session]\ndefault_dispatch_profile = \"usual\"\n", 0o644)
	w.env[slices.Index(w.env, "NOT_MENTIONED=kept")] = "NOT_MENTIONED=changed"
	in, err := json.Marshal(map[string]any{
		"Instance": first.Registration.InstancePath, "SessionID": heldSession, "Shell": theShell,
		"LeaveOut": []string{"OTEL_RESOURCE_ATTRIBUTES"},
	})
	must(t, err)
	second, two, message := w.startOutside(t, built.outside, "-resume", in)
	for _, s := range []agentStart{one, two} {
		t.Logf("a start in %s: %q", filepath.Base(s.Dir), s.Args)
	}

	if message != "" {
		t.Errorf("the resumed session is sent %q", message)
	}
	if one.Dir != two.Dir {
		t.Errorf("the session ran in %s and then in %s", one.Dir, two.Dir)
	}
	if !slices.Equal(one.Args[:2], []string{"--session-id", heldSession}) || !slices.Equal(two.Args[:2], []string{"--resume", heldSession}) || !slices.Equal(one.Args[2:], two.Args[2:]) {
		t.Errorf("the arguments are\n%q\nand then\n%q", one.Args, two.Args)
	}
	sorted := func(env []string) []string {
		env = slices.DeleteFunc(slices.Clone(env), func(kv string) bool { return strings.HasPrefix(kv, "NIWA_START_ID=") })
		slices.Sort(env)
		return env
	}
	want := sorted(one.Env)
	want[slices.Index(want, "NOT_MENTIONED=kept")] = "NOT_MENTIONED=changed"
	if got := sorted(two.Env); !slices.Equal(want, got) {
		t.Errorf("the variables are\n%q\nand then, but for the one that changed,\n%q", want, got)
	}
	if a, b := first.Launch, second.Launch; a.Settings != b.Settings || a.Model != b.Model || a.PermissionMode != b.PermissionMode || a.DispatchID != b.DispatchID || a.StartID == b.StartID || len(b.Warnings) > 0 {
		t.Errorf("the launches are\n%+v\nand then\n%+v", a, b)
	}
}

// Every call that can't be answered is refused with its own reason, changes no
// file, and says nothing of the task or a variable's value.
func TestComposeResumeRefuses(t *testing.T) {
	type change func(t *testing.T, w *launchFixture, l *niwa.Launch, o *niwa.ResumeOptions)
	option := func(f func(o *niwa.ResumeOptions)) change {
		return func(_ *testing.T, _ *launchFixture, _ *niwa.Launch, o *niwa.ResumeOptions) { f(o) }
	}
	record := func(name string, old, new string) change {
		return func(t *testing.T, w *launchFixture, l *niwa.Launch, _ *niwa.ResumeOptions) {
			path := w.store(strings.NewReplacer("<dispatch>", l.DispatchID, "<session>", heldSession).Replace(name))
			if name == "<mapping>" {
				path = filepath.Join(w.root, ".niwa", "sessions", heldSession+".json")
			}
			text := string(contents(t, path))
			old := strings.NewReplacer("<dispatch>", l.DispatchID, "<instance>", l.Dir).Replace(old)
			if !strings.Contains(text, old) {
				t.Fatalf("%s doesn't hold %q", path, old)
			}
			replace(t, path, strings.ReplaceAll(text, old, new))
		}
	}
	state := func(old, new string) change {
		return func(t *testing.T, _ *launchFixture, l *niwa.Launch, _ *niwa.ResumeOptions) {
			path := filepath.Join(l.Dir, ".niwa", "instance.json")
			text := string(contents(t, path))
			if !strings.Contains(text, old) {
				t.Fatalf("the instance's state doesn't hold %q", old)
			}
			replace(t, path, strings.Replace(text, old, new, 1))
		}
	}
	// The conversation is in the clone, and not in the instance's own folder.
	inClone := func(more change) change {
		return func(t *testing.T, w *launchFixture, l *niwa.Launch, o *niwa.ResumeOptions) {
			must(t, os.Remove(w.conversation(l.Dir)))
			w.converse(t, filepath.Join(l.Dir, "all", "app"))
			more(t, w, l, o)
		}
	}
	other := "88888888-8888-4888-8888-888888888888"
	for _, c := range []struct {
		name, reason string
		change       change
	}{
		{"a task without NotStarted", "request-invalid", option(func(o *niwa.ResumeOptions) { o.Task = "planted-task" })},
		{"plugin folders", "request-invalid", option(func(o *niwa.ResumeOptions) { o.PluginDirs = []string{"/plugins"} })},
		{"a relative folder", "request-invalid", option(func(o *niwa.ResumeOptions) { o.InstancePath = filepath.Base(o.InstancePath) })},
		{"a relative shell", "request-invalid", option(func(o *niwa.ResumeOptions) { o.Shell = "sh" })},
		{"telemetry attributes", "request-invalid", option(func(o *niwa.ResumeOptions) { o.Env = os.Environ() })},
		{"an id that isn't one", "session-id-invalid", option(func(o *niwa.ResumeOptions) { o.SessionID = "../" + heldSession })},
		{"an id in capitals", "session-id-invalid", option(func(o *niwa.ResumeOptions) { o.SessionID = "AAAAAAAA-9999-4999-8999-999999999999" })},
		{"a relative niwa path", "niwa-path-invalid", option(func(o *niwa.ResumeOptions) { o.NiwaPath = "niwa" })},
		{"a niwa that isn't there", "niwa-path-invalid", option(func(o *niwa.ResumeOptions) { o.NiwaPath = "/nothing/niwa" })},
		{"a niwa inside the instance", "niwa-path-invalid", func(t *testing.T, _ *launchFixture, l *niwa.Launch, o *niwa.ResumeOptions) {
			o.NiwaPath = filepath.Join(l.Dir, "niwa")
			must(t, os.WriteFile(o.NiwaPath, []byte("#!/bin/sh\n"), 0o755))
		}},
		{"a link to a niwa inside the instance", "niwa-path-invalid", func(t *testing.T, w *launchFixture, l *niwa.Launch, o *niwa.ResumeOptions) {
			inside := filepath.Join(l.Dir, "niwa")
			must(t, os.WriteFile(inside, []byte("#!/bin/sh\n"), 0o755))
			o.NiwaPath = filepath.Join(w.base, "niwa")
			must(t, os.Symlink(inside, o.NiwaPath))
		}},
		{"a variable with another value", "environment-mismatch", option(func(o *niwa.ResumeOptions) { o.Env = append(o.Env, "NOT_MENTIONED=planted-other") })},
		{"no Claude Code on the PATH", "claude-not-found", func(t *testing.T, w *launchFixture, _ *niwa.Launch, _ *niwa.ResumeOptions) {
			must(t, os.Remove(filepath.Join(w.bin, "claude")))
		}},
		{"a folder that's gone", "instance-gone", func(t *testing.T, _ *launchFixture, l *niwa.Launch, _ *niwa.ResumeOptions) {
			must(t, os.RemoveAll(l.Dir))
		}},
		{"a folder that is a link", "instance-gone", func(t *testing.T, w *launchFixture, l *niwa.Launch, _ *niwa.ResumeOptions) {
			must(t, os.Rename(l.Dir, filepath.Join(w.base, "moved")))
			must(t, os.Symlink(filepath.Join(w.base, "moved"), l.Dir))
		}},
		{"a folder whose removal stopped part of the way", "instance-gone", state(`"lifecycle": "ready"`, `"lifecycle": "removing"`)},
		{"a folder that lost its state file", "instance-gone", func(t *testing.T, _ *launchFixture, l *niwa.Launch, _ *niwa.ResumeOptions) {
			must(t, os.Remove(filepath.Join(l.Dir, ".niwa", "instance.json")))
		}},
		{"a folder whose state doesn't parse", "failed", state("{", "")},
		{"a session nobody registered", "session-not-registered", option(func(o *niwa.ResumeOptions) { o.SessionID = other })},
		{"a folder that isn't the session's", "session-not-registered", func(t *testing.T, w *launchFixture, l *niwa.Launch, o *niwa.ResumeOptions) {
			o.InstancePath = w.prepare(t).Path
		}},
		{"a holder record of another folder", "session-not-registered", record("holders/<session>.json", "<instance>", "/elsewhere")},
		{"a registration that wasn't finished", "session-not-registered", record("holders/<session>.json", `"registered_at"`, `"unfinished_at"`)},
		{"a holder record with another dispatch id", "invalid-record", record("holders/<session>.json", "<dispatch>", other)},
		{"a holder record that doesn't parse", "invalid-record", record("holders/<session>.json", "{", "")},
		{"a launch record of another session", "invalid-record", record("<dispatch>.json", heldSession, other)},
		{"a launch record of another instance", "invalid-record", record("<dispatch>.json", `"instance_name": "`, `"instance_name": "x`)},
		{"a launch record with a mode niwa can't order", "invalid-record", record("<dispatch>.json", `"permission_mode": "bypassPermissions"`, `"permission_mode": "yolo"`)},
		{"a launch record whose hook runs another niwa", "invalid-record", record("<dispatch>.json", "/hook-niwa/", "/hook-other/")},
		{"a launch record of an earlier niwa", "invalid-record", record("<dispatch>.json", "startup|resume|clear|compact", "resume")},
		{"a session record of another dispatch", "invalid-record", record("<mapping>", "<dispatch>", other)},
		{"a session record that's gone", "invalid-record", func(t *testing.T, w *launchFixture, _ *niwa.Launch, _ *niwa.ResumeOptions) {
			must(t, os.Remove(filepath.Join(w.root, ".niwa", "sessions", heldSession+".json")))
		}},
		{"NotStarted with a conversation", "session-started", option(func(o *niwa.ResumeOptions) { o.NotStarted, o.Task = true, "planted-task" })},
		{"no conversation", "transcript-gone", func(t *testing.T, w *launchFixture, l *niwa.Launch, _ *niwa.ResumeOptions) {
			must(t, os.Remove(w.conversation(l.Dir)))
		}},
		{"a folder of conversations that can't be read", "state-unknown", func(t *testing.T, w *launchFixture, l *niwa.Launch, _ *niwa.ResumeOptions) {
			projects := filepath.Dir(filepath.Dir(w.conversation(l.Dir)))
			must(t, os.RemoveAll(projects))
			must(t, os.WriteFile(projects, nil, 0o600))
		}},
		{"the same with NotStarted", "state-unknown", func(t *testing.T, w *launchFixture, l *niwa.Launch, o *niwa.ResumeOptions) {
			projects := filepath.Dir(filepath.Dir(w.conversation(l.Dir)))
			must(t, os.RemoveAll(projects))
			must(t, os.WriteFile(projects, nil, 0o600))
			o.NotStarted = true
		}},
		{"a conversation whose folder is gone", "transcript-dir-gone", inClone(func(t *testing.T, _ *launchFixture, l *niwa.Launch, _ *niwa.ResumeOptions) {
			must(t, os.RemoveAll(filepath.Join(l.Dir, "all", "app")))
		})},
		{"a conversation whose folder lacks the workspace's hooks", "hooks-missing", inClone(func(t *testing.T, w *launchFixture, _ *niwa.Launch, _ *niwa.ResumeOptions) {
			w.write(t, "work/.niwa/hooks/pre_tool_use/gate.sh", "#!/bin/sh\nexit 0\n", 0o755)
			w.write(t, "work/.niwa/workspace.toml", w.workspace()+"\n[[claude.hooks.pre_tool_use]]\nmatcher = \"Bash\"\nscripts = [\"hooks/pre_tool_use/gate.sh\"]\n", 0o644)
		})},
		{"a conversation whose folder isn't trusted", "dir-not-trusted", inClone(func(t *testing.T, w *launchFixture, _ *niwa.Launch, _ *niwa.ResumeOptions) {
			w.write(t, "home/.claude.json", "{}", 0o600)
		})},
		{"a workspace configuration that doesn't parse", "failed", func(t *testing.T, w *launchFixture, _ *niwa.Launch, _ *niwa.ResumeOptions) {
			w.write(t, "work/.niwa/workspace.toml", "[workspace\n", 0o644)
		}},
		{"a machine's configuration that doesn't parse", "failed", func(t *testing.T, w *launchFixture, _ *niwa.Launch, _ *niwa.ResumeOptions) {
			w.write(t, "home/.config/niwa/config.toml", "[global\n", 0o600)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := launchHere(t, recordedKind{name: "skips"})
			must(t, os.Setenv("THEIRS", "planted-variable"))
			l := w.start(t)
			w.converse(t, l.Dir)
			o := w.again(l)
			c.change(t, w, l, &o)
			var again *niwa.Launch
			var err error
			var paths []string
			quietly(t, func() {
				before := w.files(t)
				again, err = niwa.ComposeResume(t.Context(), o)
				paths = changed(before, w.files(t))
			})
			if again != nil || err == nil {
				t.Fatalf("resume accepted it: %v", again)
			}
			if reason := reasonOf(t, "ComposeResume", err); reason != c.reason {
				t.Errorf("the reason is %s, want %s: %v", reason, c.reason, err)
			}
			t.Log(err)
			// "failed" says nothing by itself, so these messages have to say why.
			file := map[string]string{
				"a workspace configuration that doesn't parse": "/work/.niwa/workspace.toml",
				"a machine's configuration that doesn't parse": "/home/.config/niwa/config.toml",
			}[c.name]
			if file != "" && !strings.Contains(err.Error(), file+", line 2: not valid TOML") {
				t.Errorf("the message lacks the file, the line or the cause: %v", err)
			}
			if earlier := "start hook runs only on a resume"; strings.Contains(err.Error(), earlier) != (c.name == "a launch record of an earlier niwa") {
				t.Errorf("the message of the record of an earlier niwa, and no other, says %q: %v", earlier, err)
			}
			if len(paths) > 0 {
				t.Errorf("the refusal changed %q", paths)
			}
			for _, planted := range []string{"planted-", "first line"} {
				if strings.Contains(err.Error(), planted) {
					t.Errorf("the message holds a variable's value or the task: %v", err)
				}
			}
		})
	}
	t.Run("an ended context", func(t *testing.T) {
		ended, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := niwa.ComposeResume(ended, niwa.ResumeOptions{}); !errors.Is(err, context.Canceled) || reasonOf(t, "ComposeResume", err) != "failed" {
			t.Errorf("a call whose context ended gave %v", err)
		}
	})
}

// A program that got the wrong idea of whether its session started is told, and
// the call it makes next succeeds.
func TestComposeResumeAfterAWrongAnswer(t *testing.T) {
	w := launchHere(t, recordedKind{name: "skips"})
	l := w.start(t)
	reason := func(o niwa.ResumeOptions) string {
		t.Helper()
		_, err := niwa.ComposeResume(t.Context(), o)
		return reasonOf(t, "ComposeResume", err)
	}
	o := w.again(l)
	if got := reason(o); got != "transcript-gone" {
		t.Fatalf("a session that never started gives %s", got)
	}
	// The program doesn't know whether the task was taken, so it sends none.
	o.NotStarted = true
	again, err := niwa.ComposeResume(t.Context(), o)
	must(t, err)
	if again.FirstMessage != "" || !slices.Equal(again.Args, l.Args) {
		t.Errorf("without a task the launch sends %q with %q, want nothing with %q", again.FirstMessage, again.Args, l.Args)
	}
	// With it, the launch is the first one.
	o.Task = w.task
	again, err = niwa.ComposeResume(t.Context(), o)
	must(t, err)
	sameLaunch(t, l, again)

	w.converse(t, l.Dir)
	if got := reason(o); got != "session-started" {
		t.Fatalf("a session with a conversation gives %s", got)
	}
	o.NotStarted, o.Task = false, ""
	again, err = niwa.ComposeResume(t.Context(), o)
	must(t, err)
	if want := append([]string{"--resume", heldSession}, l.Args[2:]...); again.FirstMessage != "" || !slices.Equal(again.Args, want) || again.Dir != l.Dir {
		t.Errorf("the resume runs %q in %s and sends %q", again.Args, again.Dir, again.FirstMessage)
	}
}

// A conversation Claude Code moved to a folder of the instance goes on there.
func TestComposeResumeFollowsTheConversation(t *testing.T) {
	for _, folder := range []string{"a clone", "a worktree"} {
		t.Run(folder, func(t *testing.T) {
			w := launchHere(t, recordedKind{name: "skips"})
			l := w.start(t)
			in := filepath.Join(l.Dir, "all", "app")
			if folder == "a worktree" {
				in = w.worktree(t, l.Dir)
			}
			w.converse(t, in)
			w.trust(t, in)
			again, err := niwa.ComposeResume(t.Context(), w.again(l))
			must(t, err)
			if again.Dir != in || again.Settings != l.Settings {
				t.Errorf("the session goes on in %s with %s, want %s with %s", again.Dir, again.Settings, in, l.Settings)
			}
		})
	}
}

// Another niwa for the hooks replaces one link and no other file, and with none
// named a link that leads nowhere is a warning.
func TestComposeResumeMovesTheNiwa(t *testing.T) {
	w := launchHere(t, recordedKind{name: "skips"})
	niwaAt := func(name string) string {
		w.write(t, name, "#!/bin/sh\n", 0o755)
		return filepath.Join(w.base, name)
	}
	old, moved := niwaAt("old/niwa"), filepath.Join(w.base, "new", "niwa")
	w.niwa = old
	l := w.start(t)
	w.converse(t, l.Dir)
	link := w.store("hook-niwa", filepath.Base(l.Dir), "niwa")
	leads := func() string {
		to, err := os.Readlink(link)
		must(t, err)
		return to
	}

	again, err := niwa.ComposeResume(t.Context(), w.again(l))
	must(t, err)
	if len(again.Warnings) > 0 {
		t.Errorf("with the niwa in place the warnings are %q", again.Warnings)
	}
	must(t, os.Rename(filepath.Dir(old), filepath.Dir(moved)))
	before := w.files(t)
	again, err = niwa.ComposeResume(t.Context(), w.again(l))
	must(t, err)
	if len(again.Warnings) != 1 || !strings.Contains(again.Warnings[0], "NiwaPath") || leads() != old {
		t.Errorf("with the niwa gone the link leads to %s and the warnings are %q", leads(), again.Warnings)
	}
	o := w.again(l)
	o.NiwaPath = moved
	again, err = niwa.ComposeResume(t.Context(), o)
	must(t, err)
	rel, err := filepath.Rel(w.base, link)
	must(t, err)
	if paths := changed(before, w.files(t)); leads() != moved || len(again.Warnings) > 0 || !slices.Equal(paths, []string{rel}) {
		t.Errorf("the link leads to %s, the warnings are %q and the files that changed are %q", leads(), again.Warnings, paths)
	}
}

// The stricter of the recorded mode and the one that applies now is used, and a
// narrower one is recorded, for good.
func TestComposeResumeModes(t *testing.T) {
	w := launchHere(t, recordedKind{name: "asks", asks: true})
	l := w.start(t)
	w.converse(t, l.Dir)
	path := w.store(l.DispatchID + ".json")
	recorded := func() string {
		var rec struct {
			PermissionMode string `json:"permission_mode"`
		}
		must(t, json.Unmarshal(contents(t, path), &rec))
		return rec.PermissionMode
	}
	record := func(mode string) {
		rec, err := workspace.ReadLaunchRecordStrict(w.root, l.DispatchID)
		must(t, err)
		rec.PermissionMode = mode
		must(t, launchreg.WriteLaunchRecord(w.root, rec))
	}
	modes := []string{"plan", "default", "acceptEdits", "bypassPermissions"}
	check := func(was, now, want, from, wantRecorded string, warns bool) {
		t.Helper()
		record(was)
		setting := ""
		if now != "" {
			setting = fmt.Sprintf("dispatch_permission_mode = %q\n", now)
		}
		w.writeMachine(t, setting)
		again, err := niwa.ComposeResume(t.Context(), w.again(l))
		must(t, err)
		arg := ""
		if i := slices.Index(again.Args, "--permission-mode"); i >= 0 {
			arg = again.Args[i+1]
		}
		if again.PermissionMode != want || arg != want || recorded() != wantRecorded {
			t.Errorf("recorded %q and now %q give %q, the argument %q and the record %q; want %q and the record %q", was, now, again.PermissionMode, arg, recorded(), want, wantRecorded)
		}
		if again.PermissionModeFrom != from {
			t.Errorf("recorded %q and now %q: the mode is from %q, want %q", was, now, again.PermissionModeFrom, from)
		}
		if got := len(again.Warnings) == 1 && strings.Contains(again.Warnings[0], now); got != warns || !warns && len(again.Warnings) > 0 {
			t.Errorf("recorded %q and now %q: the warnings are %q", was, now, again.Warnings)
		}
	}
	for i, was := range modes {
		for j, now := range modes {
			want, from := was, "recorded"
			if j < i {
				want, from = now, "machine"
			}
			check(was, now, want, from, want, false)
		}
		for _, now := range []string{"auto", "dontAsk"} {
			check(was, now, was, "recorded", was, true)
		}
	}
	// No mode counts as default.
	check("", "", "", "", "", false)
	check("", "bypassPermissions", "", "", "", false)
	check("", "plan", "plan", "machine", "plan", false)
	check("bypassPermissions", "", "default", "", "default", false)
	check("plan", "", "plan", "recorded", "plan", false)
	check("", "auto", "", "", "", true)
}

// A plugin folder niwa gave the session and that's gone is named in the refusal,
// and nothing is written.
func TestComposeResumeNamesAPluginFolderThatIsGone(t *testing.T) {
	w := launchHere(t, recordedKind{name: "asks", asks: true})
	l := w.start(t)
	w.converse(t, l.Dir)
	if len(l.PluginDirs) == 0 {
		t.Fatal("niwa gave the session no plugin folder")
	}
	gone := l.PluginDirs[0]
	must(t, os.RemoveAll(gone))
	before := w.files(t)
	again, err := niwa.ComposeResume(t.Context(), w.again(l))
	if again != nil || err == nil {
		t.Fatalf("resume accepted it: %v", again)
	}
	if reason := reasonOf(t, "ComposeResume", err); reason != "failed" || !strings.Contains(err.Error(), gone) {
		t.Errorf("the reason is %s, and %s has to be named: %v", reason, gone, err)
	}
	if paths := changed(before, w.files(t)); len(paths) > 0 {
		t.Errorf("the refusal changed %q", paths)
	}
}

// While another command holds the instance, a resume with something to write
// under its lock is refused and leaves everything as it was, the settings file
// too, and one with nothing to write goes on.
func TestComposeResumeLocked(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(t *testing.T, w *launchFixture, o *niwa.ResumeOptions)
		locked bool
	}{
		{"nothing to write", func(*testing.T, *launchFixture, *niwa.ResumeOptions) {}, false},
		{"a narrower mode", func(t *testing.T, w *launchFixture, _ *niwa.ResumeOptions) {
			w.writeMachine(t, "dispatch_permission_mode = \"plan\"\n")
		}, true},
		{"another niwa", func(t *testing.T, w *launchFixture, o *niwa.ResumeOptions) {
			w.write(t, "other/niwa", "#!/bin/sh\n", 0o755)
			o.NiwaPath = filepath.Join(w.base, "other", "niwa")
		}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := launchHere(t, recordedKind{name: "skips"})
			l := w.start(t)
			w.converse(t, l.Dir)
			// A settings file that was written over would show it.
			replace(t, l.Settings, "{}")
			o := w.again(l)
			c.change(t, w, &o)
			release, err := launchreg.Lock(l.Dir, "destroy")
			must(t, err)
			before := w.files(t)
			_, err = niwa.ComposeResume(t.Context(), o)
			if !c.locked {
				must(t, err)
				release()
				return
			}
			if reason := reasonOf(t, "ComposeResume", err); reason != "instance-locked" {
				t.Errorf("the reason is %s: %v", reason, err)
			}
			if paths := changed(before, w.files(t)); len(paths) > 0 {
				t.Errorf("the refusal changed %q", paths)
			}
			release()
			_, err = niwa.ComposeResume(t.Context(), o)
			must(t, err)
			paths := slices.DeleteFunc(changed(before, w.files(t)), func(p string) bool { return strings.Contains(p, "/locks/") })
			if len(paths) != 2 || !strings.HasPrefix(paths[0], "work/.niwa-launch/") || !strings.HasSuffix(paths[1], "/launch-settings.json") {
				t.Errorf("with the lock free the call changed %q, want the settings file and one more", paths)
			}
		})
	}
}

// A program in an agent's session, or one niwa can't place, resumes nothing and
// changes nothing. The other two calls after a prepare don't ask.
func TestResumeInsideAnAgent(t *testing.T) {
	for _, c := range []struct {
		name, variable, reason string
		above                  callerplace.Verdict
	}{
		{"a variable of Claude Code's", "CLAUDECODE", "inside-agent-session", callerplace.AncestryNone},
		{"an agent above", "", "inside-agent-session", callerplace.AncestryAgent},
		{"a process above that can't be read", "", "caller-unplaced", callerplace.AncestryUnknown},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := launchHere(t, recordedKind{name: "skips"})
			inst := w.prepare(t)
			above := callerplace.AncestryNone
			t.Cleanup(callerplace.StubAncestry(func() callerplace.AncestryVerdict {
				return callerplace.AncestryVerdict{Verdict: above, Detail: "process 7 of the test"}
			}))
			inside := func(in bool) {
				above = callerplace.AncestryNone
				if in {
					above = c.above
				}
				if c.variable != "" {
					must(t, os.Unsetenv(c.variable))
					if in {
						must(t, os.Setenv(c.variable, "planted-value"))
					}
				}
			}
			inside(true)
			reg, err := niwa.RegisterSession(t.Context(), inst, niwa.RegisterOptions{SessionID: heldSession, Holder: example})
			must(t, err)
			l, err := niwa.ComposeLaunch(t.Context(), reg)
			must(t, err)

			w.converse(t, l.Dir)
			w.writeMachine(t, "dispatch_permission_mode = \"plan\"\n")
			w.write(t, "other/niwa", "#!/bin/sh\n", 0o755)
			o := w.again(l)
			o.NiwaPath = filepath.Join(w.base, "other", "niwa")
			o.Env = slices.DeleteFunc(o.Env, func(kv string) bool { return strings.HasPrefix(kv, c.variable+"=") && c.variable != "" })
			before := w.files(t)
			_, err = niwa.ComposeResume(t.Context(), o)
			if reason := reasonOf(t, "ComposeResume", err); reason != c.reason {
				t.Errorf("the reason is %s, want %s: %v", reason, c.reason, err)
			}
			if !strings.Contains(err.Error(), "resumed only outside an agent's session") || strings.Contains(err.Error(), "planted-value") {
				t.Errorf("the message is %v", err)
			}
			if paths := changed(before, w.files(t)); len(paths) > 0 {
				t.Errorf("the refusal changed %q", paths)
			}
			inside(false)
			again, err := niwa.ComposeResume(t.Context(), o)
			must(t, err)
			if again.PermissionMode != "plan" {
				t.Errorf("from outside, the mode is %q", again.PermissionMode)
			}
		})
	}
}

// Neither the task nor a variable's value is in any file or printed form after a
// resume.
func TestAResumeKeepsPlantedValuesOut(t *testing.T) {
	w := launchHere(t, recordedKind{name: "skips"})
	w.task = "planted-task"
	must(t, os.Setenv("THEIRS", "planted-variable"))
	l := w.start(t)
	o := w.again(l)
	o.NotStarted, o.Task = true, w.task
	again, err := niwa.ComposeResume(t.Context(), o)
	must(t, err)
	if again.FirstMessage != w.task || !slices.Contains(again.Env, "THEIRS=planted-variable") {
		t.Error("the launch lost the task or a variable")
	}
	for _, v := range []any{o, &o, *again, again} {
		leavesOut(t, v, "planted-task", "planted-variable")
		if text := fmt.Sprint(v); !strings.Contains(text, filepath.Base(l.Dir)) {
			t.Errorf("%T shows too little: %q", v, text)
		}
	}
	for path, f := range w.files(t) {
		if path != "bin/runs.jsonl" && bytes.Contains(f.data, []byte("planted-")) {
			t.Errorf("%s holds a planted value", path)
		}
	}
}

// The program doesn't know whether the task was taken, so it starts the
// session with none: nothing is sent, and the id is the same.
func TestASessionStartsWithoutItsTask(t *testing.T) {
	built := outsideProgram(t)
	w := launchHere(t, recordedKind{name: "skips"})
	l := w.start(t)
	_, err := niwa.ComposeResume(t.Context(), w.again(l))
	if reason := reasonOf(t, "ComposeResume", err); reason != "transcript-gone" {
		t.Fatalf("a session that never started gives %s", reason)
	}
	in, err := json.Marshal(map[string]any{
		"Instance": l.Dir, "SessionID": heldSession, "Shell": theShell, "NotStarted": true,
		"LeaveOut": []string{"OTEL_RESOURCE_ATTRIBUTES"},
	})
	must(t, err)
	_, start, message := w.startOutside(t, built.outside, "-resume", in)
	if message != "" || start.Dir != l.Dir || !slices.Equal(start.Args, l.Args) {
		t.Errorf("the session runs %q in %s and is sent %q, want %q in %s and nothing", start.Args, start.Dir, message, l.Args, l.Dir)
	}
	if !slices.Equal(start.Args[:2], []string{"--session-id", heldSession}) {
		t.Errorf("the session isn't created under its id: %q", start.Args)
	}
}

// A session that was registered and never started comes back a day later, though
// removal passes ran. The same passes take the record of a session no program
// holds.
func TestAnOldRegistrationIsResumed(t *testing.T) {
	w := launchHere(t, recordedKind{name: "skips"})
	l := w.start(t)
	const lone = "77777777-7777-4777-8777-777777777777"
	day := time.Now().Add(-24 * time.Hour)
	for _, id := range []string{l.DispatchID, lone} {
		rec, err := workspace.ReadLaunchRecordStrict(w.root, l.DispatchID)
		must(t, err)
		rec.WrittenAt = day
		if id == lone {
			rec.DispatchID, rec.SessionID, rec.InstanceName = lone, lone, "work+gone-0a1b2c3d"
		}
		must(t, launchreg.WriteLaunchRecord(w.root, rec))
	}
	// Claude Code has run on this machine, or no pass could tell.
	must(t, os.MkdirAll(filepath.Join(w.home, ".claude", "projects"), 0o700))
	for _, after := range []time.Duration{time.Hour, 12 * time.Hour, 24 * time.Hour} {
		t.Logf("a pass said:\n%s", w.pass(t, after))
	}
	if isThere(w.store(lone + ".json")) {
		t.Error("the passes left the record of a session with no transcript and no holder")
	}
	o := w.again(l)
	o.NotStarted, o.Task = true, w.task
	again, err := niwa.ComposeResume(t.Context(), o)
	must(t, err)
	sameLaunch(t, l, again)
}

// A resume measures no disk and runs no removal pass.
func TestComposeResumeOnAFullDisk(t *testing.T) {
	w := launchHere(t, recordedKind{name: "skips"})
	l := w.start(t)
	w.converse(t, l.Dir)
	// One a pass would take now.
	t.Cleanup(niwa.SetClock(func() time.Time { return time.Now().Add(-24 * time.Hour) }))
	stale := w.prepare(t)
	w.write(t, "home/.config/niwa/config.toml", "[global.admission]\ndisk_floor_gib = 1000000000\n", 0o600)
	if _, err := niwa.PrepareInstance(t.Context(), w.options()); reasonOf(t, "PrepareInstance", err) != "disk-floor" {
		t.Fatalf("the room isn't below the floor: %v", err)
	}
	_, err := niwa.ComposeResume(t.Context(), w.again(l))
	must(t, err)
	if !isThere(stale.Path) {
		t.Error("the resume ran a removal pass")
	}
	if said := w.pass(t, 0); isThere(stale.Path) {
		t.Errorf("a pass doesn't take the stale instance either:\n%s", said)
	}
}
