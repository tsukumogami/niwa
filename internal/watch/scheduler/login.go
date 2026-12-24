package scheduler

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/watch"
)

// Job is what a unit runs.
type Job string

const (
	// JobWatch is a workspace's scheduled watch pass. It is the zero value,
	// so a Spec that names no job is the job the package had first.
	JobWatch Job = ""
	// JobObserveAtLogin runs `niwa observe ensure` once when the user logs
	// in, which starts the session observer when it is missing. There is one
	// per user on a host: it has no id, workspace key, root or interval, and
	// its files live in ~/.niwa/observer rather than in a key directory.
	//
	// Every name it uses (the unit, the label, the crontab markers) is
	// outside what FindUnits matches, so nothing that looks for a watch
	// schedule finds it, and an older niwa doesn't list it as an orphan.
	JobObserveAtLogin Job = "observe-at-login"
)

const (
	loginSystemdUnit = "niwa-observe-at-login"
	loginLabel       = "dev.niwa.observe.at-login"
	loginCronBegin   = "# niwa observe at-login begin"
	loginCronEnd     = "# niwa observe at-login end"
	loginComment     = "# niwa observe at-login: starts niwa's session watcher"
	loginWrittenBy   = "Written by niwa observe at-login on; niwa observe at-login off deletes it."

	loginLogName       = "at-login.log"
	loginCrontabBackup = "at-login-crontab.bak"
)

// LoginRecordedEnvFlag is the flag the crontab line passes `niwa observe
// ensure`. Cron has no unit to carry an environment, so the command applies
// the captured values from the install record itself.
const LoginRecordedEnvFlag = "at-login"

// LoginSpec is the login item of the user whose home is home. Removal and
// State need only home.
func LoginSpec(home, niwaPath string, env []EnvVar, user string) Spec {
	return Spec{Job: JobObserveAtLogin, Home: home, NiwaPath: niwaPath, Env: env, User: user}
}

// LoginLogPath is the log the cron and launchd login items append to.
func LoginLogPath(home string) string {
	return filepath.Join(hostdir.ObserverDir(home), loginLogName)
}

// LoginSystemdPath is the login item's service file.
func LoginSystemdPath(home string) string {
	return filepath.Join(SystemdUnitDir(home), loginSystemdUnit+".service")
}

// LoginPlistPath is the login item's launch agent.
func LoginPlistPath(home string) string {
	return filepath.Join(LaunchdAgentDir(home), loginLabel+".plist")
}

// The names and paths a driver uses for a spec, by its job.

func (s Spec) atLogin() bool { return s.Job == JobObserveAtLogin }

// systemdUnit is the unit's base name.
func (s Spec) systemdUnit() string {
	if s.atLogin() {
		return loginSystemdUnit
	}
	return SystemdUnitName(s.ID)
}

// systemdArming is the unit whose enabling arms the job, and its file: the
// watch pass's timer, or the login item's service.
func (s Spec) systemdArming() (unit, path string) {
	if s.atLogin() {
		return loginSystemdUnit + ".service", LoginSystemdPath(s.Home)
	}
	return SystemdUnitName(s.ID) + ".timer", SystemdTimerPath(s.Home, s.ID)
}

// systemdPaths are the unit files, in the order Unload deletes them.
func (s Spec) systemdPaths() []string {
	if s.atLogin() {
		return []string{LoginSystemdPath(s.Home)}
	}
	return []string{SystemdTimerPath(s.Home, s.ID), SystemdServicePath(s.Home, s.ID)}
}

func (s Spec) launchdLabel() string {
	if s.atLogin() {
		return loginLabel
	}
	return LaunchdLabel(s.ID)
}

func (s Spec) launchdPlist() string {
	return filepath.Join(LaunchdAgentDir(s.Home), s.launchdLabel()+".plist")
}

func (s Spec) cronMarkers() (begin, end string) {
	if s.atLogin() {
		return loginCronBegin, loginCronEnd
	}
	return CronBeginMarker(s.ID), CronEndMarker(s.ID)
}

func (s Spec) logPath() string {
	if s.atLogin() {
		return LoginLogPath(s.Home)
	}
	return LogPath(s.Home, s.Key)
}

// ensureLog creates the log a unit appends to.
func (s Spec) ensureLog() error {
	if s.atLogin() {
		return EnsureLoginLog(s.Home)
	}
	return EnsureLog(s.Home, s.Key)
}

// saveCrontab keeps the crontab a driver read before it rewrites it.
func (s Spec) saveCrontab(content []byte) error {
	if s.atLogin() {
		if err := hostdir.EnsureObserverTree(s.Home); err != nil {
			return watch.ShowPathIn(err, s.Home)
		}
		return writeFileAtomic(filepath.Join(hostdir.ObserverDir(s.Home), loginCrontabBackup), content, 0o600)
	}
	return writePrivate(s.Home, s.Key, CrontabBackup, content)
}

// removeRecordFiles deletes the record and the log a job owns, keeping the
// saved crontab.
func (s Spec) removeRecordFiles() error {
	if s.atLogin() {
		return RemoveLoginRecordFiles(s.Home)
	}
	return RemoveRecordFiles(s.Home, s.Key)
}

// firstRun is what install's errors call the proof.
func (s Spec) firstRun() string {
	if s.atLogin() {
		return "first run"
	}
	return "first pass"
}

// EnsureLoginLog creates the login item's log at 0600 in the observer
// directory, as EnsureLog does a schedule's.
func EnsureLoginLog(home string) error {
	if err := hostdir.EnsureObserverTree(home); err != nil {
		return fmt.Errorf("creating %s: %w", loginLogName, watch.ShowPathIn(err, home))
	}
	return ensureLogFile(LoginLogPath(home))
}

// renderLogin is Systemd.Render for the login item: one oneshot service the
// user manager's default target starts.
//
// The observer the job starts stays in the service's control group, and
// systemd kills what is left in a control group when a oneshot ends.
// KillMode=process limits that to the job's own process, so the observer
// outlives it.
func (d Systemd) renderLogin(spec Spec) Rendered {
	var svc strings.Builder
	svc.WriteString(loginComment + "\n")
	svc.WriteString("# " + loginWrittenBy + "\n")
	svc.WriteString("[Unit]\n")
	svc.WriteString("Description=start niwa's session watcher at login\n")
	svc.WriteString("\n[Service]\n")
	svc.WriteString("Type=oneshot\n")
	svc.WriteString("ExecStart=" + systemdQuote(spec.NiwaPath, true) + " observe ensure\n")
	svc.WriteString("# The watcher it starts keeps running after it ends.\n")
	svc.WriteString("KillMode=process\n")
	for _, e := range spec.Env {
		svc.WriteString("Environment=" + systemdQuote(e.Name+"="+e.Value, false) + "\n")
	}
	svc.WriteString("\n[Install]\nWantedBy=default.target\n")
	return Rendered{
		Files: []File{{Path: LoginSystemdPath(spec.Home), Mode: 0o644, Content: []byte(svc.String())}},
		Commands: []Command{
			d.systemctl("daemon-reload"),
			d.proofStart(spec),
			d.arm(spec),
		},
		LogHint: d.LogHint(spec),
	}
}

// renderLogin is Launchd.Render for the login item: an agent launchd runs
// once each time it is loaded, which is at login. AbandonProcessGroup keeps
// launchd from killing the observer when the job that started it ends.
func (d Launchd) renderLogin(spec Spec) Rendered {
	var b bytes.Buffer
	plistHead(&b, strings.TrimPrefix(loginComment, "# "), loginWrittenBy)
	plistJob(&b, loginLabel, spec.NiwaPath, "observe", "ensure")
	plistKey(&b, "RunAtLoad")
	b.WriteString("\t<true/>\n")
	plistKey(&b, "AbandonProcessGroup")
	b.WriteString("\t<true/>\n")
	plistTail(&b, spec.Env, spec.logPath())
	return Rendered{
		Files:    []File{{Path: LoginPlistPath(spec.Home), Mode: 0o644, Content: b.Bytes()}},
		Commands: []Command{d.bootstrap(spec)},
		LogPath:  spec.logPath(),
		LogHint:  d.LogHint(spec),
	}
}

// renderLogin is Cron.Render for the login item. Cron knows no login, so the
// line runs when the cron daemon starts with the host.
func (d Cron) renderLogin(spec Spec) Rendered {
	block := loginCronBegin + "\n" +
		loginComment + "\n" +
		"@reboot " + cronCommand(spec) + "\n" +
		loginCronEnd + "\n"
	return Rendered{
		CrontabBlock: block,
		Commands: []Command{
			d.proofCommand(spec),
			{Name: "crontab", Args: []string{"-l"}},
			{Name: "crontab", Args: []string{"-"}},
		},
		LogPath: spec.logPath(),
		LogHint: d.LogHint(spec),
	}
}

// LoginOutcome reads how the login item's proof came out, for Installer's
// ReadStatus. systemd and cron run the proof to its end inside Prove, so
// getting here means it exited 0. launchd started it when the agent was
// loaded, and is asked for its exit code; until it has one there is no
// outcome yet.
func LoginOutcome(ctx context.Context, d Driver, spec Spec, clock Clock) func() (*watch.PassStatus, error) {
	return func() (*watch.PassStatus, error) {
		st := &watch.PassStatus{LastStart: clock.Now(), Outcome: watch.OutcomeOK}
		l, ok := d.(Launchd)
		if !ok {
			return st, nil
		}
		code, exited := l.lastExit(ctx, spec)
		if !exited {
			return nil, nil
		}
		if code != 0 {
			st.Outcome = watch.OutcomeFailed
			st.Error = loginFailure(spec.Home, fmt.Sprintf("exit status %d", code))
		}
		return st, nil
	}
}

// launchdLastExit is the line of `launchctl print` that gives the job's last
// exit code; before the first exit it reads "(never exited)".
var launchdLastExit = regexp.MustCompile(`(?m)^\s*last exit code = ([0-9]+)`)

// lastExit is the exit code of the agent's last run, false while launchd
// gives none.
func (d Launchd) lastExit(ctx context.Context, spec Spec) (int, bool) {
	res, err := d.Runner.Run(ctx, d.print(spec))
	if err != nil || res.ExitCode != 0 {
		return 0, false
	}
	m := launchdLastExit.FindSubmatch(res.Stdout)
	if m == nil {
		return 0, false
	}
	code, err := strconv.Atoi(string(m[1]))
	return code, err == nil
}

// loginFailure is why the login item's run failed: the last line it wrote to
// its log, or fallback when it wrote none. The log is niwa's own output.
func loginFailure(home, fallback string) string {
	data, err := os.ReadFile(LoginLogPath(home))
	if err != nil {
		return fallback
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if last := watch.SanitizeErrorLine(lines[len(lines)-1]); last != "" {
		return last
	}
	return fallback
}

// FindLogin lists the drivers that have a login item in place, whether or not
// a record says so: the service file, the agent's plist or, on macOS, an
// agent still loaded after its plist went, and on Linux the crontab block. A
// crontab holding only one of the block's markers counts, so removal reports
// it instead of calling the item gone. The error is a crontab that couldn't
// be read, which may hold a block the list lacks; a host with no crontab
// command has none.
func FindLogin(ctx context.Context, home, goos string, r Runner) ([]watch.ScheduleDriver, error) {
	var out []watch.ScheduleDriver
	if lexists(LoginSystemdPath(home)) {
		out = append(out, watch.DriverSystemd)
	}
	inPlace := lexists(LoginPlistPath(home))
	if !inPlace && goos == "darwin" {
		inPlace, _, _ = Launchd{Runner: r, UID: os.Getuid()}.loaded(ctx, LoginSpec(home, "", nil, ""))
	}
	if inPlace {
		out = append(out, watch.DriverLaunchd)
	}
	if goos == "linux" {
		content, err := ReadCrontab(ctx, r)
		if errors.Is(err, exec.ErrNotFound) {
			return out, nil
		}
		if err != nil {
			return out, err
		}
		if b, err := findBlockBetween(content, loginCronBegin, loginCronEnd); err != nil || b.found {
			out = append(out, watch.DriverCron)
		}
	}
	return out, nil
}
