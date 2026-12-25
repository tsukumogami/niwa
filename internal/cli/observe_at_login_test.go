package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/watch/scheduler"
)

// The login item against the schedule tests' fake scheduler. loginFake
// answers the calls that name the login item and hands every other one to
// schedFake, which fails the test on a call it doesn't know. The tests change
// package globals and the environment, so none runs in parallel.

const (
	loginUnit  = "niwa-observe-at-login.service"
	loginAgent = "dev.niwa.observe.at-login"
	loginBegin = "# niwa observe at-login begin"
)

type loginFake struct {
	*schedFake
	enabled, loaded bool
	runs            int
	// runExit is the exit status of the login item's own run; job, when
	// set, is that run and gives its status.
	runExit int
	job     func() int
}

func (f *loginFake) runJob() {
	f.runs++
	if f.job != nil {
		f.runExit = f.job()
	}
}

func (f *loginFake) Run(ctx context.Context, c scheduler.Command) (scheduler.Result, error) {
	line := c.String()
	switch {
	case c.Name == "env":
		f.calls = append(f.calls, line)
		f.runJob()
		return scheduler.Result{ExitCode: f.runExit}, nil
	case c.Name == "systemctl" && strings.HasSuffix(line, loginUnit):
		f.calls = append(f.calls, line)
		switch c.Args[1] {
		case "start":
			f.runJob()
			if f.runExit != 0 {
				return scheduler.Result{ExitCode: 1, Stderr: []byte("Job for " + loginUnit + " failed.\n")}, nil
			}
		case "enable":
			f.enabled = true
		case "disable":
			f.enabled = false
		case "show":
			if f.enabled {
				return scheduler.Result{Stdout: []byte("LoadState=loaded\nActiveState=inactive\nUnitFileState=enabled\n")}, nil
			}
		}
		return scheduler.Result{}, nil
	case c.Name == "launchctl" && strings.Contains(line, loginAgent):
		f.calls = append(f.calls, line)
		switch c.Args[0] {
		case "bootstrap":
			f.loaded = true
			f.runJob()
		case "bootout":
			f.loaded = false
		case "print":
			if !f.loaded {
				return scheduler.Result{ExitCode: 113}, nil
			}
			code := "0"
			if f.runExit != 0 {
				code = "1"
			}
			return scheduler.Result{Stdout: []byte("\tlast exit code = " + code + "\n")}, nil
		}
		return scheduler.Result{}, nil
	}
	return f.schedFake.Run(ctx, c)
}

type loginTestEnv struct {
	*schedTestEnv
	fake *loginFake
}

// newLoginTestEnv is newScheduleTestEnv with the login item's calls answered,
// on the given driver's host, for a person at a terminal.
func newLoginTestEnv(t *testing.T, driver watch.ScheduleDriver) *loginTestEnv {
	t.Helper()
	e := newScheduleTestEnv(t)
	t.Setenv("HOME", e.home)
	f := &loginFake{schedFake: e.fake}
	scheduleRunner = f
	switch driver {
	case watch.DriverSystemd:
		e.fake.systemd = true
	case watch.DriverLaunchd:
		scheduleGOOS = "darwin"
	}
	placeLoginCaller(t, testPerson)
	return &loginTestEnv{schedTestEnv: e, fake: f}
}

func placeLoginCaller(t *testing.T, a attribution.Attribution) {
	t.Helper()
	prev := observeAtLoginPlace
	observeAtLoginPlace = func() attribution.Attribution { return a }
	t.Cleanup(func() { observeAtLoginPlace = prev })
}

// items is every login item in place, by driver.
func (e *loginTestEnv) items() []string {
	var out []string
	if _, err := os.Lstat(scheduler.LoginSystemdPath(e.home)); err == nil {
		out = append(out, "systemd")
	}
	if _, err := os.Lstat(scheduler.LoginPlistPath(e.home)); err == nil {
		out = append(out, "launchd")
	}
	for range strings.Count(e.fake.crontab, loginBegin) {
		out = append(out, "cron")
	}
	return out
}

func (e *loginTestEnv) wantOff(t *testing.T) {
	t.Helper()
	if items := e.items(); len(items) != 0 || e.fake.enabled || e.fake.loaded {
		t.Errorf("a login item is left: %v (enabled %v, loaded %v)", items, e.fake.enabled, e.fake.loaded)
	}
	for _, p := range []string{scheduler.LoginRecordPath(e.home), scheduler.LoginLogPath(e.home)} {
		if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s is left: %v", p, err)
		}
	}
}

func atLogin(t *testing.T, cmd *cobra.Command) (string, string, error) {
	t.Helper()
	return runSchedule(t, cmd.RunE)
}

func mustAtLogin(t *testing.T, cmd *cobra.Command) string {
	t.Helper()
	out, stderr, err := atLogin(t, cmd)
	if err != nil {
		t.Fatalf("at-login %s: %v\n%s", cmd.Name(), err, stderr)
	}
	return out
}

var loginDriverNames = []watch.ScheduleDriver{watch.DriverSystemd, watch.DriverCron, watch.DriverLaunchd}

func TestAtLogin_OnTwiceStatusOffOnEveryDriver(t *testing.T) {
	for _, driver := range loginDriverNames {
		t.Run(string(driver), func(t *testing.T) {
			e := newLoginTestEnv(t, driver)
			if out := mustAtLogin(t, observeAtLoginStatusCmd); !strings.Contains(out, "is off") {
				t.Errorf("status before on: %s", out)
			}
			for range 2 {
				if out := mustAtLogin(t, observeAtLoginOnCmd); !strings.Contains(out, "The login item is on ("+string(driver)+")") {
					t.Errorf("on: %s", out)
				}
				if items := e.items(); !slices.Equal(items, []string{string(driver)}) {
					t.Fatalf("login items %v, want one on %s", items, driver)
				}
			}
			if e.fake.runs != 2 {
				t.Errorf("the item ran %d times over two installs", e.fake.runs)
			}
			rec, err := scheduler.LoadLoginRecord(e.home)
			if err != nil || rec.Driver != driver || rec.NiwaPath != filepath.Join(e.bin, "niwa") {
				t.Errorf("record %+v %v", rec, err)
			}
			if hasValues := rec != nil && len(rec.EnvValues) > 0; hasValues != (driver == watch.DriverCron) {
				t.Errorf("the record holds values: %v", hasValues)
			}
			if out := mustAtLogin(t, observeAtLoginStatusCmd); !strings.Contains(out, "The login item is on ("+string(driver)+")") || strings.Contains(out, "second") {
				t.Errorf("status: %s", out)
			}
			// Installing it arms nothing.
			noArmedMarker(t, e.home)

			if out := mustAtLogin(t, observeAtLoginOffCmd); !strings.Contains(out, "The login item is off") {
				t.Errorf("off: %s", out)
			}
			e.wantOff(t)
			if out := mustAtLogin(t, observeAtLoginOffCmd); !strings.Contains(out, "already off") {
				t.Errorf("a second off: %s", out)
			}
		})
	}
}

// An item left on another scheduler goes when on installs on this one.
func TestAtLogin_OnMovesAnItemFromAnotherDriver(t *testing.T) {
	e := newLoginTestEnv(t, watch.DriverCron)
	mustAtLogin(t, observeAtLoginOnCmd)
	e.fake.systemd = true
	mustAtLogin(t, observeAtLoginOnCmd)
	if items := e.items(); !slices.Equal(items, []string{"systemd"}) {
		t.Errorf("login items %v, want the systemd one only", items)
	}
}

// The item's run makes the start itself, so a watcher that can't start fails
// on: neither the root's hook nor a command just before it may have tried
// first and left the run nothing to do.
func TestAtLogin_OnFailsWhenTheWatcherCannotStart(t *testing.T) {
	for _, triedBefore := range []bool{false, true} {
		e := newLoginTestEnv(t, watch.DriverSystemd)
		if err := hostdir.EnsureObserverTree(e.home); err != nil {
			t.Fatal(err)
		}
		m := observerMarker(dispatchTestSessionID, "d-1", "/ws", "/ws/inst", time.Now())
		if err := observe.WriteMarker(hostdir.ObserverWatchedDir(e.home), m); err != nil {
			t.Fatal(err)
		}
		// This process's own folders aren't this home's defaults.
		if err := observe.WriteWatcherFolders(e.home, nil); err != nil {
			t.Fatal(err)
		}
		prev := spawnObserver
		spawnObserver = func(string) error { return errors.New("no process for you") }
		t.Cleanup(func() { spawnObserver = prev })
		e.fake.job = func() int {
			if _, err := runEnsure(t, false); err != nil {
				return 1
			}
			return 0
		}
		if triedBefore {
			if out := runRootHook(t, observeLogCmd); !strings.Contains(out, "no process for you") {
				t.Fatalf("the earlier command printed %q", out)
			}
		}
		if out := runRootHook(t, observeAtLoginOnCmd); out != "" {
			t.Errorf("the hook for on printed %q", out)
		}
		if _, _, err := atLogin(t, observeAtLoginOnCmd); err == nil || !strings.Contains(err.Error(), "isn't installed") {
			t.Errorf("tried before %v: on = %v, want a failure", triedBefore, err)
		}
		e.wantOff(t)
	}
}

// A scheduler that can't be asked is said to be that, not taken for no item.
func TestAtLogin_SaysWhenItCannotTell(t *testing.T) {
	e := newLoginTestEnv(t, watch.DriverCron)
	mustAtLogin(t, observeAtLoginOnCmd)
	e.fake.cronFail = true
	if out := mustAtLogin(t, observeAtLoginStatusCmd); !strings.Contains(out, "can't be told") || strings.Contains(out, "isn't in place") {
		t.Errorf("status with a record: %s", out)
	}
	if err := os.Remove(scheduler.LoginRecordPath(e.home)); err != nil {
		t.Fatal(err)
	}
	if out := mustAtLogin(t, observeAtLoginStatusCmd); !strings.Contains(out, "one may be in place: crontab -l failed") || strings.Contains(out, "is off") {
		t.Errorf("status without a record: %s", out)
	}
	if _, _, err := atLogin(t, observeAtLoginOffCmd); err == nil || !strings.Contains(err.Error(), "can't tell") {
		t.Errorf("off = %v, want it to say it can't tell", err)
	}

	e = newLoginTestEnv(t, watch.DriverSystemd)
	mustAtLogin(t, observeAtLoginOnCmd)
	e.fake.cronFail = true
	if out := mustAtLogin(t, observeAtLoginStatusCmd); !strings.Contains(out, "is on (systemd)") || !strings.Contains(out, "Another login item may be in place: crontab -l failed") {
		t.Errorf("status with a systemd record: %s", out)
	}
}

// noCrontab is a host whose crontab command has gone.
type noCrontab struct{ *loginFake }

func (f noCrontab) Run(ctx context.Context, c scheduler.Command) (scheduler.Result, error) {
	if c.Name == "crontab" {
		return scheduler.Result{}, &exec.Error{Name: c.Name, Err: exec.ErrNotFound}
	}
	return f.loginFake.Run(ctx, c)
}

// A record of a cron item doesn't hold on and off back once the host has no
// crontab command: there is no item to take out.
func TestAtLogin_ACronRecordWithNoCrontabCommand(t *testing.T) {
	for _, next := range []*cobra.Command{observeAtLoginOffCmd, observeAtLoginOnCmd} {
		t.Run(next.Name(), func(t *testing.T) {
			e := newLoginTestEnv(t, watch.DriverCron)
			mustAtLogin(t, observeAtLoginOnCmd)
			e.fake.crontab, e.fake.systemd = "", true
			scheduleRunner = noCrontab{e.fake}
			mustAtLogin(t, next)
			if next == observeAtLoginOffCmd {
				e.wantOff(t)
			} else if items := e.items(); !slices.Equal(items, []string{"systemd"}) {
				t.Errorf("items %v, want the systemd one", items)
			}
		})
	}
}

// Nothing secret in the caller's environment reaches a file on writes.
func TestAtLogin_OnKeepsNoSecret(t *testing.T) {
	for _, driver := range loginDriverNames {
		e := newLoginTestEnv(t, driver)
		mustAtLogin(t, observeAtLoginOnCmd)
		var all strings.Builder
		all.WriteString(e.fake.crontab)
		for _, p := range append(e.keyDirFiles(t), scheduler.LoginSystemdPath(e.home), scheduler.LoginPlistPath(e.home)) {
			data, _ := os.ReadFile(p)
			all.Write(data)
		}
		if strings.Contains(all.String(), plantedToken) || strings.Contains(all.String(), plantedKey) {
			t.Errorf("%s: a secret value was written", driver)
		}
	}
}

func TestAtLogin_AFailedOnLeavesNothing(t *testing.T) {
	for _, driver := range loginDriverNames {
		t.Run(string(driver), func(t *testing.T) {
			e := newLoginTestEnv(t, driver)
			e.fake.runExit = 1
			_, _, err := atLogin(t, observeAtLoginOnCmd)
			if err == nil || !strings.Contains(err.Error(), "isn't installed") {
				t.Fatalf("on = %v, want a failure", err)
			}
			if strings.Contains(err.Error(), "pass") {
				t.Errorf("the error calls the run a pass: %v", err)
			}
			e.wantOff(t)
		})
	}
}

// Refusals on makes itself come before anything changes, an item already in
// place included.
func TestAtLogin_OnRefusesWithoutNiwaOnPath(t *testing.T) {
	e := newLoginTestEnv(t, watch.DriverSystemd)
	mustAtLogin(t, observeAtLoginOnCmd)
	e.environ = []string{"PATH=" + t.TempDir(), "HOME=" + e.home}
	_, _, err := atLogin(t, observeAtLoginOnCmd)
	if err == nil || !strings.Contains(err.Error(), "niwa isn't on PATH") || !strings.Contains(err.Error(), "nothing was installed") {
		t.Fatalf("on = %v", err)
	}
	if items := e.items(); !slices.Equal(items, []string{"systemd"}) || !e.fake.enabled {
		t.Errorf("the item in place changed: %v", items)
	}
}

// A caller in an agent session is refused before any scheduler is asked, and
// a caller niwa can't place is let through: only arming asks for a person.
func TestAtLogin_OnAndOffRefuseAnAgentSession(t *testing.T) {
	e := newLoginTestEnv(t, watch.DriverSystemd)
	mustAtLogin(t, observeAtLoginOnCmd)
	before, err := os.ReadFile(scheduler.LoginRecordPath(e.home))
	if err != nil {
		t.Fatal(err)
	}
	// The real placement, as a dispatched session's caller key gives it.
	observeAtLoginPlace = func() attribution.Attribution { return callerplace.Place("") }
	t.Setenv(config.CallerKeyEnv, strings.Repeat("c", 64))
	for _, cmd := range []*cobra.Command{observeAtLoginOnCmd, observeAtLoginOffCmd} {
		e.fake.calls = nil
		_, _, err := atLogin(t, cmd)
		if err == nil || !strings.Contains(err.Error(), "agent session") || !strings.Contains(err.Error(), "nothing was changed") {
			t.Errorf("%s = %v, want a refusal", cmd.Name(), err)
		}
		if len(e.fake.calls) != 0 {
			t.Errorf("%s asked the scheduler: %v", cmd.Name(), e.fake.calls)
		}
	}
	if after, err := os.ReadFile(scheduler.LoginRecordPath(e.home)); err != nil || !bytes.Equal(before, after) {
		t.Errorf("the record changed: %v", err)
	}
	// status is open to it.
	if out := mustAtLogin(t, observeAtLoginStatusCmd); !strings.Contains(out, "is on") {
		t.Errorf("status: %s", out)
	}

	placeLoginCaller(t, attribution.Attribution{Kind: attribution.Unknown, Evidence: callerplace.EvidenceNoTerminal})
	mustAtLogin(t, observeAtLoginOffCmd)
	e.wantOff(t)
}

// A host the watch schedule's probe refuses is refused with its message.
func TestAtLogin_OnRefusesAHostTheProbeRefuses(t *testing.T) {
	e := newLoginTestEnv(t, watch.DriverSystemd)
	scheduleGOOS = "plan9"
	_, _, probeErr := runSchedule(t, runScheduleInstall)
	_, _, err := atLogin(t, observeAtLoginOnCmd)
	if err == nil || probeErr == nil {
		t.Fatalf("on = %v, install = %v, want both refused", err, probeErr)
	}
	if got, want := strings.TrimPrefix(err.Error(), "niwa observe at-login on: "), strings.TrimPrefix(probeErr.Error(), "niwa watch schedule install: "); got != want {
		t.Errorf("on says %q, install says %q", got, want)
	}
	e.wantOff(t)
}

func TestAtLogin_StatusSaysWhatDoesNotMatch(t *testing.T) {
	e := newLoginTestEnv(t, watch.DriverSystemd)
	mustAtLogin(t, observeAtLoginOnCmd)
	unit, err := os.ReadFile(scheduler.LoginSystemdPath(e.home))
	if err != nil {
		t.Fatal(err)
	}

	// The record with no item.
	if err := os.Remove(scheduler.LoginSystemdPath(e.home)); err != nil {
		t.Fatal(err)
	}
	e.fake.enabled = false
	if out := mustAtLogin(t, observeAtLoginStatusCmd); !strings.Contains(out, "isn't in place") {
		t.Errorf("record without an item: %s", out)
	}
	// The item with no record, then with one that can't be read.
	if err := os.WriteFile(scheduler.LoginSystemdPath(e.home), unit, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(scheduler.LoginRecordPath(e.home)); err != nil {
		t.Fatal(err)
	}
	if out := mustAtLogin(t, observeAtLoginStatusCmd); !strings.Contains(out, "(systemd) is in place with no install record") {
		t.Errorf("item without a record: %s", out)
	}
	if err := os.WriteFile(scheduler.LoginRecordPath(e.home), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out := mustAtLogin(t, observeAtLoginStatusCmd); !strings.Contains(out, "can't be read") {
		t.Errorf("unreadable record: %s", out)
	}
	// off clears both.
	mustAtLogin(t, observeAtLoginOffCmd)
	e.wantOff(t)

	// An unreadable record alone is cleared too.
	if err := os.WriteFile(scheduler.LoginRecordPath(e.home), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out := mustAtLogin(t, observeAtLoginOffCmd); strings.Contains(out, "already off") {
		t.Errorf("off with an unreadable record: %s", out)
	}
	e.wantOff(t)
}

// The watch schedule and the login item on one host: status lists the watch
// schedule only, and neither removal, nor destroying the workspace, reaches
// the other's.
func TestAtLogin_BesideAWatchSchedule(t *testing.T) {
	for _, driver := range loginDriverNames {
		t.Run(string(driver), func(t *testing.T) {
			e := newLoginTestEnv(t, driver)
			id := scheduler.ID(scheduler.IDName("", e.root), scheduler.KeyFor(e.root))
			schedule := func(run func(*cobra.Command, []string) error) string {
				t.Helper()
				out, stderr, err := runSchedule(t, run)
				if err != nil {
					t.Fatalf("%v\n%s", err, stderr)
				}
				return out
			}
			loginStays := func(after string) {
				t.Helper()
				if out := mustAtLogin(t, observeAtLoginStatusCmd); !strings.Contains(out, "The login item is on") {
					t.Errorf("after %s the login item is gone: %s", after, out)
				}
			}
			mustAtLogin(t, observeAtLoginOnCmd)

			// Alone, it is no watch schedule, inside the workspace or out.
			if out := schedule(runScheduleStatus); !strings.Contains(out, "No schedule is installed") {
				t.Errorf("schedule status lists the login item: %s", out)
			}
			chdir(t, e.home)
			if out := schedule(runScheduleStatus); !strings.Contains(out, "No schedules are installed on this host") {
				t.Errorf("host-wide schedule status lists the login item: %s", out)
			}
			chdir(t, e.root)
			if out := schedule(runScheduleRemove); !strings.Contains(out, "No schedule to remove") {
				t.Errorf("schedule remove found the login item: %s", out)
			}

			schedule(runScheduleInstall)
			loginStays("installing the watch schedule")
			out := schedule(runScheduleStatus)
			if !strings.Contains(out, "Schedule "+id) || strings.Contains(out, "at-login") || strings.Contains(out, "Orphan") {
				t.Errorf("schedule status: %s", out)
			}

			// Pause, resume and discard ask no scheduler anything.
			calls := len(e.fake.calls)
			mustPause(t)
			mustResume(t)
			cmd, discarded, _ := newWatchCharCmd()
			err := (&discardRun{cmd: cmd, out: discarded, yes: true}).source(watch.SourceNames()[0])
			if err != nil || !strings.Contains(discarded.String(), "nothing staged from") {
				t.Errorf("discard = %v: %s", err, discarded)
			}
			if made := e.fake.calls[calls:]; len(made) != 0 {
				t.Errorf("pause, resume or discard asked the scheduler: %v", made)
			}
			loginStays("pausing, resuming and discarding")

			schedule(runScheduleRemove)
			loginStays("removing the watch schedule")

			schedule(runScheduleInstall)
			var stdout, stderr bytes.Buffer
			if err := removeWorkspaceSchedule(context.Background(), &stdout, &stderr, e.root); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(stdout.String(), id) {
				t.Errorf("destroy removed no schedule: %s%s", &stdout, &stderr)
			}
			loginStays("destroying the workspace")

			schedule(runScheduleInstall)
			mustAtLogin(t, observeAtLoginOffCmd)
			e.wantOff(t)
			if out := schedule(runScheduleStatus); !strings.Contains(out, "Schedule "+id) {
				t.Errorf("turning the login item off took the watch schedule: %s", out)
			}
		})
	}
}

// runEnsure runs niwa observe ensure as the login item does: the root's hook,
// then the command.
func runEnsure(t *testing.T, recorded bool) (string, error) {
	t.Helper()
	prev := observeEnsureAtLogin
	observeEnsureAtLogin = recorded
	t.Cleanup(func() { observeEnsureAtLogin = prev })
	hook := runRootHook(t, observeEnsureCmd)
	_, stderr, err := runSchedule(t, observeEnsureCmd.RunE)
	return hook + stderr, err
}

func TestObserveEnsure_StartsAMissingWatcherOnce(t *testing.T) {
	home := watchedHome(t)
	out, err := runEnsure(t, false)
	if err != nil || out != observerRestartedLine+"\n" {
		t.Fatalf("ensure = %q, %v, want the one line %q", out, err, observerRestartedLine)
	}
	if n := observerSpawnsFor(home); n != 1 {
		t.Fatalf("the watcher was started %d times, want once", n)
	}
	noArmedMarker(t, home)
}

func TestObserveEnsure_DoesNothingWhenThereIsNothingToDo(t *testing.T) {
	t.Run("nothing watched", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		if out, err := runEnsure(t, false); err != nil || out != "" {
			t.Errorf("ensure = %q, %v", out, err)
		}
		if n := observerSpawnsFor(home); n != 0 {
			t.Errorf("%d watchers were started", n)
		}
	})
	t.Run("a watcher running", func(t *testing.T) {
		home := watchedHome(t)
		release, err := filelock.TryFileLock(hostdir.ObserverLockPath(home), "niwa observe run 1")
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		if out, err := runEnsure(t, false); err != nil || out != "" {
			t.Errorf("ensure = %q, %v", out, err)
		}
		if n := observerSpawnsFor(home); n != 0 {
			t.Errorf("%d watchers were started", n)
		}
	})
}

// The hook's check never fails a command; ensure's own does, since its exit
// status is what the login item's install goes by.
func TestObserveEnsure_FailsWhenTheWatcherCannotStart(t *testing.T) {
	watchedHome(t)
	prev := spawnObserver
	spawnObserver = func(string) error { return errors.New("no process for you") }
	t.Cleanup(func() { spawnObserver = prev })
	_, err := runEnsure(t, false)
	if err == nil || !strings.Contains(err.Error(), "no process for you") {
		t.Fatalf("ensure = %v, want the start's failure", err)
	}
}

func TestObserveEnsure_AtLoginAppliesTheRecordedEnvironment(t *testing.T) {
	home := watchedHome(t)
	bin := filepath.Join(home, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", "/usr/bin:/bin")
	t.Setenv("LANG", "C")
	save := func(values map[string]string) {
		t.Helper()
		rec := scheduler.LoginRecord{Schema: scheduler.LoginRecordSchema, Driver: watch.DriverCron,
			NiwaPath: "/bin/niwa", EnvValues: values, InstalledAt: time.Now()}
		if err := scheduler.SaveLoginRecord(home, rec); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := runEnsure(t, true); !errors.Is(err, scheduler.ErrNoLoginRecord) {
		t.Errorf("with no record: %v", err)
	}
	for name, values := range map[string]map[string]string{
		"a variable the item doesn't keep": {"PATH": bin, "GH_HOST": "example.com"},
		"a secret's name":                  {"PATH": bin, "GH_TOKEN": "x"},
		"a config directory that's gone":   {"PATH": bin, "CLAUDE_CONFIG_DIR": filepath.Join(home, "gone")},
	} {
		save(values)
		if _, err := runEnsure(t, true); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if n := observerSpawnsFor(home); n != 0 {
		t.Fatalf("%d watchers were started by a refused ensure", n)
	}
	if got := os.Getenv("PATH"); got != "/usr/bin:/bin" {
		t.Errorf("a refused record changed PATH to %s", got)
	}

	save(map[string]string{"PATH": bin, "LANG": "C.UTF-8"})
	if _, err := runEnsure(t, true); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("PATH") != bin || os.Getenv("LANG") != "C.UTF-8" {
		t.Errorf("PATH=%s LANG=%s", os.Getenv("PATH"), os.Getenv("LANG"))
	}
	if n := observerSpawnsFor(home); n != 1 {
		t.Errorf("the watcher was started %d times, want once", n)
	}
}
