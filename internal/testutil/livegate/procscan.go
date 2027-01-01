package livegate

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// StopGrace is how long Stop waits after SIGTERM before it sends SIGKILL.
var StopGrace = 10 * time.Second

// Proc is a process found under a root, with its start time as ps reported
// it at scan time, so a later signal can tell a reused pid apart.
type Proc struct {
	PID   int
	Start string
}

// Under lists the current user's processes, other than this one, that are
// under root: their command line holds root's path or, on Linux, their HOME
// or CLAUDE_CONFIG_DIR lies inside it. It fails when ps can't run, so a check
// built on it never passes unread.
func Under(root string) ([]Proc, error) {
	out, err := psCommand("-axo", "pid=,uid=,lstart=,command=").Output()
	if err != nil {
		return nil, fmt.Errorf("running ps to list processes under %s: %w", root, err)
	}
	r := Root{Path: root}
	uid := os.Getuid()
	var procs []Proc
	for _, line := range strings.Split(string(out), "\n") {
		// pid, uid, five lstart fields ("Thu Dec 11 10:00:00 2026"), command.
		f := strings.Fields(line)
		if len(f) < 7 {
			continue
		}
		pid, err := strconv.Atoi(f[0])
		if err != nil || pid == os.Getpid() {
			continue
		}
		if u, err := strconv.Atoi(f[1]); err != nil || u != uid {
			continue
		}
		command := strings.Join(f[7:], " ")
		if !strings.Contains(command, root) && !environUnder(pid, r) {
			continue
		}
		procs = append(procs, Proc{PID: pid, Start: strings.Join(f[2:7], " ")})
	}
	return procs, nil
}

// psCommand runs ps in the C locale, so lstart always prints as five
// fields ("Thu Dec 11 10:00:00 2026"). A one-digit day is padded with a second
// space, so start times are compared with one space between the fields.
func psCommand(args ...string) *exec.Cmd {
	cmd := exec.Command("ps", args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	return cmd
}

// environUnder reports whether pid's HOME or CLAUDE_CONFIG_DIR lies inside r.
// It reads /proc, so it only ever says yes on Linux.
func environUnder(pid int, r Root) bool {
	if runtime.GOOS != "linux" {
		return false
	}
	b, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "environ"))
	if err != nil {
		return false
	}
	for _, kv := range bytes.Split(b, []byte{0}) {
		k, v, ok := strings.Cut(string(kv), "=")
		if ok && (k == "HOME" || k == "CLAUDE_CONFIG_DIR") && r.Contains(v) {
			return true
		}
	}
	return false
}

// running reports whether p is still the process the scan found: its pid is
// alive with the start time recorded then.
func running(p Proc) bool {
	return p.Start != "" && processStart(p.PID) == p.Start
}

// Stop sends SIGTERM to each process, waits up to StopGrace for them to end,
// then sends SIGKILL to any still running. Before each signal it rechecks
// that the pid still has the start time recorded at scan time, so a pid
// reused by another process is never signalled.
func Stop(procs []Proc) {
	var sent []Proc
	for _, p := range procs {
		if running(p) {
			signalPID(p.PID, syscall.SIGTERM)
			sent = append(sent, p)
		}
	}
	deadline := time.Now().Add(StopGrace)
	for len(sent) > 0 && time.Now().Before(deadline) {
		var left []Proc
		for _, p := range sent {
			if running(p) {
				left = append(left, p)
			}
		}
		sent = left
		if len(sent) > 0 {
			time.Sleep(100 * time.Millisecond)
		}
	}
	for _, p := range sent {
		if running(p) {
			signalPID(p.PID, syscall.SIGKILL)
		}
	}
}

func signalPID(pid int, sig os.Signal) {
	if proc, err := os.FindProcess(pid); err == nil {
		_ = proc.Signal(sig)
	}
}

// CheckNoneUnder is the post-teardown process check: it fails naming each
// pid still under root, and fails when the processes can't be listed.
func CheckNoneUnder(root string) error {
	procs, err := Under(root)
	if err != nil {
		return fmt.Errorf("couldn't list processes to check the temp root: %w", err)
	}
	if len(procs) == 0 {
		return nil
	}
	pids := make([]string, len(procs))
	for i, p := range procs {
		pids[i] = strconv.Itoa(p.PID)
	}
	return fmt.Errorf("processes still running under the temp root %s: pid %s", root, strings.Join(pids, ", "))
}
