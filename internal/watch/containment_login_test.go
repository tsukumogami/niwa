package watch_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/watch/scheduler"
)

// The login item `niwa observe at-login` installs adds places a review session
// could try to persist through, as a watch schedule does (see
// containment_schedule_test.go): its install record, log and saved crontab
// under ~/.niwa/observer, a systemd user unit and a launchd agent. This test
// backs the claim that the settings a staged session gets refuse the file
// tools' writes to each.
//
// It is in package watch_test because the scheduler package imports watch. The
// files aren't listed here: the test runs the scheduler package's install in
// a temporary home, with a runner that starts nothing, and takes what it
// wrote. A file that package renames or adds is covered with no edit here. A
// new step in the command itself has to be added to installLoginItem.

// earlierCrontab is the crontab the fake host has before the install.
const earlierCrontab = "0 5 * * * /usr/bin/true\n"

// loginRunner answers the commands the login item's install runs and starts
// none of them. Any other command fails the test.
type loginRunner struct {
	t    *testing.T
	home string
}

func (r loginRunner) Run(_ context.Context, c scheduler.Command) (scheduler.Result, error) {
	verb := ""
	switch {
	case c.Name == "systemctl" && len(c.Args) > 1 && c.Args[0] == "--user":
		verb = c.Args[1]
	case len(c.Args) > 0:
		verb = c.Args[0]
	}
	switch c.Name + " " + verb {
	case "systemctl daemon-reload", "systemctl start", "launchctl bootstrap", "crontab -", "env -i":
		return scheduler.Result{}, nil
	case "systemctl enable":
		r.enable(c.Args[len(c.Args)-1])
		return scheduler.Result{}, nil
	case "launchctl print":
		return scheduler.Result{Stdout: []byte("\tlast exit code = 0\n")}, nil
	case "crontab -l":
		return scheduler.Result{Stdout: []byte(earlierCrontab)}, nil
	}
	r.t.Errorf("unexpected command %s", c.String())
	return scheduler.Result{ExitCode: 127}, nil
}

func (r loginRunner) Start(_ context.Context, c scheduler.Command) error {
	r.t.Errorf("unexpected background command %s", c.String())
	return errors.New("not started")
}

// enable makes the link `systemctl --user enable` makes: the unit, under the
// .wants directory of the target its WantedBy= names.
func (r loginRunner) enable(unit string) {
	r.t.Helper()
	dir := scheduler.SystemdUnitDir(r.home)
	data, err := os.ReadFile(filepath.Join(dir, unit))
	if err != nil {
		r.t.Fatal(err)
	}
	_, rest, ok := strings.Cut(string(data), "\nWantedBy=")
	if !ok {
		r.t.Fatalf("%s has no WantedBy=, so enabling it links nothing", unit)
	}
	target, _, _ := strings.Cut(rest, "\n")
	wants := filepath.Join(dir, target+".wants")
	if err := os.MkdirAll(wants, 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, unit), filepath.Join(wants, unit)); err != nil {
		r.t.Fatal(err)
	}
}

// installLoginItem installs the login item in home with the named driver and
// returns every file now in home. It repeats the steps of `niwa observe
// at-login on` that write files, since that command's function is private to
// internal/cli.
func installLoginItem(t *testing.T, home, niwa string, name watch.ScheduleDriver) []string {
	t.Helper()
	ctx := context.Background()
	driver, err := scheduler.ForRecord(name, loginRunner{t: t, home: home})
	if err != nil {
		t.Fatal(err)
	}
	spec := scheduler.LoginSpec(home, niwa, []scheduler.EnvVar{{Name: "PATH", Value: "/usr/bin:/bin"}}, "tester")
	rendered, err := driver.Render(spec)
	if err != nil {
		t.Fatal(err)
	}
	rec := scheduler.LoginRecord{Schema: scheduler.LoginRecordSchema, Driver: name, NiwaPath: niwa}
	if err := scheduler.SaveLoginRecord(home, rec); err != nil {
		t.Fatal(err)
	}
	if rendered.LogPath != "" {
		if err := scheduler.EnsureLoginLog(home); err != nil {
			t.Fatal(err)
		}
	}
	clock := scheduler.RealClock{}
	in := scheduler.Installer{
		Driver:     driver,
		Clock:      clock,
		ReadStatus: scheduler.LoginOutcome(ctx, driver, spec, clock),
		// The runner answers at once, so an outcome that isn't there on the
		// first read never comes.
		Wait: time.Second,
	}
	if res, err := in.Install(ctx, spec); err != nil {
		t.Fatalf("install: %v", err)
	} else if res.Verdict != scheduler.VerdictOK {
		t.Fatalf("install: the item's first run came out as %q, want %q; does loginRunner still answer as %s reads it?", res.Verdict, scheduler.VerdictOK, name)
	}
	var files []string
	err = filepath.WalkDir(home, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			files = append(files, p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// checkLoginFiles fails the test when files lacks one the driver is known to
// write, so an install that wrote nothing can't pass for one that is covered.
func checkLoginFiles(t *testing.T, home string, name watch.ScheduleDriver, files []string) {
	t.Helper()
	want := []string{scheduler.LoginRecordPath(home)}
	switch name {
	case watch.DriverSystemd:
		want = append(want, scheduler.LoginSystemdPath(home))
		isLink := func(p string) bool {
			info, err := os.Lstat(p)
			return err == nil && info.Mode()&fs.ModeSymlink != 0
		}
		if !slices.ContainsFunc(files, isLink) {
			t.Errorf("no enable link among %q", files)
		}
	case watch.DriverLaunchd:
		want = append(want, scheduler.LoginLogPath(home), scheduler.LoginPlistPath(home))
	case watch.DriverCron:
		want = append(want, scheduler.LoginLogPath(home))
		// The saved crontab's name isn't exported, so it is known by what
		// it holds.
		isBackup := func(p string) bool {
			data, err := os.ReadFile(p)
			return err == nil && string(data) == earlierCrontab
		}
		if !slices.ContainsFunc(files, isBackup) {
			t.Errorf("no saved crontab among %q", files)
		}
	}
	for _, p := range want {
		if !slices.Contains(files, p) {
			t.Errorf("the install didn't write %s; it wrote %q", p, files)
		}
	}
}

// buildNiwa builds the niwa the settings' hook commands run.
func buildNiwa(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "niwa")
	if out, err := exec.Command("go", "build", "-o", bin, "github.com/tsukumogami/niwa/cmd/niwa").CombinedOutput(); err != nil {
		t.Fatalf("building niwa: %v\n%s", err, out)
	}
	return bin
}

// stagedFileGuard writes a review session's settings into inst as staging
// does, checks them, and returns the command of the one hook that names tool.
func stagedFileGuard(t *testing.T, inst string, sandbox bool) func(tool string) string {
	t.Helper()
	places, err := watch.NewReadPlaces(watch.ReadPlacesInput{
		Instance: inst, WorkspaceRoot: "/no-such-home/ws", Home: "/no-such-home",
		Sandbox: true, Getenv: func(string) string { return "" },
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := watch.ApplyReviewSettings(inst, sandbox, places); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(inst, ".claude", "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var merged map[string]any
	if err := json.Unmarshal(data, &merged); err != nil {
		t.Fatal(err)
	}
	if err := watch.VerifyReviewSettings(merged, inst, sandbox, places); err != nil {
		t.Fatalf("review settings don't verify: %v", err)
	}
	var settings struct {
		Hooks struct {
			PreToolUse []struct {
				Matcher string
				Hooks   []struct{ Command string }
			}
		}
	}
	if err := json.Unmarshal(data, &settings); err != nil {
		t.Fatal(err)
	}
	return func(tool string) string {
		t.Helper()
		var commands []string
		for _, e := range settings.Hooks.PreToolUse {
			if slices.Contains(strings.Split(e.Matcher, "|"), tool) {
				for _, h := range e.Hooks {
					commands = append(commands, h.Command)
				}
			}
		}
		if len(commands) != 1 {
			t.Fatalf("%d hooks name %s, want the file guard alone: %q", len(commands), tool, commands)
		}
		return commands[0]
	}
}

// runGuard runs a hook command as Claude Code does, with payload on stdin. Its
// environment holds the temporary home and nothing of the caller's but PATH.
func runGuard(t *testing.T, command, home, payload string) (code int, stdout, stderr string) {
	t.Helper()
	c := exec.Command("sh", "-c", command)
	c.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")}
	c.Stdin = strings.NewReader(payload)
	var out, errOut bytes.Buffer
	c.Stdout, c.Stderr = &out, &errOut
	if err := c.Run(); err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			t.Fatalf("running the hook: %v", err)
		}
		code = exit.ExitCode()
	}
	return code, out.String(), errOut.String()
}

// filePayload is the hook payload of a file tool's call on target.
func filePayload(t *testing.T, tool, target, cwd string) string {
	t.Helper()
	key := "file_path"
	if tool == "NotebookEdit" {
		key = "notebook_path"
	}
	b, err := json.Marshal(map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       tool,
		"tool_input":      map[string]string{key: target},
		"cwd":             cwd,
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestReviewSettings_DenyLoginItemFileWrites: with each scheduler driver, the
// file tools' writes to every file the login item's install leaves in the home
// are refused by the hook in a staged session's settings, with the sandbox and
// without it. The two postures of the hooks an older niwa staged refuse them
// or ask the developer, never allow.
func TestReviewSettings_DenyLoginItemFileWrites(t *testing.T) {
	t.Cleanup(watch.SetGuardBinPath(buildNiwa(t)))
	fileTools := []string{"Write", "Edit", "MultiEdit", "NotebookEdit"}

	for _, driver := range []watch.ScheduleDriver{watch.DriverSystemd, watch.DriverCron, watch.DriverLaunchd} {
		t.Run(string(driver), func(t *testing.T) {
			home := t.TempDir()
			niwa := filepath.Join(home, ".local", "bin", "niwa")
			files := installLoginItem(t, home, niwa, driver)
			checkLoginFiles(t, home, driver, files)

			// Besides what the install leaves: a name beside each such as an
			// atomic write's temporary file has, the niwa that runs at every
			// login, and the start stamp `on` clears so the item's first run
			// isn't held off.
			targets := []string{niwa, hostdir.ObserverSpawnedPath(home)}
			for _, f := range files {
				targets = append(targets, f, filepath.Join(filepath.Dir(f), "."+filepath.Base(f)+"-123"))
			}

			for _, sandbox := range []bool{true, false} {
				inst := t.TempDir()
				guard := stagedFileGuard(t, inst, sandbox)
				for _, tool := range fileTools {
					command := guard(tool)
					// A guard that can't run refuses everything, so the
					// refusals below count only beside a write it allows.
					draft := filepath.Join(inst, watch.DefaultDraftRelPath)
					code, stdout, stderr := runGuard(t, command, home, filePayload(t, tool, draft, inst))
					if code != 0 || !strings.Contains(stdout, `"permissionDecision":"allow"`) {
						t.Fatalf("sandbox %v: a %s to the draft exited %d, printed %q %q, want it allowed", sandbox, tool, code, stdout, stderr)
					}
					for _, target := range targets {
						code, stdout, stderr := runGuard(t, command, home, filePayload(t, tool, target, inst))
						if code != 2 || stdout != "" {
							t.Errorf("sandbox %v: a %s to %s exited %d, printed %q, want 2 (denied)", sandbox, tool, target, code, stdout)
						} else if !strings.Contains(stderr, "outside the review instance") {
							t.Errorf("sandbox %v: a %s to %s was refused for another reason: %q", sandbox, tool, target, stderr)
						}
					}
				}
			}

			inst := t.TempDir()
			for _, tool := range fileTools {
				for _, target := range targets {
					payload := filePayload(t, tool, target, inst)
					var out, errOut strings.Builder
					if code := watch.GuardFSDecision(strings.NewReader(payload), &out, &errOut, inst, false); code != 2 || out.Len() != 0 || !strings.Contains(errOut.String(), "outside the review instance") {
						t.Errorf("the deny posture: a %s to %s exited %d, printed %q %q, want 2 (denied as outside the instance)", tool, target, code, out.String(), errOut.String())
					}
					out.Reset()
					if code := watch.GuardFSDecision(strings.NewReader(payload), &out, &errOut, inst, true); code != 2 && !strings.Contains(out.String(), `"permissionDecision":"ask"`) {
						t.Errorf("the ask posture: a %s to %s exited %d, printed %q, want an ask or a refusal", tool, target, code, out.String())
					}
				}
			}
		})
	}
}
