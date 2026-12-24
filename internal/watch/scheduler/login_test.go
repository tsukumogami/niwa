package scheduler

import (
	"context"
	"encoding/xml"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/watch"
)

// replaceBlock is replaceBlockBetween for a schedule id's own markers.
func replaceBlock(content, id, newBlock string) (string, error) {
	return replaceBlockBetween(content, CronBeginMarker(id), CronEndMarker(id), newBlock)
}

func testLoginSpec(t *testing.T) Spec {
	t.Helper()
	return LoginSpec(t.TempDir(), "/usr/local/bin/niwa", []EnvVar{
		{Name: "PATH", Value: "/usr/local/bin:/usr/bin"},
		{Name: "LANG", Value: "C.UTF-8"},
	}, "tester")
}

func TestLoginRenderGolden(t *testing.T) {
	spec := testLoginSpec(t)

	sys, err := Systemd{}.Render(spec)
	if err != nil {
		t.Fatal(err)
	}
	if len(sys.Files) != 1 || !strings.HasSuffix(sys.Files[0].Path, ".config/systemd/user/niwa-observe-at-login.service") {
		t.Fatalf("systemd files %+v, want the one service", sys.Files)
	}
	golden(t, "login.service", spec.Home, string(sys.Files[0].Content))

	ld, err := Launchd{UID: testUID}.Render(spec)
	if err != nil {
		t.Fatal(err)
	}
	if len(ld.Files) != 1 || !strings.HasSuffix(ld.Files[0].Path, "Library/LaunchAgents/dev.niwa.observe.at-login.plist") {
		t.Fatalf("launchd files %+v, want the one plist", ld.Files)
	}
	golden(t, "login.plist", spec.Home, string(ld.Files[0].Content))
	dec := xml.NewDecoder(strings.NewReader(string(ld.Files[0].Content)))
	for {
		if _, err := dec.Token(); err == io.EOF {
			break
		} else if err != nil {
			t.Fatalf("the plist isn't well-formed XML: %v", err)
		}
	}

	cr, err := Cron{}.Render(spec)
	if err != nil {
		t.Fatal(err)
	}
	if len(cr.Files) != 0 {
		t.Errorf("cron renders %d files, want none", len(cr.Files))
	}
	golden(t, "login.block", spec.Home, cr.CrontabBlock)
}

// No login unit runs on an interval, and none kills the observer it starts:
// systemd and launchd both kill what a finished job leaves running unless the
// unit says otherwise.
func TestLoginUnitsRunOnceAndLeaveTheObserverRunning(t *testing.T) {
	spec := testLoginSpec(t)
	sys, _ := Systemd{}.Render(spec)
	svc := string(sys.Files[0].Content)
	ld, _ := Launchd{}.Render(spec)
	plist := string(ld.Files[0].Content)
	for _, want := range []string{"Type=oneshot\n", "KillMode=process\n", "WantedBy=default.target\n"} {
		if !strings.Contains(svc, want) {
			t.Errorf("the service lacks %q", want)
		}
	}
	for _, want := range []string{"<key>RunAtLoad</key>\n\t<true/>", "<key>AbandonProcessGroup</key>\n\t<true/>"} {
		if !strings.Contains(plist, want) {
			t.Errorf("the plist lacks %q", want)
		}
	}
	for _, banned := range []string{"StartInterval", "KeepAlive", "OnBootSec", "Restart="} {
		if strings.Contains(svc+plist, banned) {
			t.Errorf("a login unit carries %s", banned)
		}
	}
}

func TestLoginRenderRefuses(t *testing.T) {
	for name, mutate := range map[string]func(*Spec){
		"a relative niwa":     func(s *Spec) { s.NiwaPath = "niwa" },
		"a control character": func(s *Spec) { s.Env = []EnvVar{{Name: "LANG", Value: "C\nExecStart=/bin/evil"}} },
		"an unknown job":      func(s *Spec) { s.Job = "other" },
	} {
		for _, d := range []Driver{Systemd{}, Cron{}, Launchd{}} {
			spec := testLoginSpec(t)
			mutate(&spec)
			if _, err := d.Render(spec); err == nil {
				t.Errorf("%s rendered %s", d.Name(), name)
			}
		}
	}
	spec := testLoginSpec(t)
	spec.NiwaPath = "/opt/100%/niwa"
	if _, err := (Cron{}).Render(spec); err == nil {
		t.Error("cron rendered a path with a percent sign")
	}
}

// loginHost is a fake service manager for all three drivers: systemctl keeps
// which units are enabled, launchctl which labels are loaded, and crontab a
// crontab in memory. The login job's own run exits with runExit, writing
// runLog to its log when it isn't empty.
type loginHost struct {
	t       *testing.T
	home    string
	cron    *fakeCrontab
	enabled map[string]bool
	loaded  map[string]bool
	runExit int
	runLog  string
	runs    int
	// fail answers a command holding this text with a failure; a "$" in it
	// is the command's end.
	fail string
}

func newLoginHost(t *testing.T, home string) (*loginHost, *fakeRunner) {
	t.Helper()
	guardRealBinaries(t)
	h := &loginHost{t: t, home: home, cron: &fakeCrontab{}, enabled: map[string]bool{}, loaded: map[string]bool{}}
	return h, &fakeRunner{t: t, handler: h.handle}
}

func (h *loginHost) run() int {
	h.runs++
	if h.runLog != "" {
		if err := os.WriteFile(LoginLogPath(h.home), []byte(h.runLog), 0o600); err != nil {
			h.t.Error(err)
		}
	}
	return h.runExit
}

func (h *loginHost) handle(c Command) (Result, error) {
	if h.fail != "" && strings.Contains(c.String()+"$", h.fail) {
		return Result{ExitCode: 1, Stderr: []byte("refused by the test\n")}, nil
	}
	last := c.Args[len(c.Args)-1]
	switch c.Name {
	case "crontab":
		return h.cron.handle(c)
	case "env":
		return Result{ExitCode: h.run()}, nil
	case "systemctl":
		switch c.Args[1] {
		case "start":
			if last == loginSystemdUnit+".service" && h.run() != 0 {
				return Result{ExitCode: 1, Stderr: []byte("Job for " + last + " failed.\n")}, nil
			}
		case "enable":
			h.enabled[last] = true
		case "disable":
			delete(h.enabled, last)
		case "show":
			if h.enabled[last] {
				return Result{Stdout: []byte("LoadState=loaded\nActiveState=inactive\nUnitFileState=enabled\n")}, nil
			}
			return Result{Stdout: []byte("LoadState=not-found\nActiveState=inactive\nUnitFileState=\n")}, nil
		}
		return Result{}, nil
	case "launchctl":
		label := strings.TrimSuffix(filepath.Base(last), ".plist")
		switch c.Args[0] {
		case "bootstrap":
			if h.loaded[label] {
				return Result{ExitCode: 5, Stderr: []byte("Bootstrap failed: 5: Input/output error\n")}, nil
			}
			h.loaded[label] = true
			if label == loginLabel {
				h.run()
			}
			return Result{}, nil
		case "bootout":
			delete(h.loaded, label)
			return Result{}, nil
		case "print":
			if !h.loaded[label] {
				return Result{ExitCode: 113}, nil
			}
			exit := "(never exited)"
			if h.runs > 0 {
				exit = string(rune('0' + h.runExit))
			}
			return Result{Stdout: []byte("gui/501/" + label + " = {\n\tstate = not running\n\tlast exit code = " + exit + "\n}\n")}, nil
		}
	}
	h.t.Errorf("unexpected command %s", c.String())
	return Result{ExitCode: 127}, nil
}

// items counts the login items in place, whatever the driver.
func (h *loginHost) items() int {
	n := strings.Count(h.cron.content, loginCronBegin)
	for _, p := range []string{LoginSystemdPath(h.home), LoginPlistPath(h.home)} {
		if lexists(p) {
			n++
		}
	}
	return n
}

func loginDrivers(r Runner) []Driver {
	return []Driver{Systemd{Runner: r}, Cron{Runner: r}, Launchd{Runner: r, UID: testUID}}
}

// installLogin writes the record and the log, then runs the shared install
// sequence, as the command does.
func installLogin(t *testing.T, d Driver, spec Spec) error {
	t.Helper()
	if err := SaveLoginRecord(spec.Home, LoginRecord{Schema: LoginRecordSchema, Driver: d.Name(), NiwaPath: spec.NiwaPath}); err != nil {
		t.Fatal(err)
	}
	if err := EnsureLoginLog(spec.Home); err != nil {
		t.Fatal(err)
	}
	clock := &fakeClock{now: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}
	in := Installer{Driver: d, Clock: clock, ReadStatus: LoginOutcome(context.Background(), d, spec, clock)}
	_, err := in.Install(context.Background(), spec)
	return err
}

func TestLoginInstallAndRemoveOnEveryDriver(t *testing.T) {
	for i, name := range []watch.ScheduleDriver{watch.DriverSystemd, watch.DriverCron, watch.DriverLaunchd} {
		t.Run(string(name), func(t *testing.T) {
			spec := testLoginSpec(t)
			h, r := newLoginHost(t, spec.Home)
			d := loginDrivers(r)[i]
			ctx := context.Background()
			if err := installLogin(t, d, spec); err != nil {
				t.Fatal(err)
			}
			if h.runs != 1 {
				t.Errorf("the job ran %d times during install, want once", h.runs)
			}
			if n := h.items(); n != 1 {
				t.Errorf("%d login items after install, want one", n)
			}
			if st, err := d.State(ctx, spec); err != nil || !st.Installed || !st.Armed {
				t.Errorf("state %+v %v, want installed and armed", st, err)
			}

			// Removal has only the home, as after an upgrade or by hand.
			rm := Remover{Driver: d, Clock: &fakeClock{}}
			if err := rm.Remove(ctx, LoginSpec(spec.Home, "", nil, "")); err != nil {
				t.Fatal(err)
			}
			if n := h.items(); n != 0 {
				t.Errorf("%d login items after removal, want none", n)
			}
			for _, p := range []string{LoginRecordPath(spec.Home), LoginLogPath(spec.Home)} {
				if lexists(p) {
					t.Errorf("%s is still there", p)
				}
			}
			if st, _ := d.State(ctx, spec); st.Installed || st.Armed {
				t.Errorf("state %+v after removal", st)
			}
			// Idempotent.
			if err := rm.Remove(ctx, LoginSpec(spec.Home, "", nil, "")); err != nil {
				t.Errorf("a second removal: %v", err)
			}
			// Taking the item out must never stop what it started.
			for _, l := range r.lines() {
				if strings.HasPrefix(l, "systemctl") && (strings.Contains(l, "--now") || strings.Contains(l, " stop ")) {
					t.Errorf("ran %s, which can stop the observer", l)
				}
			}
		})
	}
}

// Whatever step fails, install leaves no item, no record and no log.
func TestLoginInstallRollsBack(t *testing.T) {
	const failedRun = "running the job"
	for i, tc := range []struct {
		driver watch.ScheduleDriver
		steps  []string
	}{
		{watch.DriverSystemd, []string{"daemon-reload", failedRun, " enable "}},
		{watch.DriverCron, []string{failedRun, "crontab -l", "crontab -$"}},
		{watch.DriverLaunchd, []string{"bootstrap", failedRun}},
	} {
		for _, step := range tc.steps {
			t.Run(string(tc.driver)+"/"+strings.TrimSpace(step), func(t *testing.T) {
				spec := testLoginSpec(t)
				h, r := newLoginHost(t, spec.Home)
				if step == failedRun {
					h.runExit = 1
					h.runLog = "earlier line\nthe observer couldn't start\n"
				} else {
					h.fail = step
				}
				err := installLogin(t, loginDrivers(r)[i], spec)
				if err == nil {
					t.Fatal("install succeeded")
				}
				if step == failedRun && tc.driver != watch.DriverSystemd && !strings.Contains(err.Error(), "the observer couldn't start") {
					t.Errorf("error %v doesn't carry the job's last line", err)
				}
				if n := h.items(); n != 0 {
					t.Errorf("%d login items left", n)
				}
				if len(h.loaded) != 0 || len(h.enabled) != 0 {
					t.Errorf("left loaded %v, enabled %v", h.loaded, h.enabled)
				}
				for _, p := range []string{LoginRecordPath(spec.Home), LoginLogPath(spec.Home)} {
					if lexists(p) {
						t.Errorf("left %s", p)
					}
				}
			})
		}
	}
}

// A launchd that hasn't given an exit code yet is no outcome, not a failure.
func TestLoginOutcome_LaunchdBeforeTheFirstExit(t *testing.T) {
	spec := testLoginSpec(t)
	h, r := newLoginHost(t, spec.Home)
	h.loaded[loginLabel] = true
	read := LoginOutcome(context.Background(), Launchd{Runner: r, UID: testUID}, spec, &fakeClock{})
	if st, err := read(); st != nil || err != nil {
		t.Errorf("outcome %+v %v before the first exit, want none", st, err)
	}
}

// A watch schedule and the login item on one host: each search finds its own
// job only, and removing either leaves the other as it was.
func TestLoginItemAndWatchScheduleStayApart(t *testing.T) {
	for i, name := range []watch.ScheduleDriver{watch.DriverSystemd, watch.DriverCron, watch.DriverLaunchd} {
		t.Run(string(name), func(t *testing.T) {
			ctx := context.Background()
			goos := "linux"
			if name == watch.DriverLaunchd {
				goos = "darwin"
			}
			watchSpec := testSpec(t)
			login := testLoginSpec(t)
			login.Home = watchSpec.Home
			_, r := newLoginHost(t, watchSpec.Home)
			d := loginDrivers(r)[i]

			installWatch := func() {
				t.Helper()
				if err := EnsureLog(watchSpec.Home, watchSpec.Key); err != nil {
					t.Fatal(err)
				}
				if err := d.Load(ctx, watchSpec); err != nil {
					t.Fatal(err)
				}
				if err := d.Arm(ctx, watchSpec); err != nil {
					t.Fatal(err)
				}
			}
			units := func() []string {
				var ids []string
				for _, u := range FindUnits(ctx, watchSpec.Home, r) {
					ids = append(ids, u.ID)
				}
				return ids
			}
			logins := func() []watch.ScheduleDriver {
				got, err := FindLogin(ctx, watchSpec.Home, goos, r)
				if err != nil {
					t.Error(err)
				}
				return got
			}

			// The login item alone is no watch schedule.
			if err := installLogin(t, d, login); err != nil {
				t.Fatal(err)
			}
			if got := units(); len(got) != 0 {
				t.Errorf("FindUnits lists %v with only the login item installed", got)
			}
			if got := FindRecords(watchSpec.Home); len(got) != 0 {
				t.Errorf("FindRecords lists %v with only the login item installed", got)
			}
			for _, id := range []string{"at-login", "observe-at-login", watchSpec.ID} {
				if got := FindUnitFiles(watchSpec.Home, id); len(got) != 0 {
					t.Errorf("FindUnitFiles(%s) lists %v", id, got)
				}
			}

			// Both, then the watch schedule out.
			installWatch()
			if got := units(); !slices.Equal(got, []string{watchSpec.ID}) {
				t.Errorf("FindUnits lists %v, want the watch schedule only", got)
			}
			bare := Spec{ID: watchSpec.ID, Key: watchSpec.Key, Home: watchSpec.Home}
			if err := (Remover{Driver: d, Clock: &fakeClock{}}).Remove(ctx, bare); err != nil {
				t.Fatal(err)
			}
			if st, _ := d.State(ctx, login); !st.Installed || !st.Armed {
				t.Errorf("removing the watch schedule left the login item %+v", st)
			}
			if _, err := LoadLoginRecord(login.Home); err != nil {
				t.Errorf("removing the watch schedule took the login record: %v", err)
			}

			// Both again, then the login item out.
			installWatch()
			if err := (Remover{Driver: d, Clock: &fakeClock{}}).Remove(ctx, LoginSpec(login.Home, "", nil, "")); err != nil {
				t.Fatal(err)
			}
			if got := logins(); len(got) != 0 {
				t.Errorf("FindLogin lists %v after its removal", got)
			}
			if got := units(); !slices.Equal(got, []string{watchSpec.ID}) {
				t.Errorf("removing the login item left watch units %v", got)
			}
			if !lexists(LogPath(watchSpec.Home, watchSpec.Key)) {
				t.Error("removing the login item took the watch log")
			}
			// The watch schedule alone is no login item.
			if _, err := LoadLoginRecord(login.Home); !errors.Is(err, ErrNoLoginRecord) {
				t.Errorf("login record: %v", err)
			}
		})
	}
}

// A crontab with one marker of the pair is reported, not read as no item.
func TestFindLogin_BrokenBlock(t *testing.T) {
	spec := testLoginSpec(t)
	h, r := newLoginHost(t, spec.Home)
	h.cron.content, h.cron.exists = loginCronBegin+"\n@reboot x\n", true
	if got, err := FindLogin(context.Background(), spec.Home, "linux", r); err != nil || !slices.Equal(got, []watch.ScheduleDriver{watch.DriverCron}) {
		t.Fatalf("FindLogin = %v, %v, want cron", got, err)
	}
	err := Cron{Runner: r}.Unload(context.Background(), spec)
	if err == nil || !strings.Contains(err.Error(), "crontab -e") {
		t.Errorf("unload = %v, want it to send the person to the crontab", err)
	}
	if h.cron.writes != 0 {
		t.Error("rewrote a crontab it couldn't read")
	}
}

// A crontab that can't be read is said, since it may hold the block. A host
// with no crontab command has no block to miss.
func TestFindLogin_NoCrontabToRead(t *testing.T) {
	spec := testLoginSpec(t)
	h, r := newLoginHost(t, spec.Home)
	h.fail = "crontab -l"
	if got, err := FindLogin(context.Background(), spec.Home, "linux", r); !errors.Is(err, ErrCrontabUnreadable) || len(got) != 0 {
		t.Errorf("an unreadable crontab: %v, %v", got, err)
	}
	none := &fakeRunner{t: t, handler: func(c Command) (Result, error) {
		return Result{}, &exec.Error{Name: c.Name, Err: exec.ErrNotFound}
	}}
	if got, err := FindLogin(context.Background(), spec.Home, "linux", none); err != nil || len(got) != 0 {
		t.Errorf("no crontab command: %v, %v", got, err)
	}
}

// A launchctl that can't be asked may have the agent loaded with its plist
// gone, so the search says so instead of finding nothing.
func TestFindLogin_NoLaunchctlToAsk(t *testing.T) {
	spec := testLoginSpec(t)
	none := &fakeRunner{t: t, handler: func(c Command) (Result, error) {
		return Result{}, &exec.Error{Name: c.Name, Err: exec.ErrNotFound}
	}}
	if got, err := FindLogin(context.Background(), spec.Home, "darwin", none); err == nil || !strings.Contains(err.Error(), "launchctl") || len(got) != 0 {
		t.Errorf("FindLogin = %v, %v, want an error naming launchctl", got, err)
	}
}

// The record niwa wrote before there was a second job, as it is on disk: it
// has no field naming a job, and still reads as a watch schedule.
func TestRecordFromBeforeTheLoginJobIsAWatchSchedule(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "watch-schedule-before-login.json"))
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	if err := os.MkdirAll(KeyDir(home, testKey), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(KeyDir(home, testKey), watch.ScheduleRecordName), data, 0o600); err != nil {
		t.Fatal(err)
	}
	found := FindRecords(home)
	if len(found) != 1 || found[0].Err != nil || found[0].Record == nil {
		t.Fatalf("FindRecords = %+v, want the one record", found)
	}
	rec := found[0].Record
	if rec.ID != "myws-01234567" || rec.Driver != watch.DriverSystemd || rec.Interval() != 5*time.Minute {
		t.Errorf("record %+v", rec)
	}
	// The spec status and remove build from it names no job, which is the
	// watch pass.
	spec := Spec{ID: rec.ID, Key: found[0].Key, Home: home}
	if spec.Job != JobWatch || spec.atLogin() {
		t.Errorf("job %q, want the watch pass", spec.Job)
	}
	if unit, _ := spec.systemdArming(); unit != "niwa-watch-myws-01234567.timer" {
		t.Errorf("unit %s", unit)
	}
	if _, err := LoadLoginRecord(home); !errors.Is(err, ErrNoLoginRecord) {
		t.Errorf("a watch record read as a login item: %v", err)
	}
}

func TestLoginRecord(t *testing.T) {
	home := t.TempDir()
	if _, err := LoadLoginRecord(home); !errors.Is(err, ErrNoLoginRecord) {
		t.Fatalf("no record: %v", err)
	}
	rec := LoginRecord{Schema: LoginRecordSchema, Driver: watch.DriverCron, NiwaPath: "/bin/niwa", EnvValues: map[string]string{"PATH": "/bin"}}
	if err := SaveLoginRecord(home, rec); err != nil {
		t.Fatal(err)
	}
	if got, err := LoadLoginRecord(home); err != nil || got.Driver != rec.Driver || got.EnvValues["PATH"] != "/bin" {
		t.Errorf("read back %+v %v", got, err)
	}
	info, err := os.Stat(LoginRecordPath(home))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("record mode: %v %v", info, err)
	}
	if filepath.Dir(LoginRecordPath(home)) != hostdir.ObserverDir(home) {
		t.Errorf("record at %s", LoginRecordPath(home))
	}
	for name, body := range map[string]string{
		"not JSON":              "{",
		"another schema":        `{"schema":"niwa.observe.at-login/v9","driver":"cron"}`,
		"an unknown driver":     `{"schema":"niwa.observe.at-login/v1","driver":"at"}`,
		"values off the driver": `{"schema":"niwa.observe.at-login/v1","driver":"systemd","env_values":{"PATH":"/x"}}`,
	} {
		if err := os.WriteFile(LoginRecordPath(home), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadLoginRecord(home); err == nil || errors.Is(err, ErrNoLoginRecord) {
			t.Errorf("%s: %v, want an error naming the file", name, err)
		}
	}
}
