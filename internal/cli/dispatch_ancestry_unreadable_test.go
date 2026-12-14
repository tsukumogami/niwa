//go:build linux || darwin

package cli

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"testing"
	"time"
)

// TestWalkAncestry_ReparentedShellWithAgentVariables: a shell an agent
// started, holding the agent's variables, that left the agent's tree (its
// parent is now init or launchd) must not read as a plain terminal. The shell
// is real, so the reader is the one the walk uses: on Linux it reads the
// shell's environment and finds the agent's variable; on macOS the OS
// withholds a platform binary's environment, and the walk has to count what
// it can't read rather than read it as an environment with no agent
// variables (niwa#904). Only the shell's parent is faked, as if it had been
// reparented.
func TestWalkAncestry_ReparentedShellWithAgentVariables(t *testing.T) {
	sh := "/bin/bash"
	if _, err := os.Stat(sh); err != nil {
		t.Skipf("no %s to start", sh)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, sh, "-c", "echo "+ancestryProbeReady+"; read _")
	cmd.Env = []string{"PATH=/usr/bin:/bin", "CLAUDECODE=1", "CLAUDE_CODE_ENTRYPOINT=cli"}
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
	defer func() {
		stdin.Close()
		_ = cmd.Wait()
	}()
	ready := false
	for sc := bufio.NewScanner(stdout); sc.Scan(); {
		if sc.Text() == ancestryProbeReady {
			ready = true
			break
		}
	}
	if !ready {
		t.Fatalf("%s exited before it was ready", sh)
	}
	shPid := cmd.Process.Pid
	read := func(pid int) (procInfo, error) {
		info, err := readProcInfo(pid)
		if pid == shPid {
			info.PPid = 1
		}
		return info, err
	}
	got := walkAncestry(shPid, read, agentProcessSignals())
	if got.Verdict == ancestryNone {
		t.Errorf("a caller under a reparented %s that started with CLAUDECODE set reads as a plain terminal (verdict none, %q); want an agent session or unknown", sh, got.Detail)
	}
	t.Logf("verdict %v: %s", got.Verdict, got.Detail)
}
