package niwa_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// startsOver is what the stand-in prints once its start hooks are done. The
// outside program ends its wait there, so a refused start takes no 30 seconds.
const startsOver = "waiting for a message"

// lines decodes a file of the stand-in's with one JSON value a line.
func lines[T any](t *testing.T, w *launchFixture, name string) []T {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(w.bin, name))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	must(t, err)
	var all []T
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var v T
		must(t, json.Unmarshal([]byte(line), &v))
		all = append(all, v)
	}
	return all
}

// launchInput is what the outside program reads to start a session, and
// resumeInput to start it again. more is laid over it.
func (w *launchFixture) launchInput(t *testing.T, more map[string]any) []byte {
	t.Helper()
	var in map[string]any
	must(t, json.Unmarshal(w.request(t, map[string]any{}), &in))
	return laidOver(t, in, more)
}

func (w *launchFixture) resumeInput(t *testing.T, more map[string]any) []byte {
	t.Helper()
	return laidOver(t, map[string]any{
		"Instance": w.instances(t)[0], "SessionID": heldSession, "Shell": theShell,
		"LeaveOut": []string{"OTEL_RESOURCE_ATTRIBUTES"},
	}, more)
}

func laidOver(t *testing.T, in, more map[string]any) []byte {
	t.Helper()
	in["Over"] = startsOver
	for name, value := range more {
		in[name] = value
	}
	data, err := json.Marshal(in)
	must(t, err)
	return data
}

// refusedStart has the outside program start a session whose hooks don't all
// run, and checks what it says, that the process has ended and that no message
// reached it.
func (w *launchFixture) refusedStart(t *testing.T, program, mode string, in []byte, missing ...string) {
	t.Helper()
	messages := len(lines[string](t, w, "messages"))
	out := w.detached(t, program, mode, in).wait(t)
	if out.exit == 0 || !strings.HasPrefix(out.stderr, "hooks-not-confirmed: ") || out.stdout != "" {
		t.Fatalf("the outside program exits %d, printing %q, and says %q", out.exit, out.stdout, out.stderr)
	}
	t.Logf("a refused start: %s", strings.TrimSpace(out.stderr))
	for _, place := range []string{folderPlace, launchPlace} {
		if strings.Contains(out.stderr, place) != slices.Contains(missing, place) {
			t.Errorf("the hooks that didn't run are %q, and the program says %s", missing, out.stderr)
		}
	}
	held := lines[int](t, w, "held")
	if err := syscall.Kill(held[len(held)-1], 0); !errors.Is(err, syscall.ESRCH) {
		t.Errorf("the session's process is still there: %v", err)
	}
	if n := len(lines[string](t, w, "messages")); n != messages {
		t.Errorf("%d messages reached the refused session", n-messages)
	}
}

// context is what the start hooks of the last start told the session.
func (w *launchFixture) context(t *testing.T) string {
	t.Helper()
	all := lines[string](t, w, "context")
	if len(all) == 0 {
		t.Fatal("no session ran its start hooks")
	}
	return all[len(all)-1]
}

// marksOf is the marks a start left.
func (w *launchFixture) marksOf(t *testing.T, startID string) []string {
	t.Helper()
	found, err := filepath.Glob(w.store("starts", heldSession+"."+startID+".*"))
	must(t, err)
	for i, path := range found {
		found[i] = strings.TrimPrefix(filepath.Ext(path), ".")
	}
	return found
}

// TestConfirmHooksOnRealStarts has the outside program start the stand-in,
// which runs the start hooks as Claude Code does, and confirm each start before
// it sends anything: a first start, a resume, and a resume in a worktree after
// niwa apply.
func TestConfirmHooksOnRealStarts(t *testing.T) {
	built := outsideProgram(t)
	w := newLaunchFixture(t, built.niwa, built.agent, recordedKind{name: "confirmed"})
	both := []string{"folder", "launch"}

	first, start, message := w.startOutside(t, built.outside, "-launch", w.launchInput(t, nil))
	if message != w.task || !slices.Equal(w.marksOf(t, first.Launch.StartID), both) {
		t.Errorf("the first start left the marks %q and was sent %q", w.marksOf(t, first.Launch.StartID), message)
	}
	if said := w.context(t); !strings.Contains(said, "This directory is a niwa instance root") {
		t.Errorf("the session's context is %q", said)
	}
	t.Logf("a confirmed first start in %s", filepath.Base(start.Dir))
	if resumed(t, w) {
		t.Error("the first start is recorded as a resume")
	}

	second, _, message := w.startOutside(t, built.outside, "-resume", w.resumeInput(t, nil))
	if message != "" || !slices.Equal(w.marksOf(t, second.Launch.StartID), both) {
		t.Errorf("the resume left the marks %q and was sent %q", w.marksOf(t, second.Launch.StartID), message)
	}
	if !resumed(t, w) {
		t.Error("the resume isn't recorded in the session's state")
	}
	t.Logf("a confirmed resume in %s", filepath.Base(second.Launch.Dir))

	in := w.worktree(t, start.Dir)
	must(t, os.Remove(w.conversation(start.Dir)))
	w.converse(t, in)
	w.trust(t, in)
	w.dir = start.Dir
	w.quiet(t, "apply")
	third, start, _ := w.startOutside(t, built.outside, "-resume", w.resumeInput(t, nil))
	if start.Dir != in || !slices.Equal(w.marksOf(t, third.Launch.StartID), both) {
		t.Errorf("the session runs in %s, want %s, and left the marks %q", start.Dir, in, w.marksOf(t, third.Launch.StartID))
	}
	if said := w.context(t); !strings.Contains(said, "isn't the instance's root") {
		t.Errorf("the session's context in the worktree is %q", said)
	}
	t.Logf("a confirmed resume in the worktree %s", filepath.Base(in))
}

// resumed is whether the session's state says it was resumed.
func resumed(t *testing.T, w *launchFixture) bool {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(workspace.LaunchDir(w.root), "session-state", heldSession+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return false
	}
	must(t, err)
	return strings.Contains(string(data), "resume")
}

// otherNiwa puts another niwa first on the PATH: it has the named start hooks,
// and prints its help for any other.
func (w *launchFixture) otherNiwa(t *testing.T, has ...string) {
	t.Helper()
	script := "#!/bin/sh\ncase \"$*\" in\n"
	for _, hook := range has {
		script += "'" + hook + "') exec '" + w.niwa + "' " + hook + ";;\n"
	}
	w.write(t, "bin/niwa", script+"esac\necho 'Usage: another niwa'\necho 'Usage: another niwa' >&2\n", 0o755)
}

// Whatever keeps a start hook from running, the start is refused, and the
// message names each place whose hook didn't. The session never gets the task,
// nor the help text of a niwa that has no such hook.
func TestConfirmHooksRefusesRealStarts(t *testing.T) {
	built := outsideProgram(t)
	const contextHook, launchHook = "instance context", "instance resumed-hook"
	for name, c := range map[string]struct {
		other   bool
		has     []string
		add     []string
		missing []string
	}{
		"a niwa with neither hook":             {other: true, missing: []string{folderPlace, launchPlace}},
		"a niwa without the folder's":          {other: true, has: []string{launchHook}, missing: []string{folderPlace}},
		"a niwa without the launch's":          {other: true, has: []string{contextHook}, missing: []string{launchPlace}},
		"hooks turned off by the caller again": {add: []string{"CLAUDE_CODE_SIMPLE=1"}, missing: []string{folderPlace, launchPlace}},
	} {
		t.Run(name, func(t *testing.T) {
			w := newLaunchFixture(t, built.niwa, built.agent, recordedKind{name: "refused"})
			if c.other {
				w.otherNiwa(t, c.has...)
			}
			more := map[string]any{"Add": c.add}
			w.refusedStart(t, built.outside, "-launch", w.launchInput(t, more), c.missing...)
			if said := w.context(t); strings.Contains(said, "Usage") {
				t.Errorf("the session is told %q", said)
			}

			// The same way, with the session started again.
			w.converse(t, w.instances(t)[0])
			w.refusedStart(t, built.outside, "-resume", w.resumeInput(t, more), c.missing...)
			if said := w.context(t); strings.Contains(said, "Usage") {
				t.Errorf("the resumed session is told %q", said)
			}
		})
	}
}

// After a refused start the program asks again with the same task, and the
// session gets it once.
func TestConfirmHooksAfterARefusedStart(t *testing.T) {
	built := outsideProgram(t)
	w := newLaunchFixture(t, built.niwa, built.agent, recordedKind{name: "again"})
	w.otherNiwa(t)
	w.refusedStart(t, built.outside, "-launch", w.launchInput(t, nil), folderPlace, launchPlace)
	must(t, os.Remove(filepath.Join(w.bin, "niwa")))

	again, start, message := w.startOutside(t, built.outside, "-resume", w.resumeInput(t, map[string]any{"NotStarted": true, "Task": w.task}))
	if message != w.task || !slices.Equal(start.Args[:2], []string{"--session-id", heldSession}) || len(w.marksOf(t, again.Launch.StartID)) != 2 {
		t.Errorf("the second start runs %q with the marks %q and is sent %q", start.Args[:2], w.marksOf(t, again.Launch.StartID), message)
	}
	if sent := lines[string](t, w, "messages"); !slices.Equal(sent, []string{w.task}) {
		t.Errorf("the session was sent %q", sent)
	}
}

// Claude Code may write the conversation's file before any message arrives. Then
// a program whose first start was refused is told that the session started. It
// asks again without NotStarted and the task, and sends the task itself once the
// start is confirmed, since it knows it never did. The session gets it once.
func TestConfirmHooksAfterARefusedStartWithAConversation(t *testing.T) {
	built := outsideProgram(t)
	for name, early := range map[string]string{
		"a line and no message": `{"type":"summary"}` + "\n",
		"nothing in it":         "",
	} {
		t.Run(name, func(t *testing.T) {
			w := newLaunchFixture(t, built.niwa, built.agent, recordedKind{name: "early"})
			w.write(t, "bin/early", early, 0o600)
			w.otherNiwa(t)
			w.refusedStart(t, built.outside, "-launch", w.launchInput(t, nil), folderPlace, launchPlace)
			must(t, os.Remove(filepath.Join(w.bin, "niwa")))
			if got := string(contents(t, w.conversation(w.instances(t)[0]))); got != early {
				t.Fatalf("the refused start left the conversation %q", got)
			}

			w.newStarts(t)
			out := w.detached(t, built.outside, "-resume", w.resumeInput(t, map[string]any{"NotStarted": true, "Task": w.task})).wait(t)
			if out.exit == 0 || !strings.HasPrefix(out.stderr, "session-started: ") || strings.Contains(out.stderr, w.task) {
				t.Fatalf("asked again as not started, the program exits %d and says %q", out.exit, out.stderr)
			}
			if starts := w.newStarts(t); len(starts) != 0 {
				t.Errorf("the refused call started %+v", starts)
			}

			again, start, message := w.startOutside(t, built.outside, "-resume", w.resumeInput(t, map[string]any{"Unsent": w.task}))
			if message != w.task || !slices.Equal(start.Args[:2], []string{"--resume", heldSession}) || len(w.marksOf(t, again.Launch.StartID)) != 2 {
				t.Errorf("the resume runs %q with the marks %q and is sent %q", start.Args[:2], w.marksOf(t, again.Launch.StartID), message)
			}
			if sent := lines[string](t, w, "messages"); !slices.Equal(sent, []string{w.task}) {
				t.Errorf("the session was sent %q", sent)
			}
		})
	}
}

// A variable that turns Claude Code's hooks off reaches neither a first start
// nor a resume, and each says so.
func TestConfirmHooksLeavesTheSimpleModeOut(t *testing.T) {
	built := outsideProgram(t)
	w := newLaunchFixture(t, built.niwa, built.agent, recordedKind{name: "simple"})
	w.env = append(w.env, "CLAUDE_CODE_SIMPLE=1")
	first, one, _ := w.startOutside(t, built.outside, "-launch", w.launchInput(t, nil))
	second, two, _ := w.startOutside(t, built.outside, "-resume", w.resumeInput(t, nil))
	for _, s := range []struct {
		reply launchReply
		start agentStart
	}{{first, one}, {second, two}} {
		if !slices.ContainsFunc(s.reply.Launch.Warnings, func(text string) bool { return strings.HasPrefix(text, "CLAUDE_CODE_SIMPLE is left out") }) {
			t.Errorf("the warnings are %q", s.reply.Launch.Warnings)
		}
		if slices.ContainsFunc(s.start.Env, func(kv string) bool { return strings.HasPrefix(kv, "CLAUDE_CODE_SIMPLE=") }) {
			t.Error("the session has CLAUDE_CODE_SIMPLE")
		}
		if missing, err := launchreg.MissingMarks(w.root, heldSession, s.reply.Launch.StartID); err != nil || len(missing) != 0 {
			t.Errorf("the marks missing are %q, %v", missing, err)
		}
	}
}
