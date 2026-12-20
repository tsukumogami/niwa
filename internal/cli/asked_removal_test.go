package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// ---- a removal asked for by name, with an unfinished run in the instance ----
//
// niwa cleanup, niwa retire and niwa destroy each name the instance to
// remove. When every session mapped to it is stopped or gone and no process
// is left in it, a workflow run nobody finished doesn't keep it. Every test
// here runs the three commands over the same fixture.

// askedRun is the name of the fixture's unfinished run.
const askedRun = "fix_login"

// askedRemoval is the retire fixture (one dispatched session, stopped and
// still listed by Claude Code, its instance's clone clean) with a pre-removal
// command that answers as a workspace's koto check does: an unfinished run
// keeps the path unless niwa says the path's sessions ended, and a store it
// can't read keeps it either way. The run lives in runs, outside the
// instance.
type askedRemoval struct {
	retireFixture
	runs string
	// seen logs the NIWA_REMOVE_SESSIONS_ENDED of every ask.
	seen string
}

func newAskedRemoval(t *testing.T) askedRemoval {
	t.Helper()
	f := askedRemoval{retireFixture: newRetireFixture(t, true)}
	t.Setenv("HOME", f.home)
	// Cleanup asks Claude Code to remove the session by the short id its
	// mapping holds.
	m, err := workspace.ReadSessionMapping(f.root, passSessionID)
	if err != nil {
		t.Fatal(err)
	}
	m.Handle = passSessionID[:8]
	if err := workspace.WriteSessionMapping(f.root, m); err != nil {
		t.Fatal(err)
	}
	prevCleanup, prevDestroy := cleanupPlace, destroyPlace
	t.Cleanup(func() { cleanupPlace, destroyPlace = prevCleanup, prevDestroy })
	cleanupPlace = func(string) attribution.Attribution { return testPerson }
	destroyPlace = func(string) attribution.Attribution { return testPerson }

	dir := t.TempDir()
	f.runs = filepath.Join(dir, "runs")
	f.seen = filepath.Join(dir, "seen.log")
	writeTestFile(t, filepath.Join(f.runs, askedRun, "state"), "implementation\n")
	writeTestFile(t, filepath.Join(f.runs, askedRun, "log"), "entry\nanalysis\nimplementation\n")
	script := filepath.Join(dir, "needed.sh")
	writeTestFile(t, script, fmt.Sprintf(`printf '[%%s]\n' "${NIWA_REMOVE_SESSIONS_ENDED-unset}" >> '%s'
if [ ! -r '%s/%s/state' ]; then
  echo "needed: the session store can't be read"
  exit 1
fi
if [ "${NIWA_REMOVE_SESSIONS_ENDED-}" = 1 ]; then exit 0; fi
echo "needed: session %s has an unfinished run; release it with koto cancel %s"
exit 1
`, f.seen, f.runs, askedRun, askedRun, askedRun))
	appendBeforeRemoveConfig(t, f.root, fmt.Sprintf("command = %q", fmt.Sprintf("/bin/sh '%s'", script)))
	return f
}

// askedCommands are the three commands a person or a coordinator names an
// instance to. Each returns everything the command printed, its error's text
// included, and the error.
var askedCommands = []struct {
	name string
	run  func(t *testing.T, f askedRemoval) (string, error)
}{
	{"cleanup", func(t *testing.T, f askedRemoval) (string, error) {
		out, errOut, err := runCleanupCommand(t, "--workspace", f.root, "test-ws-pass")
		return askedOutput(out, errOut, err), err
	}},
	{"retire", func(t *testing.T, f askedRemoval) (string, error) {
		out, errOut, err := f.run(t, "test-ws-pass")
		return askedOutput(out, errOut, err), err
	}},
	{"destroy", func(t *testing.T, f askedRemoval) (string, error) {
		chdirTo(t, f.root)
		stderr := quietDestroyCmd()
		setDestroyFlags(t, false, false, "")
		err := runDestroy(destroyCmd, []string{"test-ws-pass"})
		return askedOutput(stderr.String(), err), err
	}},
}

func askedOutput(parts ...any) string {
	var b strings.Builder
	for _, p := range parts {
		if p != nil {
			fmt.Fprintln(&b, p)
		}
	}
	return b.String()
}

// removed reports whether the instance is gone from disk.
func (f askedRemoval) removedFromDisk(t *testing.T) bool {
	t.Helper()
	_, err := os.Stat(f.inst)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return err != nil
}

// runUntouched asserts the unfinished run reads as it did before the command.
func (f askedRemoval) runUntouched(t *testing.T) {
	t.Helper()
	for name, want := range map[string]string{
		"state": "implementation\n",
		"log":   "entry\nanalysis\nimplementation\n",
	} {
		got, err := os.ReadFile(filepath.Join(f.runs, askedRun, name))
		if err != nil || string(got) != want {
			t.Errorf("the run's %s reads %q (%v) after the command; want %q", name, got, err, want)
		}
	}
}

// A stopped session Claude Code still lists, no process and one unfinished
// run: each command removes the instance and leaves the run as it was.
func TestAskedRemoval_AnUnfinishedRunDoesntHoldAStoppedSessionsInstance(t *testing.T) {
	for _, c := range askedCommands {
		t.Run(c.name, func(t *testing.T) {
			f := newAskedRemoval(t)
			out, err := c.run(t, f)
			if err != nil || !f.removedFromDisk(t) {
				t.Errorf("niwa %s kept the instance of a stopped session (error %v):\n%s%s", c.name, err, out, f.stderr.String())
			}
			f.runUntouched(t)
		})
	}
}
