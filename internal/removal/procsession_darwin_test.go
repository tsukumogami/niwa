package removal

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// endingChild starts this test binary as a sleeper that names the session
// sess-a, and returns it with its start time read while it runs.
func endingChild(t *testing.T) (*exec.Cmd, Process) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self)
	cmd.Dir = t.TempDir()
	cmd.Env = []string{sleeperVar + "=1", "PATH=/usr/bin:/bin", SessionEnvVar + "=sess-a"}
	startSleeper(t, cmd)
	t.Cleanup(func() {
		cmd.Process.Kill()
		cmd.Wait()
	})
	start, err := processStart(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	return cmd, Process{PID: cmd.Process.Pid, Start: start}
}

// waitUnreaped returns once pid, a killed child, has exited, and leaves it for
// its parent to reap: waitid with WNOWAIT, which x/sys/unix has only on Linux.
func waitUnreaped(t *testing.T, pid int) {
	t.Helper()
	const pPID = 1
	var info [16]uint64
	for {
		_, _, e := syscall.Syscall6(syscall.SYS_WAITID, pPID, uintptr(pid), uintptr(unsafe.Pointer(&info)), syscall.WEXITED|syscall.WNOWAIT, 0, 0)
		if e == 0 {
			return
		}
		if e != syscall.EINTR {
			t.Fatalf("waiting for the child to exit: %v", e)
		}
	}
}

// describeArgsRead says what kern.procargs2 answered, never what it holds: the
// buffer is a process's environment.
func describeArgsRead(buf []byte, err error) string {
	if err != nil {
		var errno syscall.Errno
		if errors.As(err, &errno) {
			return fmt.Sprintf("kern.procargs2 fails with errno %d (%v)", int(errno), err)
		}
		return fmt.Sprintf("kern.procargs2 fails: %v", err)
	}
	if _, err := parseProcArgs2(buf); err != nil {
		return fmt.Sprintf("kern.procargs2 answers %d bytes that don't parse (%v)", len(buf), err)
	}
	return "kern.procargs2 answers an environment"
}

// describeEntry says what kern.proc.pid answered.
func describeEntry(kps []unix.KinfoProc, err error) string {
	switch {
	case err != nil:
		return fmt.Sprintf("kern.proc.pid fails: %v", err)
	case len(kps) == 0:
		return "kern.proc.pid lists no process"
	}
	p := kps[0].Proc
	return fmt.Sprintf("kern.proc.pid says stat %d, exiting flag %t", p.P_stat, p.P_flag&procExitingFlag != 0)
}

// A process listed while it ran and read after it has exited (niwa#1773). The
// kernel keeps it in the process table until its parent reaps it. That the
// child has exited is known from waitid here, not from procZombie, so this
// shows the constant's value too.
func TestSessionOwnsProcess_AProcessThatExitedButIsNotReapedIsGone(t *testing.T) {
	cmd, p := endingChild(t)
	if got, why := SessionOwnsProcess(p, []string{"sess-a"}); got != OwnedBySession {
		t.Fatalf("the child while it runs: got %v (%s), want owned", got, why)
	}
	t.Logf("a running child: %s; %s", describeArgsRead(sysctlProcArgs(p.PID)), describeEntry(sysctlProc(p.PID)))

	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	waitUnreaped(t, p.PID)
	t.Logf("an exited child that isn't reaped: %s; %s", describeArgsRead(sysctlProcArgs(p.PID)), describeEntry(sysctlProc(p.PID)))
	kps, err := sysctlProc(p.PID)
	if err != nil || len(kps) != 1 {
		t.Fatalf("the exited child's process table entry: %d entries, %v; want one", len(kps), err)
	}
	if got := kps[0].Proc.P_stat; got != procZombie {
		t.Errorf("an exited child that isn't reaped has stat %d, want procZombie (%d)", got, procZombie)
	}
	if got, why := SessionOwnsProcess(p, []string{"sess-a"}); got != ProcessGone {
		t.Errorf("a child that exited and isn't reaped yet: got %v (%s), want gone", got, why)
	}

	cmd.Wait()
	if got, why := SessionOwnsProcess(p, []string{"sess-a"}); got != ProcessGone {
		t.Errorf("the same child once reaped: got %v (%s), want gone", got, why)
	}
}

// A child read over and over while it ends goes from owned to gone and is
// never a process niwa can't identify. Which moments of its exit the reads
// land in is up to the kernel, so the log says which failed reads were met.
func TestSessionOwnsProcess_AnEndingChildIsOwnedOrGone(t *testing.T) {
	const children = 25
	realProc, realArgs := sysctlProc, sysctlProcArgs
	t.Cleanup(func() { sysctlProc, sysctlProcArgs = realProc, realArgs })
	met := map[string]int{}
	failed := ""
	sysctlProcArgs = func(pid int) ([]byte, error) {
		buf, err := realArgs(pid)
		failed = ""
		if err != nil {
			failed = describeArgsRead(buf, err)
		} else if _, perr := parseProcArgs2(buf); perr != nil {
			failed = describeArgsRead(buf, err)
		}
		return buf, err
	}
	sysctlProc = func(pid int) ([]unix.KinfoProc, error) {
		kps, err := realProc(pid)
		if failed != "" {
			met[failed+", then "+describeEntry(kps, err)]++
			failed = ""
		}
		return kps, err
	}

	for range children {
		cmd, p := endingChild(t)
		if err := cmd.Process.Kill(); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(30 * time.Second)
		for {
			got, why := SessionOwnsProcess(p, []string{"sess-a"})
			if got == ProcessGone {
				break
			}
			if got != OwnedBySession {
				t.Errorf("a child that is ending: got %v (%s), want owned or gone", got, why)
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("a killed child was still owned after 30 s")
			}
		}
		cmd.Wait()
	}
	if len(met) == 0 {
		t.Logf("%d children: no read failed while one ended", children)
	}
	for _, k := range slices.Sorted(maps.Keys(met)) {
		t.Logf("%d of %d children: %s", met[k], children, k)
	}
}

// A live child whose environment read fails stays a process niwa can't
// identify, with the read's own error.
func TestSessionOwnsProcess_ALiveChildWhoseReadFailsIsNotGone(t *testing.T) {
	p := sessionChild(t, []string{SessionEnvVar + "=sess-a"})
	orig := sysctlProcArgs
	t.Cleanup(func() { sysctlProcArgs = orig })

	sysctlProcArgs = func(int) ([]byte, error) { return nil, unix.EINVAL }
	if got, why := SessionOwnsProcess(p, []string{"sess-a"}); got != NotOwned || !strings.Contains(why, "invalid argument") {
		t.Errorf("a refused read: got %v (%q), want not owned with the read's error", got, why)
	}
	sysctlProcArgs = func(int) ([]byte, error) { return nil, nil }
	if got, why := SessionOwnsProcess(p, []string{"sess-a"}); got != NotOwned || !strings.Contains(why, "too short") {
		t.Errorf("an answer that doesn't parse: got %v (%q), want not owned with the parse error", got, why)
	}
}

// What the second look at the process table makes of a refused read and of an
// answer that doesn't parse, for the moments no real child can be held in.
func TestReadProcessIdentity_AFailedReadIsGoneOnlyForAnEndedProcess(t *testing.T) {
	const pid = 4242
	entry := func(sec int64, stat int8, flag int32) []unix.KinfoProc {
		var kp unix.KinfoProc
		kp.Proc.P_pid = pid
		kp.Proc.P_starttime = unix.Timeval{Sec: sec, Usec: 7}
		kp.Proc.P_stat = stat
		kp.Proc.P_flag = flag
		return []unix.KinfoProc{kp}
	}
	const running, other = 2, 0x4004
	noStart := entry(0, running, other)
	noStart[0].Proc.P_starttime = unix.Timeval{}
	origProc, origArgs := sysctlProc, sysctlProcArgs
	t.Cleanup(func() { sysctlProc, sysctlProcArgs = origProc, origArgs })

	for _, read := range []struct {
		name string
		err  error
		want string
	}{
		{"refused", unix.EINVAL, "invalid argument"},
		{"doesn't parse", nil, "too short"},
	} {
		for _, tc := range []struct {
			name   string
			first  []unix.KinfoProc
			second []unix.KinfoProc
			err    error
			gone   bool
		}{
			{"exiting", entry(100, running, other), entry(100, running, other|procExitingFlag), nil, true},
			{"zombie", entry(100, running, other), entry(100, procZombie, other), nil, true},
			{"no longer listed", entry(100, running, other), nil, nil, true},
			{"no such process", entry(100, running, other), nil, unix.ESRCH, true},
			{"a later process", entry(100, running, other), entry(101, running, other), nil, true},
			{"alive", entry(100, running, other), entry(100, running, other), nil, false},
			{"the second look fails", entry(100, running, other), nil, unix.EPERM, false},
			{"no first start time", noStart, entry(100, running, other), nil, false},
		} {
			t.Run(read.name+"/"+tc.name, func(t *testing.T) {
				looks := 0
				sysctlProc = func(int) ([]unix.KinfoProc, error) {
					looks++
					if looks == 1 {
						return tc.first, nil
					}
					return tc.second, tc.err
				}
				sysctlProcArgs = func(int) ([]byte, error) { return nil, read.err }
				_, err := readProcessIdentity(pid)
				if looks != 2 {
					t.Errorf("looked at the process table %d times, want 2", looks)
				}
				if tc.gone {
					if !errors.Is(err, ErrNoProcess) {
						t.Errorf("got %v, want ErrNoProcess", err)
					}
					return
				}
				if err == nil || errors.Is(err, ErrNoProcess) || !strings.Contains(err.Error(), read.want) {
					t.Errorf("got %v, want the read's own error (%s)", err, read.want)
				}
			})
		}
	}
}

// The two values golang.org/x/sys/unix leaves out, against the installed
// SDK's sys/proc.h. A machine without the header can't compare them, and the
// log says so.
func TestProcHeaderValues(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/bin/xcrun", "--show-sdk-path").Output()
	if err != nil {
		t.Logf("NOT COMPARED: xcrun names no SDK: %v", err)
		return
	}
	header := filepath.Join(strings.TrimSpace(string(out)), "usr/include/sys/proc.h")
	src, err := os.ReadFile(header)
	if err != nil {
		t.Logf("NOT COMPARED: the SDK's header can't be read: %v", err)
		return
	}
	for _, c := range []struct {
		name string
		want int64
	}{
		{"SZOMB", procZombie},
		{"P_WEXIT", procExitingFlag},
	} {
		m := regexp.MustCompile(`(?m)^#define\s+` + c.name + `\s+(\w+)`).FindSubmatch(src)
		if m == nil {
			t.Logf("NOT COMPARED: %s doesn't define %s", header, c.name)
			continue
		}
		got, err := strconv.ParseInt(string(m[1]), 0, 64)
		if err != nil || got != c.want {
			t.Errorf("%s defines %s as %s, want %#x", header, c.name, m[1], c.want)
			continue
		}
		t.Logf("%s defines %s as %s, as here", header, c.name, m[1])
	}
}
