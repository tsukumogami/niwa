package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/buildinfo"
	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/watch/scheduler"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// `niwa watch schedule` installs, shows and removes the OS unit that runs
// `niwa watch --once --scheduled` for a workspace. The drivers, the install
// and remove sequences and every path they touch live in
// internal/watch/scheduler; this file resolves the workspace, captures and
// checks the environment, refuses what install must not accept, and prints.

var (
	scheduleEvery            time.Duration
	scheduleDryRun           bool
	scheduleAllowUncontained bool
	scheduleAllowEndpoints   bool
	scheduleStatusJSON       bool
)

// Seams so tests drive install, status and remove with a fake scheduler, a
// fake clock and a chosen host. No test reaches the real systemctl or
// crontab through them.
var (
	scheduleRunner  scheduler.Runner = scheduler.ExecRunner{}
	scheduleClock   scheduler.Clock  = scheduler.RealClock{}
	scheduleGOOS                     = runtime.GOOS
	scheduleUID                      = os.Getuid
	scheduleEnviron                  = os.Environ
	scheduleUser                     = currentUserName
	// scheduleProofWait and scheduleLockWait override the sequences' own
	// waits when positive.
	scheduleProofWait time.Duration
	scheduleLockWait  time.Duration
)

// scheduleTokenTimeout bounds install's `gh auth token`.
var scheduleTokenTimeout = 20 * time.Second

func init() {
	watchScheduleInstallCmd.Flags().DurationVar(&scheduleEvery, "every", scheduler.DefaultInterval, "time between passes, from 2m to 24h; on cron whole minutes dividing 60 or whole hours dividing 24")
	watchScheduleInstallCmd.Flags().BoolVar(&scheduleDryRun, "dry-run", false, "print every file and command install would write and run, and change nothing")
	watchScheduleInstallCmd.Flags().BoolVar(&scheduleAllowUncontained, "allow-uncontained", false, "has no effect for now: with watch_sandbox = \"off\" no pass stages anything, so install refuses with or without it")
	watchScheduleInstallCmd.Flags().BoolVar(&scheduleAllowEndpoints, "allow-endpoints", false, "accept a captured non-default GitHub host or proxy, which every scheduled pass then sends its token or traffic to")
	watchScheduleStatusCmd.Flags().BoolVar(&scheduleStatusJSON, "json", false, "print one niwa.watch.schedule.status/v1 JSON object")
	watchScheduleCmd.AddCommand(watchScheduleInstallCmd, watchScheduleStatusCmd, watchScheduleRemoveCmd)
	watchCmd.AddCommand(watchScheduleCmd)
}

var watchScheduleCmd = &cobra.Command{
	Use:   "schedule",
	Short: "Run niwa watch --once on an OS timer for this workspace",
	Long: `Install, inspect and remove an OS timer that runs niwa watch --once
--scheduled in the workspace root on an interval, so review requests are
staged with nobody running anything. Between passes no niwa process runs.

On macOS the timer is a launchd agent. On Linux it is a systemd user timer
when systemctl --user answers, and a marked block in your crontab otherwise.`,
}

var watchScheduleInstallCmd = &cobra.Command{
	Use: "install",
	// Its dry run returns before anything is written or installed, and
	// skips the gh token check. It still runs the scheduler probe (on
	// Linux, systemctl --user show-environment), reads the global config,
	// the workspace and the environment it would capture, and looks niwa
	// and gh up on PATH. The root pre-run may start the session watcher.
	Annotations: map[string]string{dryRunSafeAnnotation: "true"},
	Short:       "Install (or replace) this workspace's schedule and run its first pass",
	Long: `Install the schedule for the workspace you are in, or replace the one
already installed.

Install resolves niwa, claude, gh and git on your PATH and records each
one's real path. Every scheduled pass checks again that each binary still has
that real path, and that it and its directory are owned by you or root and
not writable by another user: not world-writable, and not group-writable
unless you own it and its group is your own private group (in /etc/group
with no other member, and no other account's primary group). It
captures a fixed set of non-secret variables (PATH, CLAUDE_CONFIG_DIR,
CLAUDE_CODE_TMPDIR, XDG_CONFIG_HOME, XDG_STATE_HOME, NIWA_GITHUB_API_URL,
GH_HOST, GH_CONFIG_DIR, SSL_CERT_FILE, SSL_CERT_DIR, HTTPS_PROXY, HTTP_PROXY,
NO_PROXY, LANG), drops PATH entries others can write, and never captures a
name containing TOKEN, KEY, SECRET, PASSWORD or CREDENTIAL. It prints what it
captured.

It refuses, and writes nothing, when gh can't give a token without an
exported GITHUB_TOKEN or GH_TOKEN (run gh auth login), when watch_sandbox is
off, since no pass would stage anything, and when a non-default GitHub host
or a proxy was captured and --allow-endpoints wasn't given. The record keeps
whether each flag was given; pass them again on every install.

Then it writes the install record (~/.niwa/w-<key>/watch-schedule.json, 0600)
and runs the first pass:

  launchd  ~/Library/LaunchAgents/dev.niwa.watch.<id>.plist (0644), then
           launchctl bootstrap gui/<uid>, which runs the first pass at
           load. Output is appended to ~/.niwa/w-<key>/watch.log (0600).
  systemd  ~/.config/systemd/user/niwa-watch-<id>.service and .timer (0644),
           daemon-reload, start the service once, then enable --now the
           timer. Output goes to the journal:
           journalctl --user -u niwa-watch-<id>.service
  cron     runs the crontab line's own command under env -i, then writes
           the block between "# niwa watch schedule <id> begin" and "end"
           into your crontab, saving the crontab it read to
           ~/.niwa/w-<key>/crontab.bak first. Output is appended to
           ~/.niwa/w-<key>/watch.log (0600).

It waits up to 90 seconds for the first pass. A pass that completes, or that
finds Claude Code not running, arms the timer; one that fails removes
everything install wrote, prints the error and exits 1. No verdict within
90 seconds arms the timer, and the first verdict shows in status. On
launchd the agent is armed from the bootstrap on, and a failed first pass
boots it out.

On cron, an install run by an agent session says that it runs no first pass
and arms the timer without one. Run install from a plain terminal.

With --dry-run, install itself changes nothing: it prints every file and
command it would write and run.
` + watcherCheckHelp + `

The schedule id is the registry name (the root's base name when the
workspace isn't registered) lowercased, with characters outside a-z, 0-9 and
- replaced by -, cut to 40 characters, then - and the first 8 hex digits of
the workspace key.`,
	Args: cobra.NoArgs,
	RunE: runScheduleInstall,
}

var watchScheduleStatusCmd = &cobra.Command{
	Use:   "status [<id>]",
	Short: "Show installed schedules and their last pass",
	Long: `Show the schedule of the workspace you are in, the one named by id, or,
outside any workspace, every schedule on this host. A niwa-named unit with no
install record is listed as an orphan.

Each schedule shows its install record (driver, interval, niwa path, the
captured variable names and both acknowledgement flags), whether the
scheduler has it installed and armed, where its output goes, the last pass's
outcome record and the pass running now, if any.

--json prints one niwa.watch.schedule.status/v1 object; see
docs/guides/program-results.md.`,
	Args: cobra.MaximumNArgs(1),
	RunE: runScheduleStatus,
}

var watchScheduleRemoveCmd = &cobra.Command{
	Use:   "remove [<id> | <root>]",
	Short: "Remove a schedule without stopping a running pass",
	Long: `Remove the schedule of the workspace you are in, or the one named by its
id or its recorded workspace root, which works after the workspace is gone.

Remove disarms the schedule first (systemd: disable --now on the timer only;
cron: delete the block), so no new pass starts and a running one is left
alone. Then it takes the workspace's pass lock, waiting up to 60 seconds for
a running pass. With the lock held it deletes the unit files (daemon-reload
on systemd; on launchd it boots the agent out first, which it does only with
the lock held, since bootout would stop a running pass), watch-schedule.json,
watch.log, watch.log.1 and watch-status.json, each only when it is a regular
file at the path computed from the id and key. crontab.bak is kept. Staged
reviews and their instances are never touched.

If a pass still holds the lock after 60 seconds, remove names it and exits 1,
leaving the schedule disarmed (systemd, cron) or still loaded (launchd); run
it again once the pass ends. With no install record left it removes the
niwa-named units for the id.`,
	Args: cobra.MaximumNArgs(1),
	RunE: runScheduleRemove,
}

func currentUserName() string {
	if u := os.Getenv("USER"); u != "" {
		return u
	}
	if u, err := user.Current(); err == nil {
		return u.Username
	}
	return ""
}

// scheduleWorkspace is the workspace install, status and remove act on.
type scheduleWorkspace struct {
	home, root, key, id, registryName string
}

// resolveScheduleWorkspace finds the workspace the working directory is in;
// root is "" outside one.
func resolveScheduleWorkspace(gc *config.GlobalConfig) (scheduleWorkspace, error) {
	home, err := watchHomeDir()
	if err != nil {
		return scheduleWorkspace{}, err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return scheduleWorkspace{}, fmt.Errorf("getting working directory: %w", err)
	}
	class, err := workspace.ClassifyCwd(cwd)
	if err != nil {
		return scheduleWorkspace{}, fmt.Errorf("classifying working directory: %w", err)
	}
	ws := scheduleWorkspace{home: home}
	if class.WorkspaceRoot == "" {
		return ws, nil
	}
	ws.root = filelock.CanonicalPath(class.WorkspaceRoot)
	ws.key = scheduler.KeyFor(ws.root)
	ws.registryName = registryNameForRoot(gc, ws.root)
	ws.id = scheduler.ID(scheduler.IDName(ws.registryName, ws.root), ws.key)
	return ws, nil
}

// registryNameForRoot is the registry name whose root is root, the first in
// name order when several are; "" when none is.
func registryNameForRoot(gc *config.GlobalConfig, root string) string {
	if gc == nil {
		return ""
	}
	names := make([]string, 0, len(gc.Registry))
	for name := range gc.Registry {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if e := gc.Registry[name]; e.Root != "" && filelock.CanonicalPath(e.Root) == root {
			return name
		}
	}
	return ""
}

// installRefusal is a refusal install makes before it writes anything.
func installRefusal(format string, a ...any) error {
	return fmt.Errorf("niwa watch schedule install: "+format+"; nothing was installed", a...)
}

func runScheduleInstall(cmd *cobra.Command, _ []string) error {
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	out := cmd.OutOrStdout()

	// The probe comes first, so a host niwa can't schedule on is refused
	// before anything is read or written.
	driver, err := scheduler.Probe(ctx, scheduleGOOS, scheduleRunner)
	if err != nil {
		return fmt.Errorf("niwa watch schedule install: %w", err)
	}
	gc, err := config.LoadGlobalConfig()
	if err != nil {
		return installRefusal("loading %s: %v", globalConfigPathForError(), err)
	}
	ws, err := resolveScheduleWorkspace(gc)
	if err != nil {
		return installRefusal("%v", err)
	}
	if ws.root == "" {
		return installRefusal("not inside a niwa workspace; run it from the workspace you want passes for")
	}
	if err := scheduler.CheckInterval(scheduleEvery, driver.Name()); err != nil {
		return installRefusal("%v", err)
	}

	captured, dropped, err := captureScheduleEnv(cmd, ws.root)
	if err != nil {
		return installRefusal("%v", err)
	}
	binaries, err := resolveScheduleBinaries(captured["PATH"], dropped)
	if err != nil {
		return installRefusal("%v", err)
	}
	if endpoints := capturedEndpoints(captured); len(endpoints) > 0 && !scheduleAllowEndpoints {
		return installRefusal("captured %s, which every scheduled pass would send its token or traffic to; pass --allow-endpoints to accept that, or unset them",
			strings.Join(endpoints, " and "))
	}
	mode, err := resolveSandboxMode(gc)
	if err != nil {
		return installRefusal("%v", err)
	}
	if mode == "off" {
		return installRefusal("%v", errSandboxOff)
	}
	// The token check runs gh, which reads a credential and may reach
	// GitHub, so a dry run (marked as writing nothing and running unasked)
	// skips it; the installed schedule still needs the token.
	if !scheduleDryRun {
		if err := checkScheduleToken(ctx, binaryPath(binaries, "gh")); err != nil {
			return installRefusal("%v", err)
		}
	}

	spec := scheduler.Spec{
		ID:       ws.id,
		Key:      ws.key,
		Home:     ws.home,
		Root:     ws.root,
		NiwaPath: binaryPath(binaries, "niwa"),
		Interval: scheduleEvery,
		Env:      orderedEnv(captured),
		User:     scheduleUser(),
	}
	rendered, err := driver.Render(spec)
	if err != nil {
		return installRefusal("%v", err)
	}

	printCaptured(out, ws, driver, captured, binaries)
	if scheduleDryRun {
		printDryRun(out, ws, rendered)
		return nil
	}

	if err := replaceOldSchedule(ctx, cmd, ws); err != nil {
		return fmt.Errorf("niwa watch schedule install: replacing the installed schedule: %w", err)
	}

	rec := watch.ScheduleRecord{
		Schema:           watch.ScheduleSchemaVersion,
		ID:               ws.id,
		Root:             ws.root,
		RegistryName:     ws.registryName,
		Driver:           driver.Name(),
		IntervalSeconds:  int64(scheduleEvery / time.Second),
		NiwaPath:         spec.NiwaPath,
		EnvNames:         envNames(spec.Env),
		ClaudeConfigDir:  captured["CLAUDE_CONFIG_DIR"],
		Binaries:         binaries,
		AllowUncontained: scheduleAllowUncontained,
		AllowEndpoints:   scheduleAllowEndpoints,
		NiwaVersion:      buildinfo.Version(),
		InstalledAt:      scheduleClock.Now().UTC(),
	}
	for _, f := range rendered.Files {
		rec.WrotePaths = append(rec.WrotePaths, f.Path)
	}
	if rendered.LogPath != "" {
		rec.WrotePaths = append(rec.WrotePaths, rendered.LogPath)
	}
	if driver.Name() == watch.DriverCron {
		// Cron has no unit to carry the environment; the pass applies these
		// itself, after checking them again.
		rec.EnvValues = captured
	}
	if err := watch.SaveScheduleRecord(ws.home, ws.root, rec); err != nil {
		return fmt.Errorf("niwa watch schedule install: %w; nothing was installed", watch.ShowPathIn(err, ws.home))
	}
	if rendered.LogPath != "" {
		if err := scheduler.EnsureLog(ws.home, ws.key); err != nil {
			_ = scheduler.RemoveRecordFiles(ws.home, ws.key)
			return fmt.Errorf("niwa watch schedule install: %w; nothing was installed", err)
		}
	}

	// On cron the first pass is install's own child process, so an agent
	// session behind install is behind that pass too, and it would be refused.
	// The other drivers start it themselves.
	var evidence string
	var skipProof bool
	if driver.Name() == watch.DriverCron {
		evidence, skipProof = watchAgent()
	}
	if skipProof {
		fmt.Fprintf(out, "Not running the first pass: this runs in an agent session (%s), and a pass is run from a plain terminal or by a schedule. To see a first pass run, run install again from a plain terminal.\n", evidence)
	} else {
		fmt.Fprintf(out, "Running the first pass (waiting up to %s for its verdict)...\n", scheduler.FormatInterval(scheduler.ProofWait))
	}
	in := scheduler.Installer{
		Driver: driver,
		Clock:  scheduleClock,
		ReadStatus: func() (*watch.PassStatus, error) {
			return watch.LoadPassStatusForKey(ws.home, ws.key)
		},
		Wait:      scheduleProofWait,
		SkipProof: skipProof,
	}
	res, err := in.Install(ctx, spec)
	if err != nil {
		var pf *scheduler.ProofFailedError
		if errors.As(err, &pf) {
			return fmt.Errorf("niwa watch schedule install: %v; everything install wrote was removed. Fix it and run install again", err)
		}
		return fmt.Errorf("niwa watch schedule install: %v; everything install wrote was removed", err)
	}
	switch res.Verdict {
	case scheduler.VerdictOK:
		fmt.Fprintf(out, "The first pass completed: staged %d review(s), deferred %d.\n", res.Status.Staged, res.Status.Deferred)
	case scheduler.VerdictWaiting:
		fmt.Fprintln(out, "The first pass found Claude Code not running; reviews start once Claude Code is open.")
	case scheduler.VerdictSkipped:
		fmt.Fprintln(out, "The schedule is set up without a first pass; the first verdict will show in `niwa watch schedule status`.")
	case scheduler.VerdictNone:
		fmt.Fprintf(out, "The first pass gave no verdict within %s; the first verdict will show in `niwa watch schedule status`.\n", scheduler.FormatInterval(scheduler.ProofWait))
	}
	// The hint is the log's path or, on systemd, a journalctl command that
	// holds only the checked id, so ShowPath never changes a command.
	fmt.Fprintf(out, "Installed schedule %s (%s, every %s). Output: %s\n", ws.id, driver.Name(), scheduler.FormatInterval(scheduleEvery), watch.ShowPath(rendered.LogHint))
	return nil
}

// replaceOldSchedule takes out the schedule an earlier install left for this
// workspace: disarm it without stopping a running pass, take the pass lock
// (waiting for a running pass), unload it, and release the lock before the
// new proof starts, so the proof pass never skips on install's own lock.
func replaceOldSchedule(ctx context.Context, cmd *cobra.Command, ws scheduleWorkspace) error {
	old, err := watch.LoadScheduleRecord(ws.home, ws.root)
	if errors.Is(err, watch.ErrNoScheduleRecord) {
		return nil
	}
	if err != nil {
		// A record install can't read is replaced; its units, if any, are
		// the ones this install's id names, which load overwrites.
		fmt.Fprintf(cmd.ErrOrStderr(), "niwa watch schedule install: replacing an unreadable install record: %s\n", watch.SanitizeErrorLine(err.Error()))
		return nil
	}
	if !scheduler.ValidID(old.ID) {
		return nil
	}
	driver, err := scheduler.ForRecord(old.Driver, scheduleRunner)
	if err != nil {
		return err
	}
	spec := scheduler.Spec{ID: old.ID, Key: ws.key, Home: ws.home}
	if err := driver.Disarm(ctx, spec); err != nil {
		return err
	}
	release, err := scheduler.WaitForLock(scheduler.KeyLocker(ws.home, ws.key, scheduleClock.Now), scheduleClock, lockWait())
	if err != nil {
		var lt *scheduler.LockTimeoutError
		if errors.As(err, &lt) {
			return fmt.Errorf("%v; the old schedule is %s. Run install again once the pass ends", err, stillArmed(ctx, driver, spec))
		}
		return err
	}
	defer release()
	return driver.Unload(ctx, spec)
}

func lockWait() time.Duration {
	if scheduleLockWait > 0 {
		return scheduleLockWait
	}
	return scheduler.LockWait
}

// captureScheduleEnv reads the allowlisted variables that are set and
// non-empty, and checks them with the checks a scheduled pass runs again:
// PATH entries that fail are dropped (and printed), any other failure
// refuses. A secret-named variable is never read: the allowlist holds none.
func captureScheduleEnv(cmd *cobra.Command, root string) (map[string]string, []watch.DroppedEntry, error) {
	env := map[string]string{}
	for _, kv := range scheduleEnviron() {
		name, value, ok := strings.Cut(kv, "=")
		if !ok || value == "" || watch.SecretEnvName(name) || !slices.Contains(watch.CapturedEnvNames, name) {
			continue
		}
		env[name] = value
	}
	if env["PATH"] == "" {
		return nil, nil, errors.New("PATH is empty, so there is nothing to find niwa, claude, gh and git on")
	}
	checked, err := watch.CheckScheduleEnv(env, root, scheduleUID())
	if err != nil {
		return nil, nil, fmt.Errorf("the environment failed its check: %s", strings.ReplaceAll(err.Error(), "\n", "; "))
	}
	for _, d := range checked.Dropped {
		fmt.Fprintf(cmd.ErrOrStderr(), "niwa watch schedule install: dropped PATH entry %s: %s\n", watch.ShowPath(d.Entry), watch.SanitizeErrorLine(d.Reason))
	}
	return checked.Values, checked.Dropped, nil
}

// resolveScheduleBinaries finds niwa, claude, gh and git on the captured
// PATH, records each one's real path (and its owner and mode for display),
// and checks each the way a scheduled pass will, so install refuses what every pass would.
// dropped is the PATH entries capture dropped: a binary found only in one of
// them is refused with that entry and the reason it was dropped.
func resolveScheduleBinaries(pathValue string, dropped []watch.DroppedEntry) ([]watch.ScheduleBinary, error) {
	var out []watch.ScheduleBinary
	for _, name := range scheduledBinaries {
		b, err := resolveBinary(name, pathValue, dropped)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, nil
}

// resolveBinary is resolveScheduleBinaries for one name.
func resolveBinary(name, pathValue string, dropped []watch.DroppedEntry) (watch.ScheduleBinary, error) {
	path := lookPathIn(name, pathValue)
	if path == "" {
		for _, d := range dropped {
			if lookPathIn(name, d.Entry) != "" {
				return watch.ScheduleBinary{}, fmt.Errorf("%s isn't on PATH after dropping %s, which held it: that entry %s",
					name, watch.ShowPath(d.Entry), watch.SanitizeErrorLine(d.Reason))
			}
		}
		return watch.ScheduleBinary{}, fmt.Errorf("%s isn't on PATH (after dropping the entries that failed their check)", name)
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return watch.ScheduleBinary{}, fmt.Errorf("%s at %s can't be resolved: %v", name, watch.ShowPath(path), withoutPath(err))
	}
	info, err := os.Stat(real)
	if err != nil {
		return watch.ScheduleBinary{}, fmt.Errorf("%s at %s can't be inspected: %v", name, watch.ShowPath(real), withoutPath(err))
	}
	owner, _ := statOwner(info)
	b := watch.ScheduleBinary{Name: name, Path: path, RealPath: real, UID: owner, Mode: info.Mode().Perm()}
	if err := watch.CheckBinary(b, path, scheduleUID()); err != nil {
		return watch.ScheduleBinary{}, err
	}
	return b, nil
}

// withoutPath is a file error without the path it repeats raw, for a message
// that already shows the path by watch.ShowPath.
func withoutPath(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}

// lookPathIn finds an executable regular file named name in the
// colon-separated dirs, first match wins, as exec.LookPath does with PATH.
func lookPathIn(name, dirs string) string {
	for _, dir := range filepath.SplitList(dirs) {
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		p := filepath.Join(dir, name)
		if info, err := os.Stat(p); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
			return p
		}
	}
	return ""
}

func binaryPath(bs []watch.ScheduleBinary, name string) string {
	for _, b := range bs {
		if b.Name == name {
			return b.Path
		}
	}
	return ""
}

// capturedEndpoints names the captured values that send the pass's token or
// traffic somewhere other than github.com directly.
func capturedEndpoints(env map[string]string) []string {
	var out []string
	if v := env["NIWA_GITHUB_API_URL"]; v != "" && strings.TrimRight(v, "/") != "https://api.github.com" {
		out = append(out, "NIWA_GITHUB_API_URL="+v)
	}
	if v := env["GH_HOST"]; v != "" && !strings.EqualFold(v, "github.com") {
		out = append(out, "GH_HOST="+v)
	}
	for _, name := range []string{"HTTPS_PROXY", "HTTP_PROXY"} {
		if v := env[name]; v != "" {
			out = append(out, name+"="+v)
		}
	}
	return out
}

// checkScheduleToken asks gh for a token with GITHUB_TOKEN and GH_TOKEN taken
// out of its environment, since a scheduled pass has neither. The token is
// never printed or kept.
func checkScheduleToken(ctx context.Context, gh string) error {
	ctx, cancel := context.WithTimeout(ctx, scheduleTokenTimeout)
	defer cancel()
	var env []string
	for _, kv := range scheduleEnviron() {
		if strings.HasPrefix(kv, "GITHUB_TOKEN=") || strings.HasPrefix(kv, "GH_TOKEN=") {
			continue
		}
		env = append(env, kv)
	}
	res, err := scheduleRunner.Run(ctx, scheduler.Command{Name: gh, Args: []string{"auth", "token"}, Env: env})
	if err != nil {
		return fmt.Errorf("no GitHub token is reachable without an exported GITHUB_TOKEN or GH_TOKEN (gh auth token: %s); run `gh auth login`", watch.SanitizeErrorLine(err.Error()))
	}
	if res.ExitCode != 0 || strings.TrimSpace(string(res.Stdout)) == "" {
		reason := watch.SanitizeErrorLine(childoutput.Scrub(childoutput.HideEnv(ctx, env), string(res.Stderr)))
		if reason == "" {
			reason = fmt.Sprintf("exit status %d, no token", res.ExitCode)
		}
		return fmt.Errorf("no GitHub token is reachable without an exported GITHUB_TOKEN or GH_TOKEN (gh auth token: %s); run `gh auth login`", reason)
	}
	return nil
}

// orderedEnv is the captured values in allowlist order, PATH first.
func orderedEnv(env map[string]string) []scheduler.EnvVar {
	var out []scheduler.EnvVar
	for _, name := range watch.CapturedEnvNames {
		if v, ok := env[name]; ok {
			out = append(out, scheduler.EnvVar{Name: name, Value: v})
		}
	}
	return out
}

func envNames(env []scheduler.EnvVar) []string {
	out := make([]string, 0, len(env))
	for _, e := range env {
		out = append(out, e.Name)
	}
	return out
}

// printCaptured says what install found and will use.
func printCaptured(w io.Writer, ws scheduleWorkspace, driver scheduler.Driver, env map[string]string, binaries []watch.ScheduleBinary) {
	fmt.Fprintf(w, "Schedule %s for %s\n", ws.id, watch.ShowPath(ws.root))
	fmt.Fprintf(w, "  driver: %s, every %s\n", driver.Name(), scheduler.FormatInterval(scheduleEvery))
	for _, b := range binaries {
		fmt.Fprintf(w, "  %s: %s (%s, mode %s)\n", b.Name, watch.ShowPath(b.Path), watch.ShowPath(b.RealPath), b.Mode)
	}
	for _, e := range orderedEnv(env) {
		fmt.Fprintf(w, "  captured %s=%s\n", e.Name, watch.ShowPath(e.Value))
	}
	fmt.Fprintf(w, "  allow-uncontained: %s, allow-endpoints: %s\n", yesNo(scheduleAllowUncontained), yesNo(scheduleAllowEndpoints))
}

// printDryRun prints every file and command install would write and run. A
// path in any of them may hold a character that shows as nothing, or a byte
// that isn't UTF-8, so each is shown by watch.ShowChars; what install writes
// holds the character itself. A command that shows changed is followed by a
// line saying it can't be pasted.
func printDryRun(w io.Writer, ws scheduleWorkspace, r scheduler.Rendered) {
	fmt.Fprintln(w, "Dry run: nothing is written and nothing is run.")
	fmt.Fprintf(w, "Would write %s (mode 0600)\n", watch.ShowPath(watch.ScheduleRecordPath(ws.home, ws.root)))
	if r.LogPath != "" {
		fmt.Fprintf(w, "Would create %s (mode 0600)\n", watch.ShowPath(r.LogPath))
	}
	for _, f := range r.Files {
		fmt.Fprintf(w, "Would write %s (mode %04o):\n%s", watch.ShowPath(f.Path), f.Mode.Perm(), indentShown(string(f.Content)))
	}
	if r.CrontabBlock != "" {
		fmt.Fprintf(w, "Would save the crontab to %s (mode 0600), then add to it:\n%s", watch.ShowPath(scheduler.CrontabBackupPath(ws.home, ws.key)), indentShown(r.CrontabBlock))
	}
	fmt.Fprintln(w, "Would run, in order:")
	for _, c := range r.Commands {
		line := c.String()
		shown := watch.ShowChars(line)
		fmt.Fprintf(w, "  %s\n", shown)
		if shown != line {
			fmt.Fprintln(w, "    (that command can't be pasted as shown: a character in it is written as its code point or byte)")
		}
	}
}

// indentShown is s with each line indented and shown by watch.ShowChars,
// except its tabs, which a plist is indented with, printed as they are.
func indentShown(s string) string {
	var b strings.Builder
	for _, l := range strings.SplitAfter(s, "\n") {
		if l == "" {
			continue
		}
		line, ended := strings.CutSuffix(l, "\n")
		b.WriteString("    ")
		for i, part := range strings.Split(line, "\t") {
			if i > 0 {
				b.WriteByte('\t')
			}
			b.WriteString(watch.ShowChars(part))
		}
		if ended {
			b.WriteByte('\n')
		}
	}
	if !strings.HasSuffix(b.String(), "\n") {
		b.WriteString("\n")
	}
	return b.String()
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// --- status ---

func runScheduleStatus(cmd *cobra.Command, args []string) error {
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	gc, _ := config.LoadGlobalConfig()
	ws, err := resolveScheduleWorkspace(gc)
	if err != nil {
		return fmt.Errorf("niwa watch schedule status: %w", err)
	}
	var id string
	if len(args) == 1 {
		id = args[0]
		if !scheduler.ValidID(id) {
			return fmt.Errorf("niwa watch schedule status: %q is not a schedule id (1 to %d characters of a-z, 0-9 and -)", id, scheduler.MaxIDLen)
		}
	}

	doc := clidoc.WatchScheduleStatus{
		Schema:     clidoc.KindWatchScheduleStatus,
		Schedules:  []clidoc.WatchSchedule{},
		Orphans:    []clidoc.WatchScheduleOrphan{},
		Unreadable: []clidoc.WatchScheduleUnreadable{},
	}
	found := scheduler.FindRecords(ws.home)
	recorded := map[string]bool{}
	for _, f := range found {
		if f.Record != nil {
			recorded[string(f.Record.Driver)+"/"+f.Record.ID] = true
		}
	}
	// Inside a workspace with no id, only that workspace's key counts.
	only := func(f scheduler.Found) bool {
		switch {
		case id != "":
			return f.Record != nil && f.Record.ID == id
		case ws.root != "":
			return f.Key == ws.key
		}
		return true
	}
	// The text shows a path's invisible characters by code point; --json
	// keeps the path itself.
	showPath := watch.ShowPath
	if scheduleStatusJSON {
		showPath = safeText
	}
	for _, f := range found {
		if !only(f) {
			continue
		}
		if f.Err != nil {
			err := f.Err
			if !scheduleStatusJSON {
				err = watch.ShowPathIn(err, ws.home)
			}
			doc.Unreadable = append(doc.Unreadable, clidoc.WatchScheduleUnreadable{Key: f.Key, Error: watch.SanitizeErrorLine(err.Error())})
			continue
		}
		row := scheduleStatusRow(ctx, ws.home, f)
		row.Root, row.NiwaPath = showPath(f.Record.Root), showPath(f.Record.NiwaPath)
		if !scheduleStatusJSON {
			row.Log = watch.ShowPath(row.Log)
		}
		doc.Schedules = append(doc.Schedules, row)
	}
	for _, u := range scheduler.FindUnits(ctx, ws.home, scheduleRunner) {
		if recorded[string(u.Driver)+"/"+u.ID] {
			continue
		}
		if (id != "" && u.ID != id) || (id == "" && ws.root != "" && u.ID != ws.id) {
			continue
		}
		doc.Orphans = append(doc.Orphans, clidoc.WatchScheduleOrphan{ID: u.ID, Driver: string(u.Driver), Path: showPath(u.Path)})
	}

	if ws.root != "" {
		doc.Pause = schedulePauseRow(ws.home, ws.root)
		if st, err := watch.LoadPassStatus(ws.home, ws.root); err == nil && st != nil {
			doc.LastPass = schedulePassRow(st)
		}
	}

	if scheduleStatusJSON {
		return clidoc.Encode(cmd.OutOrStdout(), doc)
	}
	printScheduleStatus(cmd.OutOrStdout(), ws, id, doc)
	return nil
}

// scheduleStatusRow reads one schedule's record, the scheduler's state, the
// outcome record and the lock. The caller fills in Root and NiwaPath, which
// the text and --json show differently.
func scheduleStatusRow(ctx context.Context, home string, f scheduler.Found) clidoc.WatchSchedule {
	rec := f.Record
	row := clidoc.WatchSchedule{
		ID:               rec.ID,
		RegistryName:     safeText(rec.RegistryName),
		Driver:           string(rec.Driver),
		IntervalSeconds:  rec.IntervalSeconds,
		NiwaVersion:      safeText(rec.NiwaVersion),
		InstalledAt:      rec.InstalledAt.UTC().Format(time.RFC3339),
		AllowUncontained: rec.AllowUncontained,
		AllowEndpoints:   rec.AllowEndpoints,
		EnvNames:         []string{},
	}
	for _, n := range rec.EnvNames {
		row.EnvNames = append(row.EnvNames, safeText(n))
	}
	spec := scheduler.Spec{ID: rec.ID, Key: f.Key, Home: home}
	row.Log = scheduler.LogPath(home, f.Key)
	if driver, err := scheduler.ForRecord(rec.Driver, scheduleRunner); err != nil {
		row.StateDetail = watch.SanitizeErrorLine(err.Error())
	} else {
		row.Log = driver.LogHint(spec)
		if st, err := driver.State(ctx, spec); err != nil {
			row.StateDetail = watch.SanitizeErrorLine(err.Error())
		} else {
			row.Installed, row.Armed, row.StateDetail = st.Installed, st.Armed, watch.SanitizeErrorLine(st.Detail)
		}
	}
	if st, err := watch.LoadPassStatusForKey(home, f.Key); err == nil && st != nil {
		row.LastPass = schedulePassRow(st)
	}
	release, err := watch.TakePassLockForKey(home, f.Key, os.Getpid(), scheduleClock.Now())
	if err == nil {
		release()
	} else if holder := watch.HolderFromLockError(err); holder != "" {
		row.Running = watch.SanitizeErrorLine(holder)
	}
	return row
}

// schedulePauseRow reads the workspace's pause file: nil when not paused.
func schedulePauseRow(home, root string) *clidoc.WatchPause {
	p, err := watch.LoadPause(home, root)
	if err != nil {
		return &clidoc.WatchPause{Paused: true, Error: watch.SanitizeErrorLine(err.Error())}
	}
	if p == nil {
		return nil
	}
	return &clidoc.WatchPause{Paused: true, Since: safeText(p.Since), Waiting: len(p.Waiting)}
}

func schedulePassRow(st *watch.PassStatus) *clidoc.WatchPass {
	p := &clidoc.WatchPass{
		Outcome:             safeText(string(st.Outcome)),
		LastStart:           st.LastStart.UTC().Format(time.RFC3339),
		LastEnd:             st.LastEnd.UTC().Format(time.RFC3339),
		Error:               watch.SanitizeErrorLine(st.Error),
		ConsecutiveFailures: st.ConsecutiveFailures,
		Staged:              st.Staged,
		Deferred:            st.Deferred,
		HeldByLimit:         st.HeldByLimit,
		LaunchRefused:       st.LaunchRefused,
		LaunchRetryWaiting:  st.LaunchRetryWaiting,
		Scheduled:           st.Scheduled,
	}
	if st.FailingSince != nil {
		p.FailingSince = st.FailingSince.UTC().Format(time.RFC3339)
	}
	if st.WaitingSince != nil {
		p.WaitingSince = st.WaitingSince.UTC().Format(time.RFC3339)
	}
	return p
}

// safeText is s when it can be printed as is, and s through the sanitizer
// otherwise: a record edited by hand can hold anything.
func safeText(s string) string {
	if c, ok := clidoc.Clean(s); ok {
		return c
	}
	return watch.SanitizeErrorLine(s)
}

// passSummary is the last-pass line's text: outcome, times and counts, with
// "held by limit <n>" only when the daily staging limit held something, and
// "launch refused <n>" and "waiting to retry <n>" only when a launch was
// refused or a PR waited out an earlier refusal's backoff.
func passSummary(p *clidoc.WatchPass) string {
	counts := fmt.Sprintf("staged %d, deferred %d", p.Staged, p.Deferred)
	if p.HeldByLimit > 0 {
		counts += fmt.Sprintf(", held by limit %d", p.HeldByLimit)
	}
	if p.LaunchRefused > 0 {
		counts += fmt.Sprintf(", launch refused %d", p.LaunchRefused)
	}
	if p.LaunchRetryWaiting > 0 {
		counts += fmt.Sprintf(", waiting to retry %d", p.LaunchRetryWaiting)
	}
	return fmt.Sprintf("%s, started %s, ended %s (%s)", p.Outcome, p.LastStart, p.LastEnd, counts)
}

func printScheduleStatus(w io.Writer, ws scheduleWorkspace, id string, doc clidoc.WatchScheduleStatus) {
	if p := doc.Pause; p != nil {
		if p.Error != "" {
			fmt.Fprintf(w, "Staging paused (%s)\n", p.Error)
		} else {
			fmt.Fprintf(w, "Staging paused since %s, %d waiting\n", p.Since, p.Waiting)
		}
	}
	if len(doc.Schedules) == 0 && len(doc.Orphans) == 0 && len(doc.Unreadable) == 0 {
		switch {
		case id != "":
			fmt.Fprintf(w, "No schedule %s is installed.\n", id)
		case ws.root != "":
			fmt.Fprintf(w, "No schedule is installed for %s. Run `niwa watch schedule install` to set one up.\n", watch.ShowPath(ws.root))
			// A pass run by hand still leaves an outcome record to read.
			if p := doc.LastPass; p != nil {
				fmt.Fprintf(w, "Last pass: %s\n", passSummary(p))
			}
		default:
			fmt.Fprintln(w, "No schedules are installed on this host.")
		}
		return
	}
	for _, s := range doc.Schedules {
		fmt.Fprintf(w, "Schedule %s\n", s.ID)
		fmt.Fprintf(w, "  root:      %s\n", s.Root)
		fmt.Fprintf(w, "  driver:    %s, every %s\n", s.Driver, scheduler.FormatInterval(time.Duration(s.IntervalSeconds)*time.Second))
		state := "not installed"
		switch {
		case s.Armed:
			state = "armed"
		case s.Installed:
			state = "installed, not armed"
		}
		if s.StateDetail != "" {
			state += " (" + s.StateDetail + ")"
		}
		fmt.Fprintf(w, "  state:     %s\n", state)
		fmt.Fprintf(w, "  niwa:      %s (installed %s by niwa %s)\n", s.NiwaPath, s.InstalledAt, s.NiwaVersion)
		fmt.Fprintf(w, "  captured:  %s\n", strings.Join(s.EnvNames, ", "))
		fmt.Fprintf(w, "  allow-uncontained: %s, allow-endpoints: %s\n", yesNo(s.AllowUncontained), yesNo(s.AllowEndpoints))
		fmt.Fprintf(w, "  output:    %s\n", s.Log)
		if p := s.LastPass; p != nil {
			fmt.Fprintf(w, "  last pass: %s\n", passSummary(p))
			if p.Error != "" {
				fmt.Fprintf(w, "  error:     %s\n", p.Error)
			}
			if p.ConsecutiveFailures > 0 {
				fmt.Fprintf(w, "  failures:  %d in a row since %s\n", p.ConsecutiveFailures, p.FailingSince)
			}
			if p.WaitingSince != "" {
				fmt.Fprintf(w, "  waiting for Claude Code since %s\n", p.WaitingSince)
			}
		} else {
			fmt.Fprintln(w, "  last pass: none yet")
		}
		if s.Running != "" {
			fmt.Fprintf(w, "  running:   %s\n", s.Running)
		}
	}
	for _, o := range doc.Orphans {
		fmt.Fprintf(w, "Orphan %s: a %s unit (%s) with no install record; `niwa watch schedule remove %s` removes it\n", o.ID, o.Driver, o.Path, o.ID)
	}
	for _, u := range doc.Unreadable {
		fmt.Fprintf(w, "Unreadable install record in %s: %s\n", u.Key, u.Error)
	}
}

// --- remove ---

func runScheduleRemove(cmd *cobra.Command, args []string) error {
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	gc, _ := config.LoadGlobalConfig()
	ws, err := resolveScheduleWorkspace(gc)
	if err != nil {
		return fmt.Errorf("niwa watch schedule remove: %w", err)
	}
	target := ""
	if len(args) == 1 {
		target = args[0]
	}
	targets, err := findRemoveTargets(ctx, gc, ws, target)
	if err != nil {
		return fmt.Errorf("niwa watch schedule remove: %w", err)
	}
	if len(targets) == 0 {
		fmt.Fprintln(cmd.OutOrStdout(), "No schedule to remove.")
		return nil
	}
	return removeTargets(ctx, cmd.OutOrStdout(), cmd.ErrOrStderr(), ws.home, targets)
}

// removeTarget is one schedule (or orphan unit) remove takes out.
type removeTarget struct {
	id     string
	key    string
	driver watch.ScheduleDriver
}

// findRemoveTargets resolves what remove acts on. The key always comes from
// where the record was found (or from the root), never from the record's
// fields.
func findRemoveTargets(ctx context.Context, gc *config.GlobalConfig, ws scheduleWorkspace, target string) ([]removeTarget, error) {
	records := scheduler.FindRecords(ws.home)
	var key, id string
	switch {
	case target == "":
		if ws.root == "" {
			return nil, errors.New("not inside a niwa workspace; name the schedule by its id or workspace root (see `niwa watch schedule status`)")
		}
		key, id = ws.key, ws.id
	case filepath.IsAbs(target):
		root := filelock.CanonicalPath(target)
		key = scheduler.KeyFor(root)
		id = scheduler.ID(scheduler.IDName(registryNameForRoot(gc, root), root), key)
		for _, f := range records {
			if f.Record != nil && filelock.CanonicalPath(f.Record.Root) == root {
				key = f.Key
			}
		}
	default:
		if !scheduler.ValidID(target) {
			return nil, fmt.Errorf("%q is not a schedule id (1 to %d characters of a-z, 0-9 and -) or an absolute workspace root", target, scheduler.MaxIDLen)
		}
		id = target
	}

	var out []removeTarget
	seen := map[string]bool{}
	add := func(t removeTarget) {
		k := string(t.driver) + "/" + t.id
		if !seen[k] {
			seen[k] = true
			out = append(out, t)
		}
	}
	for _, f := range records {
		if f.Record == nil {
			if key != "" && f.Key == key {
				return nil, fmt.Errorf("%v; fix or delete it by hand, then run remove again", f.Err)
			}
			continue
		}
		if (key != "" && f.Key == key) || (key == "" && f.Record.ID == id) {
			add(removeTarget{id: f.Record.ID, key: f.Key, driver: f.Record.Driver})
		}
	}
	if len(out) > 0 {
		return out, nil
	}
	// No record left: the niwa-named units for the id.
	for _, u := range scheduler.FindUnits(ctx, ws.home, scheduleRunner) {
		if u.ID != id {
			continue
		}
		k := key
		if k == "" {
			k = u.Key
		}
		add(removeTarget{id: u.ID, key: k, driver: u.Driver})
	}
	return out, nil
}

// removeTargets runs the remove sequence on each target.
func removeTargets(ctx context.Context, out, errOut io.Writer, home string, targets []removeTarget) error {
	var failed []error
	for _, t := range targets {
		if err := removeOne(ctx, out, errOut, home, t); err != nil {
			failed = append(failed, err)
		}
	}
	return errors.Join(failed...)
}

func removeOne(ctx context.Context, out, errOut io.Writer, home string, t removeTarget) error {
	driver, err := scheduler.ForRecord(t.driver, scheduleRunner)
	if err != nil {
		// No driver to unload with (a record naming a driver this niwa
		// doesn't have): the records still go.
		if t.key != "" {
			if err := scheduler.RemoveRecordFiles(home, t.key); err != nil {
				fmt.Fprintf(errOut, "niwa watch schedule remove: %s\n", watch.SanitizeErrorLine(err.Error()))
			}
		}
		return fmt.Errorf("niwa watch schedule remove: %s: %v; its records were removed, its unit was not", t.id, err)
	}
	rm := scheduler.Remover{Driver: driver, Clock: scheduleClock, Wait: scheduleLockWait}
	if scheduler.ValidKey(t.key) {
		rm.Lock = scheduler.KeyLocker(home, t.key, scheduleClock.Now)
	}
	spec := scheduler.Spec{ID: t.id, Key: t.key, Home: home}
	err = rm.Remove(ctx, spec)
	var lt *scheduler.LockTimeoutError
	if errors.As(err, &lt) {
		return fmt.Errorf("niwa watch schedule remove: %s: %v. The schedule is %s; run `niwa watch schedule remove %s` again once that pass ends", t.id, err, stillArmed(ctx, driver, spec), t.id)
	}
	if err != nil {
		var nr *scheduler.NotRegularError
		if errors.As(err, &nr) {
			fmt.Fprintf(errOut, "niwa watch schedule remove: %s\n", watch.SanitizeErrorLine(err.Error()))
			fmt.Fprintf(out, "Removed schedule %s (%s).\n", t.id, t.driver)
			return nil
		}
		return fmt.Errorf("niwa watch schedule remove: %s: %v", t.id, err)
	}
	fmt.Fprintf(out, "Removed schedule %s (%s).\n", t.id, t.driver)
	return nil
}

// stillArmed says, after the lock wait ran out, whether the schedule is
// still starting passes, as the driver reports it: disarmed on systemd and
// cron, still loaded on launchd, whose bootout waits for the lock.
func stillArmed(ctx context.Context, driver scheduler.Driver, spec scheduler.Spec) string {
	if st, err := driver.State(ctx, spec); err == nil && st.Armed {
		return "still loaded, so it can start another pass"
	}
	return "disarmed, so no new pass starts"
}

// destroyRemoveSchedule is the removal `niwa destroy` of a whole workspace
// runs; tests replace it.
var destroyRemoveSchedule = removeWorkspaceSchedule

// removeWorkspaceSchedule is the removal `niwa destroy` of a whole workspace
// runs before it removes any instance.
func removeWorkspaceSchedule(ctx context.Context, out, errOut io.Writer, root string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	home, err := watchHomeDir()
	if err != nil {
		fmt.Fprintf(errOut, "niwa destroy: skipped removing this workspace's watch schedule, since the home directory can't be resolved (%s)\n", watch.SanitizeErrorLine(err.Error()))
		return nil
	}
	gc, _ := config.LoadGlobalConfig()
	root = filelock.CanonicalPath(root)
	key := scheduler.KeyFor(root)
	ws := scheduleWorkspace{home: home, root: root, key: key, registryName: registryNameForRoot(gc, root)}
	ws.id = scheduler.ID(scheduler.IDName(ws.registryName, root), key)
	var targets []removeTarget
	if _, err := watch.LoadScheduleRecordForKey(home, key); errors.Is(err, watch.ErrNoScheduleRecord) {
		// No record: only this workspace's own unit files (the systemd units
		// and the launchd plist), found by the paths its id names, without
		// asking any scheduler. A workspace with no schedule costs a few
		// lstat calls. A cron block left with no record is listed by status
		// and removed by remove with its id.
		for _, u := range scheduler.FindUnitFiles(home, ws.id) {
			targets = append(targets, removeTarget{id: ws.id, key: key, driver: u.Driver})
		}
	} else {
		targets, err = findRemoveTargets(ctx, gc, ws, "")
		if err != nil {
			return err
		}
	}
	if len(targets) == 0 {
		return nil
	}
	return removeTargets(ctx, out, errOut, home, targets)
}
