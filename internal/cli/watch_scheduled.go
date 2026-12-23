package cli

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The scheduled pass, `niwa watch --once --scheduled`, is what an installed
// schedule's unit runs in the workspace root. It differs from a hand-run pass
// only at the entry: it takes the pass lock before it classifies the
// directory, reads the install record, runs a preflight and a Claude Code
// check, and has two exit codes of its own. Past the preflight it runs the
// same pass body a hand-run pass does.
//
// Every exit 75 and 78 happens while holding the pass lock and leaves an
// outcome record (waiting or failed), which is what install's proof and the
// failure notice read. A pass without --scheduled never exits with either.

const (
	// exitScheduledWaiting is a scheduled pass that found Claude Code not
	// running. The systemd unit lists it under SuccessExitStatus.
	exitScheduledWaiting = 75
	// exitScheduledPreflight is a scheduled pass whose install record,
	// captured environment or preflight failed (EX_CONFIG).
	exitScheduledPreflight = 78
)

// watchExitError carries a scheduled pass's exit code to Execute. err is
// printed on stderr; a nil err (the waiting exit, which has already printed
// its line) prints nothing.
type watchExitError struct {
	code int
	err  error
}

func (e *watchExitError) Error() string {
	if e.err == nil {
		return fmt.Sprintf("niwa watch: exit %d", e.code)
	}
	return e.err.Error()
}

func (e *watchExitError) Unwrap() error { return e.err }

// ghAuthTokenTimeout bounds the preflight's `gh auth token`, so a keyring
// prompt nobody can see fails the pass with a named reason instead of hanging
// it. A var so tests can shorten it.
var ghAuthTokenTimeout = 20 * time.Second

// daemonStatusTimeout bounds `claude daemon status`.
var daemonStatusTimeout = 20 * time.Second

// Seams for the preflight's host facts, so tests can stand in for them.
var (
	scheduledGOOS   = runtime.GOOS
	scheduledUID    = os.Getuid
	userRuntimeBase = "/run/user"
	// wellKnownBinDirs are probed only to say where a binary that left PATH
	// went; the pass never runs what the probe finds.
	wellKnownBinDirs = func(home string) []string {
		return []string{
			filepath.Join(home, ".tsuku", "bin"),
			filepath.Join(home, ".local", "bin"),
			filepath.Join(home, "bin"),
			filepath.Join(home, "go", "bin"),
			"/opt/homebrew/bin",
			"/usr/local/bin",
			"/usr/bin",
			"/bin",
		}
	}
)

// scheduledBinaries are the binaries the preflight checks, in order.
var scheduledBinaries = []string{"niwa", "claude", "gh", "git"}

// runScheduledWatchOnce is `niwa watch --once --scheduled`.
//
// The lock is keyed on the working directory, not on the classified root: a
// unit starts the pass in the workspace root, so the key is the one a
// hand-run pass in that root computes after classifying, and the lock path
// needs only HOME, which every scheduler sets. Taking it first means the
// install record is read, and on cron the captured values applied, before
// classification or config loading read anything.
func runScheduledWatchOnce(cmd *cobra.Command) error {
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("niwa watch: getting working directory: %w", err)
	}
	home, err := watchHomeDir()
	if err != nil {
		return err
	}

	start := timeNow()
	release, err := watch.TakePassLock(home, cwd, os.Getpid(), start)
	switch {
	case err == nil:
		defer release()
	case errors.Is(err, filelock.ErrLockHeld):
		printSkipLine(cmd, err, scheduleInterval(home, cwd))
		return nil
	case errors.Is(err, filelock.ErrLockUnsupported):
		// No record: only a lock holder writes one. No scheduler niwa
		// installs runs on such a platform.
		return &watchExitError{code: exitScheduledPreflight,
			err: errors.New("niwa watch: this platform has no file locking, so a scheduled pass can't take the pass lock")}
	default:
		return fmt.Errorf("niwa watch: taking the pass lock: %w", err)
	}

	p := &scheduledPass{cmd: cmd, home: home, cwd: cwd, start: start}
	return p.run()
}

// scheduledPass is one scheduled pass holding the pass lock. Its records are
// keyed on cwd, the root the unit runs in.
type scheduledPass struct {
	cmd   *cobra.Command
	home  string
	cwd   string
	start time.Time
}

func (p *scheduledPass) run() error {
	// Rotate before anything else writes: the pass holds the lock, so no
	// other pass rotates at the same time, and a skipped pass never gets here.
	if _, err := watch.RotateWatchLog(p.home, p.cwd); err != nil {
		fmt.Fprintf(p.cmd.ErrOrStderr(), "niwa watch: warning: %s\n", watch.SanitizeErrorLine(watch.ShowPathIn(err, p.home).Error()))
	}

	rec, err := watch.LoadScheduleRecord(p.home, p.cwd)
	if errors.Is(err, watch.ErrNoScheduleRecord) {
		return p.fail(fmt.Errorf("niwa watch: no schedule is installed for %s; run `niwa watch schedule install` in the workspace root to set one up", watch.ShowPath(p.cwd)))
	}
	if err != nil {
		return p.fail(fmt.Errorf("niwa watch: %v; run `niwa watch schedule install` again to replace it", watch.ShowPathIn(err, p.home)))
	}
	if rec.Driver == watch.DriverCron {
		if err := applyCronEnv(p.cmd, rec, p.cwd); err != nil {
			return p.fail(err)
		}
	}

	class, err := workspace.ClassifyCwd(p.cwd)
	if err != nil {
		return p.fail(fmt.Errorf("niwa watch: classifying working directory: %w", err))
	}
	if class.WorkspaceRoot == "" {
		return p.fail(fmt.Errorf("niwa watch: %s is not inside a niwa workspace; run `niwa watch schedule install` from the workspace root", watch.ShowPath(p.cwd)))
	}
	root := class.WorkspaceRoot
	if hostdir.WorkspaceKey(root) != hostdir.WorkspaceKey(p.cwd) {
		return p.fail(fmt.Errorf("niwa watch: a scheduled pass runs in the workspace root %s, not in %s; run `niwa watch schedule install` from the workspace root", watch.ShowPath(root), watch.ShowPath(p.cwd)))
	}

	token, err := p.preflight(rec)
	if errors.Is(err, errClaudeNotRunning) {
		return p.wait()
	}
	if err != nil {
		return p.fail(err)
	}

	res, passErr := runWatchPass(p.cmd, p.cwd, root, token)
	r := watch.PassResult{
		Start:              p.start,
		End:                timeNow(),
		Outcome:            watch.OutcomeOK,
		Staged:             res.staged,
		Deferred:           res.deferred,
		HeldByLimit:        res.heldByLimit,
		LaunchRefused:      res.launchRefused,
		LaunchRetryWaiting: res.launchRetryWaiting,
		Scheduled:          true,
	}
	if passErr != nil {
		r.Outcome = watch.OutcomeFailed
		r.Err = passErr
	}
	p.record(r)
	return passErr
}

// fail records a failed scheduled pass and returns its exit 78. The message
// goes through the one sanitizer before it reaches stderr or the record,
// since parts of it (a command's error, a recorded path) came from outside.
func (p *scheduledPass) fail(err error) error {
	err = errors.New(watch.SanitizeErrorLine(err.Error()))
	p.record(watch.PassResult{
		Start:     p.start,
		End:       timeNow(),
		Outcome:   watch.OutcomeFailed,
		Err:       err,
		Scheduled: true,
	})
	return &watchExitError{code: exitScheduledPreflight, err: err}
}

// wait records a waiting pass and returns its exit 75. The failure streak is
// left alone, and waiting_since is kept from an earlier waiting record.
func (p *scheduledPass) wait() error {
	fmt.Fprintln(p.cmd.OutOrStdout(), "niwa watch: waiting for Claude Code to be running; no review is staged until it is")
	p.record(watch.PassResult{
		Start:     p.start,
		End:       timeNow(),
		Outcome:   watch.OutcomeWaiting,
		Scheduled: true,
	})
	return &watchExitError{code: exitScheduledWaiting}
}

// record writes the outcome record; a write failure is reported and never
// changes the pass's own result.
func (p *scheduledPass) record(r watch.PassResult) {
	if err := recordPassFunc(p.home, p.cwd, r); err != nil {
		fmt.Fprintf(p.cmd.ErrOrStderr(), "niwa watch: warning: %v\n", err)
	}
}

// applyCronEnv checks the captured values a cron record holds with the checks
// install ran, then sets the ones that passed in the pass's own environment.
// It checks before it sets, so a value that fails is never applied. A PATH
// entry that fails is dropped, as at install; any other failure fails the
// pass.
func applyCronEnv(cmd *cobra.Command, rec *watch.ScheduleRecord, root string) error {
	checked, err := watch.CheckScheduleEnv(rec.EnvValues, root, scheduledUID())
	if err != nil {
		return fmt.Errorf("niwa watch: the schedule's captured environment failed its check (%s); run `niwa watch schedule install` again",
			strings.ReplaceAll(err.Error(), "\n", "; "))
	}
	for _, d := range checked.Dropped {
		fmt.Fprintf(cmd.ErrOrStderr(), "niwa watch: dropped PATH entry %s: %s\n", watch.ShowPath(d.Entry), watch.SanitizeErrorLine(d.Reason))
	}
	for name, value := range checked.Values {
		if err := os.Setenv(name, value); err != nil {
			return fmt.Errorf("niwa watch: applying the captured %s: %w", name, err)
		}
	}
	return nil
}

// errClaudeNotRunning is the preflight's last step finding no Claude daemon.
var errClaudeNotRunning = errors.New("claude code is not running")

// preflight runs the scheduled pass's checks in order and names the first
// thing missing: the binaries resolve to the real paths install recorded and
// pass watch.CheckBinary's owner and mode rule (owned by the caller or root,
// not writable by another user; the recorded UID and Mode are not compared),
// a token is reachable, CLAUDE_CONFIG_DIR matches
// the captured one, the sandbox posture and check, and last whether Claude
// Code is running. The binary checks come before the token because getting
// the token runs gh, and no binary runs before it is checked. It returns the
// GitHub token it resolved, which the pass body then uses.
func (p *scheduledPass) preflight(rec *watch.ScheduleRecord) (string, error) {
	ctx := p.cmd.Context()
	uid := scheduledUID()

	paths := make(map[string]string, len(scheduledBinaries))
	for _, name := range scheduledBinaries {
		path, err := p.resolveBinary(rec, name)
		if err != nil {
			return "", err
		}
		paths[name] = path
	}

	// Every binary the pass runs is checked against its install entry before
	// any of them runs: one with no entry is refused, not run unchecked.
	for _, name := range scheduledBinaries {
		b, ok := recordedBinary(rec, name)
		if !ok {
			return "", fmt.Errorf("niwa watch: the schedule records no %s binary to check; run `niwa watch schedule install` again", name)
		}
		if err := watch.CheckBinary(b, paths[name], uid); err != nil {
			return "", fmt.Errorf("niwa watch: %v; run `niwa watch schedule install` again once it is fixed", err)
		}
	}

	token, err := preflightToken(ctx, paths["gh"])
	if err != nil {
		return "", err
	}

	if got, want := os.Getenv("CLAUDE_CONFIG_DIR"), rec.ClaudeConfigDir; !sameConfigDir(got, want) {
		return "", fmt.Errorf("niwa watch: CLAUDE_CONFIG_DIR is %q, but the schedule was installed with %q; run `niwa watch schedule install` again from a shell with the right one", got, want)
	}

	gc, err := config.LoadGlobalConfig()
	if err != nil {
		return "", fmt.Errorf("niwa watch: error: loading %s: %w", globalConfigPathForError(), err)
	}
	mode, err := resolveSandboxMode(gc)
	if err != nil {
		return "", fmt.Errorf("niwa watch: %w", err)
	}
	if mode == "off" && !rec.AllowUncontained {
		return "", errors.New("niwa watch: watch_sandbox is off, and the schedule was installed without --allow-uncontained; set watch_sandbox back to required or run `niwa watch schedule install --allow-uncontained`")
	}
	if _, err := resolveReviewPlan(ctx, mode); err != nil {
		return "", fmt.Errorf("niwa watch: %w", err)
	}

	running, err := claudeDaemonRunning(ctx, paths["claude"])
	if err != nil {
		return "", err
	}
	if !running {
		return "", errClaudeNotRunning
	}
	return token, nil
}

// recordedBinary is the install record's entry for name.
func recordedBinary(rec *watch.ScheduleRecord, name string) (watch.ScheduleBinary, bool) {
	for _, b := range rec.Binaries {
		if b.Name == name {
			return b, true
		}
	}
	return watch.ScheduleBinary{}, false
}

// resolveBinary finds name as the pass will run it: niwa at the path the unit
// runs, the others on the pass's PATH. A binary that isn't there fails the
// pass; the well-known directories are probed only to say where it went.
func (p *scheduledPass) resolveBinary(rec *watch.ScheduleRecord, name string) (string, error) {
	if name == "niwa" {
		path := rec.NiwaPath
		if path == "" {
			for _, b := range rec.Binaries {
				if b.Name == "niwa" {
					path = b.Path
				}
			}
		}
		if path != "" {
			if info, err := os.Stat(path); err == nil && !info.IsDir() {
				return path, nil
			}
		}
		return "", fmt.Errorf("niwa watch: niwa isn't at %s any more%s; run `niwa watch schedule install` again", watch.ShowPath(path), p.probeHint(name))
	}
	path, err := exec.LookPath(name)
	if err != nil {
		return "", fmt.Errorf("niwa watch: %s isn't on the schedule's PATH any more%s; run `niwa watch schedule install` again", name, p.probeHint(name))
	}
	return path, nil
}

// probeHint names where a missing binary turned up, or says nothing.
func (p *scheduledPass) probeHint(name string) string {
	for _, dir := range wellKnownBinDirs(p.home) {
		path := filepath.Join(dir, name)
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
			return fmt.Sprintf(" (there is one at %s)", watch.ShowPath(path))
		}
	}
	return ""
}

// sameConfigDir compares two CLAUDE_CONFIG_DIR values, where unset and empty
// are the same and paths compare cleaned.
func sameConfigDir(a, b string) bool {
	if a == "" || b == "" {
		return a == b
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

// preflightToken checks a GitHub token is reachable: an exported GITHUB_TOKEN
// or GH_TOKEN, else `gh auth token` within ghAuthTokenTimeout. On failure it
// reports gh's own error. The token resolution a hand-run pass uses is
// unchanged; a scheduled pass hands this token to the pass body instead,
// since the body's own `gh auth token` call wouldn't get the session bus.
func preflightToken(ctx context.Context, gh string) (string, error) {
	if token := os.Getenv("GITHUB_TOKEN"); token != "" {
		return token, nil
	}
	if token := os.Getenv("GH_TOKEN"); token != "" {
		return token, nil
	}
	ctx, cancel := context.WithTimeout(ctx, ghAuthTokenTimeout)
	defer cancel()
	c := exec.CommandContext(ctx, gh, "auth", "token")
	// The session bus reaches this one call, never the pass's own
	// environment, so the review launch doesn't inherit it.
	c.Env = append(os.Environ(), ghBusEnv()...)
	// A child gh left running past the timeout can't hold the pass on its
	// output pipe.
	c.WaitDelay = time.Second
	var stdout, stderr bytes.Buffer
	c.Stdout, c.Stderr = &stdout, &stderr
	err := c.Run()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return "", fmt.Errorf("niwa watch: no GitHub token: `gh auth token` didn't answer within %s (a keyring waiting to be unlocked?); run `gh auth login` or unlock the keyring", ghAuthTokenTimeout)
	}
	if err != nil {
		reason := watch.SanitizeErrorLine(stderr.String())
		if reason == "" {
			reason = err.Error()
		}
		return "", fmt.Errorf("niwa watch: no GitHub token: `gh auth token` failed: %s; run `gh auth login`", reason)
	}
	token := strings.TrimSpace(stdout.String())
	if token == "" {
		return "", errors.New("niwa watch: no GitHub token: `gh auth token` printed none; run `gh auth login`")
	}
	return token, nil
}

// ghBusEnv is the session bus a cron pass's `gh auth token` call gets on
// Linux, so a keyring-backed gh works while the keyring is unlocked: when
// neither XDG_RUNTIME_DIR nor DBUS_SESSION_BUS_ADDRESS is set, the user's
// runtime directory and its bus socket, and only after both are checked to
// belong to the user. It returns nothing when either is set, off Linux, or
// when a check fails.
func ghBusEnv() []string {
	if scheduledGOOS != "linux" {
		return nil
	}
	if os.Getenv("XDG_RUNTIME_DIR") != "" || os.Getenv("DBUS_SESSION_BUS_ADDRESS") != "" {
		return nil
	}
	uid := scheduledUID()
	dir := filepath.Join(userRuntimeBase, strconv.Itoa(uid))
	if !ownedLstat(dir, uid, fs.ModeDir) {
		return nil
	}
	bus := filepath.Join(dir, "bus")
	if !ownedLstat(bus, uid, fs.ModeSocket) {
		return nil
	}
	return []string{"XDG_RUNTIME_DIR=" + dir, "DBUS_SESSION_BUS_ADDRESS=unix:path=" + bus}
}

// ownedLstat reports whether path, not followed, is of type typ and owned by
// uid.
func ownedLstat(path string, uid int, typ fs.FileMode) bool {
	info, err := os.Lstat(path)
	if err != nil || info.Mode().Type() != typ {
		return false
	}
	st, ok := statOwner(info)
	return ok && st == uid
}

// claudeDaemonRunning asks `claude daemon status` whether a Claude daemon is
// running, without starting one. A running daemon answers with exit 0 and a
// `pid:` line; any other answer from a command that ran means none is
// running. A command that can't run or doesn't answer in time is an error,
// since the pass can't tell either way.
func claudeDaemonRunning(ctx context.Context, claude string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, daemonStatusTimeout)
	defer cancel()
	c := exec.CommandContext(ctx, claude, "daemon", "status")
	c.WaitDelay = time.Second
	out, err := c.Output()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return false, fmt.Errorf("niwa watch: `claude daemon status` didn't answer within %s", daemonStatusTimeout)
	}
	var exitErr *exec.ExitError
	if err != nil && !errors.As(err, &exitErr) {
		return false, fmt.Errorf("niwa watch: couldn't ask Claude Code whether it is running: %v", err)
	}
	if err != nil {
		return false, nil
	}
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		if strings.HasPrefix(strings.TrimSpace(sc.Text()), "pid:") {
			return true, nil
		}
	}
	return false, nil
}

// statOwner reads the unix owner of info.
func statOwner(info fs.FileInfo) (int, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return int(st.Uid), true
}
