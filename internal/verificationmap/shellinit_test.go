package verificationmap

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// shellInitRun is what the shell-init command did with stand-ins for go and
// for the niwa it builds.
type shellInitRun struct {
	out     string
	err     error
	workDir string
	goHome  string
	niwa    []niwaCall
}

// niwaCall is one run of the stand-in niwa: its arguments, its HOME, whether
// that was a folder, and which of the caller's variables it got.
type niwaCall struct{ args, home, isDir, inherited string }

// runShellInit runs the map's shell-init command in an empty folder. No niwa
// is built: the stand-in go writes a script in its place, which records what
// it was given and then runs body. So nothing here can start a session watcher.
func runShellInit(t *testing.T, callerHome, body string) shellInitRun {
	t.Helper()
	bin, work, records := t.TempDir(), t.TempDir(), t.TempDir()
	// A folder like the ones Claude Code gives a session, which the check's
	// own temporary folder must not follow.
	tmp := filepath.Join(t.TempDir(), ".claude", "tmp")
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		t.Fatal(err)
	}
	niwa := `#!/bin/sh
dir=no; [ -d "$HOME" ] && dir=yes
printf '%s|%s|%s|%s\n' "$*" "$HOME" "$dir" "${XDG_CONFIG_HOME+XDG_CONFIG_HOME }${XDG_STATE_HOME+XDG_STATE_HOME }${CLAUDE_CONFIG_DIR+CLAUDE_CONFIG_DIR }" >> "$RECORDS/niwa"
` + body
	goScript := `#!/bin/sh
[ "$*" = "build -o niwa-test ./cmd/niwa" ] || { echo "unexpected: go $*"; exit 2; }
printf '%s' "$HOME" > "$RECORDS/go"
cp "$RECORDS/niwa.sh" niwa-test
`
	for path, text := range map[string]string{
		filepath.Join(bin, "go"):          goScript,
		filepath.Join(records, "niwa.sh"): niwa,
	} {
		if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	run := readMap(t).Commands["shell-init"].Run
	cmd := exec.Command(run[0], run[1:]...)
	cmd.Dir = work
	cmd.Env = append(os.Environ(),
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"RECORDS="+records,
		"TMPDIR="+tmp,
		"HOME="+callerHome,
		"XDG_CONFIG_HOME="+filepath.Join(callerHome, "config"),
		"XDG_STATE_HOME="+filepath.Join(callerHome, "state"),
		"CLAUDE_CONFIG_DIR="+filepath.Join(callerHome, "claude"),
	)
	var out strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(body, waitForTERM) {
		// The whole group gets it, as when a check runs out of time.
		waiting := filepath.Join(records, "waiting")
		for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			if _, err := os.Lstat(waiting); err == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Error("niwa didn't start within 20 seconds")
				break
			}
		}
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM); err != nil {
			t.Error(err)
		}
	}
	// Wait returns once nothing holds the output any more, so the clean-up is
	// over even when the first shell ended before it.
	err := cmd.Wait()
	r := shellInitRun{out: out.String(), err: err, workDir: work}
	if b, err := os.ReadFile(filepath.Join(records, "go")); err == nil {
		r.goHome = string(b)
	}
	if b, err := os.ReadFile(filepath.Join(records, "niwa")); err == nil {
		for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
			f := strings.Split(l, "|")
			if len(f) != 4 {
				t.Fatalf("can't read the record %q", l)
			}
			r.niwa = append(r.niwa, niwaCall{f[0], f[1], f[2], strings.TrimSpace(f[3])})
		}
	}
	return r
}

// What a niwa that passes the check prints, and what's left out of it below.
const (
	wrapperLine    = "echo 'niwa() {'\n"
	completionLine = "echo '__complete'\n"
	// waitForTERM keeps niwa running until runShellInit stops the command.
	waitForTERM = "touch \"$RECORDS/waiting\"; exec sleep 60\n"
)

// TestShellInitKeepsTheCallersHomeOut: every niwa command starts a missing
// session watcher for the HOME it runs under, and one started here would be
// the build under test and outlive the check.
func TestShellInitKeepsTheCallersHomeOut(t *testing.T) {
	callerHome := t.TempDir()
	r := runShellInit(t, callerHome, wrapperLine+completionLine)
	if r.err != nil {
		t.Fatalf("the command failed: %v\n%s", r.err, r.out)
	}
	if r.goHome != callerHome {
		t.Errorf("go build got HOME %q, want the caller's, %q, where its caches are", r.goHome, callerHome)
	}
	var args []string
	for _, c := range r.niwa {
		args = append(args, c.args)
		if c.home == callerHome {
			t.Errorf("%s: the check runs the built niwa with the caller's own `HOME`", c.args)
			continue
		}
		if filepath.Dir(c.home) != "/tmp" || c.isDir != "yes" {
			t.Errorf("%s: niwa's HOME is %q, want a folder straight below /tmp", c.args, c.home)
		}
		if c.inherited != "" {
			t.Errorf("%s: niwa got the caller's %s", c.args, c.inherited)
		}
	}
	if got, want := strings.Join(args, ", "), "shell-init bash, shell-init zsh"; got != want {
		t.Errorf("niwa ran as %q, want %q", got, want)
	}
	wantNothingLeft(t, r)
}

// TestShellInitCheckCatchesFaults runs the command over output it has to
// refuse. zsh runs second, so a fault only there shows that both are read.
func TestShellInitCheckCatchesFaults(t *testing.T) {
	const both = wrapperLine + completionLine
	for _, tc := range []struct{ name, body string }{
		{"the output is empty", ""},
		{"the wrapper function is missing", completionLine},
		{"the completion call is missing", wrapperLine},
		{"niwa fails", both + "exit 1\n"},
		{"the check is stopped with TERM", waitForTERM},
		{"only zsh's output is empty", "[ \"$2\" = zsh ] && exit 0\n" + both},
		{"only zsh's wrapper function is missing", "[ \"$2\" = zsh ] || " + wrapperLine + completionLine},
		{"only zsh's completion call is missing", wrapperLine + "[ \"$2\" = zsh ] || " + completionLine},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := runShellInit(t, t.TempDir(), tc.body)
			if r.err == nil {
				t.Errorf("the command passed:\n%s", r.out)
			}
			if len(r.niwa) == 0 {
				t.Fatalf("niwa never ran:\n%s", r.out)
			}
			wantNothingLeft(t, r)
		})
	}
}

// wantNothingLeft fails when a temporary HOME or the built niwa is still there.
func wantNothingLeft(t *testing.T, r shellInitRun) {
	t.Helper()
	for _, c := range r.niwa {
		if filepath.Dir(c.home) != "/tmp" {
			continue // not a folder the command made
		}
		if _, err := os.Lstat(c.home); !os.IsNotExist(err) {
			t.Errorf("%s is still there (%v)", c.home, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(r.workDir, "niwa-test")); !os.IsNotExist(err) {
		t.Errorf("niwa-test is still there (%v)", err)
	}
}

// TestShellInitProseShowsTheCommand: work-on.md shows the command as the map
// has it.
func TestShellInitProseShowsTheCommand(t *testing.T) {
	run := readMap(t).Commands["shell-init"].Run
	if want := "\n- `" + run[len(run)-1] + "`\n"; !strings.Contains(readRepo(t, prosePath), want) {
		t.Errorf("%s doesn't show the map's shell-init command:%s", prosePath, want)
	}
}
