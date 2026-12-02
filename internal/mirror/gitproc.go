package mirror

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
)

// disposableGitKey is the context key WithDisposableGit sets.
type disposableGitKey struct{}

// WithDisposableGit returns ctx marked so that every git process a mirror
// call starts under it stops completely when ctx is done, its remote helper
// included: under the mark each git process leads a session of its own, and
// cancelling ctx sends SIGTERM to that whole process group, then SIGKILL a
// second later. Without it, cancelling kills git alone, and an https fetch's
// git-remote-https outlives it until its own connect timeout. It's the
// mirror's side of workspace.WithDisposableGit, which sets both marks, so a
// caller that cancels its context on SIGTERM, such as niwa dispatch, leaves
// no mirror git process behind either. Every mirror call already runs with
// GIT_TERMINAL_PROMPT=0, so losing the terminal changes no prompt.
func WithDisposableGit(ctx context.Context) context.Context {
	return context.WithValue(ctx, disposableGitKey{}, true)
}

// disposableGit reports whether ctx carries WithDisposableGit's mark.
func disposableGit(ctx context.Context) bool {
	marked, _ := ctx.Value(disposableGitKey{}).(bool)
	return marked
}

// unattendedGitKey is the context key WithUnattendedGit sets.
type unattendedGitKey struct{}

// Unattended is the environment a run nobody watches pins on every git
// process it starts. Set holds NAME=value entries that replace whatever the
// process would otherwise get under those names; Unset holds names removed
// from it. workspace.WithUnattendedGit builds it once per run and sets it
// here as well as in its own package.
type Unattended struct {
	Set   []string
	Unset []string
}

// Apply returns environ with every name in u.Set and u.Unset removed and
// u.Set appended, so u's values win whatever environ held.
func (u Unattended) Apply(environ []string) []string {
	drop := map[string]bool{}
	for _, kv := range u.Set {
		name, _, _ := strings.Cut(kv, "=")
		drop[name] = true
	}
	for _, name := range u.Unset {
		drop[name] = true
	}
	out := make([]string, 0, len(environ)+len(u.Set))
	for _, kv := range environ {
		name, _, _ := strings.Cut(kv, "=")
		if drop[name] {
			continue
		}
		out = append(out, kv)
	}
	return append(out, u.Set...)
}

// WithUnattendedGit returns ctx marked so that every git process a mirror
// call starts under it gets u applied to its environment and the null
// device as standard input when the call sends it nothing.
func WithUnattendedGit(ctx context.Context, u Unattended) context.Context {
	return context.WithValue(ctx, unattendedGitKey{}, u)
}

// unattendedGit returns the settings WithUnattendedGit put on ctx, and
// whether it put any.
func unattendedGit(ctx context.Context) (Unattended, bool) {
	u, ok := ctx.Value(unattendedGitKey{}).(Unattended)
	return u, ok
}

// gitKillDelay is how long a cancelled git process group has to end on
// SIGTERM before it is sent SIGKILL; gitWaitDelay bounds the wait for its
// output pipes after that, and is longer, so the group is killed first.
const (
	gitKillDelay = time.Second
	gitWaitDelay = 3 * time.Second
)

// killGroup sends sig to the process group pgid leads. The tests replace it
// to count the signals a cancelled command's group is sent.
var killGroup = func(pgid int, sig syscall.Signal) error {
	return syscall.Kill(-pgid, sig)
}

// makeDisposable sets cmd up as WithDisposableGit describes when ctx carries
// the mark, and leaves it as exec.CommandContext made it otherwise. It
// returns the function the caller runs once cmd's Wait has returned, however
// it returned: it stops the delayed SIGKILL a cancel started, so a timer
// left over from a git that already exited can never signal a process group
// whose id the system has since given to another process. git's remote
// helper holds its stderr open, and Wait waits up to gitWaitDelay for that
// pipe, longer than gitKillDelay, so the SIGKILL still reaches a helper that
// ignored the SIGTERM before Wait returns.
func makeDisposable(ctx context.Context, cmd *exec.Cmd) (exited func()) {
	if !disposableGit(ctx) {
		return func() {}
	}
	var (
		mu    sync.Mutex
		timer *time.Timer
		done  bool
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error {
		// Setsid makes git's pid its process group id. TERM first, so git
		// removes its lock files; KILL follows for anything that ignored it.
		pgid := cmd.Process.Pid
		err := killGroup(pgid, syscall.SIGTERM)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		mu.Lock()
		if !done {
			timer = time.AfterFunc(gitKillDelay, func() { _ = killGroup(pgid, syscall.SIGKILL) })
		}
		mu.Unlock()
		return err
	}
	cmd.WaitDelay = gitWaitDelay
	return func() {
		mu.Lock()
		done = true
		if timer != nil {
			timer.Stop()
		}
		mu.Unlock()
	}
}
