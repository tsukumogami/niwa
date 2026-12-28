package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/callerplace"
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

// dropSetting takes confirm_session out of the configuration.
func (f *confirmCleanupFixture) dropSetting(t *testing.T) {
	t.Helper()
	path := sessionlist.WorkspaceConfigPath(f.root)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, path, strings.Replace(string(data), `confirm_session = "koto"`, `job_scratch = "disposable"`, 1))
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
	f.dropSetting(t)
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
		return "This session was not removed. niwa couldn't confirm koto's record of it (" + why + "). Nothing was deleted. Trying again later may be enough. " + strings.TrimSuffix(wayOutOfAlpha(), ".") + ", unless it can confirm the session by then."
	}
	noRecord := unconfirmed("koto's answer names no record")
	for name, tc := range map[string]struct {
		answer, word, want string
	}{
		"no record":      {"exit 4", clidoc.ReasonSessionUnrecorded, "This session was not removed. koto has no record of it on this computer, so niwa can't check it. Nothing was deleted. " + wayOutOfAlpha()},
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
		// Waiting doesn't bring koto, so the message doesn't suggest it.
		want := "This session was not removed. niwa couldn't confirm koto's record of it (koto isn't on PATH). Nothing was deleted. " + wayOutOfAlpha()
		if got := f.refused(t, clidoc.ReasonSessionUnconfirmed); got != want {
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

// koto can answer from a log that ends in half a line and only warn about it.
// The session is kept whatever koto's exit status, the message doesn't suggest
// trying again, and koto isn't asked a second time, after the code either.
// koto's other warnings change nothing.
func TestCleanupConfirm_ADamagedKotoLogStops(t *testing.T) {
	const (
		cut    = "printf 'warning: truncated final line in /s/koto-anchor-a.state.jsonl, recovering: EOF\\n' >&2; "
		failed = "printf 'failed to parse last event line: EOF while parsing a string\\n' >&2; "
		found  = "printf '%s' '" + kotoAnchorWithRun + "'"
	)
	want := "This session was not removed. niwa couldn't confirm koto's record of it (koto couldn't be read: one of its logs ends in half a line). Nothing was deleted. " + wayOutOfAlpha()
	asked := func(t *testing.T, f *confirmCleanupFixture) int {
		t.Helper()
		data, err := os.ReadFile(f.kotoLog)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Count(string(data), "\n")
	}
	for name, answer := range map[string]string{
		"a record all the same": cut + found,
		"no record":             cut + "exit 4",
		"a refused read":        failed + "exit 3",
	} {
		t.Run(name, func(t *testing.T) {
			f := newConfirmCleanup(t)
			f.answer(t, answer)
			if got := f.refused(t, clidoc.ReasonSessionUnconfirmed); got != want {
				t.Errorf("detail = %q\nwant     %q", got, want)
			}
			if n := asked(t, f); n != 1 {
				t.Errorf("koto was asked %d times, want once", n)
			}
		})
	}
	t.Run("once with the code too", func(t *testing.T) {
		f := newConfirmCleanup(t)
		f.answer(t, cut+found)
		tty := withTerminal("abcd2345\n")
		openTerminalFunc = func() (io.ReadWriteCloser, error) { return tty, nil }
		f.removed(t, "--confirm")
		if said := "koto couldn't be read: one of its logs ends in half a line"; !strings.Contains(tty.shown.String(), said) {
			t.Errorf("the prompt lacks %q:\n%s", said, tty.shown.String())
		}
		if n := asked(t, f); n != 1 {
			t.Errorf("koto was asked %d times, want once", n)
		}
	})
	t.Run("another warning", func(t *testing.T) {
		f := newConfirmCleanup(t)
		f.answer(t, "printf 'warning: project config: 1 unrecognized key(s) ignored\\n' >&2; "+found)
		f.removed(t)
	})
}

// Trying again later can't be enough when the session has two ids as well, so
// koto's message doesn't suggest it then.
func TestCleanupConfirm_NoRetryBesideTwoIDs(t *testing.T) {
	f := newConfirmCleanup(t)
	f.answer(t, "exit 3")
	f.job(t, tgtAlpha.sessionID, f.continuedJob(tgtAlpha, cleanupRunningSID, stopJobStopped))
	out, _, err := f.run(t, "--json", tgtAlpha.handle)
	if err == nil {
		t.Fatal("cleanup went through")
	}
	for _, want := range []string{"ended with exit status 3", "It has two ids"} {
		if !strings.Contains(out+err.Error(), want) {
			t.Errorf("the refusal lacks %q:\n%s", want, out)
		}
	}
	for _, not := range []string{"Trying again later", "unless it can confirm the session by then"} {
		if strings.Contains(out+err.Error(), not) {
			t.Errorf("the refusal says %q:\n%s", not, out)
		}
	}
	assertUnitKept(t, f.cleanupFixture, tgtAlpha)
}

// The same holds when the person has confirmed the two ids and koto fails only
// after the code.
func TestCleanupConfirm_NoRetryBesideConfirmedTwoIDs(t *testing.T) {
	f, _ := newDiscardCleanup(t)
	f.job(t, tgtAlpha.sessionID, f.continuedJob(tgtAlpha, cleanupRunningSID, stopJobStopped))
	ran := whileTyping(t, func() { f.answer(t, "exit 3") })
	detail := f.refused(t, clidoc.ReasonSessionUnconfirmed, confirmDiscardFlags...)
	if !ran() {
		t.Fatal("no code was asked for")
	}
	for _, not := range []string{"Trying again later", "unless it can confirm the session by then"} {
		if strings.Contains(detail, not) {
			t.Errorf("the refusal says %q: %s", not, detail)
		}
	}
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
	t.Run("the terminal can't be opened", func(t *testing.T) {
		f := setup(t)
		f.refused(t, clidoc.ReasonNoTerminal, "--confirm")
	})
	// A caller with no terminal and no sign of an agent, a desktop app say, is
	// the person for a plain cleanup and still can't confirm, though a terminal
	// could be opened. It hears so and gets the command with its flags, and the
	// refused use isn't logged.
	for _, c := range unplacedCallers() {
		if c.refused != "" || c.terminal {
			continue
		}
		for _, flags := range [][]string{{"--confirm"}, {"--confirm", "--discard-unpushed"}} {
			t.Run(c.name+", "+strings.Join(flags, " "), func(t *testing.T) {
				f := setup(t)
				tty := withTerminal("abcd2345\n")
				c.become(t, &cleanupPlace)
				detail := f.refused(t, clidoc.ReasonNoTerminal, flags...)
				if want := "a person runs niwa cleanup " + strings.Join(flags, " ") + " " + tgtAlpha.handle; !strings.Contains(detail, want) {
					t.Errorf("detail lacks %q: %s", want, detail)
				}
				if tty.shown.Len() != 0 {
					t.Errorf("it prompted: %q", tty.shown.String())
				}
				assertUse(t, verbCleanup, f.inst, nil)
			})
		}
	}
	// With a sign of an agent the caller isn't the person, so it hears that and
	// not that a terminal is missing.
	for _, flags := range [][]string{{"--confirm"}, {"--confirm", "--discard-unpushed"}} {
		t.Run("no terminal, Codex's thread variable, "+strings.Join(flags, " "), func(t *testing.T) {
			f := setup(t)
			tty := withTerminal("abcd2345\n")
			c := unplacedCaller{
				place: attribution.Attribution{Kind: attribution.Unknown, Evidence: callerplace.EvidenceNoTerminal},
				env:   map[string]string{callerplace.CodexThreadEnv: "t"},
				above: noAgentAbove,
			}
			c.become(t, &cleanupPlace)
			detail := f.refused(t, clidoc.ReasonCallerUnplaced, flags...)
			if want := "(" + callerplace.EvidenceCodexThread + ")"; !strings.Contains(detail, want) {
				t.Errorf("detail lacks %q: %s", want, detail)
			}
			if tty.shown.Len() != 0 {
				t.Errorf("it prompted: %q", tty.shown.String())
			}
			assertUse(t, verbCleanup, f.inst, nil)
		})
	}
	// At a terminal, a process above that couldn't be read leaves the caller
	// the person for a plain cleanup, and it still can't confirm.
	t.Run("a terminal, a process above unread", func(t *testing.T) {
		f := setup(t)
		tty := withTerminal("abcd2345\n")
		c := unplacedCaller{
			place: attribution.Attribution{Kind: attribution.Unknown, Evidence: unreadAbove.Detail},
			above: unreadAbove, terminal: true,
		}
		c.become(t, &cleanupPlace)
		f.refused(t, clidoc.ReasonSessionUnrecorded)
		for _, flags := range [][]string{{"--confirm"}, {"--confirm", "--discard-unpushed"}} {
			f.refused(t, clidoc.ReasonCallerUnplaced, flags...)
		}
		if tty.shown.Len() != 0 {
			t.Errorf("it prompted: %q", tty.shown.String())
		}
		assertUse(t, verbCleanup, f.inst, nil)
	})
	// The refusal lists its blocker and says what the code was asked for. It
	// carries no removal answer, as no refusal about the caller does.
	t.Run("the document", func(t *testing.T) {
		f := setup(t)
		withTerminal("no\n")
		out, _, _ := f.run(t, "--json", "--confirm", tgtAlpha.handle)
		doc := decodeRefusal(t, []byte(out))
		if doc.RemovalAnswer != "" || len(doc.Blockers) != 1 || doc.Blockers[0].Reason != clidoc.ReasonNotConfirmed {
			t.Errorf("answer %q, blockers %+v", doc.RemovalAnswer, doc.Blockers)
		}
		if !strings.Contains(doc.Detail, "koto has no record of it") {
			t.Errorf("detail doesn't say what wasn't confirmed: %s", doc.Detail)
		}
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

// The stops hold for a caller taken as the person without a terminal: it is
// let in, which its log line shows, and the stop still keeps the session.
func TestCleanupConfirm_TheStopsHoldWithoutATerminal(t *testing.T) {
	stops := map[string]struct {
		word string
		set  func(*testing.T, *confirmCleanupFixture)
	}{
		"koto has no record": {clidoc.ReasonSessionUnrecorded, func(t *testing.T, f *confirmCleanupFixture) {
			f.answer(t, "exit 4")
		}},
		"two ids": {clidoc.ReasonSessionTwoIDs, func(t *testing.T, f *confirmCleanupFixture) {
			f.job(t, tgtAlpha.sessionID, f.continuedJob(tgtAlpha, cleanupRunningSID, stopJobStopped))
		}},
	}
	for _, c := range unplacedCallers() {
		if c.refused != "" || c.terminal {
			continue
		}
		for name, stop := range stops {
			t.Run(c.name+", "+name, func(t *testing.T) {
				f := newConfirmCleanup(t)
				stop.set(t, f)
				c.become(t, &cleanupPlace)
				f.refused(t, stop.word)
				assertUse(t, verbCleanup, f.inst, c.logged)
			})
		}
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

// A stop confirmed for koto's record doesn't cover Claude Code's record going
// away meanwhile, though both carry the same reason.
func TestCleanupConfirm_TheJobRecordGoesWhileTheCodeIsTyped(t *testing.T) {
	f := newConfirmCleanup(t)
	lookKoto = func() (string, error) { return "", errors.New("not found") }
	openTerminalFunc = func() (io.ReadWriteCloser, error) {
		f.rows = nil
		if err := os.RemoveAll(f.jobDir()); err != nil {
			t.Error(err)
		}
		return &fakeTerminal{in: strings.NewReader("abcd2345\n")}, nil
	}
	if detail := f.refused(t, clidoc.ReasonSessionUnconfirmed, "--confirm"); !strings.Contains(detail, "Claude Code's record of it is gone") {
		t.Errorf("detail = %s", detail)
	}
}

// readingTerminal is a terminal where happen runs once, when the code is
// about to be typed: the prompt, code included, is on the screen by then.
type readingTerminal struct {
	*fakeTerminal
	happen func(shown string)
}

func (r *readingTerminal) Read(p []byte) (int, error) {
	if r.happen != nil {
		happen := r.happen
		r.happen = nil
		happen(r.shown.String())
	}
	return r.fakeTerminal.Read(p)
}

// whileTyping makes happen run between the prompt and the code. The returned
// function reports whether it ran.
func whileTyping(t *testing.T, happen func()) (ran func() bool) {
	t.Helper()
	did := false
	openTerminalFunc = func() (io.ReadWriteCloser, error) {
		return &readingTerminal{&fakeTerminal{in: strings.NewReader("abcd2345\n")}, func(shown string) {
			did = true
			if !strings.Contains(shown, "seen.txt") || !strings.Contains(shown, "type abcd2345") {
				t.Errorf("the list wasn't on the screen yet:\n%s", shown)
			}
			happen()
		}}, nil
	}
	return func() bool { return did }
}

// discardPlaces are the places of a confirmed cleanup with work in each.
type discardPlaces struct{ clone, worktree, inst, jobDir, scratch, remote string }

// newDiscardCleanup is a cleanup koto has no record of, with a listed
// seen.txt in a clone, in a linked worktree, beside the repositories, in a
// loose folder and in a repository of the job directory, with a staged
// staged.txt in each of the three repositories, and with a commit
// that isn't listed since the remote's main has it. The linked worktree has
// a commit that is listed.
func newDiscardCleanup(t *testing.T) (*confirmCleanupFixture, discardPlaces) {
	t.Helper()
	f := newConfirmCleanup(t)
	f.answer(t, "exit 4")
	p := discardPlaces{clone: cleanupCloneInto(t, f.inst), inst: f.inst, jobDir: f.jobDir()}
	p.worktree, p.scratch = filepath.Join(f.inst, "linked"), filepath.Join(p.jobDir, "scratch")
	p.remote = strings.TrimPrefix(gitSays(t, p.clone, "remote", "get-url", "origin"), "file://")
	writeTestFile(t, filepath.Join(p.clone, "pushed.txt"), "pushed\n")
	passGit(t, p.clone, "add", "pushed.txt")
	passGit(t, p.clone, "commit", "-q", "-m", "on the remote")
	passGit(t, p.clone, "push", "-q", "origin", "main")
	passGit(t, p.clone, "worktree", "add", "-q", "-b", "side", p.worktree)
	writeTestFile(t, filepath.Join(p.worktree, "side.txt"), "side\n")
	passGit(t, p.worktree, "add", "side.txt")
	passGit(t, p.worktree, "commit", "-q", "-m", "only here")
	passGit(t, p.jobDir, "clone", "-q", "file://"+p.remote, p.scratch)
	for _, dir := range []string{p.clone, p.worktree, p.inst, filepath.Join(p.inst, "loose"), p.scratch} {
		writeTestFile(t, filepath.Join(dir, "seen.txt"), "seen\n")
	}
	for _, dir := range []string{p.clone, p.worktree, p.scratch} {
		writeTestFile(t, filepath.Join(dir, "staged.txt"), "staged\n")
		passGit(t, dir, "add", "staged.txt")
	}
	return f, p
}

// gitSays is what git prints for args in dir.
func gitSays(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v in %s: %v", args, dir, err)
	}
	return strings.TrimSpace(string(out))
}

var confirmDiscardFlags = []string{"--confirm", "--discard-unpushed"}

// lateWork is work a session might still do, one thing each. Every function
// does it and returns the check that it is still there.
var lateWork = map[string]func(t *testing.T, p discardPlaces) func(t *testing.T){
	"a new commit":           func(t *testing.T, p discardPlaces) func(*testing.T) { return lateCommit(t, p.clone) },
	"a new uncommitted file": func(t *testing.T, p discardPlaces) func(*testing.T) { return lateFile(t, p.clone, "late.txt") },
	"a listed file changed":  func(t *testing.T, p discardPlaces) func(*testing.T) { return lateFile(t, p.clone, "seen.txt") },
	"a commit in a worktree": func(t *testing.T, p discardPlaces) func(*testing.T) { return lateCommit(t, p.worktree) },
	// The count of commits stays the same.
	"a listed commit replaced": func(t *testing.T, p discardPlaces) func(*testing.T) {
		return lateCommit(t, p.worktree, "--amend")
	},
	"a file in a worktree":         func(t *testing.T, p discardPlaces) func(*testing.T) { return lateFile(t, p.worktree, "late.txt") },
	"a worktree's file changed":    func(t *testing.T, p discardPlaces) func(*testing.T) { return lateFile(t, p.worktree, "seen.txt") },
	"a file beside the repository": func(t *testing.T, p discardPlaces) func(*testing.T) { return lateFile(t, p.inst, "late.txt") },
	"a loose file changed":         func(t *testing.T, p discardPlaces) func(*testing.T) { return lateFile(t, p.inst, "seen.txt") },
	"a file in a listed folder":    func(t *testing.T, p discardPlaces) func(*testing.T) { return lateFile(t, p.inst, "loose/late.txt") },
	"a commit in the job files":    func(t *testing.T, p discardPlaces) func(*testing.T) { return lateCommit(t, p.scratch) },
	"a job file changed":           func(t *testing.T, p discardPlaces) func(*testing.T) { return lateFile(t, p.scratch, "seen.txt") },
	"a repository in the job files": func(t *testing.T, p discardPlaces) func(*testing.T) {
		passGit(t, p.jobDir, "init", "-q", filepath.Join(p.jobDir, "late"))
		return lateFile(t, p.jobDir, "late/late.txt")
	},
	// Only git's index changes in these, never a file on disk.
	"a staged version replaced": func(t *testing.T, p discardPlaces) func(*testing.T) {
		return lateIndex(t, p.clone, "staged.txt", "update-index", "--cacheinfo", "100644,"+lateBlob(t, p.clone)+",staged.txt")
	},
	"a worktree's staged version replaced": func(t *testing.T, p discardPlaces) func(*testing.T) {
		return lateIndex(t, p.worktree, "staged.txt", "update-index", "--cacheinfo", "100644,"+lateBlob(t, p.worktree)+",staged.txt")
	},
	"a job file's staged version replaced": func(t *testing.T, p discardPlaces) func(*testing.T) {
		return lateIndex(t, p.scratch, "staged.txt", "update-index", "--cacheinfo", "100644,"+lateBlob(t, p.scratch)+",staged.txt")
	},
	"a staged file's mode changed": func(t *testing.T, p discardPlaces) func(*testing.T) {
		return lateIndex(t, p.clone, "staged.txt", "update-index", "--chmod=+x", "staged.txt")
	},
	"a listed file newly staged": func(t *testing.T, p discardPlaces) func(*testing.T) {
		return lateIndex(t, p.clone, "seen.txt", "add", "seen.txt")
	},
	"a staged version removed": func(t *testing.T, p discardPlaces) func(*testing.T) {
		return lateIndex(t, p.clone, "staged.txt", "rm", "-q", "--cached", "staged.txt")
	},
}

// lateIndex runs git args in dir, which change the index's entry for name and
// nothing on disk, and returns the check that the entry is as they left it.
func lateIndex(t *testing.T, dir, name string, args ...string) func(*testing.T) {
	was := gitSays(t, dir, "ls-files", "-s", "--", name)
	passGit(t, dir, args...)
	entry := gitSays(t, dir, "ls-files", "-s", "--", name)
	if entry == was {
		t.Fatalf("git %v left the index entry at %q", args, was)
	}
	return func(t *testing.T) {
		if got := gitSays(t, dir, "ls-files", "-s", "--", name); got != entry {
			t.Errorf("the index entry is %q; want %q", got, entry)
		}
	}
}

// lateBlob is the id of a content that only the repository at dir holds.
func lateBlob(t *testing.T, dir string) string {
	path := filepath.Join(t.TempDir(), "blob")
	writeTestFile(t, path, "staged after the list was shown\n")
	return gitSays(t, dir, "hash-object", "-w", path)
}

func lateFile(t *testing.T, dir, name string) func(*testing.T) {
	const text = "written after the list was shown\n"
	path := filepath.Join(dir, name)
	writeTestFile(t, path, text)
	return func(t *testing.T) {
		if got, err := os.ReadFile(path); err != nil || string(got) != text {
			t.Errorf("the late file reads %q, %v", got, err)
		}
	}
}

func lateCommit(t *testing.T, dir string, more ...string) func(*testing.T) {
	passGit(t, dir, append([]string{"commit", "-q", "--allow-empty", "-m", "late"}, more...)...)
	head := gitSays(t, dir, "rev-parse", "HEAD")
	return func(t *testing.T) {
		if got := gitSays(t, dir, "rev-parse", "HEAD"); got != head {
			t.Errorf("HEAD is %s; want the late commit %s", got, head)
		}
	}
}

// Under --discard-unpushed the prompt lists the work that goes too, and the
// code lets only that go: each thing that happens between the list and the
// code keeps the session by itself, and nothing is deleted.
func TestCleanupConfirm_DiscardsOnlyWhatThePromptListed(t *testing.T) {
	t.Run("nothing changed", func(t *testing.T) {
		f, _ := newDiscardCleanup(t)
		tty := withTerminal("abcd2345\n")
		f.removed(t, confirmDiscardFlags...)
		if got := tty.shown.String(); !strings.Contains(got, "can't be brought back") || !strings.Contains(got, "seen.txt") {
			t.Errorf("the prompt doesn't list the work:\n%s", got)
		}
	})
	for name, happen := range lateWork {
		t.Run(name, func(t *testing.T) {
			f, p := newDiscardCleanup(t)
			var kept func(*testing.T)
			ran := whileTyping(t, func() { kept = happen(t, p) })
			detail := f.refused(t, "unpushed-work", confirmDiscardFlags...)
			if !ran() {
				t.Fatal("no code was asked for")
			}
			if !strings.Contains(detail, cleanupUnseenWayOut) {
				t.Errorf("detail doesn't say what happened: %s", detail)
			}
			kept(t)
			withTerminal("abcd2345\n")
			f.removed(t, confirmDiscardFlags...)
		})
	}
	// Nothing changes on this computer, but a commit is now only here.
	t.Run("a commit gone from the remote", func(t *testing.T) {
		f, p := newDiscardCleanup(t)
		whileTyping(t, func() { passGit(t, p.remote, "update-ref", "refs/heads/main", "main~1") })
		if detail := f.refused(t, "unpushed-work", confirmDiscardFlags...); !strings.Contains(detail, cleanupUnseenWayOut) {
			t.Errorf("detail doesn't say what happened: %s", detail)
		}
	})
}

// The last comparison comes after every check, right before the first
// deletion: work that arrives once the checks after the code are done keeps
// the session too.
func TestCleanupConfirm_LooksOnceMoreRightBeforeTheDeletion(t *testing.T) {
	for name, happen := range lateWork {
		t.Run(name, func(t *testing.T) {
			f, p := newDiscardCleanup(t)
			withTerminal("abcd2345\n")
			var kept func(*testing.T)
			ran := atTheFlip(t, func() { kept = happen(t, p) })
			word := "unpushed-work"
			if name == "a file in a worktree" {
				// The worktrees' own recheck comes first and has its own word.
				word = "state-unknown"
			}
			f.refused(t, word, confirmDiscardFlags...)
			if !ran() {
				t.Fatal("the removal never reached its flip")
			}
			kept(t)
		})
	}
}

// koto fails once, the refusal names the command with both flags and says it
// asks for a code; by then koto answers. The work is still shown first.
func TestCleanupConfirm_TheListComesWithNoStopLeft(t *testing.T) {
	f, _ := newDiscardCleanup(t)
	f.answer(t, "exit 3")
	if detail := f.refused(t, clidoc.ReasonSessionUnconfirmed, "--discard-unpushed"); !strings.Contains(detail, "--confirm --discard-unpushed") || !strings.Contains(detail, "asks for a code before it deletes anything, unless it can confirm the session by then and there is no unpushed work to list.") {
		t.Errorf("detail = %s", detail)
	}
	f.answer(t, "printf '%s' '"+kotoAnchorWithRun+"'")
	if detail := f.refused(t, clidoc.ReasonNoTerminal, confirmDiscardFlags...); strings.Contains(detail, "couldn't confirm") || !strings.Contains(detail, "unpushed work") {
		t.Errorf("detail = %s", detail)
	}
	tty := withTerminal("wrong\n")
	f.refused(t, clidoc.ReasonNotConfirmed, confirmDiscardFlags...)
	if got := tty.shown.String(); !strings.Contains(got, "seen.txt") {
		t.Errorf("the prompt doesn't list the work:\n%s", got)
	}
	// A stop that comes back while the code is typed wasn't shown.
	whileTyping(t, func() { f.answer(t, "exit 4") })
	f.refused(t, clidoc.ReasonSessionUnrecorded, confirmDiscardFlags...)
	f.answer(t, "printf '%s' '"+kotoAnchorWithRun+"'")
	withTerminal("abcd2345\n")
	f.removed(t, confirmDiscardFlags...)
}

// The list counts even when the setting goes while the code is typed.
func TestCleanupConfirm_TheSettingGoesWhileTheCodeIsTyped(t *testing.T) {
	f, p := newDiscardCleanup(t)
	var kept func(*testing.T)
	whileTyping(t, func() {
		f.dropSetting(t)
		kept = lateFile(t, p.inst, "late.txt")
	})
	f.refused(t, "unpushed-work", confirmDiscardFlags...)
	kept(t)
}

// Branches, tags, stashes and commits on no branch are all named, however
// many there are and however long their names.
func TestCleanupConfirm_ThePromptNamesEveryRef(t *testing.T) {
	f, p := newDiscardCleanup(t)
	var want []string
	long := strings.Repeat("long-", 15)
	for where, dir := range map[string]string{"clone": p.clone, "job": p.scratch} {
		main := gitSays(t, dir, "rev-parse", "HEAD")
		commit := func(subject string) {
			writeTestFile(t, filepath.Join(dir, "work.txt"), subject+"\n")
			passGit(t, dir, "add", "work.txt")
			passGit(t, dir, "commit", "-q", "-m", subject)
		}
		for i := range 8 {
			branch := fmt.Sprintf("%s-branch-%s%d", where, long, i)
			passGit(t, dir, "checkout", "-q", "-b", branch, main)
			commit(branch)
			tag := fmt.Sprintf("%s-tag-%s%d", where, long, i)
			passGit(t, dir, "tag", "-a", "-m", tag, tag)
			writeTestFile(t, filepath.Join(dir, "stashed.txt"), tag)
			passGit(t, dir, "add", "stashed.txt")
			passGit(t, dir, "stash", "push", "-q", "--", "stashed.txt")
			want = append(want, branch, tag, fmt.Sprintf("stash@{%d}", i))
		}
		// One line of commits and seven more, all on no branch.
		for i := range 7 {
			dropped := fmt.Sprintf("%s-dropped-%d", where, i)
			passGit(t, dir, "checkout", "-q", "--detach", main)
			commit(dropped)
			commit(dropped + "-top")
			want = append(want, dropped+`"`, dropped+"-top")
		}
		passGit(t, dir, "checkout", "-q", "main")
	}
	tty := withTerminal("abcd2345\n")
	f.removed(t, confirmDiscardFlags...)
	shown := tty.shown.String()
	for _, w := range want {
		if !strings.Contains(shown, w) {
			t.Errorf("the prompt doesn't name %q", w)
		}
	}
	if strings.Contains(shown, " more") {
		t.Errorf("the prompt counts what it doesn't name:\n%s", shown)
	}
}

// With the instance gone only the job directory is left to lose.
func TestCleanupConfirm_ComparesTheJobFilesAlone(t *testing.T) {
	f, p := newDiscardCleanup(t)
	if err := os.RemoveAll(f.inst); err != nil {
		t.Fatal(err)
	}
	var kept func(*testing.T)
	whileTyping(t, func() { kept = lateFile(t, p.scratch, "seen.txt") })
	out, _, err := f.run(t, append([]string{"--json"}, append(confirmDiscardFlags, tgtAlpha.handle)...)...)
	if _, doc := assertCleanupRefused(t, out, err, tgtAlpha.handle, "unpushed-work"); !strings.Contains(doc.Detail, cleanupUnseenWayOut) {
		t.Errorf("detail = %s", doc.Detail)
	}
	kept(t)
	withTerminal("abcd2345\n")
	f.removed(t, confirmDiscardFlags...)
}

// A list that can't be made whole is never put to a person: nothing is
// deleted and no code is asked for.
func TestCleanupConfirm_AListThatIsNotWholeStops(t *testing.T) {
	for name, spoil := range spoiledLists {
		t.Run(name, func(t *testing.T) {
			f, p := newDiscardCleanup(t)
			says := spoil(t, p)
			openTerminalFunc = func() (io.ReadWriteCloser, error) {
				t.Error("a code was asked for")
				return nil, errors.New("no terminal in this test")
			}
			out, _, err := f.run(t, append([]string{"--json"}, append(confirmDiscardFlags, tgtAlpha.handle)...)...)
			if err == nil {
				t.Fatalf("cleanup went through: %s", out)
			}
			// The detail alone says what it is, why, and what helps.
			for _, want := range append(says, "it can't list", "a person pushes that work", "a branch on a remote outside GitHub can be deleted here instead, once that remote is seen to have all of it") {
				if !strings.Contains(refusalDetail(t, out), want) {
					t.Errorf("detail lacks %q: %s", want, refusalDetail(t, out))
				}
			}
			assertUnitKept(t, f.cleanupFixture, tgtAlpha)
		})
	}
}

// A branch already on a remote that isn't GitHub can't be compared, and
// pushing it again doesn't change that. Deleting the local branch does, as the
// refusal says.
func TestCleanupConfirm_APushedBranchIsDeletedToGetPast(t *testing.T) {
	f, p := newDiscardCleanup(t)
	passGit(t, p.worktree, "push", "-q", "-u", "origin", "side")
	if detail := f.refused(t, "unpushed-work", confirmDiscardFlags...); !strings.Contains(detail, "compare branch side in app") {
		t.Fatalf("detail names another reason: %s", detail)
	}
	passGit(t, p.worktree, "checkout", "-q", "--detach")
	passGit(t, p.clone, "branch", "-q", "-D", "side")
	withTerminal("abcd2345\n")
	f.removed(t, confirmDiscardFlags...)
}

// Without --confirm the flag lets the same things go as it does in a
// workspace without the setting.
func TestCleanupConfirm_DiscardAloneIsAsBefore(t *testing.T) {
	for _, setting := range []bool{false, true} {
		for name, spoil := range spoiledLists {
			if strings.HasPrefix(name, "a folder") || strings.Contains(name, " folder ") {
				// The removal itself fails on those.
				continue
			}
			t.Run(fmt.Sprintf("%s, setting %v", name, setting), func(t *testing.T) {
				f, p := newDiscardCleanup(t)
				f.answer(t, "printf '%s' '"+kotoAnchorWithRun+"'")
				if !setting {
					f.dropSetting(t)
				}
				spoil(t, p)
				f.removed(t, "--discard-unpushed")
			})
		}
	}
}

func refusalDetail(t *testing.T, out string) string {
	t.Helper()
	var doc clidoc.Refusal
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("no refusal document: %v\n%s", err, out)
	}
	return doc.Detail
}

// spoiledLists each make something uncheckable and return what the refusal
// has to say about it.
var spoiledLists = map[string]func(t *testing.T, p discardPlaces) []string{
	"a repository git can't read": func(t *testing.T, p discardPlaces) []string {
		writeTestFile(t, filepath.Join(p.clone, ".git", "HEAD"), "no such thing\n")
		return []string{"app"}
	},
	"a job repository git can't read": func(t *testing.T, p discardPlaces) []string {
		writeTestFile(t, filepath.Join(p.scratch, ".git", "HEAD"), "no such thing\n")
		return []string{"job:scratch"}
	},
	"a remote that can't be reached": func(t *testing.T, p discardPlaces) []string {
		if err := os.RemoveAll(p.remote); err != nil {
			t.Fatal(err)
		}
		return []string{"app", "unreachable"}
	},
	"a pushed branch on another host": func(t *testing.T, p discardPlaces) []string {
		passGit(t, p.worktree, "push", "-q", "-u", "origin", "side")
		return []string{"compare branch side in app", "isn't a GitHub remote"}
	},
	// Its commits can't be compared with anything.
	"a commit in a repository with no remote": func(t *testing.T, p discardPlaces) []string {
		passGit(t, p.scratch, "remote", "remove", "origin")
		lateCommit(t, p.scratch)
		return []string{"job:scratch", "no clone URL"}
	},
	"a folder that can't be read": func(t *testing.T, p discardPlaces) []string {
		closeFolder(t, filepath.Join(p.inst, "loose", "closed"))
		return []string{"closed"}
	},
	"a job folder that can't be read": func(t *testing.T, p discardPlaces) []string {
		closeFolder(t, filepath.Join(p.jobDir, "tmp", "closed"))
		return []string{"closed"}
	},
	"an ignored folder that can't be read": func(t *testing.T, p discardPlaces) []string {
		writeTestFile(t, filepath.Join(p.clone, ".git", "info", "exclude"), "closed/\n")
		closeFolder(t, filepath.Join(p.clone, "closed"))
		return []string{"closed"}
	},
}

// closeFolder makes a folder at dir that nobody can read.
func closeFolder(t *testing.T, dir string) {
	t.Helper()
	if os.Getuid() == 0 {
		t.Skip("root reads every folder")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
}

// The prompt names every file, however many there are.
func TestCleanupConfirm_ThePromptNamesEveryFile(t *testing.T) {
	f, p := newDiscardCleanup(t)
	var want []string
	for i := range 30 {
		for _, dir := range []string{p.clone, p.inst, p.scratch} {
			name := fmt.Sprintf("%s-%02d.txt", filepath.Base(dir), i)
			writeTestFile(t, filepath.Join(dir, name), "x\n")
			want = append(want, name)
		}
	}
	tty := withTerminal("abcd2345\n")
	f.removed(t, confirmDiscardFlags...)
	for _, name := range want {
		if !strings.Contains(tty.shown.String(), name) {
			t.Errorf("the prompt doesn't name %s", name)
		}
	}
}

// With unpushed work in the way too, the stop doesn't promise that its
// command alone removes the session.
func TestCleanupConfirm_AStopBesideUnpushedWork(t *testing.T) {
	f := newConfirmCleanup(t)
	f.answer(t, "exit 4")
	writeTestFile(t, filepath.Join(cleanupCloneInto(t, f.inst), "notes.txt"), "not committed\n")
	detail := f.refused(t, "unpushed-work")
	for _, want := range []string{"koto has no record of it", "To remove it anyway, once nothing else keeps it, a person"} {
		if !strings.Contains(detail, want) {
			t.Errorf("detail lacks %q: %s", want, detail)
		}
	}
}

// Only cleanup asks: the other removals go ahead without koto.
func TestCleanupConfirm_OtherRemovalsNeverAsk(t *testing.T) {
	const setting = "\n[session.removal]\nconfirm_session = \"koto\"\n"
	noKoto := func(t *testing.T) {
		prev := lookKoto
		t.Cleanup(func() { lookKoto = prev })
		lookKoto = func() (string, error) {
			t.Error("koto was looked for")
			return "", errors.New("no koto in this test")
		}
	}
	t.Run("retire", func(t *testing.T) {
		f := newRetireFixture(t, true)
		f.appendConfig(t, setting)
		noKoto(t)
		if out, _, err := f.run(t, "test-ws-pass"); err != nil || !strings.Contains(out, "and removed it") {
			t.Fatalf("retire = %v, output %q", err, out)
		}
	})
	t.Run("reap", func(t *testing.T) {
		f := newPassFixture(t)
		t.Setenv("HOME", filepath.Dir(f.jobsDir))
		f.appendConfig(t, setting)
		noKoto(t)
		if _, errOut, err := runReapCommand(t, f.root); err != nil || len(*f.destroyed) != 1 {
			t.Fatalf("reap = %v, removed %v\n%s%s", err, *f.destroyed, errOut, f.stderr.String())
		}
	})
	t.Run("destroy", func(t *testing.T) {
		root := destroyTestSetup(t, []string{"alpha"})
		writeTestFile(t, sessionlist.WorkspaceConfigPath(root), "[workspace]\nname = \"testws\"\n"+setting)
		chdirTo(t, root)
		noKoto(t)
		destroyCmd.SetOut(io.Discard)
		destroyCmd.SetErr(io.Discard)
		if err := runDestroy(destroyCmd, []string{"alpha"}); err != nil {
			t.Fatal(err)
		}
		assertNothingAt(t, filepath.Join(root, "alpha"), "destroy succeeded")
	})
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
