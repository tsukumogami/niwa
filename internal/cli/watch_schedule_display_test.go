package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/watch"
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
