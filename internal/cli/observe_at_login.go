package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/buildinfo"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/watch/scheduler"
)

// `niwa observe at-login` installs, removes and shows the one login item a
// user can have on a host, and `niwa observe ensure` is what the item runs.
// The item's shapes, record and names live in internal/watch/scheduler
// (login.go), whose drivers and install sequence it shares with `niwa watch
// schedule`; so do the seams (scheduleRunner and the rest).

// loginProofWait is how long `on` waits for the first run's exit code where
// the scheduler doesn't hand it over at once (launchd). It is shorter than
// the wait for a watch pass, since the run is one check that asks no network.
const loginProofWait = 30 * time.Second

// loginEnvNames are the variables the login item keeps, out of the ones the
// watcher is given (observerEnvKeys). HOME, USER and LOGNAME come from the
// scheduler. TMPDIR is left out because a directory made for one login may be
// gone after a restart, and LC_ALL and LC_CTYPE because LANG is enough for a
// watcher whose output goes to a log.
var loginEnvNames = []string{"PATH", "CLAUDE_CONFIG_DIR", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "LANG"}

var observeEnsureAtLogin bool

func init() {
	observeEnsureCmd.Flags().BoolVar(&observeEnsureAtLogin, scheduler.LoginRecordedEnvFlag, false,
		"first apply the environment niwa observe at-login on recorded (the crontab line passes it)")
	observeAtLoginCmd.AddCommand(observeAtLoginOnCmd, observeAtLoginOffCmd, observeAtLoginStatusCmd)
	observeCmd.AddCommand(observeEnsureCmd, observeAtLoginCmd)
}

var observeEnsureCmd = &cobra.Command{
	Use:   "ensure",
	Short: "Start the session watcher if a session is watched and it isn't running",
	Long: `Start the session watcher if a session is watched and it isn't running.

This is the check most other niwa commands make before their own work, and
nothing else. niwa sessions doesn't make it, so where only a program that
polls niwa sessions runs niwa, this is the command that keeps the watcher up.

With nothing to watch, or with a watcher running, it does nothing and exits 0.
A start in the last minute is left to come up. A running watcher from an older
niwa is replaced. It exits 1 when the watcher couldn't be checked or started.

It also exits 1 when it starts none because the folders the watcher should
work in can't be told (niwa observe folders).

It is what the login item runs (niwa observe at-login on). It arms nothing:
the watcher it starts acts only on a host a person armed.

With --at-login it first sets the environment the login item's install record
holds, checking each value again. The crontab line passes it, since cron has
no unit to carry an environment; with no record it exits 1.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		home, err := observeHome()
		if err != nil {
			return err
		}
		if observeEnsureAtLogin {
			if err := applyLoginEnv(home); err != nil {
				return fmt.Errorf("niwa observe ensure: %w", err)
			}
		}
		out, err := checkWatcher(cmd.ErrOrStderr(), home)
		if err != nil {
			return errors.New(observerRestartFailedLine + oneLineErr(err))
		}
		if out.refusedLine != "" && !out.running {
			return errors.New(out.refusedLine)
		}
		sayFolders(cmd.ErrOrStderr(), home, out, foldersEachTime)
		return nil
	},
}

// applyLoginEnv sets the values the login item's record holds in this
// process, which the watcher's environment is built from. They are checked
// again as a scheduled watch pass checks its own: the record is a file, and
// a directory that was private when it was written may not be now. With the
// account's folders recorded (observe_folders.go) the item's own are left
// out, since the record wins and a folder the account has moved away from may
// be gone.
func applyLoginEnv(home string) error {
	rec, err := scheduler.LoadLoginRecord(home)
	if err != nil {
		return err
	}
	for name := range rec.EnvValues {
		if !slices.Contains(loginEnvNames, name) {
			return fmt.Errorf("the login item's record holds %s, which the login item doesn't keep", watch.SanitizeErrorLine(name))
		}
	}
	if _, recorded, err := observe.ReadWatcherFolders(home); recorded || err != nil {
		maps.DeleteFunc(rec.EnvValues, func(name, _ string) bool { return slices.Contains(observe.WatcherFolderNames, name) })
	}
	checked, err := watch.CheckScheduleEnv(rec.EnvValues, "", scheduleUID())
	if err != nil {
		return fmt.Errorf("the recorded environment failed its check: %s", strings.ReplaceAll(err.Error(), "\n", "; "))
	}
	for name, value := range checked.Values {
		if err := os.Setenv(name, value); err != nil {
			return err
		}
	}
	return nil
}

var observeAtLoginCmd = &cobra.Command{
	Use:   "at-login",
	Short: "Start the session watcher when you log in to this host",
	Long: `Install, remove and show a login item that starts the session watcher.

Without one, a watcher a restart ended comes back with the next niwa command
that checks for it, as most do and niwa sessions doesn't. The login item
runs niwa observe ensure once at login, so it comes back without one. It is
off until you turn it on. A host with a niwa watch schedule gets its watcher
back at the schedule's first pass already.

The login item arms nothing: a watcher it started acts only on a host a
person armed (niwa observe arm).`,
}

var observeAtLoginOnCmd = &cobra.Command{
	Use:   "on",
	Short: "Install (or replace) the login item and run it once",
	Long: `Install the login item for your user on this host, or replace the one
already installed.

It resolves niwa on your PATH, captures the variables the watcher needs (` + strings.Join(loginEnvNames, ",\n") + `) and drops
PATH entries others can write. It writes ~/.niwa/observer/at-login.json
(0600), then installs with the first of these the host has:

  launchd  ~/Library/LaunchAgents/dev.niwa.observe.at-login.plist, which
           runs when it is loaded, now and at each login. Output is
           appended to ~/.niwa/observer/at-login.log (0600).
  systemd  ~/.config/systemd/user/niwa-observe-at-login.service, started
           once, then enabled for your default target, which starts at your
           first login (at boot, for a user with lingering on). Output goes
           to the journal.
  cron     an @reboot line between "# niwa observe at-login begin" and
           "end" in your crontab, which cron runs when the host starts,
           login or not. The crontab it read is kept in
           ~/.niwa/observer/at-login-crontab.bak. Output is appended to
           ~/.niwa/observer/at-login.log.

The item is run once before it is kept, which starts the watcher when a
session is watched and none is running. When that run fails, everything on
wrote is removed and it exits 1. An item already installed is removed before the new one goes in.

The folders it captures (` + strings.Join(observe.WatcherFolderNames, ", ") + `)
are recorded as the ones every session watcher of this account works in, as
niwa observe folders set does.

An agent session can't run it: what starts at login is a person's decision.`,
	Args: cobra.NoArgs,
	RunE: runObserveAtLoginOn,
}

var observeAtLoginOffCmd = &cobra.Command{
	Use:   "off",
	Short: "Remove the login item",
	Long: `Remove the login item, its install record and its log. A host without one is
left as it is.

It removes the item from every scheduler it finds one on, whether or not a
record is left. A running watcher keeps running, and any watch schedule stays.
The crontab saved in ~/.niwa/observer/at-login-crontab.bak stays too, and so
do the folders on recorded (niwa observe folders clear removes those). An item
from before there was such a record has its folders recorded first; when they
can't be read, off says so and removes the item all the same.

An agent session can't run it: what starts at login is a person's decision.`,
	Args: cobra.NoArgs,
	RunE: runObserveAtLoginOff,
}

var observeAtLoginStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show whether the login item is installed",
	Long: `Show whether the login item is installed on this host, with its scheduler,
the niwa it runs, when it was installed and where its output goes. A record
with no item behind it, an item with no record and a record that can't be read
are each said, with the command that puts it right.

The command itself changes nothing, and every caller can run it.
` + watcherCheckHelp,
	Args: cobra.NoArgs,
	RunE: runObserveAtLoginStatus,
}

// observeAtLoginPlace places the caller of at-login on and off, and of
// folders set and clear (foldersCaller). A variable so a test can place its
// caller.
var observeAtLoginPlace = func() attribution.Attribution { return observeArmPlace() }

// atLoginRefusalFor is the refusal for a caller in an agent session, or nil.
// Unlike arm, on and off let a caller niwa can't place through: the item
// arms nothing.
func atLoginRefusalFor(a attribution.Attribution, verb string) error {
	if a.Kind != attribution.Agent {
		return nil
	}
	return fmt.Errorf("niwa observe at-login %s: what starts at login is a person's decision, and this runs in an agent session (%s); ask a person to run it; nothing was changed", verb, a.Evidence)
}

// atLoginRefusal is a refusal on makes before it installs or removes
// anything.
func atLoginRefusal(format string, a ...any) error {
	return fmt.Errorf("niwa observe at-login on: "+format+"; nothing was installed", a...)
}

func commandContext(cmd *cobra.Command) context.Context {
	if ctx := cmd.Context(); ctx != nil {
		return ctx
	}
	return context.Background()
}

func runObserveAtLoginOn(cmd *cobra.Command, _ []string) error {
	ctx, out := commandContext(cmd), cmd.OutOrStdout()
	if err := atLoginRefusalFor(observeAtLoginPlace(), "on"); err != nil {
		return err
	}
	home, err := observeHome()
	if err != nil {
		return err
	}
	driver, err := scheduler.Probe(ctx, scheduleGOOS, scheduleRunner)
	if err != nil {
		return fmt.Errorf("niwa observe at-login on: %w", err)
	}
	env, dropped, err := captureLoginEnv(cmd.ErrOrStderr())
	if err != nil {
		return atLoginRefusal("%v", err)
	}
	niwa, err := resolveBinary("niwa", env["PATH"], dropped)
	if err != nil {
		return atLoginRefusal("%v", err)
	}
	spec := scheduler.LoginSpec(home, niwa.Path, orderedEnv(env), scheduleUser())
	rendered, err := driver.Render(spec)
	if err != nil {
		return atLoginRefusal("%v", err)
	}

	folders, err := newLoginFolders(home)
	if err != nil {
		return atLoginRefusal("%v", err)
	}

	// So the item's run makes the start itself, and its exit code says how
	// that went, whatever an earlier command tried in the last minute.
	if err := observe.ForgetStart(home, time.Now()); err != nil {
		return atLoginRefusal("%v", err)
	}
	// The old item goes first, as a watch schedule's does: the new one takes
	// its names, and one left on another scheduler would run beside it.
	_, unread, err := removeLoginItem(ctx, home)
	if err != nil {
		return fmt.Errorf("niwa observe at-login on: removing the login item already here: %w", errors.Join(err, folders.undo()))
	}
	if unread != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "niwa observe at-login on: another login item may be left in place: %v\n", unread)
	}
	rec := scheduler.LoginRecord{
		Schema:      scheduler.LoginRecordSchema,
		Driver:      driver.Name(),
		NiwaPath:    spec.NiwaPath,
		EnvNames:    envNames(spec.Env),
		NiwaVersion: buildinfo.Version(),
		InstalledAt: scheduleClock.Now().UTC(),
	}
	if driver.Name() == watch.DriverCron {
		rec.EnvValues = env
	}
	failed := func(err error) error {
		err = errors.Join(err, folders.undo())
		return fmt.Errorf("niwa observe at-login on: %v; the login item isn't installed. Fix it and run it again", err)
	}
	// Before the item's run, which starts a watcher by this record.
	captured := observe.WatcherFolders{}
	for _, name := range observe.WatcherFolderNames {
		if dir := env[name]; dir != "" {
			captured[name] = dir
		}
	}
	if err := observe.WriteWatcherFolders(home, captured); err != nil {
		return failed(err)
	}
	if err := scheduler.SaveLoginRecord(home, rec); err != nil {
		return failed(err)
	}
	if rendered.LogPath != "" {
		if err := scheduler.EnsureLoginLog(home); err != nil {
			return failed(errors.Join(err, scheduler.RemoveLoginRecordFiles(home)))
		}
	}
	in := scheduler.Installer{
		Driver:     driver,
		Clock:      scheduleClock,
		ReadStatus: scheduler.LoginOutcome(ctx, driver, spec, scheduleClock),
		Wait:       loginProofWait,
	}
	res, err := in.Install(ctx, spec)
	if err != nil {
		return failed(err)
	}
	fmt.Fprintf(out, "The login item is on (%s): %s.\n", driver.Name(), whenLoginItemRuns(driver.Name()))
	fmt.Fprintf(out, "  niwa:     %s\n", watch.ShowPath(spec.NiwaPath))
	for _, e := range spec.Env {
		fmt.Fprintf(out, "  captured: %s=%s\n", e.Name, watch.ShowPath(e.Value))
	}
	if res.Verdict == scheduler.VerdictNone {
		fmt.Fprintf(out, "  Its first run gave no exit code within %s; its output says how it went.\n", scheduler.FormatInterval(loginProofWait))
	}
	fmt.Fprintf(out, "  output:   %s\n", watch.ShowPath(rendered.LogHint))
	fmt.Fprintln(out, "  Every session watcher gets these folders now, not only the login item's (niwa observe folders).")
	if err := folders.renew(captured); err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "niwa observe at-login on: the folders are recorded, but %s\n", oneLineErr(err))
	}
	return nil
}

// whenLoginItemRuns says when a driver's item starts the watcher.
func whenLoginItemRuns(d watch.ScheduleDriver) string {
	switch d {
	case watch.DriverCron:
		return "cron checks for the session watcher when this host starts"
	case watch.DriverSystemd:
		return "the session watcher is checked for at your first login, or when this host starts if you have lingering on"
	default:
		return "the session watcher is checked for each time you log in"
	}
}

// captureLoginEnv reads the variables the login item keeps that are set and
// non-empty, and checks them as install checks a watch schedule's: a PATH
// entry others can write is dropped and printed, any other failure refuses.
func captureLoginEnv(stderr io.Writer) (map[string]string, []watch.DroppedEntry, error) {
	env := map[string]string{}
	for _, kv := range scheduleEnviron() {
		if name, value, ok := strings.Cut(kv, "="); ok && value != "" && slices.Contains(loginEnvNames, name) {
			env[name] = value
		}
	}
	if env["PATH"] == "" {
		return nil, nil, errors.New("PATH is empty, so there is nothing to find niwa on")
	}
	checked, err := watch.CheckScheduleEnv(env, "", scheduleUID())
	if err != nil {
		return nil, nil, fmt.Errorf("the environment failed its check: %s", strings.ReplaceAll(err.Error(), "\n", "; "))
	}
	for _, d := range checked.Dropped {
		fmt.Fprintf(stderr, "niwa observe at-login on: dropped PATH entry %s: %s\n", watch.ShowPath(d.Entry), watch.SanitizeErrorLine(d.Reason))
	}
	return checked.Values, checked.Dropped, nil
}

// removeLoginItem takes the login item out of every scheduler that has it,
// and of the one its record names, then deletes the record and the log. It
// returns the drivers it removed one from, none when there was nothing, and
// apart from its own error, why the search for items is incomplete.
func removeLoginItem(ctx context.Context, home string) (drivers []watch.ScheduleDriver, unread, err error) {
	drivers, unread = scheduler.FindLogin(ctx, home, scheduleGOOS, scheduleRunner)
	rec, err := scheduler.LoadLoginRecord(home)
	switch {
	case err == nil:
		// The crontab block is the whole cron item, so a search that found
		// none, with the crontab read or no crontab command on the host,
		// leaves cron nothing to take out. Asking it again would fail for
		// good on a host whose crontab command has gone.
		cronHasNone := rec.Driver == watch.DriverCron && unread == nil
		if !cronHasNone && !slices.Contains(drivers, rec.Driver) {
			drivers = append(drivers, rec.Driver)
		}
	case errors.Is(err, scheduler.ErrNoLoginRecord) && len(drivers) == 0:
		return nil, unread, nil
	}
	if len(drivers) == 0 {
		// A record with no item anywhere: only the files are left to delete.
		return nil, unread, scheduler.RemoveLoginRecordFiles(home)
	}
	spec := scheduler.LoginSpec(home, "", nil, "")
	var errs []error
	for _, name := range drivers {
		driver, err := scheduler.ForRecord(name, scheduleRunner)
		if err == nil {
			err = scheduler.Remover{Driver: driver, Clock: scheduleClock}.Remove(ctx, spec)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
		}
	}
	return drivers, unread, errors.Join(errs...)
}

func runObserveAtLoginOff(cmd *cobra.Command, _ []string) error {
	if err := atLoginRefusalFor(observeAtLoginPlace(), "off"); err != nil {
		return err
	}
	home, err := observeHome()
	if err != nil {
		return err
	}
	_, statErr := os.Lstat(scheduler.LoginRecordPath(home))
	kept, keep, lost := loginItemOnlyFolders(home)
	if keep {
		if err := observe.WriteWatcherFolders(home, kept); err != nil {
			return fmt.Errorf("niwa observe at-login off: %w; nothing was removed", err)
		}
	}
	if lost != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "niwa observe at-login off: %s\n", oneLineErr(lost))
	}
	removed, unread, err := removeLoginItem(commandContext(cmd), home)
	if err != nil {
		return fmt.Errorf("niwa observe at-login off: %w", err)
	}
	if unread != nil && len(removed) == 0 {
		return fmt.Errorf("niwa observe at-login off: can't tell whether there is a login item: %w", unread)
	}
	if unread != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "niwa observe at-login off: another login item may be left in place: %v\n", unread)
	}
	if len(removed) == 0 && statErr != nil {
		fmt.Fprintln(cmd.OutOrStdout(), "The login item is already off: there is none on this host.")
		return nil
	}
	fmt.Fprintln(cmd.OutOrStdout(), "The login item is off. A session watcher that is running keeps running.")
	if keep {
		fmt.Fprintln(cmd.OutOrStdout(), "Its folders are recorded as the session watcher's now (niwa observe folders).")
	}
	return nil
}

func runObserveAtLoginStatus(cmd *cobra.Command, _ []string) error {
	ctx, out := commandContext(cmd), cmd.OutOrStdout()
	home, err := observeHome()
	if err != nil {
		return err
	}
	found, unread := scheduler.FindLogin(ctx, home, scheduleGOOS, scheduleRunner)
	rec, err := scheduler.LoadLoginRecord(home)
	switch {
	case errors.Is(err, scheduler.ErrNoLoginRecord) && len(found) == 0 && unread != nil:
		fmt.Fprintf(out, "No login item was found, but one may be in place: %v\n", unread)
		return nil
	case errors.Is(err, scheduler.ErrNoLoginRecord) && len(found) == 0:
		fmt.Fprintln(out, "The login item is off. Turn it on with `niwa observe at-login on`.")
		return nil
	case errors.Is(err, scheduler.ErrNoLoginRecord):
		fmt.Fprintf(out, "A login item (%s) is in place with no install record. `niwa observe at-login off` removes it.\n", joinDrivers(found))
		return nil
	case err != nil:
		fmt.Fprintf(out, "The login item's install record can't be read: %s\n", watch.SanitizeErrorLine(watch.ShowPathIn(err, home).Error()))
		if len(found) > 0 {
			fmt.Fprintf(out, "A login item (%s) is in place.\n", joinDrivers(found))
		}
		fmt.Fprintln(out, "`niwa observe at-login off` clears both; `on` installs it again.")
		return nil
	}

	spec := scheduler.LoginSpec(home, "", nil, "")
	driver, err := scheduler.ForRecord(rec.Driver, scheduleRunner)
	if err != nil {
		return fmt.Errorf("niwa observe at-login status: %w", err)
	}
	st, err := driver.State(ctx, spec)
	if err != nil {
		return fmt.Errorf("niwa observe at-login status: %w", err)
	}
	switch {
	case st.Installed && st.Armed:
		fmt.Fprintf(out, "The login item is on (%s): %s.\n", rec.Driver, whenLoginItemRuns(rec.Driver))
	case st.Unasked:
		fmt.Fprintf(out, "The login item is recorded (%s), but whether it is in place can't be told from here.\n", rec.Driver)
	default:
		fmt.Fprintf(out, "The login item is recorded (%s) but isn't in place, so nothing starts at login. `niwa observe at-login on` installs it again; `off` clears the record.\n", rec.Driver)
	}
	if st.Detail != "" {
		fmt.Fprintf(out, "  state:     %s\n", watch.SanitizeErrorLine(st.Detail))
	}
	fmt.Fprintf(out, "  niwa:      %s (installed %s by niwa %s)\n", watch.ShowPath(rec.NiwaPath), rec.InstalledAt.UTC().Format(time.RFC3339), safeText(rec.NiwaVersion))
	fmt.Fprintf(out, "  captured:  %s\n", safeText(strings.Join(rec.EnvNames, ", ")))
	fmt.Fprintf(out, "  output:    %s\n", watch.ShowPath(driver.LogHint(spec)))
	if others := slices.DeleteFunc(found, func(d watch.ScheduleDriver) bool { return d == rec.Driver }); len(others) > 0 {
		fmt.Fprintf(out, "A second login item (%s) is in place too. `niwa observe at-login on` leaves only one.\n", joinDrivers(others))
	}
	// A cron record's own line above already says the crontab can't be read.
	if unread != nil && rec.Driver != watch.DriverCron {
		fmt.Fprintf(out, "Another login item may be in place: %v\n", unread)
	}
	return nil
}

func joinDrivers(ds []watch.ScheduleDriver) string {
	names := make([]string, len(ds))
	for i, d := range ds {
		names[i] = string(d)
	}
	return strings.Join(names, ", ")
}
