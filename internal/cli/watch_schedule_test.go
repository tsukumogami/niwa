package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/watch/scheduler"
)

// `niwa watch schedule` against a fake scheduler: every systemctl, crontab
// and gh call goes to schedFake, and a call it doesn't know fails the test.
// The tests mutate package globals, the environment and the working
// directory, so none runs in parallel.

type schedFake struct {
	t        *testing.T
	mu       sync.Mutex
	calls    []string
	started  []scheduler.Command
	systemd  bool
	crontab  string
	hasCron  bool
	cronFail bool
	writes   int
	ghOK     bool
	// loaded is whether the fake launchd has the agent loaded; onLaunchctl
	// runs before each launchctl call is answered.
	loaded      bool
	onLaunchctl func(c scheduler.Command)
	// proof is the outcome the proof pass records; "" records none.
	proof watch.PassOutcome
	home  string
	root  string
	clock *schedClock
}

func (f *schedFake) Run(_ context.Context, c scheduler.Command) (scheduler.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, c.String())
	switch {
	case c.Name == "systemctl" && len(c.Args) >= 2 && c.Args[1] == "show-environment":
		if f.systemd {
			return scheduler.Result{}, nil
		}
		return scheduler.Result{ExitCode: 1}, nil
	case c.Name == "systemctl":
		if !f.systemd {
			f.t.Errorf("systemctl on a cron host: %s", c.String())
		}
		if len(c.Args) >= 2 && c.Args[1] == "start" {
			f.recordProof()
		}
		return scheduler.Result{}, nil
	case c.Name == "launchctl" && len(c.Args) > 0:
		if f.onLaunchctl != nil {
			f.onLaunchctl(c)
		}
		switch c.Args[0] {
		case "bootstrap":
			// RunAtLoad: launchd starts the first pass at load.
			f.loaded = true
			f.recordProof()
			return scheduler.Result{}, nil
		case "bootout":
			if !f.loaded {
				return scheduler.Result{ExitCode: 3, Stderr: []byte("Boot-out failed: 3: No such process\n")}, nil
			}
			f.loaded = false
			return scheduler.Result{}, nil
		case "print":
			if f.loaded {
				return scheduler.Result{}, nil
			}
			return scheduler.Result{ExitCode: 113}, nil
		}
	case c.Name == "crontab" && strings.Join(c.Args, " ") == "-l":
		if f.cronFail {
			return scheduler.Result{ExitCode: 1, Stderr: []byte("crontab: permission denied\n")}, nil
		}
		if !f.hasCron {
			return scheduler.Result{ExitCode: 1, Stderr: []byte("no crontab for tester\n")}, nil
		}
		return scheduler.Result{Stdout: []byte(f.crontab)}, nil
	case c.Name == "crontab" && strings.Join(c.Args, " ") == "-":
		f.crontab, f.hasCron = string(c.Stdin), true
		f.writes++
		return scheduler.Result{}, nil
	case filepath.Base(c.Name) == "gh" && strings.Join(c.Args, " ") == "auth token":
		for _, kv := range c.Env {
			if strings.HasPrefix(kv, "GH_TOKEN=") || strings.HasPrefix(kv, "GITHUB_TOKEN=") {
				f.t.Errorf("gh auth token ran with %s set", strings.SplitN(kv, "=", 2)[0])
			}
		}
		if f.ghOK {
			return scheduler.Result{Stdout: []byte("gho_fromkeyring\n")}, nil
		}
		return scheduler.Result{ExitCode: 1, Stderr: []byte("not logged in\n")}, nil
	}
	f.t.Errorf("unexpected command %s", c.String())
	return scheduler.Result{ExitCode: 127}, nil
}

func (f *schedFake) Start(_ context.Context, c scheduler.Command) error {
	f.mu.Lock()
	f.started = append(f.started, c)
	f.mu.Unlock()
	f.recordProof()
	return nil
}

func (f *schedFake) recordProof() {
	if f.proof == "" {
		return
	}
	st := watch.PassStatus{LastStart: f.clock.Now(), LastEnd: f.clock.Now(), Outcome: f.proof, Scheduled: true}
	if f.proof == watch.OutcomeFailed {
		st.Error = "preflight: claude moved"
	}
	if err := watch.SavePassStatus(f.home, f.root, st); err != nil {
		f.t.Fatal(err)
	}
}

type schedClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *schedClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *schedClock) Sleep(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

type schedTestEnv struct {
	home, root, bin string
	fake            *schedFake
	environ         []string
}

const (
	plantedToken = "ghp_plantedtokenvalue"
	plantedKey   = "plantedkeyvalue"
)

func newScheduleTestEnv(t *testing.T) *schedTestEnv {
	t.Helper()
	root, home := setupWatchCharEnv(t)
	e := &schedTestEnv{home: home, root: root}
	writeTestFile(t, filepath.Join(home, "xdg", "niwa", "config.toml"), "[global]\nwatch_sandbox = \"required\"\n")
	if err := os.Chmod(filepath.Join(home, "xdg"), 0o700); err != nil {
		t.Fatal(err)
	}
	e.bin = filepath.Join(home, "bin")
	if err := os.MkdirAll(e.bin, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range scheduledBinaries {
		writeExec(t, filepath.Join(e.bin, name), "#!/bin/sh\nexit 0\n")
	}
	e.environ = []string{
		"PATH=" + e.bin + ":relative/dir",
		"HOME=" + home,
		"LANG=C.UTF-8",
		"XDG_CONFIG_HOME=" + filepath.Join(home, "xdg"),
		"GH_TOKEN=" + plantedToken,
		"MY_SERVICE_KEY=" + plantedKey,
	}
	e.fake = &schedFake{t: t, ghOK: true, proof: watch.OutcomeWaiting, home: home, root: root,
		clock: &schedClock{now: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}}

	prev := []any{scheduleRunner, scheduleClock, scheduleGOOS, scheduleEnviron, scheduleUser,
		scheduleEvery, scheduleDryRun, scheduleAllowUncontained, scheduleAllowEndpoints, scheduleStatusJSON, scheduleLockWait}
	t.Cleanup(func() {
		scheduleRunner = prev[0].(scheduler.Runner)
		scheduleClock = prev[1].(scheduler.Clock)
		scheduleGOOS = prev[2].(string)
		scheduleEnviron = prev[3].(func() []string)
		scheduleUser = prev[4].(func() string)
		scheduleEvery = prev[5].(time.Duration)
		scheduleDryRun = prev[6].(bool)
		scheduleAllowUncontained = prev[7].(bool)
		scheduleAllowEndpoints = prev[8].(bool)
		scheduleStatusJSON = prev[9].(bool)
		scheduleLockWait = prev[10].(time.Duration)
	})
	scheduleRunner = e.fake
	scheduleClock = e.fake.clock
	scheduleGOOS = "linux"
	scheduleEnviron = func() []string { return e.environ }
	scheduleUser = func() string { return "tester" }
	scheduleEvery = scheduler.DefaultInterval
	scheduleDryRun, scheduleAllowUncontained, scheduleAllowEndpoints, scheduleStatusJSON = false, false, false, false
	scheduleLockWait = 0
	chdir(t, root)
	return e
}

func runSchedule(t *testing.T, run func(*cobra.Command, []string) error, args ...string) (string, string, error) {
	t.Helper()
	cmd, stdout, stderr := newWatchCharCmd()
	err := run(cmd, args)
	return stdout.String(), stderr.String(), err
}

// keyDirFiles lists every file under ~/.niwa/<key>.
func (e *schedTestEnv) keyDirFiles(t *testing.T) []string {
	t.Helper()
	var out []string
	_ = filepath.WalkDir(filepath.Join(e.home, ".niwa"), func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			out = append(out, p)
		}
		return nil
	})
	return out
}

func TestScheduleInstall_MacOSDryRunChangesNothing(t *testing.T) {
	e := newScheduleTestEnv(t)
	scheduleGOOS = "darwin"
	scheduleDryRun = true
	out, _, err := runSchedule(t, runScheduleInstall)
	if err != nil {
		t.Fatal(err)
	}
	id := scheduler.ID(scheduler.IDName("", e.root), scheduler.KeyFor(e.root))
	plist := scheduler.LaunchdPlistPath(e.home, id)
	for _, want := range []string{"Dry run", "driver: launchd", "Would write " + plist + " (mode 0644)", "<key>RunAtLoad</key>",
		"launchctl bootstrap gui/" + fmt.Sprint(os.Getuid()) + " " + plist, scheduler.LogPath(e.home, scheduler.KeyFor(e.root))} {
		if !strings.Contains(out, want) {
			t.Errorf("dry run doesn't print %q:\n%s", want, out)
		}
	}
	for _, c := range e.fake.calls {
		if strings.HasPrefix(c, "launchctl") {
			t.Errorf("dry run ran %s", c)
		}
	}
	if files := e.keyDirFiles(t); len(files) != 0 {
		t.Errorf("wrote %v", files)
	}
	if _, err := os.Stat(filepath.Join(e.home, "Library")); err == nil {
		t.Error("dry run created the agent directory")
	}
}

// TestScheduleLaunchd_InstallStatusRemove runs install, status and remove on
// the launchd driver against the fake launchctl.
func TestScheduleLaunchd_InstallStatusRemove(t *testing.T) {
	e := newScheduleTestEnv(t)
	scheduleGOOS = "darwin"
	e.fake.proof = watch.OutcomeOK
	out, stderr, err := runSchedule(t, runScheduleInstall)
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	key := scheduler.KeyFor(e.root)
	id := scheduler.ID(scheduler.IDName("", e.root), key)
	log := scheduler.LogPath(e.home, key)
	if !strings.Contains(out, "The first pass completed") || !strings.Contains(out, "Output: "+log) {
		t.Errorf("output:\n%s", out)
	}
	if !e.fake.loaded {
		t.Error("the agent isn't loaded after install")
	}
	plist, err := os.ReadFile(scheduler.LaunchdPlistPath(e.home, id))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(plist), plantedToken) || strings.Contains(string(plist), plantedKey) {
		t.Error("the plist carries a secret value")
	}
	if info, err := os.Stat(log); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("watch.log: %v", err)
	}
	rec, err := watch.LoadScheduleRecordForKey(e.home, key)
	if err != nil || rec.Driver != watch.DriverLaunchd || len(rec.EnvValues) != 0 {
		t.Errorf("record %+v %v", rec, err)
	}

	scheduleStatusJSON = true
	out, _, err = runSchedule(t, runScheduleStatus)
	if err != nil {
		t.Fatal(err)
	}
	var doc clidoc.WatchScheduleStatus
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(doc.Schedules) != 1 || len(doc.Orphans) != 0 {
		t.Fatalf("doc %+v", doc)
	}
	if s := doc.Schedules[0]; s.Driver != "launchd" || !s.Installed || !s.Armed || s.Log != log {
		t.Errorf("row %+v", s)
	}
	scheduleStatusJSON = false

	e.fake.calls = nil
	locked := false
	e.fake.onLaunchctl = func(c scheduler.Command) {
		if c.Args[0] == "bootout" {
			locked = passLockHeld(t, e.home, e.root)
		}
	}
	if _, stderr, err := runSchedule(t, runScheduleRemove); err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	if !locked {
		t.Error("remove booted the agent out without the pass lock")
	}
	if e.fake.loaded {
		t.Error("the agent is still loaded after remove")
	}
	if _, err := os.Lstat(scheduler.LaunchdPlistPath(e.home, id)); !os.IsNotExist(err) {
		t.Error("the plist survived remove")
	}
	for _, p := range scheduler.RecordFiles(e.home, key) {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Errorf("%s survived remove", p)
		}
	}
}

// passLockHeld reports whether something holds root's pass lock: a second
// lock from this process fails on a held flock the way another process's
// does.
func passLockHeld(t *testing.T, home, root string) bool {
	t.Helper()
	release, err := watch.TakePassLock(home, root, os.Getpid(), time.Now())
	if err != nil {
		return true
	}
	release()
	return false
}

// hookClock runs onSleep on every Sleep, so a test can end a pass while
// install waits for the lock.
type hookClock struct {
	*schedClock
	onSleep func()
}

func (c *hookClock) Sleep(d time.Duration) {
	if c.onSleep != nil {
		c.onSleep()
	}
	c.schedClock.Sleep(d)
}

// TestScheduleLaunchd_ReinstallOrder replaces a loaded agent while a pass
// holds the lock: install waits for it, boots the old agent out with the
// lock held, releases it, and only then bootstraps the new agent, whose
// RunAtLoad proof pass then finds the lock free.
func TestScheduleLaunchd_ReinstallOrder(t *testing.T) {
	e := newScheduleTestEnv(t)
	scheduleGOOS = "darwin"
	if _, _, err := runSchedule(t, runScheduleInstall); err != nil {
		t.Fatal(err)
	}
	release, err := watch.TakePassLock(e.home, e.root, 4242, time.Now())
	if err != nil {
		t.Skipf("no pass lock here: %v", err)
	}
	var events []string
	clock := &hookClock{schedClock: e.fake.clock, onSleep: func() {
		if release != nil {
			release()
			release = nil
			events = append(events, "pass ended")
		}
	}}
	scheduleClock = clock
	t.Cleanup(func() {
		if release != nil {
			release()
		}
	})
	e.fake.onLaunchctl = func(c scheduler.Command) {
		switch c.Args[0] {
		case "bootout", "bootstrap":
			state := "free"
			if passLockHeld(t, e.home, e.root) {
				state = "held"
			}
			events = append(events, c.Args[0]+" lock "+state)
		}
	}
	scheduleEvery = 10 * time.Minute
	if _, stderr, err := runSchedule(t, runScheduleInstall); err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	if got := strings.Join(events, ", "); got != "pass ended, bootout lock held, bootstrap lock free" {
		t.Errorf("events %q", got)
	}
	if !e.fake.loaded {
		t.Error("the new agent isn't loaded")
	}
	id := scheduler.ID(scheduler.IDName("", e.root), scheduler.KeyFor(e.root))
	plist, _ := os.ReadFile(scheduler.LaunchdPlistPath(e.home, id))
	if !strings.Contains(string(plist), "<integer>600</integer>") {
		t.Errorf("plist after re-install:\n%s", plist)
	}
}

func TestScheduleLaunchd_FailedProofBootsOut(t *testing.T) {
	e := newScheduleTestEnv(t)
	scheduleGOOS = "darwin"
	e.fake.proof = watch.OutcomeFailed
	_, _, err := runSchedule(t, runScheduleInstall)
	if err == nil || !strings.Contains(err.Error(), "claude moved") {
		t.Fatalf("err %v", err)
	}
	if e.fake.loaded {
		t.Error("the agent is still loaded after a failed proof")
	}
	if files := e.keyDirFiles(t); len(files) != 0 {
		t.Errorf("left %v", files)
	}
	agents, _ := os.ReadDir(filepath.Join(e.home, "Library", "LaunchAgents"))
	if len(agents) != 0 {
		t.Errorf("left agents %v", agents)
	}
}

// TestScheduleLaunchd_LockTimeoutSaysStillLoaded: on launchd a remove whose
// lock wait runs out leaves the agent loaded, and says so.
func TestScheduleLaunchd_LockTimeoutSaysStillLoaded(t *testing.T) {
	e := newScheduleTestEnv(t)
	scheduleGOOS = "darwin"
	if _, _, err := runSchedule(t, runScheduleInstall); err != nil {
		t.Fatal(err)
	}
	holdPassLock(t, e.root, time.Now())
	_, _, err := runSchedule(t, runScheduleRemove)
	if err == nil || !strings.Contains(err.Error(), "still running") || !strings.Contains(err.Error(), "still loaded") {
		t.Fatalf("err %v", err)
	}
	if !e.fake.loaded {
		t.Error("remove booted the agent out without the lock")
	}
}

func TestScheduleInstall_DryRunChangesNothing(t *testing.T) {
	for _, systemd := range []bool{false, true} {
		t.Run(fmt.Sprintf("systemd=%v", systemd), func(t *testing.T) {
			e := newScheduleTestEnv(t)
			e.fake.systemd = systemd
			scheduleDryRun = true
			out, _, err := runSchedule(t, runScheduleInstall)
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{"Dry run", "watch-schedule.json", "Would run, in order:"} {
				if !strings.Contains(out, want) {
					t.Errorf("dry run doesn't print %q:\n%s", want, out)
				}
			}
			if systemd && !strings.Contains(out, "ExecStart=") {
				t.Errorf("dry run doesn't print the unit:\n%s", out)
			}
			if !systemd && !strings.Contains(out, "# niwa watch schedule ") {
				t.Errorf("dry run doesn't print the block:\n%s", out)
			}
			if files := e.keyDirFiles(t); len(files) != 0 {
				t.Errorf("wrote %v", files)
			}
			if e.fake.writes != 0 || len(e.fake.started) != 0 {
				t.Error("dry run wrote the crontab or started a pass")
			}
			if _, err := os.Stat(filepath.Join(e.home, ".config", "systemd")); err == nil {
				t.Error("dry run created the unit directory")
			}
			for _, c := range e.fake.calls {
				if strings.Contains(c, "daemon-reload") || strings.Contains(c, "enable") || strings.Contains(c, "start") {
					t.Errorf("dry run ran %s", c)
				}
			}
		})
	}
}

func TestScheduleInstall_CronWaitingArmsAndCarriesNoSecret(t *testing.T) {
	e := newScheduleTestEnv(t)
	e.fake.crontab, e.fake.hasCron = "MAILTO=me\n", true
	out, stderr, err := runSchedule(t, runScheduleInstall)
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	if !strings.Contains(out, "reviews start once Claude Code is open") {
		t.Errorf("no waiting line:\n%s", out)
	}
	if !strings.Contains(stderr, "dropped PATH entry relative/dir") {
		t.Errorf("didn't say it dropped the relative PATH entry:\n%s", stderr)
	}
	if !strings.HasPrefix(e.fake.crontab, "MAILTO=me\n# niwa watch schedule ") {
		t.Errorf("crontab:\n%s", e.fake.crontab)
	}
	key := scheduler.KeyFor(e.root)
	rec, err := watch.LoadScheduleRecordForKey(e.home, key)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Driver != watch.DriverCron || rec.IntervalSeconds != 300 || rec.EnvValues["PATH"] != e.bin || rec.AllowUncontained || rec.AllowEndpoints {
		t.Errorf("record %+v", rec)
	}
	recPath := watch.ScheduleRecordPath(e.home, e.root)
	data, _ := os.ReadFile(recPath)
	for _, secret := range []string{plantedToken, plantedKey, "gho_fromkeyring"} {
		for what, text := range map[string]string{"crontab": e.fake.crontab, "record": string(data), "output": out + stderr} {
			if strings.Contains(text, secret) {
				t.Errorf("the %s carries a secret value", what)
			}
		}
	}
	for path, mode := range map[string]os.FileMode{recPath: 0o600, scheduler.LogPath(e.home, key): 0o600, filepath.Dir(recPath): 0o700} {
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != mode {
			t.Errorf("%s: %v, want mode %o", path, err, mode)
		}
	}
	if len(e.fake.started) != 1 || e.fake.started[0].Args[0] != "-i" {
		t.Errorf("proof %+v", e.fake.started)
	}
	if !strings.Contains(e.fake.started[0].String(), "watch --once --scheduled") {
		t.Errorf("proof doesn't run the crontab line: %s", e.fake.started[0].String())
	}
}

func TestScheduleInstall_SystemdOK(t *testing.T) {
	e := newScheduleTestEnv(t)
	e.fake.systemd = true
	e.fake.proof = watch.OutcomeOK
	out, _, err := runSchedule(t, runScheduleInstall)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "The first pass completed") {
		t.Errorf("output:\n%s", out)
	}
	calls := strings.Join(e.fake.calls, "\n")
	reload := strings.Index(calls, "daemon-reload")
	start := strings.Index(calls, "start --no-block")
	enable := strings.Index(calls, "enable --now")
	if reload < 0 || start < reload || enable < start {
		t.Errorf("order:\n%s", calls)
	}
	id := scheduler.ID(scheduler.IDName("", e.root), scheduler.KeyFor(e.root))
	svc, err := os.ReadFile(scheduler.SystemdServicePath(e.home, id))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(svc), plantedToken) || strings.Contains(string(svc), plantedKey) {
		t.Error("the unit carries a secret value")
	}
	rec, err := watch.LoadScheduleRecordForKey(e.home, scheduler.KeyFor(e.root))
	if err != nil || len(rec.EnvValues) != 0 {
		t.Errorf("systemd record keeps values: %v %v", rec, err)
	}
}

func TestScheduleInstall_FailedProofRollsBack(t *testing.T) {
	for _, systemd := range []bool{false, true} {
		t.Run(fmt.Sprintf("systemd=%v", systemd), func(t *testing.T) {
			e := newScheduleTestEnv(t)
			e.fake.systemd = systemd
			e.fake.proof = watch.OutcomeFailed
			_, _, err := runSchedule(t, runScheduleInstall)
			if err == nil || !strings.Contains(err.Error(), "claude moved") {
				t.Fatalf("err %v", err)
			}
			if files := e.keyDirFiles(t); len(files) != 0 {
				t.Errorf("left %v", files)
			}
			if e.fake.writes != 0 {
				t.Error("wrote the crontab")
			}
			units, _ := os.ReadDir(scheduler.SystemdUnitDir(e.home))
			if len(units) != 0 {
				t.Errorf("left units %v", units)
			}
		})
	}
}

func TestScheduleInstall_NoVerdictArms(t *testing.T) {
	e := newScheduleTestEnv(t)
	e.fake.proof = ""
	out, _, err := runSchedule(t, runScheduleInstall)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "first verdict will show") || e.fake.writes != 1 {
		t.Errorf("output %s, writes %d", out, e.fake.writes)
	}
}

// TestScheduleInstall_FirstPassByCaller: on cron the first pass is install's
// own child, so install says why it doesn't run one for an agent session, and
// arms at once. A person, and systemd and launchd whoever installs, get the pass
// as before.
func TestScheduleInstall_FirstPassByCaller(t *testing.T) {
	agent := callerplace.Found{Terminal: true, Agent: attribution.Attribution{Kind: attribution.Agent, Evidence: "CLAUDECODE is set"}}
	for _, tc := range []struct {
		name    string
		driver  watch.ScheduleDriver
		caller  callerplace.Found
		skipped bool
	}{
		{"cron, agent", watch.DriverCron, agent, true},
		{"cron, person", watch.DriverCron, callerplace.Found{Terminal: true}, false},
		{"cron, no terminal", watch.DriverCron, callerplace.Found{}, false},
		{"systemd, agent", watch.DriverSystemd, agent, false},
		{"systemd, person", watch.DriverSystemd, callerplace.Found{Terminal: true}, false},
		{"launchd, agent", watch.DriverLaunchd, agent, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newScheduleTestEnv(t)
			e.fake.systemd = tc.driver == watch.DriverSystemd
			if tc.driver == watch.DriverLaunchd {
				scheduleGOOS = "darwin"
			}
			e.fake.proof = watch.OutcomeOK
			prev := watchCaller
			watchCaller = func(string) callerplace.Found { return tc.caller }
			t.Cleanup(func() { watchCaller = prev })
			before := e.fake.clock.Now()
			out, _, err := runSchedule(t, runScheduleInstall)
			if err != nil {
				t.Fatal(err)
			}
			requireAll(t, out, "Installed schedule ")
			calls := strings.Join(e.fake.calls, "\n")
			if armed := e.fake.writes == 1 || strings.Contains(calls, "enable --now") || e.fake.loaded; !armed {
				t.Errorf("not armed:\n%s", calls)
			}
			ran := len(e.fake.started) == 1 || strings.Contains(calls, "start --no-block") || e.fake.loaded
			if ran == tc.skipped {
				t.Errorf("first pass ran = %v:\n%s", ran, calls)
			}
			if tc.skipped {
				requireAll(t, out, "Not running the first pass: this runs in an agent session (CLAUDECODE is set)", "from a plain terminal", "set up without a first pass")
				if strings.Contains(out, "waiting up to") || !e.fake.clock.Now().Equal(before) {
					t.Errorf("install waited:\n%s", out)
				}
				return
			}
			requireAll(t, out, "Running the first pass (waiting up to", "The first pass completed")
			if strings.Contains(out, "agent session") {
				t.Errorf("names an agent session:\n%s", out)
			}
		})
	}
}

func TestScheduleInstall_Refusals(t *testing.T) {
	cases := []struct {
		name  string
		setup func(e *schedTestEnv)
		want  string
	}{
		{"no token", func(e *schedTestEnv) { e.fake.ghOK = false }, "gh auth login"},
		{"sandbox off", func(e *schedTestEnv) {
			writeTestFile(t, filepath.Join(e.home, "xdg", "niwa", "config.toml"), "[global]\nwatch_sandbox = \"off\"\n")
		}, "niwa config unset watch-sandbox"},
		{"sandbox off with the flag", func(e *schedTestEnv) {
			writeTestFile(t, filepath.Join(e.home, "xdg", "niwa", "config.toml"), "[global]\nwatch_sandbox = \"off\"\n")
			scheduleAllowUncontained = true
		}, "niwa config unset watch-sandbox"},
		{"proxy", func(e *schedTestEnv) { e.environ = append(e.environ, "HTTPS_PROXY=http://proxy.example:3128") }, "--allow-endpoints"},
		{"api host", func(e *schedTestEnv) { e.environ = append(e.environ, "GH_HOST=ghe.example.com") }, "--allow-endpoints"},
		{"proxy password", func(e *schedTestEnv) {
			e.environ = append(e.environ, "HTTPS_PROXY=http://me:hunter2pass@proxy.example:3128")
			scheduleAllowEndpoints = true
		}, "must not carry a user or password"},
		{"invisible character in PATH", func(e *schedTestEnv) { e.environ[0] += ":/opt/a\u202eb" },
			"PATH entry 3 (/opt/a<U+202E>b) holds a format or separator character (U+202E); rename the directory or take the entry off PATH, then install again"},
		{"cron interval", func(e *schedTestEnv) { scheduleEvery = 7 * time.Minute }, "6m"},
		{"too short", func(e *schedTestEnv) { e.fake.systemd = true; scheduleEvery = time.Minute }, "2m"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newScheduleTestEnv(t)
			c.setup(e)
			out, stderr, err := runSchedule(t, runScheduleInstall)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err %v, want it to name %q", err, c.want)
			}
			if strings.Contains(err.Error()+out+stderr, "hunter2pass") {
				t.Error("the refusal printed the proxy password")
			}
			if files := e.keyDirFiles(t); len(files) != 0 {
				t.Errorf("wrote %v", files)
			}
			if e.fake.writes != 0 || len(e.fake.started) != 0 {
				t.Error("a refusal wrote the crontab or ran a pass")
			}
		})
	}
}

// TestScheduleInstall_DroppedEntriesSayWhy: each dropped PATH entry's line
// carries the reason it failed, and when the drop leaves a binary
// unresolvable the refusal names the dropped entry that held it.
func TestScheduleInstall_DroppedEntriesSayWhy(t *testing.T) {
	e := newScheduleTestEnv(t)
	shared := filepath.Join(e.home, "shared-bin")
	if err := os.Mkdir(shared, 0o755); err != nil {
		t.Fatal(err)
	}
	writeExec(t, filepath.Join(shared, "claude"), "#!/bin/sh\nexit 0\n")
	if err := os.Chmod(shared, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(e.bin, "claude")); err != nil {
		t.Fatal(err)
	}
	e.environ[0] = "PATH=" + e.bin + ":relative/dir:" + shared

	_, stderr, err := runSchedule(t, runScheduleInstall)
	for _, want := range []string{
		"dropped PATH entry relative/dir: is not an absolute path\n",
		"dropped PATH entry " + shared + ": is world-writable (mode drwxrwxrwx)",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr doesn't say %q:\n%s", want, stderr)
		}
	}
	want := "claude isn't on PATH after dropping " + shared + ", which held it: that entry is world-writable"
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("err %v, want it to say %q", err, want)
	}
	if files := e.keyDirFiles(t); len(files) != 0 {
		t.Errorf("wrote %v", files)
	}
}

func TestScheduleInstall_FlagsAreRecorded(t *testing.T) {
	e := newScheduleTestEnv(t)
	e.environ = append(e.environ, "HTTPS_PROXY=http://proxy.example:3128")
	scheduleAllowUncontained, scheduleAllowEndpoints = true, true
	if _, _, err := runSchedule(t, runScheduleInstall); err != nil {
		t.Fatal(err)
	}
	rec, err := watch.LoadScheduleRecordForKey(e.home, scheduler.KeyFor(e.root))
	if err != nil || !rec.AllowUncontained || !rec.AllowEndpoints {
		t.Errorf("record %+v %v", rec, err)
	}
}

// TestScheduleInstall_ReinstallDisarmsFirst replaces a cron schedule: the old
// block goes before the new proof runs, and the pass lock is free by then.
func TestScheduleInstall_ReinstallDisarmsFirst(t *testing.T) {
	e := newScheduleTestEnv(t)
	if _, _, err := runSchedule(t, runScheduleInstall); err != nil {
		t.Fatal(err)
	}
	e.fake.calls = nil
	var crontabAtProof string
	lockFreeAtProof := false
	e.fake.proof = ""
	runner := &proofSpy{schedFake: e.fake, onStart: func() {
		crontabAtProof = e.fake.crontab
		release, err := watch.TakePassLock(e.home, e.root, os.Getpid(), time.Now())
		if err == nil {
			lockFreeAtProof = true
			release()
		}
	}}
	scheduleRunner = runner
	scheduleEvery = 10 * time.Minute
	if _, _, err := runSchedule(t, runScheduleInstall); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(crontabAtProof, "niwa watch schedule") {
		t.Errorf("the old block was still armed at the proof:\n%s", crontabAtProof)
	}
	if !lockFreeAtProof {
		t.Error("the pass lock was held at the proof")
	}
	if !strings.Contains(e.fake.crontab, "*/10 ") || strings.Count(e.fake.crontab, "begin") != 1 {
		t.Errorf("crontab after re-install:\n%s", e.fake.crontab)
	}
}

type proofSpy struct {
	*schedFake
	onStart func()
}

func (p *proofSpy) Start(ctx context.Context, c scheduler.Command) error {
	p.onStart()
	return p.schedFake.Start(ctx, c)
}

func TestScheduleStatusAndRemove(t *testing.T) {
	e := newScheduleTestEnv(t)
	e.fake.crontab, e.fake.hasCron = "MAILTO=me\n", true
	if _, _, err := runSchedule(t, runScheduleInstall); err != nil {
		t.Fatal(err)
	}
	key := scheduler.KeyFor(e.root)
	id := scheduler.ID(scheduler.IDName("", e.root), key)

	scheduleStatusJSON = true
	out, _, err := runSchedule(t, runScheduleStatus)
	if err != nil {
		t.Fatal(err)
	}
	var doc clidoc.WatchScheduleStatus
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if doc.Schema != clidoc.KindWatchScheduleStatus || len(doc.Schedules) != 1 {
		t.Fatalf("doc %+v", doc)
	}
	s := doc.Schedules[0]
	if s.ID != id || !s.Armed || s.Driver != "cron" || s.LastPass == nil || s.LastPass.Outcome != "waiting" || s.Log != scheduler.LogPath(e.home, key) {
		t.Errorf("row %+v", s)
	}
	scheduleStatusJSON = false
	out, _, _ = runSchedule(t, runScheduleStatus)
	if !strings.Contains(out, "Schedule "+id) || !strings.Contains(out, "armed") {
		t.Errorf("status:\n%s", out)
	}

	// A planted symlink at watch.log.1 is neither followed nor deleted.
	victim := filepath.Join(t.TempDir(), "victim")
	writeTestFile(t, victim, "keep")
	old := filepath.Join(scheduler.KeyDir(e.home, key), scheduler.OldLogName)
	if err := os.Symlink(victim, old); err != nil {
		t.Fatal(err)
	}
	out, stderr, err := runSchedule(t, runScheduleRemove)
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	if !strings.Contains(out, "Removed schedule "+id) || !strings.Contains(stderr, "left") {
		t.Errorf("out %s err %s", out, stderr)
	}
	if e.fake.crontab != "MAILTO=me\n" {
		t.Errorf("crontab after remove %q", e.fake.crontab)
	}
	if data, _ := os.ReadFile(victim); string(data) != "keep" {
		t.Error("followed the symlink")
	}
	if _, err := os.Lstat(old); err != nil {
		t.Error("deleted the symlink")
	}
	for _, p := range scheduler.RecordFiles(e.home, key)[:3] {
		if p == old {
			continue
		}
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Errorf("%s survived remove", p)
		}
	}
	if _, err := os.Stat(scheduler.CrontabBackupPath(e.home, key)); err != nil {
		t.Error("remove deleted crontab.bak")
	}
}

func TestScheduleRemove_LockTimeoutLeavesItDisarmed(t *testing.T) {
	e := newScheduleTestEnv(t)
	if _, _, err := runSchedule(t, runScheduleInstall); err != nil {
		t.Fatal(err)
	}
	holdPassLock(t, e.root, time.Now())
	_, _, err := runSchedule(t, runScheduleRemove)
	if err == nil || !strings.Contains(err.Error(), "still running") || !strings.Contains(err.Error(), "disarmed") {
		t.Fatalf("err %v", err)
	}
	if strings.Contains(e.fake.crontab, "niwa watch schedule") {
		t.Error("the block survived a timed-out remove")
	}
	if _, err := watch.LoadScheduleRecordForKey(e.home, scheduler.KeyFor(e.root)); err != nil {
		t.Errorf("the record went without the lock: %v", err)
	}
}

// TestScheduleRemove_TamperedRecord points the record's root and id at
// somewhere else: remove computes its paths from the key it was found under,
// and deletes nothing outside niwa's own.
func TestScheduleRemove_TamperedRecord(t *testing.T) {
	e := newScheduleTestEnv(t)
	e.fake.systemd = true
	e.fake.proof = watch.OutcomeOK
	if _, _, err := runSchedule(t, runScheduleInstall); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "important")
	writeTestFile(t, outside, "keep")
	key := scheduler.KeyFor(e.root)
	rec, _ := watch.LoadScheduleRecordForKey(e.home, key)
	rec.WrotePaths = append(rec.WrotePaths, outside)
	rec.NiwaPath = outside
	if err := watch.SaveScheduleRecord(e.home, e.root, *rec); err != nil {
		t.Fatal(err)
	}
	scheduleRunner = e.fake
	if _, _, err := runSchedule(t, runScheduleRemove); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(outside); string(data) != "keep" {
		t.Error("remove deleted a path the record named")
	}
	if _, err := os.Stat(scheduler.SystemdTimerPath(e.home, rec.ID)); !os.IsNotExist(err) {
		t.Error("the timer survived")
	}
}

func TestScheduleRemove_RefusesBadID(t *testing.T) {
	newScheduleTestEnv(t)
	for _, id := range []string{"../../etc", "UPPER", strings.Repeat("a", 50)} {
		if _, _, err := runSchedule(t, runScheduleRemove, id); err == nil {
			t.Errorf("accepted %q", id)
		}
	}
}

func TestScheduleRemove_OrphanUnit(t *testing.T) {
	e := newScheduleTestEnv(t)
	e.fake.systemd = true
	e.fake.proof = watch.OutcomeOK
	if _, _, err := runSchedule(t, runScheduleInstall); err != nil {
		t.Fatal(err)
	}
	key := scheduler.KeyFor(e.root)
	id := scheduler.ID(scheduler.IDName("", e.root), key)
	if err := os.Remove(watch.ScheduleRecordPath(e.home, e.root)); err != nil {
		t.Fatal(err)
	}
	chdir(t, e.home)
	scheduleStatusJSON = true
	out, _, _ := runSchedule(t, runScheduleStatus)
	if !strings.Contains(out, `"orphans":[{"id":`) || !strings.Contains(out, id) {
		t.Errorf("status doesn't list the orphan:\n%s", out)
	}
	if _, _, err := runSchedule(t, runScheduleRemove, id); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(scheduler.SystemdServicePath(e.home, id)); !os.IsNotExist(err) {
		t.Error("the orphan unit survived")
	}
}

// TestRemoveWorkspaceSchedule_LaunchdOrphan: destroy removes a launchd agent
// this workspace left without a record, found by the plist path its id names.
func TestRemoveWorkspaceSchedule_LaunchdOrphan(t *testing.T) {
	e := newScheduleTestEnv(t)
	scheduleGOOS = "darwin"
	if _, _, err := runSchedule(t, runScheduleInstall); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(watch.ScheduleRecordPath(e.home, e.root)); err != nil {
		t.Fatal(err)
	}
	var out, errOut strings.Builder
	if err := removeWorkspaceSchedule(context.Background(), &out, &errOut, e.root); err != nil {
		t.Fatalf("%v\n%s", err, errOut.String())
	}
	id := scheduler.ID(scheduler.IDName("", e.root), scheduler.KeyFor(e.root))
	if _, err := os.Lstat(scheduler.LaunchdPlistPath(e.home, id)); !os.IsNotExist(err) {
		t.Error("the orphan plist survived destroy")
	}
	if e.fake.loaded {
		t.Error("the orphan agent is still loaded")
	}
}

// TestRemoveWorkspaceSchedule_NoHome: destroy says it skipped the schedule
// removal when the home directory can't be resolved, and carries on.
func TestRemoveWorkspaceSchedule_NoHome(t *testing.T) {
	e := newScheduleTestEnv(t)
	prev := watchUserHomeDir
	watchUserHomeDir = func() (string, error) { return "", errors.New("$HOME is not defined") }
	t.Cleanup(func() { watchUserHomeDir = prev })
	var out, errOut strings.Builder
	if err := removeWorkspaceSchedule(context.Background(), &out, &errOut, e.root); err != nil {
		t.Fatalf("err %v, want destroy to carry on", err)
	}
	if got := errOut.String(); strings.Count(got, "\n") != 1 || !strings.Contains(got, "skipped removing") || !strings.Contains(got, "$HOME is not defined") {
		t.Errorf("stderr %q", got)
	}
}

func TestRemoveWorkspaceSchedule(t *testing.T) {
	e := newScheduleTestEnv(t)
	if err := removeWorkspaceSchedule(context.Background(), os.Stdout, os.Stderr, e.root); err != nil {
		t.Fatalf("no schedule: %v", err)
	}
	if len(e.fake.calls) > 1 {
		t.Errorf("no schedule ran %v", e.fake.calls)
	}
	if _, _, err := runSchedule(t, runScheduleInstall); err != nil {
		t.Fatal(err)
	}
	holdPassLock(t, e.root, time.Now())
	err := removeWorkspaceSchedule(context.Background(), os.Stdout, os.Stderr, e.root)
	var lt *scheduler.LockTimeoutError
	if err == nil || !errors.As(err, &lt) && !strings.Contains(err.Error(), "still running") {
		t.Errorf("err %v, want the lock timeout", err)
	}
}
