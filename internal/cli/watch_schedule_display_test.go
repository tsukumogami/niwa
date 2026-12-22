package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/watch/scheduler"
)

// joinerDirs makes a directory a pass may use and one other users can write
// to, each with a zero-width joiner in its name.
func joinerDirs(t *testing.T, parent string) (good, shared string) {
	t.Helper()
	good, shared = filepath.Join(parent, "go\u200dod"), filepath.Join(parent, "sha\u200dred")
	for _, d := range []string{good, shared} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(shared, 0o777); err != nil {
		t.Fatal(err)
	}
	return good, shared
}

// checkDroppedLine checks that the line for the dropped entry shows its
// joiner as a code point and prints no chmod to paste.
func checkDroppedLine(t *testing.T, stderr string) {
	t.Helper()
	for _, line := range strings.Split(stderr, "\n") {
		if !strings.Contains(line, "dropped PATH entry") {
			continue
		}
		entry, reason, _ := strings.Cut(line, ": is world-writable")
		if !strings.HasSuffix(entry, "/sha<U+200D>red") || !strings.Contains(reason, "/sha<U+200D>red") {
			t.Errorf("the line doesn't show the joiner by code point:\n%+q", line)
		}
		if strings.Contains(line, "run `chmod") {
			t.Errorf("the line prints a command that would miss the directory:\n%+q", line)
		}
		return
	}
	t.Errorf("no line for the dropped entry:\n%+q", stderr)
}

// Everything install prints about a path shows a zero-width joiner in it as
// its code point: the dropped entries, the binaries, the captured values and
// the dry run's unit or crontab block. The joiner is allowed, so none of
// these is a refusal (#1619).
func TestScheduleInstall_ShowsJoinersByCodePoint(t *testing.T) {
	for _, systemd := range []bool{false, true} {
		e := newScheduleTestEnv(t)
		e.fake.systemd = systemd
		scheduleDryRun = true
		good, shared := joinerDirs(t, e.home)
		for _, name := range scheduledBinaries {
			writeExec(t, filepath.Join(good, name), "#!/bin/sh\nexit 0\n")
		}
		e.environ[0] = "PATH=" + shared + ":" + good

		out, stderr, err := runSchedule(t, runScheduleInstall)
		if err != nil {
			t.Fatalf("systemd=%v: %v", systemd, err)
		}
		checkDroppedLine(t, stderr)
		for _, want := range []string{"claude: " + e.home + "/go<U+200D>od/claude (", "captured PATH=" + e.home + "/go<U+200D>od\n"} {
			if !strings.Contains(out, want) {
				t.Errorf("systemd=%v: the output doesn't say %q:\n%+q", systemd, want, out)
			}
		}
		if strings.ContainsRune(out+stderr, '\u200d') {
			t.Errorf("systemd=%v: the output carries a raw joiner:\n%+q", systemd, out+stderr)
		}
	}
}

// joinHome and joinRoot give the test a home directory and a workspace root
// with a zero-width joiner in their names, and return each as it is shown.
func joinHome(t *testing.T, e *schedTestEnv) string {
	t.Helper()
	parent := e.home
	e.home = filepath.Join(parent, "ho\u200dme")
	if err := os.Mkdir(e.home, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", e.home)
	e.environ[1] = "HOME=" + e.home
	e.fake.home = e.home
	return parent + "/ho<U+200D>me"
}

func joinRoot(t *testing.T, root *string) string {
	t.Helper()
	parent := filepath.Dir(*root)
	moved := filepath.Join(parent, "ro\u200dot")
	if err := os.Rename(*root, moved); err != nil {
		t.Fatal(err)
	}
	*root = moved
	chdir(t, moved)
	return parent + "/ro<U+200D>ot"
}

// The dry run shows a joiner in the root as its code point in each driver's
// unit or crontab text, and leaves the tabs a plist is indented with alone.
func TestScheduleDryRun_ShowsTabsAndJoiners(t *testing.T) {
	for _, driver := range []string{"cron", "systemd", "launchd"} {
		t.Run(driver, func(t *testing.T) {
			e := newScheduleTestEnv(t)
			e.fake.systemd = driver == "systemd"
			if driver == "launchd" {
				scheduleGOOS = "darwin"
			}
			scheduleDryRun = true
			root := joinRoot(t, &e.root)
			out, _, err := runSchedule(t, runScheduleInstall)
			if err != nil {
				t.Fatal(err)
			}
			_, text, _ := strings.Cut(out, "Dry run: ")
			if !strings.Contains(out, "driver: "+driver) || !strings.Contains(text, root) || strings.ContainsRune(out, '\u200d') {
				t.Errorf("the dry run doesn't show the root as %s:\n%+q", root, out)
			}
			if strings.Contains(out, "<U+0009>") {
				t.Errorf("the dry run shows a tab as its code point:\n%s", out)
			}
			if driver == "launchd" && !strings.Contains(out, "\n    \t<key>RunAtLoad</key>\n") {
				t.Errorf("the plist isn't printed with its tabs:\n%s", out)
			}
		})
	}
}

// A command the dry run can't print as it is, is followed by a line saying
// so; one it prints as it is, isn't.
func TestScheduleDryRun_CommandThatCantBePasted(t *testing.T) {
	const note = "can't be pasted as shown"
	for _, joiner := range []bool{false, true} {
		e := newScheduleTestEnv(t)
		scheduleGOOS = "darwin"
		scheduleDryRun = true
		if joiner {
			joinHome(t, e)
		}
		out, _, err := runSchedule(t, runScheduleInstall)
		if err != nil {
			t.Fatal(err)
		}
		_, commands, _ := strings.Cut(out, "Would run, in order:\n")
		if !strings.Contains(commands, "launchctl bootstrap") || strings.Contains(commands, note) != joiner {
			t.Errorf("joiner=%v: want the note only for a joiner:\n%+q", joiner, commands)
		}
	}
}

// Install's last line and status show the paths they print by code point, and
// status --json keeps the values as they are.
func TestScheduleStatus_ShowsJoinersByCodePoint(t *testing.T) {
	e := newScheduleTestEnv(t)
	home, root := joinHome(t, e), joinRoot(t, &e.root)
	e.fake.root = e.root
	bin := filepath.Join(e.home, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range scheduledBinaries {
		writeExec(t, filepath.Join(bin, name), "#!/bin/sh\nexit 0\n")
	}
	e.environ[0] = "PATH=" + bin

	out, _, err := runSchedule(t, runScheduleStatus)
	if want := "No schedule is installed for " + root + ". "; err != nil || !strings.Contains(out, want) {
		t.Errorf("status with no schedule doesn't say %q: %v\n%+q", want, err, out)
	}

	scheduleGOOS = "darwin"
	out, stderr, err := runSchedule(t, runScheduleInstall)
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	key := scheduler.KeyFor(e.root)
	log := home + "/.niwa/" + key + "/" + scheduler.LogName
	if !strings.Contains(out, "Output: "+log+"\n") || strings.ContainsRune(out, '\u200d') {
		t.Errorf("install doesn't end with %q:\n%+q", log, out)
	}

	out, _, err = runSchedule(t, runScheduleStatus)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"root:      " + root + "\n", "niwa:      " + home + "/bin/niwa (", "output:    " + log + "\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("status doesn't say %q:\n%+q", want, out)
		}
	}
	if strings.ContainsRune(out, '\u200d') {
		t.Errorf("status prints a raw joiner:\n%+q", out)
	}

	scheduleStatusJSON = true
	out, _, err = runSchedule(t, runScheduleStatus)
	var doc clidoc.WatchScheduleStatus
	if err != nil || json.Unmarshal([]byte(out), &doc) != nil || len(doc.Schedules) != 1 {
		t.Fatalf("%v\n%s", err, out)
	}
	if s := doc.Schedules[0]; s.Root != e.root || s.NiwaPath != filepath.Join(bin, "niwa") || s.Log != scheduler.LogPath(e.home, key) {
		t.Errorf("--json changed a path: %+q %+q %+q", s.Root, s.NiwaPath, s.Log)
	}

	// The record malformed, then gone: an unreadable record and an orphan.
	rec := watch.ScheduleRecordPath(e.home, e.root)
	writeTestFile(t, rec, "{")
	scheduleStatusJSON = false
	out, _, _ = runSchedule(t, runScheduleStatus)
	if want := home + "/.niwa/" + key + "/"; !strings.Contains(out, "Unreadable install record") || !strings.Contains(out, want) {
		t.Errorf("status doesn't show the unreadable record's path as %q:\n%+q", want, out)
	}
	if err := os.Remove(rec); err != nil {
		t.Fatal(err)
	}
	out, _, _ = runSchedule(t, runScheduleStatus)
	if want := " unit (" + home + "/Library/LaunchAgents/"; !strings.Contains(out, "Orphan ") || !strings.Contains(out, want) || strings.ContainsRune(out, '\u200d') {
		t.Errorf("status doesn't show the orphan as %q:\n%+q", want, out)
	}
}

// Each pass failure that names the workspace root or the directory the pass
// runs in shows a joiner in it by code point, on stderr and in the outcome
// record.
func TestScheduledPass_RootShowsJoiner(t *testing.T) {
	for _, tc := range []struct {
		name string
		// place moves the pass and returns the path the message must show.
		place func(t *testing.T, e *schedEnv) string
	}{
		{"no record", func(t *testing.T, e *schedEnv) string {
			return "no schedule is installed for " + joinRoot(t, &e.root) + ";"
		}},
		{"outside a workspace", func(t *testing.T, e *schedEnv) string {
			parent := canonicalTempDir(t)
			e.root = filepath.Join(parent, "plain")
			if err := os.Mkdir(e.root, 0o755); err != nil {
				t.Fatal(err)
			}
			shown := joinRoot(t, &e.root)
			e.save(t)
			return shown + " is not inside a niwa workspace"
		}},
		{"below the root", func(t *testing.T, e *schedEnv) string {
			shown := joinRoot(t, &e.root)
			e.root = filepath.Join(e.root, "sub")
			if err := os.Mkdir(e.root, 0o755); err != nil {
				t.Fatal(err)
			}
			chdir(t, e.root)
			e.save(t)
			return "workspace root " + shown + ", not in " + shown + "/sub;"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newSchedEnv(t, "")
			noGitHub(t)
			want := tc.place(t, e)
			_, _, err := e.pass()
			e.assertPreflightFailed(t, err, want)
		})
	}
}

// A binary only a dropped entry held: the refusal names that entry the same way.
func TestScheduleInstall_DroppedHolderShowsJoiner(t *testing.T) {
	e := newScheduleTestEnv(t)
	_, shared := joinerDirs(t, e.home)
	writeExec(t, filepath.Join(shared, "claude"), "#!/bin/sh\nexit 0\n")
	if err := os.Remove(filepath.Join(e.bin, "claude")); err != nil {
		t.Fatal(err)
	}
	e.environ[0] = "PATH=" + e.bin + ":" + shared
	_, _, err := runSchedule(t, runScheduleInstall)
	if err == nil || !strings.Contains(err.Error(), "after dropping "+e.home+"/sha<U+200D>red, which held it") ||
		strings.ContainsRune(err.Error(), '\u200d') || strings.Contains(err.Error(), "run `chmod") {
		t.Errorf("refusal %+q; want the entry by code point and no command", err)
	}
}

// A cron pass drops entries again, and prints them as install does.
func TestApplyCronEnv_ShowsJoinersByCodePoint(t *testing.T) {
	t.Setenv("PATH", os.Getenv("PATH"))
	_, shared := joinerDirs(t, t.TempDir())
	var stderr bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetErr(&stderr)
	rec := &watch.ScheduleRecord{EnvValues: map[string]string{"PATH": shared + ":/usr/bin"}}
	if err := applyCronEnv(cmd, rec, ""); err != nil {
		t.Fatal(err)
	}
	checkDroppedLine(t, stderr.String())
}
