package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/removal"
)

// holdFixture is the retire fixture with a program holding the session in its
// instance, no process running, and a person at a terminal who types the code.
type holdFixture struct {
	retireFixture
	tty *fakeTerminal
	// procs is what the process listing answers.
	procs *removal.Listing
}

func newHoldFixture(t *testing.T) *holdFixture {
	t.Helper()
	f := &holdFixture{retireFixture: newRetireFixture(t, true), procs: &removal.Listing{}}
	prevPlace, prevProcs := keptClearPlace, launchreg.ListProcesses
	t.Cleanup(func() { keptClearPlace, launchreg.ListProcesses = prevPlace, prevProcs })
	keptClearPlace = func(string) attribution.Attribution { return testPerson }
	launchreg.ListProcesses = func(context.Context, string) *removal.Listing { return f.procs }
	f.tty = withTerminal("abcd2345\n")
	holdSession(t, f.root, f.inst, passSessionID)
	return f
}

func (f *holdFixture) end(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	cmd := newHoldCmd()
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs(append([]string{"end", "--workspace", f.root}, args...))
	err := cmd.Execute()
	return out.String(), errOut.String(), err
}

func (f *holdFixture) holds(t *testing.T) bool {
	t.Helper()
	h, err := launchreg.ReadHolder(f.root, passSessionID)
	if err != nil {
		t.Fatal(err)
	}
	return h.Holds()
}

func TestHoldEnd(t *testing.T) {
	f := newHoldFixture(t)
	out, _, err := f.end(t, passSessionID)
	if err != nil || !strings.HasPrefix(out, "niwa: ended the hold on session "+passSessionID) {
		t.Fatalf("got %q, %v", out, err)
	}
	if f.holds(t) {
		t.Error("the hold stands")
	}
	for _, want := range []string{"a.program", "copy-1", passSessionID, f.inst, "type abcd2345 to end the hold on session " + passSessionID} {
		if !strings.Contains(f.tty.shown.String(), want) {
			t.Errorf("the terminal doesn't show %q:\n%s", want, f.tty.shown.String())
		}
	}

	// Again: nothing is asked and nothing fails.
	f.tty = withTerminal("")
	if out, _, err := f.end(t, passSessionID); err != nil || !strings.Contains(out, "has ended already") || f.tty.shown.Len() != 0 {
		t.Errorf("a second time: %q, %v, asked %q", out, err, f.tty.shown.String())
	}

	if f.markedPass.run(t); !f.gone(t) {
		t.Error("the next pass kept the instance")
	}
}

func (f *holdFixture) gone(t *testing.T) bool {
	t.Helper()
	_, err := os.Lstat(f.inst)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return err != nil
}

// printed is path as the commands print it: a long folder name such as a
// test's own is masked there.
func printed(path string) string { return removal.ScrubEvidence(path, 400) }

// A record niwa can't read is removed, after the person saw which file it is.
func TestHoldEnd_UnreadRecord(t *testing.T) {
	f := newHoldFixture(t)
	path := holderRecord(t, f.root, passSessionID, "{")
	if _, _, err := f.end(t, passSessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the record is still there: %v", err)
	}
	for _, want := range []string{path, printed(f.inst)} {
		if !strings.Contains(f.tty.shown.String(), want) {
			t.Errorf("the terminal doesn't show %s:\n%s", want, f.tty.shown.String())
		}
	}
}

// With a folder of holder records it can't use, the command names the folder and
// asks for no code, since it could end nothing.
func TestHoldEnd_FolderThatCannotBeUsed(t *testing.T) {
	f := newHoldFixture(t)
	repair := spoilHolders(t, f.root)
	_, _, err := f.end(t, passSessionID)
	if err == nil || !strings.Contains(err.Error(), holdersFolder) || !strings.Contains(err.Error(), "repair that first") || strings.Contains(err.Error(), "the hold stands") {
		t.Errorf("it says %v", err)
	}
	if _, errOut, err := f.end(t, "notes"); err == nil || !strings.Contains(errOut, holdersFolder) || !strings.Contains(errOut, "keep the holder records") {
		t.Errorf("given no session id it says %v and\n%s", err, errOut)
	}
	if f.tty.shown.Len() != 0 {
		t.Errorf("it asked %q", f.tty.shown.String())
	}
	repair()
	holdSession(t, f.root, f.inst, passSessionID)
	if _, _, err := f.end(t, passSessionID); err != nil || f.holds(t) {
		t.Errorf("with the folder repaired: %v", err)
	}
}

// A file that names no session is said with its path, whatever the command is
// given, since no session id reaches it.
func TestHoldEnd_NamesAStrayFile(t *testing.T) {
	f := newHoldFixture(t)
	stray := holderRecord(t, f.root, "notes", "x")
	for _, arg := range []string{"notes", passSessionID} {
		_, errOut, _ := f.end(t, arg)
		if !strings.Contains(errOut, stray) {
			t.Errorf("given %s it doesn't name %s:\n%s", arg, stray, errOut)
		}
	}
	if _, err := os.Lstat(stray); err != nil {
		t.Errorf("the file changed: %v", err)
	}
}

func TestHoldEnd_Refusals(t *testing.T) {
	const none = "eeeeeeee-0000-4000-8000-00000000000e"
	for name, tc := range map[string]struct {
		change func(t *testing.T, f *holdFixture)
		args   []string
		says   string
		exit   int
		asked  bool
	}{
		"no session":           {args: nil, says: "needs one session id", exit: 2},
		"two sessions":         {args: []string{passSessionID, none}, says: "needs one session id", exit: 2},
		"an instance's name":   {args: []string{"test-ws-pass"}, says: "isn't a session id", exit: 2},
		"a session nobody has": {args: []string{none}, says: "no program holds it", exit: 1},
		"inside an instance": {change: func(t *testing.T, f *holdFixture) {
			guardGetwd = func() (string, error) { return f.inst, nil }
		}, says: "inside an instance", exit: 1},
		"a dispatched session": {change: func(t *testing.T, f *holdFixture) {
			t.Setenv("NIWA_DISPATCH_ID", holdTestDispatch)
		}, says: "inside an instance", exit: 1},
		"an agent": {change: func(t *testing.T, f *holdFixture) {
			keptClearPlace = func(string) attribution.Attribution {
				return attribution.Attribution{Kind: attribution.Agent, Evidence: "a test agent"}
			}
		}, says: "a person's decision", exit: 1},
		"a caller niwa can't place": {change: func(t *testing.T, f *holdFixture) {
			keptClearPlace = func(string) attribution.Attribution {
				return attribution.Attribution{Kind: attribution.Unknown, Evidence: "a test"}
			}
		}, says: "a person's decision", exit: 1},
		"no terminal": {change: func(t *testing.T, f *holdFixture) {
			openTerminalFunc = func() (io.ReadWriteCloser, error) { return nil, errors.New("none") }
		}, says: "no controlling terminal", exit: 1},
		"another code": {change: func(t *testing.T, f *holdFixture) { f.tty = withTerminal("yes\n") },
			says: "didn't match", exit: 1, asked: true},
		"a process in the instance": {change: func(t *testing.T, f *holdFixture) {
			f.procs = &removal.Listing{Procs: []removal.Process{{PID: 4711, Cwd: filepath.Join(f.inst, "repo")}}}
		}, says: "process 4711", exit: 1},
		"processes that can't be listed": {change: func(t *testing.T, f *holdFixture) {
			f.procs = &removal.Listing{Err: errors.New("no list")}
		}, says: "can't tell", exit: 1},
		"a taken lock": {change: func(t *testing.T, f *holdFixture) {
			holdRealInstanceLock(t, f.home, f.inst, "a test")
		}, says: "the hold stands", exit: 1, asked: true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newHoldFixture(t)
			if tc.change != nil {
				tc.change(t, f)
			}
			args := tc.args
			if args == nil && name != "no session" {
				args = []string{passSessionID}
			}
			_, _, err := f.end(t, args...)
			if err == nil || !strings.Contains(err.Error(), tc.says) || discardExit(err) != tc.exit {
				t.Errorf("exit %d, %v; want %d and %q", discardExit(err), err, tc.exit, tc.says)
			}
			if !f.holds(t) {
				t.Error("the hold ended")
			}
			if asked := f.tty.shown.Len() > 0; asked != tc.asked {
				t.Errorf("asked for the code: %v, want %v", asked, tc.asked)
			}
		})
	}
}

// When the hold goes while the person is asked, the message doesn't say that it
// stands.
func TestHoldEnd_GoneMeanwhile(t *testing.T) {
	f := newHoldFixture(t)
	launchreg.ListProcesses = func(context.Context, string) *removal.Listing {
		if err := launchreg.RemoveHolder(f.root, passSessionID); err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Error(err)
		}
		return f.procs
	}
	_, _, err := f.end(t, passSessionID)
	if err == nil || !strings.Contains(err.Error(), "no hold is there now") || strings.Contains(err.Error(), "the hold stands") {
		t.Errorf("it says %v", err)
	}
}
