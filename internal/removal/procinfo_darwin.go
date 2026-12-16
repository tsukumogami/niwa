package removal

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"

	"golang.org/x/sys/unix"
)

// ReadProcess reads one process from the kernel process table: its parent,
// its start time (the sysctl the listing reads it from) and its short
// command name, then its working directory from one lsof run over that
// process alone, started the way the listing starts lsof. A process that
// isn't there, or exits mid-read, is ErrNoProcess.
func (e *Env) ReadProcess(ctx context.Context, pid int) (ProcessInfo, error) {
	if pid <= 0 {
		return ProcessInfo{}, ErrNoProcess
	}
	kps, err := unix.SysctlKinfoProcSlice("kern.proc.pid", pid)
	if err != nil {
		if errors.Is(err, unix.ESRCH) {
			return ProcessInfo{}, ErrNoProcess
		}
		return ProcessInfo{}, fmt.Errorf("reading process %d: %v", pid, err)
	}
	if len(kps) == 0 {
		return ProcessInfo{}, ErrNoProcess
	}
	if len(kps) != 1 || int(kps[0].Proc.P_pid) != pid {
		return ProcessInfo{}, fmt.Errorf("process %d: the kernel answered for another process", pid)
	}
	ppid := int(kps[0].Eproc.Ppid)
	comm := kps[0].Proc.P_comm[:]
	if i := bytes.IndexByte(comm, 0); i >= 0 {
		comm = comm[:i]
	}
	start, err := processStartTime(pid)
	if errors.Is(err, errProcessGone) {
		return ProcessInfo{}, ErrNoProcess
	}
	if err != nil {
		return ProcessInfo{}, fmt.Errorf("reading process %d start time: %v", pid, err)
	}
	cwd, err := e.readCwd(ctx, pid)
	if err != nil {
		return ProcessInfo{}, err
	}
	return ProcessInfo{PID: pid, PPID: ppid, Start: start, Cwd: cwd, Command: string(comm)}, nil
}

// readCwd runs lsof over the one process for its working directory.
func (e *Env) readCwd(ctx context.Context, pid int) (string, error) {
	if e == nil || e.Lsof == "" {
		return "", fmt.Errorf("no lsof on the filtered PATH (%w)", exec.ErrNotFound)
	}
	ctx, cancel := context.WithTimeout(ctx, listTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, e.Lsof, "-n", "-P", "-w", "-a", "-p", strconv.Itoa(pid), "-d", "cwd", "-F", "0pRn")
	cmd.Env = []string{"PATH=" + e.PATH, "LANG=C"}
	cmd.Dir = "/"
	groupKill(cmd)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	code := 0
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if ctx.Err() != nil || !errors.As(err, &ee) || ee.ExitCode() != 1 {
			return "", fmt.Errorf("reading process %d working directory: lsof: %v", pid, err)
		}
		code = 1
	}
	if code == 1 && stdout.Len() == 0 {
		return "", ErrNoProcess
	}
	procs, err := acceptLsof(code, stdout.Bytes())
	if err != nil {
		return "", fmt.Errorf("reading process %d working directory: %v", pid, err)
	}
	for _, p := range procs {
		if p.PID == pid && p.Cwd != "" {
			return p.Cwd, nil
		}
	}
	return "", fmt.Errorf("reading process %d working directory: lsof reported none", pid)
}
