package cli

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"sync/atomic"
	"syscall"
	"time"
)

// configuredCommand is one run of a command a workspace configuration
// declares: [session.before_remove] and the [session.answers.*] questions run
// through it, so both share one way of starting, bounding and killing a
// command.
//
// The command runs under sh -c from Dir, in its own process group, with the
// whole environment Env and nothing else. Stdin, when nil, is /dev/null. On
// timeout the whole group is killed, and WaitDelay stops the wait from
// hanging on a pipe a grandchild still holds.
type configuredCommand struct {
	Dir     string
	Command string
	Env     []string
	Timeout time.Duration
	Stdin   io.Reader
	Stdout  io.Writer
	Stderr  io.Writer
}

// configuredCommandRun is how a run ended. Err is cmd.Run's error, nil for an
// exit 0. TimedOut says the run's time limit ended it.
type configuredCommandRun struct {
	Err      error
	TimedOut bool
}

// configuredCommandStarts counts the runs runConfiguredCommand has started, so
// a test can tell that nothing ran.
var configuredCommandStarts atomic.Int64

// runConfiguredCommand runs c once and reports how it ended.
func runConfiguredCommand(c configuredCommand) configuredCommandRun {
	ctx, cancel := context.WithTimeout(context.Background(), c.Timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, onReapShell, "-c", c.Command)
	cmd.Dir = c.Dir
	cmd.Env = c.Env
	cmd.Stdin = c.Stdin
	cmd.Stdout = c.Stdout
	cmd.Stderr = c.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		// The group id is the shell's pid (Setpgid with Pgid 0).
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = onReapWaitDelay

	configuredCommandStarts.Add(1)
	err := cmd.Run()
	return configuredCommandRun{Err: err, TimedOut: err != nil && ctx.Err() != nil}
}

// exitedZeroHoldingPipe reports whether a run's error only says the shell
// exited 0 while something it started still held a pipe open.
func exitedZeroHoldingPipe(err error) bool {
	return errors.Is(err, exec.ErrWaitDelay)
}
