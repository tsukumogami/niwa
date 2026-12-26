package niwa_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/workspace"
)

func done(l *niwa.Launch) niwa.EndHoldOptions {
	return niwa.EndHoldOptions{InstancePath: l.Dir, SessionID: heldSession, Holder: example}
}

func holdMarker(instance string) string {
	return filepath.Join(instance, ".niwa", "dispatch-retain")
}

// sleeper is a process of this test's in dir. It ends with the test.
func sleeper(t *testing.T, dir string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command("/bin/sleep", "300")
	cmd.Dir = dir
	must(t, cmd.Start())
	t.Cleanup(func() { end(cmd) })
	return cmd
}

func end(cmd *exec.Cmd) {
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
}

// realProcesses puts the machine's own process lister in place of the fixture's,
// which lists nothing but itself. Linux needs none.
func (w *launchFixture) realProcesses(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "darwin" {
		return
	}
	must(t, os.Remove(filepath.Join(w.bin, "lsof")))
	must(t, os.Symlink("/usr/sbin/lsof", filepath.Join(w.bin, "lsof")))
}

// record writes the record Claude Code keeps of a process.
func (w *launchFixture) record(t *testing.T, pid int, text string) {
	t.Helper()
	w.write(t, fmt.Sprintf("home/.claude/sessions/%d.json", pid), text, 0o600)
}

// An ended hold lets the instance go and keeps the session from starting again.
func TestEndHold(t *testing.T) {
	w := launchHere(t, recordedKind{name: "skips"})
	inst := w.prepare(t)
	register := func() (*niwa.Registration, error) {
		return niwa.RegisterSession(t.Context(), inst, niwa.RegisterOptions{SessionID: heldSession, Holder: example})
	}
	reg, err := register()
	must(t, err)
	l, err := niwa.ComposeLaunch(t.Context(), reg)
	must(t, err)
	w.converse(t, l.Dir)
	w.mark(t, l.StartID, launchreg.PlaceFolder)

	before := w.files(t)
	must(t, niwa.EndHold(t.Context(), done(l)))
	paths := slices.DeleteFunc(changed(before, w.files(t)), func(p string) bool { return strings.Contains(p, "/locks/") })
	if len(paths) != 2 || !strings.Contains(paths[0], "/holders/"+heldSession) || !strings.HasSuffix(paths[1], "/dispatch-retain") {
		t.Errorf("ending the hold changed %q, want the holder record and the marker", paths)
	}
	if _, err := os.Lstat(holdMarker(l.Dir)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the marker is still there: %v", err)
	}

	for call, c := range map[string]struct {
		reason string
		do     func() error
	}{
		"ComposeResume":   {"session-not-registered", func() error { _, err := niwa.ComposeResume(t.Context(), w.again(l)); return err }},
		"ComposeLaunch":   {"session-not-registered", func() error { _, err := niwa.ComposeLaunch(t.Context(), reg); return err }},
		"RegisterSession": {"session-id-in-use", func() error { _, err := register(); return err }},
	} {
		if err := c.do(); err == nil {
			t.Errorf("%s starts the session after its hold was ended", call)
		} else if r := reasonOf(t, call, err); r != c.reason {
			t.Errorf("%s: the reason is %s, want %s: %v", call, r, c.reason, err)
		}
	}
	// A launch composed earlier can't be confirmed any more either.
	if err := launchreg.MarkStart(w.root, heldSession, l.StartID, launchreg.PlaceLaunch); err == nil {
		t.Error("a start hook still leaves its mark")
	}

	must(t, niwa.EndHold(t.Context(), done(l)))
	// A process that died between the two writes left the marker.
	must(t, os.WriteFile(holdMarker(l.Dir), []byte("a program holds session "+heldSession+"\n"), 0o600))
	must(t, niwa.EndHold(t.Context(), done(l)))
	if _, err := os.Lstat(holdMarker(l.Dir)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the same call doesn't finish the work: %v", err)
	}
}

// A launch whose hooks both ran before its session's hold was ended isn't
// confirmed after it, and neither is one that waits while the hold is ended.
func TestConfirmHooksAfterEndHold(t *testing.T) {
	ended := func(t *testing.T, err error) {
		t.Helper()
		if err == nil {
			t.Error("the start is confirmed")
		} else if r := reasonOf(t, "ConfirmHooks", err); r != "failed" || !strings.Contains(err.Error(), "ended its hold") {
			t.Errorf("the reason is %s: %v", r, err)
		}
	}
	t.Run("both hooks ran before", func(t *testing.T) {
		w := launchHere(t, recordedKind{name: "skips"})
		l := w.start(t)
		w.mark(t, l.StartID, launchreg.PlaceFolder, launchreg.PlaceLaunch)
		must(t, niwa.EndHold(t.Context(), done(l)))
		ended(t, niwa.ConfirmHooks(t.Context(), l))
	})
	t.Run("ended while the call waits", func(t *testing.T) {
		w := launchHere(t, recordedKind{name: "skips"})
		l := w.start(t)
		w.mark(t, l.StartID, launchreg.PlaceFolder)
		waited := false
		ended(t, niwa.ConfirmHooks(&waiting{t.Context(), func() {
			waited = true
			w.mark(t, l.StartID, launchreg.PlaceLaunch)
			must(t, niwa.EndHold(t.Context(), done(l)))
		}}, l))
		if !waited {
			t.Error("the call didn't wait")
		}
	})
}

// A removal that stopped part of the way leaves a folder no session can be
// started in. Its program can still end the hold. A process started before that
// is confirmed by its marks, as they say only that its hooks ran.
func TestAHalfRemovedInstance(t *testing.T) {
	w := launchHere(t, recordedKind{name: "skips"})
	l := w.start(t)
	o := w.again(l)
	o.NotStarted = true
	later, err := niwa.ComposeResume(t.Context(), o)
	must(t, err)
	if _, err := workspace.MarkRemoving(l.Dir); err != nil {
		t.Fatal(err)
	}
	if _, err := niwa.ComposeResume(t.Context(), o); err == nil {
		t.Error("the session is started again")
	} else if r := reasonOf(t, "ComposeResume", err); r != "instance-gone" {
		t.Errorf("the reason is %s: %v", r, err)
	}

	w.mark(t, l.StartID, launchreg.PlaceFolder, launchreg.PlaceLaunch)
	must(t, niwa.ConfirmHooks(t.Context(), l))
	w.mark(t, later.StartID, launchreg.PlaceLaunch)
	over, end := context.WithCancel(t.Context())
	end()
	refused(t, niwa.ConfirmHooks(over, later), folderPlace)

	must(t, niwa.EndHold(t.Context(), done(l)))
	if isThere(holdMarker(l.Dir)) {
		t.Error("the marker is still there")
	}
	h, err := launchreg.ReadHolder(w.root, heldSession)
	must(t, err)
	if !h.Released() {
		t.Error("the holder record doesn't say that the hold ended")
	}
	if said := w.pass(t, 25*time.Hour); isThere(l.Dir) {
		t.Errorf("the next pass doesn't finish the removal:\n%s", said)
	}
}

// Ending the hold deletes nothing. The next pass past the wait judges the folder
// by the ordinary rules, so a commit nobody else has still keeps it.
func TestThePassAfterEndHold(t *testing.T) {
	for name, work := range map[string]bool{"nothing to keep": false, "a commit of its own": true} {
		t.Run(name, func(t *testing.T) {
			w := launchHere(t, recordedKind{name: "skips"})
			l := w.start(t)
			if work {
				app := filepath.Join(l.Dir, "all", "app")
				replace(t, filepath.Join(app, "work.txt"), "a person's work\n")
				for _, args := range [][]string{{"add", "work.txt"}, {"commit", "-q", "-m", "work"}} {
					cmd := exec.Command("git", append([]string{"-C", app, "-c", "user.name=person", "-c", "user.email=person@example.com"}, args...)...)
					if out, err := cmd.CombinedOutput(); err != nil {
						t.Fatalf("git %s: %v: %s", args[0], err, out)
					}
				}
			}
			if said := w.pass(t, 25*time.Hour); !isThere(l.Dir) {
				t.Fatalf("a pass took the held instance:\n%s", said)
			}
			must(t, niwa.EndHold(t.Context(), done(l)))
			if !isThere(filepath.Join(l.Dir, "all", "app")) {
				t.Fatal("ending the hold took the folder")
			}
			if said := w.pass(t, 25*time.Hour); isThere(l.Dir) != work {
				t.Errorf("after the pass the folder is there: %v, want %v:\n%s", isThere(l.Dir), work, said)
			}
		})
	}
}

// Another process than the one that registered the session ends its hold, and
// no later one starts the session again.
func TestEndHoldInALaterProcess(t *testing.T) {
	built := outsideProgram(t)
	w := newLaunchFixture(t, built.niwa, built.agent, recordedKind{name: "ended"})
	reply, _, _ := w.startOutside(t, built.outside, "-launch", w.launchInput(t, nil))
	give := func(h niwa.Holder) result {
		t.Helper()
		in, err := json.Marshal(niwa.EndHoldOptions{InstancePath: reply.Launch.Dir, SessionID: heldSession, Holder: h})
		must(t, err)
		return w.detached(t, built.outside, "-end-hold", in).wait(t)
	}
	other := example
	other.CopyID += "-other"
	if r := give(other); r.exit == 0 || !strings.HasPrefix(r.stderr, "session-not-registered: ") || !isThere(holdMarker(reply.Launch.Dir)) {
		t.Errorf("for another holder the program exits %d and says %q", r.exit, r.stderr)
	}
	if r := give(example); r.exit != 0 || r.stdout+r.stderr != "" || isThere(holdMarker(reply.Launch.Dir)) {
		t.Fatalf("the program exits %d and says %q", r.exit, r.stdout+r.stderr)
	}
	w.newStarts(t)
	if r := w.detached(t, built.outside, "-resume", w.resumeInput(t, nil)).wait(t); r.exit == 0 || !strings.HasPrefix(r.stderr, "session-not-registered: ") {
		t.Errorf("started again, the program exits %d and says %q", r.exit, r.stderr)
	}
	if starts := w.newStarts(t); len(starts) != 0 {
		t.Errorf("the refused call started %+v", starts)
	}
}

// A marker a person wrote isn't the program's to take.
func TestEndHoldLeavesAPersonsMarker(t *testing.T) {
	w := launchHere(t, recordedKind{name: "skips"})
	l := w.start(t)
	replace(t, holdMarker(l.Dir), "I still need this\n")
	must(t, niwa.EndHold(t.Context(), done(l)))
	if got := string(contents(t, holdMarker(l.Dir))); got != "I still need this\n" {
		t.Errorf("the marker holds %q", got)
	}
}

// What the program believes about its process isn't asked: niwa looks. Once the
// process is over the same call succeeds.
func TestEndHoldWhileAProcessRuns(t *testing.T) {
	session := func(id, start string) string {
		text, _ := json.Marshal(map[string]string{"sessionId": id, "procStart": start})
		return string(text)
	}
	for _, c := range []struct {
		name, reason, record string // no record when empty
		inside               bool
	}{
		{"in the instance", "session-running", "", true},
		{"elsewhere, recorded as the session's", "session-running", session(heldSession, ""), false},
		{"elsewhere, with a record that doesn't parse", "state-unknown", "{", false},
		{"elsewhere, recorded as another session's", "", session("88888888-8888-4888-8888-888888888888", ""), false},
		{"elsewhere, with an earlier process's record", "", session(heldSession, "Mon Jan  1 00:00:00 2001"), false},
		{"elsewhere, with no record", "", "", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := launchHere(t, recordedKind{name: "skips"})
			l := w.start(t)
			w.realProcesses(t)
			dir := w.base
			if c.inside {
				dir = filepath.Join(l.Dir, "all", "app")
			}
			p := sleeper(t, dir)
			if c.record != "" {
				w.record(t, p.Process.Pid, c.record)
			}
			before := w.files(t)
			err := niwa.EndHold(t.Context(), done(l))
			if c.reason == "" {
				must(t, err)
				return
			}
			if err == nil {
				t.Fatal("the hold is ended")
			}
			if r := reasonOf(t, "EndHold", err); r != c.reason {
				t.Errorf("the reason is %s, want %s: %v", r, c.reason, err)
			}
			if paths := changed(before, w.files(t)); len(paths) > 0 {
				t.Errorf("the refusal changed %q", paths)
			}
			end(p)
			must(t, niwa.EndHold(t.Context(), done(l)))
		})
	}
}

// Every other refusal, each leaving everything as it was.
func TestEndHoldRefuses(t *testing.T) {
	type change func(t *testing.T, w *launchFixture, l *niwa.Launch, o *niwa.EndHoldOptions)
	option := func(f func(o *niwa.EndHoldOptions)) change {
		return func(_ *testing.T, _ *launchFixture, _ *niwa.Launch, o *niwa.EndHoldOptions) { f(o) }
	}
	holder := func(old, new string) change {
		return func(t *testing.T, w *launchFixture, l *niwa.Launch, _ *niwa.EndHoldOptions) {
			path := w.store("holders", heldSession+".json")
			text := string(contents(t, path))
			if !strings.Contains(text, old) {
				t.Fatalf("the holder record doesn't hold %q", old)
			}
			replace(t, path, strings.Replace(text, old, new, 1))
		}
	}
	type refusal struct {
		name, reason string
		change       change
	}
	refusals := []refusal{
		{"a relative folder", "request-invalid", option(func(o *niwa.EndHoldOptions) { o.InstancePath = filepath.Base(o.InstancePath) })},
		{"an id that isn't one", "session-id-invalid", option(func(o *niwa.EndHoldOptions) { o.SessionID = "../" + heldSession })},
		{"a session nobody registered", "session-not-registered", option(func(o *niwa.EndHoldOptions) { o.SessionID = "88888888-8888-4888-8888-888888888888" })},
		{"another program", "session-not-registered", option(func(o *niwa.EndHoldOptions) { o.Holder.Program = "another-host" })},
		{"another copy", "session-not-registered", option(func(o *niwa.EndHoldOptions) { o.Holder.CopyID = "copy-2" })},
		{"no holder", "session-not-registered", option(func(o *niwa.EndHoldOptions) { o.Holder = niwa.Holder{} })},
		{"another instance's folder", "session-not-registered", func(t *testing.T, w *launchFixture, _ *niwa.Launch, o *niwa.EndHoldOptions) {
			o.InstancePath = w.prepare(t).Path
		}},
		{"a registration that wasn't finished", "session-not-registered", holder(`"registered_at"`, `"unfinished_at"`)},
		{"a holder record that doesn't parse", "state-unknown", holder("{", "")},
		{"a folder that's gone", "instance-gone", func(t *testing.T, _ *launchFixture, l *niwa.Launch, _ *niwa.EndHoldOptions) {
			must(t, os.RemoveAll(l.Dir))
		}},
		{"a folder of Claude Code's that can't be told", "state-unknown", func(t *testing.T, _ *launchFixture, _ *niwa.Launch, _ *niwa.EndHoldOptions) {
			t.Setenv("CLAUDE_CONFIG_DIR", "relative")
		}},
		{"another command at work", "instance-locked", func(t *testing.T, _ *launchFixture, l *niwa.Launch, _ *niwa.EndHoldOptions) {
			release, err := launchreg.Lock(l.Dir, "destroy")
			must(t, err)
			t.Cleanup(release)
		}},
		{"an agent above", "inside-agent-session", func(t *testing.T, _ *launchFixture, _ *niwa.Launch, _ *niwa.EndHoldOptions) {
			t.Cleanup(callerplace.StubAncestry(func() callerplace.AncestryVerdict {
				return callerplace.AncestryVerdict{Verdict: callerplace.AncestryAgent, Detail: "process 7 of the test"}
			}))
		}},
	}
	// Only macOS has a program list the processes, which can fail here. A list
	// that failed is refused on every system by the test beside the code.
	if runtime.GOOS == "darwin" {
		refusals = append(refusals, refusal{"processes that can't be listed", "state-unknown", func(t *testing.T, w *launchFixture, _ *niwa.Launch, _ *niwa.EndHoldOptions) {
			w.write(t, "bin/lsof", "#!/bin/sh\nexit 1\n", 0o755)
		}})
	}
	for _, c := range refusals {
		t.Run(c.name, func(t *testing.T) {
			w := launchHere(t, recordedKind{name: "skips"})
			l := w.start(t)
			o := done(l)
			c.change(t, w, l, &o)
			before := w.files(t)
			err := niwa.EndHold(t.Context(), o)
			if err == nil {
				t.Fatal("the hold is ended")
			}
			if r := reasonOf(t, "EndHold", err); r != c.reason {
				t.Errorf("the reason is %s, want %s: %v", r, c.reason, err)
			}
			if paths := changed(before, w.files(t)); len(paths) > 0 {
				t.Errorf("the refusal changed %q", paths)
			}
		})
	}

	w := launchHere(t, recordedKind{name: "skips"})
	l := w.start(t)
	over, cancel := context.WithCancel(t.Context())
	cancel()
	if err := niwa.EndHold(over, done(l)); !errors.Is(err, context.Canceled) {
		t.Errorf("with its context over the call says %v", err)
	}
}
