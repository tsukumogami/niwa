//go:build linux

package callerplace

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/tsukumogami/niwa/internal/attribution"
)

// fakeProc points procRoot at a fresh directory for the test and returns it.
func fakeProc(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	prev := procRoot
	procRoot = root
	t.Cleanup(func() { procRoot = prev })
	return root
}

// fakeStat is a /proc stat line for a process whose parent is ppid and whose
// start time is start, with a command name holding spaces and ')'.
func fakeStat(pid, ppid int, start uint64, tty int) string {
	return fmt.Sprintf("%d (a) b (c) S %d %d %d %d -1 4194560 0 0 0 0 0 0 0 0 20 0 1 0 %d 0 0", pid, ppid, pid, pid, tty, start)
}

// writeProc writes a fake /proc/<pid> entry: each file in files, mode 0600
// unless modes says otherwise.
func writeProc(t *testing.T, root string, pid int, files map[string]string, modes map[string]os.FileMode) {
	t.Helper()
	dir := filepath.Join(root, fmt.Sprint(pid))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		mode := os.FileMode(0o600)
		if m, ok := modes[name]; ok {
			mode = m
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(filepath.Join(dir, name), mode); err != nil {
			t.Fatal(err)
		}
	}
}

// skipAsRoot skips a test that relies on a mode-000 file failing to read.
func skipAsRoot(t *testing.T) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root reads a mode-000 file")
	}
}

// TestReadProc reads a fake /proc entry: the parent pid and start time after
// a command name holding spaces and ')', argv[0], the command name, the
// executable link and the environment's names, never a value.
func TestReadProc(t *testing.T) {
	root := fakeProc(t)
	writeProc(t, root, 42, map[string]string{
		"stat":    fakeStat(42, 7, 12345, 0),
		"cmdline": "claude\x00--bg\x00",
		"comm":    "2.1.346\n",
		"environ": "HOME=/h\x00CLAUDECODE=secret\x00",
	}, nil)
	if err := os.Symlink("/opt/claude/versions/2.1.346", filepath.Join(root, "42", "exe")); err != nil {
		t.Fatal(err)
	}
	got, err := ReadProc(42)
	if err != nil {
		t.Fatal(err)
	}
	want := ProcInfo{PPid: 7, Start: 12345, Argv0: "claude", Comm: "2.1.346", Exe: "/opt/claude/versions/2.1.346", EnvNames: []string{"HOME", "CLAUDECODE"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("info = %+v, want %+v", got, want)
	}
	if _, err := ReadProc(43); err == nil {
		t.Error("a missing process read without an error")
	}
	writeProc(t, root, 44, map[string]string{"stat": "44 (a) S 7 44"}, nil)
	if _, err := ReadProc(44); err == nil {
		t.Error("a stat with no start time read without an error")
	}
}

// TestReadProc_Environments: whether a failed environment read is skipped or
// read as unreadable.
func TestReadProc_Environments(t *testing.T) {
	skipAsRoot(t)
	const noCaps, aCap = "0000000000000000", "0000000800000000"
	for _, tc := range []struct {
		name                    string
		ownCaps, theirCaps      string
		hideNames               bool
		withheld, envUnreadable bool
	}{
		// This user's own process, nothing withheld: its environment is ours
		// to read, so a failed read is unreadable.
		{"own process", noCaps, noCaps, false, false, true},
		// The user's systemd --user holds a capability the caller lacks, so
		// the kernel withholds its environment from every same-user reader.
		{"holds a capability the caller lacks", noCaps, aCap, false, true, false},
		{"holds only capabilities the caller has", aCap, aCap, false, false, true},
		// hidepid hides its command name and line too: nothing can be
		// checked, so it reads as unreadable.
		{"withheld with its names hidden", noCaps, aCap, true, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := fakeProc(t)
			writeProc(t, root, 1, nil, nil)
			if err := os.Rename(filepath.Join(root, "1"), filepath.Join(root, "self")); err != nil {
				t.Fatal(err)
			}
			writeProc(t, root, 0, nil, nil)
			if err := os.Rename(filepath.Join(root, "0"), filepath.Join(root, "unused")); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, "self", "status"), []byte("Name:\tniwa\nCapPrm:\t"+tc.ownCaps+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			modes := map[string]os.FileMode{"environ": 0}
			if tc.hideNames {
				modes["cmdline"], modes["comm"] = 0, 0
			}
			writeProc(t, root, 42, map[string]string{
				"stat":    fakeStat(42, 1, 5, 0),
				"cmdline": "systemd\x00--user\x00",
				"comm":    "systemd\n",
				"environ": "HOME=/h\x00",
				"status":  "Name:\tsystemd\nCapPrm:\t" + tc.theirCaps + "\n",
			}, modes)
			got, err := ReadProc(42)
			if err != nil {
				t.Fatal(err)
			}
			if got.Withheld != tc.withheld || got.EnvUnreadable != tc.envUnreadable || got.EnvNames != nil {
				t.Errorf("info = %+v, want withheld %v, unreadable %v and no names", got, tc.withheld, tc.envUnreadable)
			}
		})
	}
}

// TestReadProc_PidReusedMidRead: a process replaced by another under the
// same pid while it was read fails the read, since its environment or
// withheld status may be the other process's.
func TestReadProc_PidReusedMidRead(t *testing.T) {
	root := fakeProc(t)
	writeProc(t, root, 42, map[string]string{
		"stat":    fakeStat(42, 7, 100, 0),
		"cmdline": "bash\x00",
		"comm":    "bash\n",
		"environ": "HOME=/h\x00",
	}, nil)
	prev := procReadHook
	t.Cleanup(func() { procReadHook = prev })
	procReadHook = func(dir string) {
		if err := os.WriteFile(filepath.Join(dir, "stat"), []byte(fakeStat(42, 7, 200, 0)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if info, err := ReadProc(42); err == nil {
		t.Fatalf("read = %+v, want an error for a process replaced mid-read", info)
	}
	// Read through the walk, it's unknown.
	tree := func(pid int) (ProcInfo, error) {
		if pid == fakeSelf {
			return ProcInfo{PPid: 42, Start: math.MaxUint64}, nil
		}
		return ReadProc(pid)
	}
	if got := walkAncestry(fakeSelf, tree, func() int { return 42 }, processSignals()); got.Verdict != AncestryUnknown {
		t.Errorf("verdict = %v (%s), want unknown", got.Verdict, got.Detail)
	}
	// With the start time unchanged the read succeeds.
	procReadHook = func(string) {}
	if _, err := ReadProc(42); err != nil {
		t.Errorf("a stable process failed to read: %v", err)
	}
}

// TestReadProc_EndsWhileRead: a process that ends while niwa reads it counts
// as not read. A live process with an empty environment is read in full, and
// another user's process reads the same whether it ends or not.
func TestReadProc_EndsWhileRead(t *testing.T) {
	skipAsRoot(t)
	const live, exiting = "4194560", "4194564"
	stat := func(state, flags string) string {
		return fmt.Sprintf("42 (a) b (c) %s 7 42 42 0 -1 %s 0 0 0 0 0 0 0 0 20 0 1 0 5 0 0", state, flags)
	}
	otherUser := uint32(os.Geteuid()) + 1
	for _, tc := range []struct {
		name string
		// stat is what the read's last look at the process finds.
		stat          string
		environMode   os.FileMode
		owner         uint32
		envUnreadable bool
	}{
		{"live, with an empty environment", stat("S", live), 0o600, uint32(os.Geteuid()), false},
		{"ended, its environment empty", stat("Z", exiting), 0o600, uint32(os.Geteuid()), true},
		{"ended, its environment refused", stat("Z", exiting), 0, uint32(os.Geteuid()), true},
		{"dead", stat("X", exiting), 0o600, uint32(os.Geteuid()), true},
		{"ending, its state not changed yet", stat("R", exiting), 0o600, uint32(os.Geteuid()), true},
		{"another user's, ended", stat("Z", exiting), 0o600, otherUser, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := fakeProc(t)
			if err := os.Mkdir(filepath.Join(root, "self"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, "self", "status"), []byte("CapPrm:\t0000000000000000\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			writeProc(t, root, 42, map[string]string{
				"stat":    stat("S", live),
				"cmdline": "",
				"comm":    "bash\n",
				"environ": "",
				"status":  "CapPrm:\t0000000800000000\n",
			}, map[string]os.FileMode{"environ": tc.environMode})
			prevHook, prevOwner := procReadHook, procOwner
			t.Cleanup(func() { procReadHook, procOwner = prevHook, prevOwner })
			procOwner = func(string) (uint32, error) { return tc.owner, nil }
			procReadHook = func(dir string) {
				if err := os.WriteFile(filepath.Join(dir, "stat"), []byte(tc.stat), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			got, err := ReadProc(42)
			if err != nil {
				t.Fatal(err)
			}
			if got.EnvUnreadable != tc.envUnreadable || got.PPid != 7 {
				t.Errorf("info = %+v, want unreadable %v and parent 7", got, tc.envUnreadable)
			}
		})
	}
}

// TestReadProc_RealEndedProcess: a real child that has ended and hasn't been
// waited for counts as not read.
func TestReadProc_RealEndedProcess(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Wait() })
	var si unix.Siginfo
	if err := unix.Waitid(unix.P_PID, cmd.Process.Pid, &si, unix.WEXITED|unix.WNOWAIT, nil); err != nil {
		t.Fatal(err)
	}
	info, err := ReadProc(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	if !info.EnvUnreadable || info.PPid != os.Getpid() {
		t.Errorf("info = %+v, want an unreadable process whose parent is %d", info, os.Getpid())
	}
}

// TestReadProc_ThisProcess: the real reader finds this process's parent and
// a start time no earlier than its parent's.
func TestReadProc_ThisProcess(t *testing.T) {
	got, err := ReadProc(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if got.PPid != os.Getppid() {
		t.Errorf("ppid = %d, want %d", got.PPid, os.Getppid())
	}
	parent, err := ReadProc(got.PPid)
	if err != nil {
		t.Skipf("the parent can't be read here: %v", err)
	}
	if parent.Start > got.Start {
		t.Errorf("the parent started at %d, after this process at %d", parent.Start, got.Start)
	}
}

// TestReadTerminal: a terminal needs a non-zero tty_nr and a device that
// opens.
func TestReadTerminal(t *testing.T) {
	dev := filepath.Join(t.TempDir(), "tty")
	if err := os.WriteFile(dev, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		tty  int
		dev  string
		want bool
	}{
		{"terminal", 34816, dev, true},
		{"no tty_nr", 0, dev, false},
		{"no device", 34816, dev + ".missing", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := fakeProc(t)
			writeProc(t, root, 1, map[string]string{"stat": fakeStat(1, 0, 1, tc.tty)}, nil)
			if err := os.Rename(filepath.Join(root, "1"), filepath.Join(root, "self")); err != nil {
				t.Fatal(err)
			}
			prev := ttyPath
			ttyPath = tc.dev
			t.Cleanup(func() { ttyPath = prev })
			if got := readTerminal(); got != tc.want {
				t.Errorf("readTerminal = %v, want %v", got, tc.want)
			}
		})
	}
}

// nondumpableHelperEnv marks the test binary run as a non-dumpable helper:
// it makes itself non-dumpable, says it is ready and waits until stdin
// closes.
const nondumpableHelperEnv = "NIWA_TEST_CALLERPLACE_NONDUMPABLE"

const nondumpableReady = "niwa-callerplace-nondumpable-ready"

func TestNondumpableHelper(t *testing.T) {
	if os.Getenv(nondumpableHelperEnv) == "" {
		t.Skip("run only as the non-dumpable helper")
	}
	if err := unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0); err != nil {
		fmt.Println("prctl:", err)
		os.Exit(1)
	}
	fmt.Println(nondumpableReady)
	_, _ = io.Copy(io.Discard, os.Stdin)
}

// startNondumpable runs the test binary as a non-dumpable helper with argv0
// and returns its pid. The helper runs until the test ends.
func startNondumpable(t *testing.T, argv0 string) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestNondumpableHelper$", "-test.count=1")
	cmd.Args[0] = argv0
	cmd.Env = append(os.Environ(), nondumpableHelperEnv+"=1")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		stdin.Close()
		_ = cmd.Wait()
		cancel()
	})
	sc := bufio.NewScanner(stdout)
	for sc.Scan() {
		if sc.Text() == nondumpableReady {
			return cmd.Process.Pid
		}
	}
	t.Fatalf("the non-dumpable helper exited before it was ready")
	return 0
}

// TestWalk_RealNondumpableProcess runs a real non-dumpable process, as sshd's
// per-user session process is. Its environment is withheld from this user,
// so the reader marks it withheld. The walk checks its names first: one
// named claude places as an agent, while one named for sshd is skipped and
// leaves a person at a terminal a person.
func TestWalk_RealNondumpableProcess(t *testing.T) {
	// Root reads a non-dumpable process's environment.
	skipAsRoot(t)
	for _, tc := range []struct {
		argv0 string
		want  attribution.Kind
	}{
		{"claude", attribution.Agent},
		{"sshd-session: u@pts/0", attribution.Person},
	} {
		t.Run(tc.argv0, func(t *testing.T) {
			pid := startNondumpable(t, tc.argv0)
			info, err := ReadProc(pid)
			if err != nil {
				t.Fatal(err)
			}
			if !info.Withheld || info.EnvUnreadable || info.EnvNames != nil || info.Argv0 != tc.argv0 {
				t.Fatalf("info = %+v, want a withheld process named %q with no names", info, tc.argv0)
			}
			// The caller is a fake child of the helper; the walk stops at this
			// test process, above the helper.
			read := func(p int) (ProcInfo, error) {
				switch p {
				case fakeSelf:
					return ProcInfo{PPid: pid, Start: math.MaxUint64}, nil
				case os.Getpid():
					return ProcInfo{}, nil
				}
				return ReadProc(p)
			}
			placeEnv(t, map[string]string{}, func() AncestryVerdict {
				return walkAncestry(fakeSelf, read, func() int { return pid }, processSignals())
			}, true)
			if got := Place(t.TempDir()); got.Kind != tc.want {
				t.Errorf("Place = %+v, want %s", got, tc.want)
			}
		})
	}
}
