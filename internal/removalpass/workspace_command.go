package removalpass

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/removal"
)

// configuredCommand is one run of a command a workspace configuration
// declares: [session.before_remove] and the [session.answers.*] questions run
// through it, so both share one way of starting, bounding and killing a
// command.
//
// The command runs under sh -c from Dir, in its own process group, with the
// whole environment Env and nothing else. Stdin, when nil, is /dev/null. On
// timeout, or when the caller's context ends, the whole group is killed, and
// WaitDelay stops the wait from hanging on a pipe a grandchild still holds.
type configuredCommand struct {
	// Caller is the context of whoever asked for the pass (callerOf).
	Caller  context.Context
	Dir     string
	Command string
	Env     []string
	Timeout time.Duration
	Stdin   io.Reader
	Stdout  io.Writer
	Stderr  io.Writer
}

type callerKey struct{}

// withCaller is ctx, marked as the context of whoever asked for the pass.
//
// The commands a workspace configures run to their own time limits, not to a
// unit's budget: a unit's context never ends one. The caller's does, so a
// program that gives up on an answer leaves nothing running behind it.
//
// Only a verdict-only pass is marked, since only that one answers a library
// call. In a pass that removes things, a command still ends at its own limit
// and at nothing else, as before the library.
func withCaller(ctx context.Context) context.Context {
	return context.WithValue(ctx, callerKey{}, ctx)
}

// callerOf is the context withCaller marked, or one that never ends in a pass
// that marked none.
func callerOf(ctx context.Context) context.Context {
	if ctx != nil {
		if c, ok := ctx.Value(callerKey{}).(context.Context); ok {
			return c
		}
	}
	return context.Background()
}

// configuredCommandRun is how a run ended. Err is cmd.Run's error, nil for an
// exit 0. TimedOut says the run's time limit ended it.
type configuredCommandRun struct {
	Err      error
	TimedOut bool
}

// ConfiguredCommandStarts counts the runs runConfiguredCommand has started, so
// a test can tell that nothing ran.
var ConfiguredCommandStarts atomic.Int64

// KillConfiguredCommand ends a run at its timeout by killing the shell's whole
// process group, whose id is the shell's pid (Setpgid with Pgid 0). A variable
// so a test can have the shell exit 0 while the kill is under way.
var KillConfiguredCommand = func(shellPid int) error {
	return syscall.Kill(-shellPid, syscall.SIGKILL)
}

// runConfiguredCommand runs c once and reports how it ended.
func runConfiguredCommand(c configuredCommand) configuredCommandRun {
	ctx, cancel := context.WithTimeout(c.Caller, c.Timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, OnReapShell, "-c", c.Command)
	cmd.Dir = c.Dir
	cmd.Env = c.Env
	cmd.Stdin = c.Stdin
	cmd.Stdout = c.Stdout
	cmd.Stderr = c.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return KillConfiguredCommand(cmd.Process.Pid) }
	cmd.WaitDelay = onReapWaitDelay

	ConfiguredCommandStarts.Add(1)
	err := cmd.Run()
	return configuredCommandRun{Err: err, TimedOut: err != nil && ctx.Err() != nil}
}

// ConfiguredCommandPATH is the PATH a workspace's [session.on_reap] and
// [session.before_remove] commands run with: niwa's own PATH through the
// removal pass's filter for the same workspace root, so a relative entry, an
// entry that doesn't resolve, or one inside the root (where an agent could
// plant a program) can't supply the program a command names. When nothing
// survives the filter, including when niwa's PATH is unset or empty, it is
// config.DefaultAnswerPath, so the shell never falls back to a search list of
// its own.
//
// Both environment builders add it before any name the workspace lists, so a
// PATH in a command's env can't put the unfiltered value back.
func ConfiguredCommandPATH(root string) string {
	if p := removal.FilteredPATH(os.Getenv("PATH"), root); p != "" {
		return p
	}
	return config.DefaultAnswerPath
}

// exitedZeroHoldingPipe reports whether a run's error only says the shell
// exited 0 while something it started still held a pipe open.
func exitedZeroHoldingPipe(err error) bool {
	return errors.Is(err, exec.ErrWaitDelay)
}
