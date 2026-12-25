package niwa_test

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/tsukumogami/niwa/internal/checkrun"
	"github.com/tsukumogami/niwa/internal/testutil/fixturews"
)

// Under a process that adopts orphans and belongs to an agent session, or
// can't be read, a case that needs nobody above the program says that it
// didn't run: skipped, and failed in CI. The test runs itself twice over, as
// the process that adopts and, below it, as the case.
func TestACaseThatNeedsNobodyAboveSaysSo(t *testing.T) {
	const (
		role = "NIWA_TEST_STANDING_ROLE"
		// readable is what the case prints when it can read the variables of
		// the process that adopts.
		readable = "the variables of the process above can be read"
	)
	itself := func(env ...string) *exec.Cmd {
		cmd := exec.Command(os.Args[0], "-test.run=^TestACaseThatNeedsNobodyAboveSaysSo$", "-test.v")
		cmd.Env = env
		return cmd
	}
	switch as := os.Getenv(role); as {
	case "case":
		// Tried with the look's own read, from below the process, where the
		// look reads it too. Only a missing right makes it unreadable, and it
		// counts as read only when the role it started with is there.
		env, err := variables(procRoot, strconv.Itoa(os.Getppid()))
		switch {
		case err == nil && strings.Contains(string(env), role+"="):
			t.Log(readable)
		case !errors.Is(err, fs.ErrPermission):
			t.Fatalf("trying to read the process above gave %d bytes without its role, and %v", len(env), err)
		}
		needsNobodyAbove(t, fixturews.New(t))
		return
	case "marked", "unreadable":
		must(t, unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0))
		if as == "unreadable" {
			must(t, unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0))
			// Read back, so that a process that never became unreadable fails
			// the test, rather than passing for one that this user can read.
			if dumpable, err := unix.PrctlRetInt(unix.PR_GET_DUMPABLE, 0, 0, 0, 0); err != nil || dumpable != 0 {
				t.Fatalf("the process is still dumpable (%d, %v)", dumpable, err)
			}
		}
		out, err := itself("TMPDIR="+t.TempDir(), "CI="+os.Getenv("CI"), role+"=case").CombinedOutput()
		t.Logf("%s", out)
		must(t, err)
		return
	}

	const line = "standing-alone: did not run: session-above"
	for _, c := range []struct{ as, env, sign string }{
		{"marked", "CLAUDECODE=1", " started with CLAUDECODE set"},
		{"unreadable", "LANG=C", " has variables that can't be read"},
	} {
		for _, ci := range []string{"", "true"} {
			out, err := itself("TMPDIR="+t.TempDir(), "CI="+ci, role+"="+c.as, c.env).CombinedOutput()
			got := string(out)
			if c.as == "unreadable" && strings.Contains(got, readable) {
				// Root with the ptrace capability reads every process. Root
				// without it, as in a default container, doesn't.
				t.Log("this user can read a process that isn't dumpable, so none is unreadable")
				break
			}
			ended := err == nil && strings.Contains(got, "--- SKIP: ")
			if ci != "" {
				ended = err != nil && strings.Contains(got, checkrun.ListFile)
			}
			if !ended || !strings.Contains(got, line) || !strings.Contains(got, c.sign) {
				t.Errorf("with CI=%q, under a process that is %s, the case ended with %v and printed\n%s", ci, c.as, err, got)
			}
		}
	}
}

// The look at the processes above a program goes up to process 1 and judges it
// too. No other test shows that on a host whose process 1 isn't an agent, so
// this one hands the look a process table of its own.
func TestTheLookAboveReachesProcess1(t *testing.T) {
	w := fixturews.New(t)
	for _, c := range []struct{ name, first, want string }{
		{"an agent", "claude", `process 1 ("claude"), above the program, is an agent`},
		{"no agent", "init", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			table := t.TempDir()
			// 40 is the program and 30 a shell in its session. 20 is what
			// adopted that shell, and process 1 has no parent.
			for _, p := range []struct{ pid, parent, session, name string }{
				{"40", "30", "30", "sh"},
				{"30", "20", "30", "sh"},
				{"20", "1", "20", "adopter"},
				{"1", "0", "1", c.first},
			} {
				dir := filepath.Join(table, p.pid)
				must(t, os.Mkdir(dir, 0o755))
				uid := strconv.Itoa(os.Geteuid())
				status := "Name:\t" + p.name + "\nPPid:\t" + p.parent +
					"\nUid:\t" + strings.Join([]string{uid, uid, uid, uid}, "\t") + "\nNSsid:\t" + p.session + "\n"
				must(t, os.WriteFile(filepath.Join(dir, "status"), []byte(status), 0o644))
				must(t, os.WriteFile(filepath.Join(dir, "cmdline"), []byte(p.name+"\x00"), 0o644))
				must(t, os.WriteFile(filepath.Join(dir, "environ"), []byte("LANG=C\x00"), 0o644))
			}
			if got := signAbove(t, w, table, "40"); got != c.want {
				t.Errorf("with %s as process 1, the look above the program found %q, want %q", c.name, got, c.want)
			}
		})
	}
}
