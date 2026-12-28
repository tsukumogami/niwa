package mirror

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// disposableGitKey is the context key WithDisposableGit sets.
type disposableGitKey struct{}

// WithDisposableGit returns ctx marked so that every git process a mirror
// call starts under it stops completely when ctx is done, its remote helper
// included: under the mark each git process leads a session of its own, and
// cancelling ctx sends SIGTERM to that whole process group, then SIGKILL a
// second later to what is left of it, and the call returns once the group is
// gone (see StopProcessGroup). Without it, cancelling kills git alone, and an https
// fetch's git-remote-https outlives it until its own connect timeout. It's the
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

// How long stopping a process group can take. groupKillDelay is how long the
// group has to end on SIGTERM before it is sent SIGKILL, and groupKilledWait how
// long after that it is waited for. For git, gitWaitDelay then bounds the wait
// for the output pipes, which only a process that left the group can still
// hold. Together they have to fit in the grace period of a signalled niwa
// (dispatchInterruptGrace in internal/cli).
const (
	groupKillDelay  = time.Second
	groupKilledWait = time.Second
	gitWaitDelay    = 3 * time.Second
)

// groupPoll is how often StopProcessGroup looks whether the group is gone.
const groupPoll = 5 * time.Millisecond

// kill is syscall.Kill. The tests replace it to see the signals a stopped
// group is sent, and to stand in for a group that behaves as none they can
// start would.
var kill = syscall.Kill

// StopProcessGroup stops the process group that the command with process id
// pgid leads, and returns once no process of it is running: SIGTERM first, so
// that git, for one, removes its lock files, then SIGKILL, groupKillDelay later,
// for anything that ignored it. It waits at most groupKilledWait more, whatever
// the group does. An error is the SIGTERM's; os.ErrProcessDone means there was
// no group left.
//
// It is meant for the Cancel of an exec.Cmd that leads a session of its own.
// Wait on such a command doesn't return before Cancel has, so whoever ran the
// command, and with it niwa, doesn't go on while a helper of the command's still
// runs. Only niwa's own end cuts it short: a second Ctrl-C ends niwa at once,
// and a helper that ignores SIGTERM can outlive that. And Cancel runs only until
// Wait has seen the command end: a helper left by a command that ended before
// the cancel isn't signalled, since the group's id is no longer known to be the
// command's.
//
// On Linux a process that has ended counts as part of the group until its
// parent has waited for it, and no signal tells it from a running one. For a
// helper that the command left behind that parent is normally the system's first
// process, so in a container whose first process waits for no one even a normal
// stop takes the whole two seconds.
//
// The group's id can't pass to another process while the command hasn't been
// waited for or a process of the group is left. Once both are over it can, so
// nothing is sent after a look that found the group gone, or found a process
// under the command's own id again after the command had been waited for. Only
// an id given away and taken again between two looks, groupPoll apart, goes
// unnoticed.
func StopProcessGroup(pgid int) error {
	if err := kill(-pgid, syscall.SIGTERM); err != nil {
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	reaped := false
	if groupEnds(pgid, groupKillDelay, &reaped) {
		return nil
	}
	_ = kill(-pgid, syscall.SIGKILL)
	groupEnds(pgid, groupKilledWait, &reaped)
	return nil
}

// groupEnds reports whether the process group a command led under pgid is gone
// within limit. reaped is set once the command has been waited for, and is
// carried from one call to the next.
//
// A group counts as there only while signal 0 reaches it. ESRCH says it has no
// process. EPERM says it has none niwa may signal, so neither the SIGKILL nor
// more waiting would do anything: on macOS that is a group whose processes
// have all ended and not all been waited for, where Linux reports success
// until they are.
func groupEnds(pgid int, limit time.Duration, reaped *bool) bool {
	for deadline := time.Now().Add(limit); ; time.Sleep(groupPoll) {
		if kill(-pgid, 0) != nil {
			return true
		}
		if errors.Is(kill(pgid, 0), syscall.ESRCH) {
			*reaped = true
		} else if *reaped {
			// A new process has the command's id, so the group is another one.
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
	}
}

// makeDisposable sets cmd up as WithDisposableGit describes when ctx carries
// the mark, and leaves it as exec.CommandContext made it otherwise.
func makeDisposable(ctx context.Context, cmd *exec.Cmd) {
	if !disposableGit(ctx) {
		return
	}
	// Setsid makes git's pid its process group id.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error { return StopProcessGroup(cmd.Process.Pid) }
	cmd.WaitDelay = gitWaitDelay
}
