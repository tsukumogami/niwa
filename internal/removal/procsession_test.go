package removal

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

// sleeperVar set to 1 makes this test binary sleep instead of running tests.
// With sleeperReadyVar set to 1 as well, the sleeper first writes one byte to
// its file descriptor 3, so a parent can wait until the child is running its
// own code (startSleeper).
const (
	sleeperVar      = "NIWA_TEST_SLEEPER"
	sleeperReadyVar = "NIWA_TEST_SLEEPER_READY"
)

func init() {
	if os.Getenv(sleeperVar) == "1" {
		if os.Getenv(sleeperReadyVar) == "1" {
			ready := os.NewFile(3, "ready")
			ready.Write([]byte{1})
			ready.Close()
		}
		time.Sleep(time.Minute)
		os.Exit(0)
	}
}

// startSleeper starts cmd, which runs this test binary with sleeperVar set,
// and returns once the child is running its own code. os/exec's Start returns
// when the child's close-on-exec descriptors close, and on Linux the kernel
// closes them part way through exec, before it records where the new
// program's arguments are: /proc/<pid>/cmdline read in that window is empty, or
// still this program's.
// The byte the sleeper writes once it runs closes the window.
func startSleeper(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	cmd.Env = append(cmd.Env, sleeperReadyVar+"=1")
	cmd.ExtraFiles = []*os.File{w}
	err = cmd.Start()
	w.Close()
	if err != nil {
		t.Fatal(err)
	}
	if err := r.SetReadDeadline(time.Now().Add(30 * time.Second)); err != nil {
		cmd.Process.Kill()
		cmd.Wait()
		t.Fatal(err)
	}
	if _, err := r.Read(make([]byte, 1)); err != nil {
		cmd.Process.Kill()
		cmd.Wait()
		t.Fatalf("the sleeper never said it was running: %v", err)
	}
}

// sessionChild starts this test binary as a sleeper in its own temporary
// directory, with env, sleeperVar and the sleeperReadyVar startSleeper adds
// as its whole environment, and returns it as the host's process listing sees
// it. It isn't /bin/sleep, because macOS
// shows no environment for a program of its own. startSleeper returns only
// once the child runs its own code, so the environment read afterwards is the
// child's own.
func sessionChild(t *testing.T, env []string) Process {
	t.Helper()
	e := hostEnv(t)
	dir := t.TempDir()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self)
	cmd.Dir = dir
	cmd.Env = append([]string{sleeperVar + "=1"}, env...)
	startSleeper(t, cmd)
	t.Cleanup(func() {
		cmd.Process.Kill()
		cmd.Wait()
	})
	l := e.ListProcesses(context.Background())
	if l.Err != nil {
		t.Fatal(l.Err)
	}
	in := l.CwdWithin(dir)
	if len(in) != 1 || in[0].PID != cmd.Process.Pid {
		t.Fatalf("processes in the child's directory: %+v, want the child %d", in, cmd.Process.Pid)
	}
	return in[0]
}

// The attribution read runs on every operating system CI runs (Linux reads
// /proc/<pid>/environ, macOS reads KERN_PROCARGS2), against real child
// processes, so each platform's reader is exercised where it ships.
func TestSessionOwnsProcess_ReadsAChildsSessionID(t *testing.T) {
	p := sessionChild(t, []string{"PATH=/usr/bin:/bin", SessionEnvVar + "=sess-a", "OTHER=1"})

	if got, why := SessionOwnsProcess(p, []string{"sess-a"}); got != OwnedBySession {
		t.Fatalf("a child carrying the session's id: got %v (%s), want owned", got, why)
	}
	if got, why := SessionOwnsProcess(p, []string{"sess-z", "sess-a"}); got != OwnedBySession {
		t.Fatalf("one of several ids: got %v (%s), want owned", got, why)
	}
	got, why := SessionOwnsProcess(p, []string{"sess-b"})
	if got != NotOwned || !strings.Contains(why, "another Claude Code session") {
		t.Fatalf("a child of another session: got %v (%s), want not owned", got, why)
	}
	if got, _ := SessionOwnsProcess(p, nil); got != NotOwned {
		t.Fatalf("no ids to match: got %v, want not owned", got)
	}
}

func TestSessionOwnsProcess_AChildWithNoSessionIDIsNotOwned(t *testing.T) {
	p := sessionChild(t, []string{"PATH=/usr/bin:/bin"})
	got, why := SessionOwnsProcess(p, []string{"sess-a"})
	if got != NotOwned || !strings.Contains(why, "no Claude Code session id") {
		t.Fatalf("got %v (%s), want not owned for no session id", got, why)
	}
}

// An id that only starts like the session's, or is empty, never matches.
func TestSessionOwnsProcess_APrefixOrAnEmptyIDDoesNotMatch(t *testing.T) {
	p := sessionChild(t, []string{SessionEnvVar + "=sess-a-longer"})
	if got, _ := SessionOwnsProcess(p, []string{"sess-a", ""}); got != NotOwned {
		t.Fatalf("got %v, want not owned", got)
	}
	empty := sessionChild(t, []string{SessionEnvVar + "="})
	if got, _ := SessionOwnsProcess(empty, []string{""}); got != NotOwned {
		t.Fatalf("an empty id: got %v, want not owned", got)
	}
}

// pid 1 belongs to root. Run as any other user, its environment can't be
// read and it runs as another user; run as root, it holds no session id.
// Either way it is not the session's.
func TestSessionOwnsProcess_AProcessOfAnotherUserIsNotOwned(t *testing.T) {
	start, err := processStart(1)
	if err != nil {
		t.Fatalf("reading pid 1: %v", err)
	}
	got, why := SessionOwnsProcess(Process{PID: 1, Start: start}, []string{"sess-a"})
	if got != NotOwned || why == "" {
		t.Fatalf("pid 1: got %v (%q), want not owned with a reason", got, why)
	}
	if os.Getuid() != 0 && !strings.Contains(why, "can't be read") && !strings.Contains(why, "runs as user") {
		t.Errorf("pid 1 as a non-root user: reason %q names neither an unreadable environment nor another user", why)
	}
}

func TestSessionOwnsProcess_AnExitedOrReusedProcessIsGone(t *testing.T) {
	cmd := exec.Command("/bin/sleep", "60")
	cmd.Env = []string{SessionEnvVar + "=sess-a"}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	start, err := processStart(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	p := Process{PID: cmd.Process.Pid, Start: start}
	// The same pid with another start time is a later process.
	reused := Process{PID: p.PID, Start: start.Add(-time.Second)}
	if got, _ := SessionOwnsProcess(reused, []string{"sess-a"}); got != ProcessGone {
		t.Errorf("a pid whose start time changed: got %v, want gone", got)
	}
	cmd.Process.Kill()
	cmd.Wait()
	if got, _ := SessionOwnsProcess(p, []string{"sess-a"}); got != ProcessGone {
		t.Errorf("an exited process: got %v, want gone", got)
	}
}

func TestJudgeOwnership(t *testing.T) {
	const me = 501
	cases := []struct {
		name  string
		ident processIdentity
		want  Ownership
		why   string
	}{
		{"owned", processIdentity{uids: []uint32{me, me, me}, env: []string{"A=1", SessionEnvVar + "=s1"}}, OwnedBySession, ""},
		{"another user", processIdentity{uids: []uint32{me, 0, me}, env: []string{SessionEnvVar + "=s1"}}, NotOwned, "runs as user 0"},
		{"no user read", processIdentity{env: []string{SessionEnvVar + "=s1"}}, NotOwned, "can't be read"},
		{"no id", processIdentity{uids: []uint32{me}, env: []string{"A=1"}}, NotOwned, "no Claude Code session id"},
		{"no environment shown", processIdentity{uids: []uint32{me}}, NotOwned, "reads empty"},
		{"another id", processIdentity{uids: []uint32{me}, env: []string{SessionEnvVar + "=s2"}}, NotOwned, "another Claude Code session"},
		{"two values", processIdentity{uids: []uint32{me}, env: []string{SessionEnvVar + "=s1", SessionEnvVar + "=s2"}}, NotOwned, "more than one"},
		{"same value twice", processIdentity{uids: []uint32{me}, env: []string{SessionEnvVar + "=s1", SessionEnvVar + "=s1"}}, NotOwned, "more than one"},
		{"name as a value", processIdentity{uids: []uint32{me}, env: []string{"X=" + SessionEnvVar + "=s1"}}, NotOwned, "no Claude Code session id"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, why := judgeOwnership(c.ident, []string{"s1"}, me)
			if got != c.want || !strings.Contains(why, c.why) {
				t.Fatalf("got %v (%q), want %v (%q)", got, why, c.want, c.why)
			}
		})
	}
}

// A failed read of a process is told apart by a second look at the process
// table: only a process the table shows ended is gone.
func TestEndedSince(t *testing.T) {
	start := time.Unix(1700000000, 123000)
	for _, tc := range []struct {
		name  string
		first time.Time
		now   processState
		err   error
		want  bool
	}{
		{"no longer listed", start, processState{}, ErrNoProcess, true},
		{"exiting or a zombie", start, processState{start: start, ending: true}, nil, true},
		{"the pid is a later process's", start, processState{start: start.Add(time.Second)}, nil, true},
		{"alive", start, processState{start: start}, nil, false},
		{"the second look fails", start, processState{}, errors.New("no answer"), false},
		{"no first start time", time.Time{}, processState{start: start}, nil, false},
		{"no second start time", start, processState{}, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := endedSince(7, tc.first, func(pid int) (processState, error) {
				if pid != 7 {
					t.Errorf("looked at pid %d, want 7", pid)
				}
				return tc.now, tc.err
			})
			if got != tc.want {
				t.Errorf("endedSince = %v, want %v", got, tc.want)
			}
		})
	}
}

// procArgs2 builds a KERN_PROCARGS2 buffer the way the macOS kernel lays it
// out.
func procArgs2(path string, args, env []string, pad int) []byte {
	buf := binary.NativeEndian.AppendUint32(nil, uint32(len(args)))
	buf = append(buf, path...)
	buf = append(buf, make([]byte, 1+pad)...)
	for _, a := range args {
		buf = append(append(buf, a...), 0)
	}
	for _, e := range env {
		buf = append(append(buf, e...), 0)
	}
	return append(buf, 0, 0, 0)
}

func TestParseProcArgs2(t *testing.T) {
	env := []string{"PATH=/usr/bin", SessionEnvVar + "=s1"}
	got, err := parseProcArgs2(procArgs2("/bin/sleep", []string{"sleep", "60"}, env, 5))
	if err != nil || !slices.Equal(got, env) {
		t.Fatalf("got %q, %v; want %q", got, err, env)
	}
	// An argument that looks like the variable is an argument, not the
	// environment.
	got, err = parseProcArgs2(procArgs2("/bin/sh", []string{"sh", SessionEnvVar + "=s1"}, nil, 0))
	if err != nil || len(got) != 0 {
		t.Fatalf("got %q, %v; want no environment", got, err)
	}
	// Truncated buffers fail rather than read past what is there.
	for _, bad := range [][]byte{nil, {1, 0}, binary.NativeEndian.AppendUint32(nil, 3), append(binary.NativeEndian.AppendUint32(nil, 2), "/bin/x\x00a\x00"...)} {
		if _, err := parseProcArgs2(bad); err == nil {
			t.Errorf("%q parsed", bad)
		}
	}
}
