package cli

import (
	"bufio"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/testutil/ownargs"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// helperFixture is a workspace with one instance, the test process standing
// in for the program that runs niwa helper from inside it.
type helperFixture struct {
	home, root, inst string
	fake             *fakeClaudeSessions
}

func newHelperFixture(t *testing.T) helperFixture {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("reads processes from /proc")
	}
	if _, err := exec.LookPath("sleep"); err != nil {
		t.Skip("no sleep")
	}
	f := helperFixture{home: lockTestHome(t)}
	base := canonicalTempDir(t)
	f.root = filepath.Join(base, "ws")
	writeTestFile(t, filepath.Join(f.root, config.ConfigDir, config.ConfigFile), "[workspace]\nname = \"test-ws\"\n")
	f.inst = makeReapInstance(t, f.root, "test-ws-helper")
	st, err := workspace.LoadState(f.inst)
	if err != nil {
		t.Fatal(err)
	}
	st.Created = time.Now().Add(-time.Hour).UTC()
	if err := workspace.SaveState(f.inst, st); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(f.inst, "tools"), 0o755); err != nil {
		t.Fatal(err)
	}

	prevHome, prevWd, prevParent := enginebase.HomeDir, helperGetwd, helperParentPID
	enginebase.HomeDir = func() string { return f.home }
	helperGetwd = func() (string, error) { return filepath.Join(f.inst, "tools"), nil }
	// The test process is the caller: the processes it starts are its
	// children, as a program's are when it runs niwa helper.
	helperParentPID = os.Getpid
	t.Cleanup(func() { enginebase.HomeDir, helperGetwd, helperParentPID = prevHome, prevWd, prevParent })

	f.fake = &fakeClaudeSessions{}
	installFakeClaudeSessions(t, f.fake)
	return f
}

// start starts sleep in dir as the test's child and stops it when the test
// ends.
func startSleep(t *testing.T, dir string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command("sleep", "60")
	cmd.Dir = dir
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	ownargs.Wait(t, cmd)
	return cmd
}

func (f helperFixture) run(t *testing.T, args ...string) error {
	t.Helper()
	cmd := newHelperCmd()
	cmd.SilenceErrors, cmd.SilenceUsage = true, true
	cmd.SetArgs(args)
	cmd.SetContext(context.Background())
	return cmd.Execute()
}

func (f helperFixture) recordPath(pid int) string {
	return filepath.Join(f.inst, ".niwa", "pids", strconv.Itoa(pid)+".json")
}

func (f helperFixture) ledger() removal.LedgerStore { return removal.NewLedgerStore(f.home, f.root) }

// refused asserts err is the refusal holding want, and that nothing was
// written: no record and no ledger entry.
func (f helperFixture) refused(t *testing.T, err error, pid int, want string) {
	t.Helper()
	if err == nil {
		t.Fatal("niwa helper succeeded; want a refusal")
	}
	prefix := "niwa: cannot record " + strconv.Itoa(pid) + ": "
	if !strings.HasPrefix(err.Error(), prefix) || !strings.Contains(err.Error(), want) {
		t.Fatalf("refusal %q; want %q then %q", err, prefix, want)
	}
	if _, serr := os.Lstat(f.recordPath(pid)); !errors.Is(serr, os.ErrNotExist) {
		t.Fatalf("a refused call left %s: %v", f.recordPath(pid), serr)
	}
	if b, rerr := os.ReadFile(hostdir.LedgerPath(f.home, f.root, filepath.Base(f.inst))); rerr == nil && strings.Contains(string(b), "pids/") {
		t.Fatalf("a refused call left a ledger entry: %s", b)
	}
}

func TestHelper_RecordsALiveChildInsideTheInstance(t *testing.T) {
	f := newHelperFixture(t)
	cmd := startSleep(t, filepath.Join(f.inst, "tools"))
	pid := cmd.Process.Pid
	if err := f.run(t, strconv.Itoa(pid), "--purpose", "watch for review comments"); err != nil {
		t.Fatalf("niwa helper: %v", err)
	}
	info, err := os.Lstat(f.recordPath(pid))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("record mode %v, want 0600", info.Mode().Perm())
	}
	got := removal.ReadPidRecords(f.ledger(), f.inst)
	if len(got) != 1 {
		t.Fatalf("records %+v; want one", got)
	}
	r := got[0]
	env := removal.NewProcessEnv("", t.TempDir())
	live, err := env.ReadProcess(context.Background(), pid)
	if err != nil {
		t.Fatal(err)
	}
	if r.PID != pid || !r.Started.Equal(live.Start) || filepath.Base(r.Command) != "sleep" || r.Purpose != "watch for review comments" || r.Schema != removal.PidSchema {
		t.Fatalf("record %+v; process %+v", r, live)
	}
	l, err := f.ledger().Load(f.inst)
	if err != nil {
		t.Fatal(err)
	}
	e, ok := l.Entry("pids/" + strconv.Itoa(pid) + ".json")
	if !ok || e.Writer != removal.WriterHelper || e.SHA256 == "" || e.Bytes == 0 || e.WrittenAt.IsZero() {
		t.Fatalf("ledger entry %+v, %v", e, ok)
	}
}

// The command comes from the operating system, never from the caller: an
// argument can't name it.
func TestHelper_TheCommandIsTheOperatingSystems(t *testing.T) {
	f := newHelperFixture(t)
	cmd := startSleep(t, f.inst)
	if err := f.run(t, strconv.Itoa(cmd.Process.Pid), "--purpose", "koto"); err != nil {
		t.Fatal(err)
	}
	got := removal.ReadPidRecords(f.ledger(), f.inst)
	if len(got) != 1 || filepath.Base(got[0].Command) != "sleep" {
		t.Fatalf("records %+v", got)
	}
}

func TestHelper_RefusesAProcessThatIsNotTheCallersChild(t *testing.T) {
	f := newHelperFixture(t)
	// sh starts sleep and prints its pid: sleep's parent is sh, not the
	// test.
	sh := exec.Command("sh", "-c", "sleep 60 & echo $!; wait")
	sh.Dir = f.inst
	out, err := sh.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := sh.Start(); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	grandchild, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if p, err := os.FindProcess(grandchild); err == nil {
			_ = p.Kill()
		}
		_ = sh.Wait()
	})
	err = f.run(t, strconv.Itoa(grandchild), "--purpose", "x")
	if err == nil || err.Error() != "niwa: cannot record "+strconv.Itoa(grandchild)+": it is not a child of the calling process" {
		t.Fatalf("refusal %v", err)
	}
	f.refused(t, err, grandchild, "it is not a child of the calling process")
}

func TestHelper_RefusesAProcessThatIsNotRunning(t *testing.T) {
	f := newHelperFixture(t)
	const gone = 1<<22 + 7
	f.refused(t, f.run(t, strconv.Itoa(gone), "--purpose", "x"), gone, "no process with that id is running")
}

func TestHelper_RefusesAProcessWorkingOutsideTheInstance(t *testing.T) {
	f := newHelperFixture(t)
	cmd := startSleep(t, t.TempDir())
	f.refused(t, f.run(t, strconv.Itoa(cmd.Process.Pid), "--purpose", "x"), cmd.Process.Pid, "its working directory is not inside instance test-ws-helper")
}

func TestHelper_RefusesASessionProcessClaudeLists(t *testing.T) {
	f := newHelperFixture(t)
	cmd := startSleep(t, f.inst)
	f.fake.rows = []removalpass.ClaudeSessionRow{{ID: "abcd1234", SessionID: "abcd1234-0000-4000-8000-000000000000", Cwd: f.inst, PID: cmd.Process.Pid, Status: "busy"}}
	f.refused(t, f.run(t, strconv.Itoa(cmd.Process.Pid), "--purpose", "x"), cmd.Process.Pid, "it is a session process claude agents lists")
}

func TestHelper_RefusesWhenClaudesSessionsCanNotBeListed(t *testing.T) {
	f := newHelperFixture(t)
	cmd := startSleep(t, f.inst)
	f.fake.listErr = errors.New("claude went away")
	f.refused(t, f.run(t, strconv.Itoa(cmd.Process.Pid), "--purpose", "x"), cmd.Process.Pid, "Claude Code's sessions could not be listed")
}

func TestHelper_RefusesAnAncestorOfNiwa(t *testing.T) {
	f := newHelperFixture(t)
	// The test process is niwa's caller here, so its own parent is one of
	// niwa's ancestors.
	ancestor := os.Getppid()
	f.refused(t, f.run(t, strconv.Itoa(ancestor), "--purpose", "x"), ancestor, "it is an ancestor of niwa")
}

func TestHelper_RefusesOutsideAnInstance(t *testing.T) {
	f := newHelperFixture(t)
	cmd := startSleep(t, f.inst)
	helperGetwd = func() (string, error) { return f.root, nil }
	f.refused(t, f.run(t, strconv.Itoa(cmd.Process.Pid), "--purpose", "x"), cmd.Process.Pid, "the working directory is not inside an instance")
}

// A ledger that can't be written refuses the call and leaves no record.
func TestHelper_ABlockedLedgerWriteLeavesNoRecord(t *testing.T) {
	f := newHelperFixture(t)
	cmd := startSleep(t, f.inst)
	dir := hostdir.LedgerDir(f.home, f.root)
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, []byte("blocked"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := f.run(t, strconv.Itoa(cmd.Process.Pid), "--purpose", "x")
	f.refused(t, err, cmd.Process.Pid, "the record could not be written")
	entries, _ := os.ReadDir(filepath.Join(f.inst, ".niwa", "pids"))
	if len(entries) != 0 {
		t.Fatalf("pids holds %v after a blocked ledger write", entries)
	}
}

func TestHelper_RefusesALinkedOrMisplacedRecordDirectory(t *testing.T) {
	for name, setup := range map[string]func(t *testing.T, f helperFixture){
		"pids is a symlink": func(t *testing.T, f helperFixture) {
			if err := os.Symlink(t.TempDir(), filepath.Join(f.inst, ".niwa", "pids")); err != nil {
				t.Fatal(err)
			}
		},
		"pids is a file": func(t *testing.T, f helperFixture) {
			writeTestFile(t, filepath.Join(f.inst, ".niwa", "pids"), "")
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newHelperFixture(t)
			cmd := startSleep(t, f.inst)
			setup(t, f)
			err := f.run(t, strconv.Itoa(cmd.Process.Pid), "--purpose", "x")
			if err == nil || !strings.HasPrefix(err.Error(), "niwa: cannot record ") {
				t.Fatalf("niwa helper: %v; want a refusal", err)
			}
			if b, rerr := os.ReadFile(hostdir.LedgerPath(f.home, f.root, filepath.Base(f.inst))); rerr == nil && strings.Contains(string(b), "pids/") {
				t.Fatalf("a refused call left a ledger entry: %s", b)
			}
		})
	}
}

func TestHelper_UsageErrors(t *testing.T) {
	f := newHelperFixture(t)
	for name, args := range map[string][]string{
		"no pid":       {"--purpose", "x"},
		"two pids":     {"1", "2", "--purpose", "x"},
		"not a pid":    {"abc", "--purpose", "x"},
		"zero":         {"0", "--purpose", "x"},
		"no purpose":   {"123"},
		"empty":        {"123", "--purpose", " "},
		"unknown flag": {"123", "--purpose", "x", "--force"},
	} {
		t.Run(name, func(t *testing.T) {
			err := f.run(t, args...)
			var xe *exitCodeError
			if !errors.As(err, &xe) || xe.code != 2 {
				t.Fatalf("err %v; want a usage error exiting 2", err)
			}
		})
	}
}
