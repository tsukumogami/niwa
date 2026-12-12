package scheduler

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// Command is one command a driver runs: systemctl, crontab, the cron proof's
// env -i, and later launchctl. Every one goes through a Runner, so a test can
// replace the runner with a fake and no test reaches the real scheduler.
type Command struct {
	Name string
	Args []string
	// Stdin is fed to the command; nil gives it no input.
	Stdin []byte
	// Env, when non-nil, is the command's whole environment. nil inherits
	// niwa's own.
	Env []string
}

// String renders c as a shell would read it, for --dry-run and errors.
func (c Command) String() string {
	parts := make([]string, 0, len(c.Args)+1)
	parts = append(parts, shellWord(c.Name))
	for _, a := range c.Args {
		parts = append(parts, shellWord(a))
	}
	return strings.Join(parts, " ")
}

// shellWord quotes s for display only when it needs it.
func shellWord(s string) string {
	if s != "" && strings.IndexFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_./=:@+,", r))
	}) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// Result is what a command that ran reported.
type Result struct {
	Stdout   []byte
	Stderr   []byte
	ExitCode int
}

// Runner runs scheduler commands.
type Runner interface {
	// Run runs c to completion. The error is non-nil only when c couldn't
	// run or didn't finish in time; a command that ran and exited non-zero
	// reports its ExitCode with a nil error.
	Run(ctx context.Context, c Command) (Result, error)
	// Start starts c in the background and returns without waiting for it.
	// The command outlives the caller: the cron proof's pass keeps running
	// when install stops waiting for it.
	Start(ctx context.Context, c Command) error
}

// ExecRunner runs commands with os/exec.
type ExecRunner struct {
	// Timeout bounds Run; zero is DefaultCommandTimeout.
	Timeout time.Duration
}

// DefaultCommandTimeout bounds one scheduler command. systemctl and crontab
// answer at once; the bound is for a user manager or a keyring that hangs.
const DefaultCommandTimeout = 30 * time.Second

// Run implements Runner.
func (r ExecRunner) Run(ctx context.Context, c Command) (Result, error) {
	timeout := r.Timeout
	if timeout <= 0 {
		timeout = DefaultCommandTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, c.Name, c.Args...)
	cmd.Env = c.Env
	if c.Stdin != nil {
		cmd.Stdin = bytes.NewReader(c.Stdin)
	}
	cmd.WaitDelay = time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	res := Result{Stdout: stdout.Bytes(), Stderr: stderr.Bytes()}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return res, errors.New(c.Name + " didn't answer within " + timeout.String())
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		res.ExitCode = exitErr.ExitCode()
		return res, nil
	}
	if err != nil {
		return res, err
	}
	return res, nil
}

// Start implements Runner. The command gets its own session, so it isn't
// stopped with install's terminal, and no standard streams: the cron proof
// redirects its own output into watch.log.
func (r ExecRunner) Start(_ context.Context, c Command) error {
	cmd := exec.Command(c.Name, c.Args...)
	cmd.Env = c.Env
	if c.Stdin != nil {
		cmd.Stdin = bytes.NewReader(c.Stdin)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
