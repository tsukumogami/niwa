package workspace

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/tsukumogami/niwa/internal/childproc"
	"github.com/tsukumogami/niwa/internal/mirror"
)

// disposableGitKey is the context key WithDisposableGit sets.
type disposableGitKey struct{}

// WithDisposableGit returns ctx marked so that the network git commands this
// package starts under it stop completely when ctx is done, not just git.
//
// Killing git alone is not enough. git runs an https fetch in a remote helper
// (git-remote-https) that it doesn't stop when it is killed, and the helper
// holds git's stderr open, so the Wait on git doesn't return until the helper's
// own connect timeout ends it, minutes later. Under the mark each git command
// leads a session of its own and cancelling ctx kills that whole process group.
//
// It is opt-in because the session takes git off the terminal. A Ctrl-C at the
// terminal no longer reaches git directly, so a caller that marks ctx has to
// cancel it on the signals it wants honoured (niwa dispatch, niwa workspace
// make and niwa workspace retry cancel on SIGINT and SIGTERM). And git can't
// prompt there: with no controlling terminal, a credential or ssh prompt fails
// at once rather than waiting on a keyboard. A process group alone would leave
// git on the terminal's session but off its foreground group, where reading
// /dev/tty stops the process instead.
// GIT_TERMINAL_PROMPT=0 makes git say why the prompt failed.
//
// The mark also reaches the host mirror's git processes, through
// mirror.WithDisposableGit, so a mirror seeded or restored under ctx stops
// the same way.
func WithDisposableGit(ctx context.Context) context.Context {
	return mirror.WithDisposableGit(context.WithValue(ctx, disposableGitKey{}, true))
}

// gitKillDelay is how long a cancelled disposable git command's process group
// has to end on SIGTERM before it is sent SIGKILL.
const gitKillDelay = time.Second

// gitWaitDelay bounds how long a disposable git command's Wait waits for its
// output pipes once it has been cancelled. It is longer than gitKillDelay, so
// Wait doesn't give up on the pipes before the group has been killed.
const gitWaitDelay = 3 * time.Second

// unattendedGitKey is the context key WithUnattendedGit sets.
type unattendedGitKey struct{}

// askpassCandidates are the programs, by absolute path, that an unattended
// run names as its askpass helper: the first that exists. Each exits 1
// without printing, so a request for a password or passphrase fails at once.
// They are never looked up through PATH. The tests replace the list.
var askpassCandidates = []string{"/usr/bin/false", "/bin/false"}

// unattendedSSHCommand is the ssh an unattended run uses when the user named
// none: it never asks for anything and forwards no agent. Host key checking
// is left as the user's ssh configuration sets it.
const unattendedSSHCommand = "ssh -o BatchMode=yes -o ForwardAgent=no"

// unattendedCloneDeadline bounds each clone an unattended run makes, retries
// included. The tests shorten it.
var unattendedCloneDeadline = 10 * time.Minute

// sshConfigProbeTimeout bounds the git config read WithUnattendedGit makes to
// learn whether the user set core.sshCommand.
const sshConfigProbeTimeout = 10 * time.Second

// WithUnattendedGit returns ctx marked so that every git process started
// under it, by this package and by the host mirror, runs as a run nobody
// watches needs: standard input is the null device, GIT_TERMINAL_PROMPT=0,
// SSH_ASKPASS_REQUIRE=never and GCM_INTERACTIVE=never, and GIT_ASKPASS and
// SSH_ASKPASS name a program that always fails (or are removed when no such
// program exists), whatever the caller's environment says. When the user
// set neither GIT_SSH_COMMAND, GIT_SSH nor core.sshCommand, ssh runs in
// batch mode with no agent forwarding; otherwise ssh is left as the user set
// it. Credential helpers still run, and no protocol allowlist is set. Each
// clone a create run makes under the mark also gets
// unattendedCloneDeadline, and its command line ends in -- <url> <dir>.
//
// It is meant for a context WithDisposableGit already marked: the settings
// are read once, here, from the process environment and the user's git
// configuration.
func WithUnattendedGit(ctx context.Context) context.Context {
	u := unattendedSettings(ctx, os.Environ())
	return mirror.WithUnattendedGit(context.WithValue(ctx, unattendedGitKey{}, u), u)
}

// unattendedSettings builds the settings WithUnattendedGit pins, for a
// process environment environ.
func unattendedSettings(ctx context.Context, environ []string) mirror.Unattended {
	u := mirror.Unattended{Set: []string{
		"GIT_TERMINAL_PROMPT=0",
		"SSH_ASKPASS_REQUIRE=never",
		"GCM_INTERACTIVE=never",
	}}
	if p := askpassProgram(); p != "" {
		u.Set = append(u.Set, "GIT_ASKPASS="+p, "SSH_ASKPASS="+p)
	} else {
		u.Unset = append(u.Unset, "GIT_ASKPASS", "SSH_ASKPASS")
	}
	if !userSetSSH(ctx, environ) {
		u.Set = append(u.Set, "GIT_SSH_COMMAND="+unattendedSSHCommand)
	}
	return u
}

// askpassProgram returns the first of askpassCandidates that exists as a
// regular file, or "" when none does.
func askpassProgram() string {
	for _, p := range askpassCandidates {
		if !filepath.IsAbs(p) {
			continue
		}
		if info, err := os.Stat(p); err == nil && info.Mode().IsRegular() {
			return p
		}
	}
	return ""
}

// userSetSSH reports whether the user chose how git runs ssh: GIT_SSH_COMMAND
// or GIT_SSH in environ, or core.sshCommand in their git configuration as
// git config reads it with environ, from the root directory so no
// repository's own configuration counts. A read that fails counts as unset.
func userSetSSH(ctx context.Context, environ []string) bool {
	for _, kv := range environ {
		name, _, _ := strings.Cut(kv, "=")
		if name == "GIT_SSH_COMMAND" || name == "GIT_SSH" {
			return true
		}
	}
	ctx, cancel := context.WithTimeout(ctx, sshConfigProbeTimeout)
	defer cancel()
	cmd := childproc.Command(ctx, "git", "config", "--get", "core.sshCommand")
	cmd.Dir = string(filepath.Separator)
	cmd.Env = append(slices.Clone(environ), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.Output()
	return err == nil && strings.TrimSpace(string(out)) != ""
}

// unattendedGit returns the settings WithUnattendedGit put on ctx, and
// whether it put any.
func unattendedGit(ctx context.Context) (mirror.Unattended, bool) {
	u, ok := ctx.Value(unattendedGitKey{}).(mirror.Unattended)
	return u, ok
}

// UnattendedEnv returns environ with the settings WithUnattendedGit put on
// ctx applied, and true; or environ unchanged and false when ctx carries no
// such mark. A caller that starts a child of its own on an unattended run,
// such as the plugin prewarm, gives it this environment and leaves its
// standard input the null device.
func UnattendedEnv(ctx context.Context, environ []string) ([]string, bool) {
	u, ok := unattendedGit(ctx)
	if !ok {
		return environ, false
	}
	return u.Apply(environ), true
}

// unattendedCloneContext returns ctx bounded by unattendedCloneDeadline when
// it carries WithUnattendedGit's mark, and ctx itself otherwise.
func unattendedCloneContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if _, ok := unattendedGit(ctx); !ok {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, unattendedCloneDeadline)
}

// gitCommand returns exec.CommandContext(ctx, "git", args...), set up as
// WithDisposableGit describes when ctx carries its mark, with
// WithUnattendedGit's settings applied over its environment when ctx carries
// that mark too. Without either mark the command is exactly what
// exec.CommandContext returns. Standard input is never set here, so exec
// opens the null device.
func gitCommand(ctx context.Context, args ...string) *exec.Cmd {
	cmd := childproc.Command(ctx, "git", args...)
	if u, ok := unattendedGit(ctx); ok {
		cmd.Env = u.Apply(os.Environ())
	}
	if disposable, _ := ctx.Value(disposableGitKey{}).(bool); !disposable {
		return cmd
	}
	if cmd.Env == nil {
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error {
		// Setsid makes git's pid its process group id. TERM first: git removes
		// its lock files on TERM, and not every repository it works on is
		// thrown away afterwards (the managed marketplace copies outlive the
		// instance). KILL follows for anything in the group that ignored it;
		// by then the group is normally gone, and the KILL finds no one. It
		// needs niwa to be still running: a helper that ignores TERM outlives a
		// niwa that ends before gitKillDelay is over.
		pgid := cmd.Process.Pid
		err := syscall.Kill(-pgid, syscall.SIGTERM)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		time.AfterFunc(gitKillDelay, func() { _ = syscall.Kill(-pgid, syscall.SIGKILL) })
		return err
	}
	cmd.WaitDelay = gitWaitDelay
	return cmd
}
