package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// What the stand-in koto prints for a session it has a record of, without
// and with a workflow the session ran.
const (
	kotoAnchorNoRun   = `{"v":1,"anchors":[{"name":"anchor-a","holds":"recorded"}],"workflows":[]}`
	kotoAnchorWithRun = `{"v":1,"anchors":[{"name":"anchor-a","holds":"recorded"}],"workflows":[{"name":"w"}]}`
)

// confirmCleanupFixture is a cleanup of tgtAlpha, stopped and with one id,
// in a workspace that sets confirm_session. koto is a stand-in that knows
// the session until answer says otherwise, and logs each call to kotoLog.
type confirmCleanupFixture struct {
	*continuedCleanup
	kotoLog string
}

func newConfirmCleanup(t *testing.T) *confirmCleanupFixture {
	t.Helper()
	f := &confirmCleanupFixture{continuedCleanup: newContinuedCleanup(t)}
	f.job(t, tgtAlpha.sessionID, stopJob(tgtAlpha.sessionID, `,"cwd":"`+f.inst+`"`+stopJobStopped))
	f.rows = []removalpass.ClaudeSessionRow{{ID: tgtAlpha.handle, SessionID: tgtAlpha.sessionID, Cwd: f.inst}}
	f.kotoLog = filepath.Join(canonicalTempDir(t), "koto-calls.log")
	f.config(t, "[session.removal]\nconfirm_session = \"koto\"\n")

	prevLook, prevLimit, prevTTY, prevCode := lookKoto, kotoRecordLimit, openTerminalFunc, confirmCodeFunc
	t.Cleanup(func() {
		lookKoto, kotoRecordLimit, openTerminalFunc, confirmCodeFunc = prevLook, prevLimit, prevTTY, prevCode
	})
	openTerminalFunc = func() (io.ReadWriteCloser, error) { return nil, errors.New("no terminal in a test") }
	confirmCodeFunc = func() (string, error) { return "abcd2345", nil }
	f.answer(t, "printf '%s' '"+kotoAnchorWithRun+"'")
	return f
}

// config appends body to the workspace's configuration.
func (f *confirmCleanupFixture) config(t *testing.T, body string) {
	t.Helper()
	path := sessionlist.WorkspaceConfigPath(f.root)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, path, string(data)+"\n"+body)
}

// answer makes koto a script that logs its call and then runs body.
func (f *confirmCleanupFixture) answer(t *testing.T, body string) {
	t.Helper()
	bin := filepath.Join(canonicalTempDir(t), "koto")
	script := fmt.Sprintf("#!/bin/sh\nprintf '%%s %%s\\n' \"$KOTO_SESSION_BACKEND\" \"$*\" >> '%s'\n%s\n", f.kotoLog, body)
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	lookKoto = func() (string, error) { return bin, nil }
}

// refused runs cleanup with args, checks it refused with word and removed
// nothing, and returns the document's detail.
func (f *confirmCleanupFixture) refused(t *testing.T, word string, args ...string) string {
	t.Helper()
	out, _, err := f.run(t, append([]string{"--json"}, append(args, tgtAlpha.handle)...)...)
	_, doc := assertCleanupRefused(t, out, err, tgtAlpha.handle, word)
	assertUnitKept(t, f.cleanupFixture, tgtAlpha)
	if rms := f.claudeRms(t); len(rms) != 0 {
		t.Errorf("claude rm ran: %q", rms)
	}
	return doc.Detail
}

// removed runs cleanup with args and checks everything is gone.
func (f *confirmCleanupFixture) removed(t *testing.T, args ...string) {
	t.Helper()
	if _, _, err := f.run(t, append(args, tgtAlpha.handle)...); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	assertNothingAt(t, f.inst, "cleanup succeeded")
	assertNothingAt(t, f.jobDir(), "cleanup succeeded")
}

const confirmWayOut = "You can leave it as it is. To remove it anyway, a person opens a terminal in the workspace folder and runs niwa cleanup --confirm " +
	"%s; niwa then asks for a code before it deletes anything."

func wayOutOfAlpha() string { return fmt.Sprintf(confirmWayOut, tgtAlpha.handle) }

// Without the setting nothing changes: koto is never asked, and a session
// with two ids is removed.
func TestCleanupConfirm_OffNeverAsksKoto(t *testing.T) {
	f := newConfirmCleanup(t)
	path := sessionlist.WorkspaceConfigPath(f.root)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, path, strings.Replace(string(data), `confirm_session = "koto"`, `job_scratch = "disposable"`, 1))
	f.answer(t, "exit 4")
	f.job(t, tgtAlpha.sessionID, f.continuedJob(tgtAlpha, cleanupRunningSID, stopJobStopped))

	f.removed(t)
	if log := readCleanupLog(t, f.kotoLog); log != "" {
		t.Errorf("koto was run: %q", log)
	}
}

// A session koto has a record of is removed, one that never had a run too.
// koto is asked about the recorded id, in this computer's store.
func TestCleanupConfirm_ARecordedSessionIsRemoved(t *testing.T) {
	for name, answer := range map[string]string{"with a run": kotoAnchorWithRun, "without a run": kotoAnchorNoRun} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("KOTO_SESSION_BACKEND", "cloud")
			f := newConfirmCleanup(t)
			f.answer(t, "printf '%s' '"+answer+"'")
			f.removed(t)
			want := "local session workflows --harness-session " + tgtAlpha.sessionID + " --json\n"
			if log := readCleanupLog(t, f.kotoLog); log != want {
				t.Errorf("koto calls %q, want %q", log, want)
			}
		})
	}
}

// A session koto has no record of is kept, and so is one koto gives no
// usable answer about. The two say different things.
func TestCleanupConfirm_KotoStops(t *testing.T) {
	unconfirmed := func(why string) string {
		return "This session was not removed. niwa couldn't confirm koto's record of it (" + why + "). Nothing was deleted. Trying again later may be enough. " + wayOutOfAlpha()
	}
	noRecord := unconfirmed("koto's answer names no record")
	for name, tc := range map[string]struct {
		answer, word, want string
	}{
		"no record":      {"exit 4", clidoc.ReasonSessionUnrecorded, "This session was not removed. koto has no record of it on this computer, so niwa can't confirm that its work is finished. Nothing was deleted. " + wayOutOfAlpha()},
		"store unread":   {"exit 3", clidoc.ReasonSessionUnconfirmed, unconfirmed("koto session workflows ended with exit status 3")},
		"bad usage":      {"exit 2", clidoc.ReasonSessionUnconfirmed, unconfirmed("koto session workflows ended with exit status 2")},
		"no anchors":     {`printf '{"v":1,"anchors":[]}'`, clidoc.ReasonSessionUnconfirmed, noRecord},
		"empty answer":   {"exit 0", clidoc.ReasonSessionUnconfirmed, noRecord},
		"garbled answer": {"printf 'anchors: a'", clidoc.ReasonSessionUnconfirmed, noRecord},
		"killed":         {"kill -9 $$", clidoc.ReasonSessionUnconfirmed, ""},
	} {
		t.Run(name, func(t *testing.T) {
			f := newConfirmCleanup(t)
			f.answer(t, tc.answer)
			if got := f.refused(t, tc.word); tc.want != "" && got != tc.want {
				t.Errorf("detail = %q\nwant     %q", got, tc.want)
			}
		})
	}
	t.Run("koto missing", func(t *testing.T) {
		f := newConfirmCleanup(t)
		lookKoto = func() (string, error) { return "", errors.New("not found") }
		if got, want := f.refused(t, clidoc.ReasonSessionUnconfirmed), unconfirmed("koto isn't on PATH"); got != want {
			t.Errorf("detail = %q\nwant     %q", got, want)
		}
	})
	t.Run("koto hangs", func(t *testing.T) {
		f := newConfirmCleanup(t)
		kotoRecordLimit = 200 * time.Millisecond
		f.answer(t, "exec /bin/sleep 30")
		start := time.Now()
		f.refused(t, clidoc.ReasonSessionUnconfirmed)
		if took := time.Since(start); took > 20*time.Second {
			t.Errorf("cleanup waited %s for koto", took)
		}
	})
}

// A session with two ids is kept, whichever of them Claude Code lists it
// under, and the message ends with both.
func TestCleanupConfirm_TwoIDs(t *testing.T) {
	want := "This session was not removed. It has two ids, and niwa can't rule out that something still belongs to the other one. Nothing was deleted. " +
		wayOutOfAlpha() + " The two ids: " + tgtAlpha.sessionID + " and " + cleanupRunningSID
	for name, listed := range map[string]string{"listed under the new id": cleanupRunningSID, "listed under the recorded id": tgtAlpha.sessionID} {
		t.Run(name, func(t *testing.T) {
			f := newConfirmCleanup(t)
			f.job(t, tgtAlpha.sessionID, f.continuedJob(tgtAlpha, cleanupRunningSID, stopJobStopped))
			f.rows[0].SessionID = listed
			if got := f.refused(t, clidoc.ReasonSessionTwoIDs); got != want {
				t.Errorf("detail = %q\nwant     %q", got, want)
			}
		})
	}
	t.Run("resumed under its own id", func(t *testing.T) {
		f := newConfirmCleanup(t)
		f.job(t, tgtAlpha.sessionID, f.continuedJob(tgtAlpha, tgtAlpha.sessionID, stopJobStopped))
		f.removed(t)
	})
}

// With Claude Code's record gone niwa can't tell whether there is a second
// id, so the session is kept, unless an earlier removal had begun or nothing
// is left to delete.
func TestCleanupConfirm_JobRecordGone(t *testing.T) {
	gone := func(t *testing.T) *confirmCleanupFixture {
		f := newConfirmCleanup(t)
		f.rows = nil
		if err := os.RemoveAll(f.jobDir()); err != nil {
			t.Fatal(err)
		}
		return f
	}
	t.Run("kept", func(t *testing.T) {
		want := "This session was not removed. Claude Code's record of it is gone, so niwa can't tell whether it has a second id. Nothing was deleted. " + wayOutOfAlpha()
		if got := gone(t).refused(t, clidoc.ReasonSessionUnconfirmed); got != want {
			t.Errorf("detail = %q\nwant     %q", got, want)
		}
	})
	t.Run("an earlier removal had begun", func(t *testing.T) {
		f := gone(t)
		state, err := workspace.LoadState(f.inst)
		if err != nil {
			t.Fatal(err)
		}
		state.Lifecycle = workspace.LifecycleRemoving
		if err := workspace.SaveState(f.inst, state); err != nil {
			t.Fatal(err)
		}
		f.removed(t)
	})
	t.Run("nothing left to delete", func(t *testing.T) {
		f := gone(t)
		if err := os.RemoveAll(f.inst); err != nil {
			t.Fatal(err)
		}
		f.removed(t)
	})
}

// --discard-unpushed waives neither stop, both are named together, and the
// command named keeps the flag.
func TestCleanupConfirm_DiscardUnpushedWaivesNothing(t *testing.T) {
	f := newConfirmCleanup(t)
	f.answer(t, "exit 4")
	f.job(t, tgtAlpha.sessionID, f.continuedJob(tgtAlpha, cleanupRunningSID, stopJobStopped))
	detail := f.refused(t, clidoc.ReasonSessionUnrecorded, "--discard-unpushed")
	command := "niwa cleanup --confirm --discard-unpushed " + tgtAlpha.handle + ";"
	for _, want := range []string{"koto has no record of it", "It has two ids", cleanupRunningSID, command} {
		if !strings.Contains(detail, want) {
			t.Errorf("detail lacks %q: %s", want, detail)
		}
	}
}

// The typed code gets past both stops. The prompt says what niwa couldn't
// confirm, the instance's lock isn't held while it waits, and the gate is
// asked again after it.
func TestCleanupConfirm_TheCodeRemoves(t *testing.T) {
	f := newConfirmCleanup(t)
	f.answer(t, "exit 4")
	f.job(t, tgtAlpha.sessionID, f.continuedJob(tgtAlpha, cleanupRunningSID, stopJobStopped))
	gateLog := cleanupGate(t, f.root, "")
	held := 0
	instancelock.TryFunc = func(string, string) (func(), error) {
		held++
		return func() { held-- }, nil
	}
	tty := withTerminal("abcd2345\n")
	asksBefore := 0
	openTerminalFunc = func() (io.ReadWriteCloser, error) {
		if held != 0 {
			t.Error("the instance's lock is held while a person types")
		}
		asksBefore = strings.Count(readCleanupLog(t, gateLog), "\n")
		return tty, nil
	}

	f.removed(t, "--confirm")
	for _, want := range []string{tgtAlpha.sessionID, tgtAlpha.instanceName, "koto has no record of it", "It has two ids", cleanupRunningSID, "abcd2345"} {
		if !strings.Contains(tty.shown.String(), want) {
			t.Errorf("the prompt lacks %q:\n%s", want, tty.shown.String())
		}
	}
	if after := strings.Count(readCleanupLog(t, gateLog), "\n"); asksBefore == 0 || after <= asksBefore {
		t.Errorf("the gate was asked %d times before the code and %d in all; want it asked again after", asksBefore, after)
	}
}

// --confirm on a session nothing stops asks for no code.
func TestCleanupConfirm_NothingToConfirmAsksNothing(t *testing.T) {
	f := newConfirmCleanup(t)
	tty := withTerminal("")
	f.removed(t, "--confirm")
	if tty.shown.Len() != 0 {
		t.Errorf("it prompted: %q", tty.shown.String())
	}
}

// Only a person who types the code at a terminal gets past the stops.
func TestCleanupConfirm_WhoIsRefused(t *testing.T) {
	setup := func(t *testing.T) *confirmCleanupFixture {
		f := newConfirmCleanup(t)
		f.answer(t, "exit 4")
		return f
	}
	t.Run("another code", func(t *testing.T) {
		f := setup(t)
		for _, typed := range []string{"abcd2346\n", tgtAlpha.handle + "\n", "yes\n", "\n", ""} {
			withTerminal(typed)
			f.refused(t, clidoc.ReasonNotConfirmed, "--confirm")
		}
	})
	t.Run("no terminal", func(t *testing.T) {
		f := setup(t)
		f.refused(t, clidoc.ReasonNoTerminal, "--confirm")
	})
	// The session may remove its own worker, and still can't confirm.
	for name, tc := range map[string]struct {
		place attribution.Attribution
		word  string
	}{
		"an agent": {attribution.Attribution{Kind: attribution.Agent, Evidence: "a test agent"}, clidoc.ReasonSessionContext},
		"unplaced": {attribution.Attribution{Kind: attribution.Unknown, Evidence: "a test"}, clidoc.ReasonCallerUnplaced},
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			tty := withTerminal("abcd2345\n")
			asked := 0
			cleanupPlace = func(string) attribution.Attribution {
				if asked++; asked == 1 {
					return testPerson
				}
				return tc.place
			}
			f.refused(t, tc.word, "--confirm")
			if tty.shown.Len() != 0 {
				t.Errorf("it prompted: %q", tty.shown.String())
			}
		})
	}
}

// With something else in the way --confirm asks for no code: the refusal
// names that, and the stops as not checked.
func TestCleanupConfirm_OtherChecksComeFirst(t *testing.T) {
	f := newConfirmCleanup(t)
	f.answer(t, "exit 4")
	writeTestFile(t, filepath.Join(cleanupCloneInto(t, f.inst), "notes.txt"), "not committed\n")
	tty := withTerminal("abcd2345\n")
	detail := f.refused(t, "unpushed-work", "--confirm")
	if !strings.Contains(detail, cleanupCheckConfirm) {
		t.Errorf("detail doesn't name the check it left out: %s", detail)
	}
	if tty.shown.Len() != 0 || readCleanupLog(t, f.kotoLog) != "" {
		t.Errorf("it went on to the stops: prompt %q", tty.shown.String())
	}
}

// What turns up while the person types the code keeps the session.
func TestCleanupConfirm_ChecksRunAgainAfterTheCode(t *testing.T) {
	for name, tc := range map[string]struct {
		word   string
		happen func(t *testing.T, f *confirmCleanupFixture, clone string)
	}{
		"work": {"unpushed-work", func(t *testing.T, _ *confirmCleanupFixture, clone string) {
			writeTestFile(t, filepath.Join(clone, "notes.txt"), "not committed\n")
		}},
		"a process": {cleanupInstanceInUse, func(_ *testing.T, f *confirmCleanupFixture, _ string) {
			f.procs = func(int) *removal.Listing {
				return &removal.Listing{Procs: []removal.Process{{PID: 4242, Cwd: f.inst}}}
			}
		}},
		"the session runs again": {cleanupSessionRunning, func(_ *testing.T, f *confirmCleanupFixture, _ string) {
			f.rows[0].PID = 4242
		}},
		"the gate refuses": {cleanupRemovalGate, func(t *testing.T, f *confirmCleanupFixture, _ string) {
			appendBeforeRemoveConfig(t, f.root, `command = "echo held; exit 3"`)
		}},
		"a second id": {clidoc.ReasonSessionTwoIDs, func(t *testing.T, f *confirmCleanupFixture, _ string) {
			f.job(t, tgtAlpha.sessionID, f.continuedJob(tgtAlpha, cleanupRunningSID, stopJobStopped))
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newConfirmCleanup(t)
			f.answer(t, "exit 4")
			clone := cleanupCloneInto(t, f.inst)
			tty := &fakeTerminal{in: strings.NewReader("abcd2345\n")}
			openTerminalFunc = func() (io.ReadWriteCloser, error) {
				tc.happen(t, f, clone)
				return tty, nil
			}
			f.refused(t, tc.word, "--confirm")
			if tty.shown.Len() == 0 {
				t.Error("no code was asked for")
			}
		})
	}
}

// The code confirms the session the prompt showed. When the target names
// another one by then, that one isn't removed, though the same stop holds
// for it.
func TestCleanupConfirm_TheTargetNamesAnotherSessionAfterTheCode(t *testing.T) {
	f := newConfirmCleanup(t)
	f.answer(t, "exit 4")
	name := tgtAlpha.sessionName
	tty := &fakeTerminal{in: strings.NewReader("abcd2345\n")}
	openTerminalFunc = func() (io.ReadWriteCloser, error) {
		renamed, other := tgtAlpha, tgtBeta
		renamed.sessionName, other.sessionName = "renamed", name
		tgtSeed(t, f.root, renamed)
		f.seed(t, other)
		return tty, nil
	}

	out, _, err := f.run(t, "--json", "--confirm", name)
	_, doc := assertCleanupRefused(t, out, err, name, clidoc.ReasonNotConfirmed)
	if want := "the target names another session now"; !strings.Contains(doc.Detail, want) {
		t.Errorf("detail lacks %q: %s", want, doc.Detail)
	}
	if !strings.Contains(tty.shown.String(), tgtAlpha.sessionID) {
		t.Errorf("the prompt doesn't show the first session:\n%s", tty.shown.String())
	}
	assertUnitKept(t, f.cleanupFixture, tgtAlpha)
	assertUnitKept(t, f.cleanupFixture, tgtBeta)
	if rms := f.claudeRms(t); len(rms) != 0 {
		t.Errorf("claude rm ran: %q", rms)
	}
}

// A configuration that can't be read, or that holds a word niwa doesn't
// know, never reads as off: cleanup removes nothing and names the file, and
// for the word its key too.
func TestCleanupConfirm_AnUnreadableSettingStops(t *testing.T) {
	for name, tc := range map[string]struct {
		spoil func(t *testing.T, path string)
		want  string
	}{
		"gone since cleanup began": {func(t *testing.T, path string) {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		}, "is missing"},
		"not TOML": {func(t *testing.T, path string) { writeTestFile(t, path, "[workspace\n") }, "could not be parsed"},
		"unknown word": {func(t *testing.T, path string) {
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			writeTestFile(t, path, strings.Replace(string(data), `"koto"`, `"kotto"`, 1))
		}, "session.removal.confirm_session"},
	} {
		for _, args := range [][]string{nil, {"--confirm"}} {
			t.Run(name+strings.Join(args, ""), func(t *testing.T) {
				f := newConfirmCleanup(t)
				path := sessionlist.WorkspaceConfigPath(f.root)
				// The detail redacts a long temporary directory's name.
				file := strings.TrimPrefix(path, f.root)
				withTerminal("abcd2345\n")
				instancelock.TryFunc = func(string, string) (func(), error) {
					tc.spoil(t, path)
					return func() {}, nil
				}
				detail := f.refused(t, cleanupRemovalGate, args...)
				if !strings.Contains(detail, file) || !strings.Contains(detail, tc.want) {
					t.Errorf("detail lacks %q or %q: %s", file, tc.want, detail)
				}
			})
		}
	}
	t.Run("missing from the start", func(t *testing.T) {
		f := newConfirmCleanup(t)
		path := sessionlist.WorkspaceConfigPath(f.root)
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		_, _, err := f.run(t, tgtAlpha.handle)
		if err == nil || !strings.Contains(err.Error(), path+" is missing") {
			t.Errorf("err = %v, want a refusal that names %s", err, path)
		}
		assertUnitKept(t, f.cleanupFixture, tgtAlpha)
	})
}
