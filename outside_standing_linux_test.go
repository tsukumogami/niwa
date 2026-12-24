package niwa_test

import (
	"os"
	"os/exec"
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
	const role = "NIWA_TEST_STANDING_ROLE"
	itself := func(env ...string) *exec.Cmd {
		cmd := exec.Command(os.Args[0], "-test.run=^TestACaseThatNeedsNobodyAboveSaysSo$", "-test.v")
		cmd.Env = env
		return cmd
	}
	switch as := os.Getenv(role); as {
	case "case":
		needsNobodyAbove(t, fixturews.New(t))
		return
	case "marked", "unreadable":
		must(t, unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0))
		if as == "unreadable" {
			must(t, unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0))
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
		if c.as == "unreadable" && os.Geteuid() == 0 {
			t.Log("root can read every process")
			continue
		}
		for _, ci := range []string{"", "true"} {
			out, err := itself("TMPDIR="+t.TempDir(), "CI="+ci, role+"="+c.as, c.env).CombinedOutput()
			got := string(out)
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
