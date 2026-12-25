package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Work that arrives in an instance while a removal is under way: after niwa
// judged the instance and before it deletes anything. Whatever would have
// kept the instance before the removal keeps it then too.

// waitingGate is a [session.before_remove] command body that writes began and
// allows the removal once done is there. The command waits for the file, not
// for a fixed time, so what the test puts in is always in place before the
// removal goes on.
func waitingGate(began, done string) string {
	return fmt.Sprintf("command = %q\ntimeout = \"60s\"\n",
		fmt.Sprintf("touch '%s'; while [ ! -e '%s' ]; do sleep 0.05; done", began, done))
}

// whileTheGateRuns declares a waitingGate in root's workspace configuration
// and runs put once the command has started, while the command waits. The
// returned function reports whether put ran, and is called after the removal.
func whileTheGateRuns(t *testing.T, root string, put func()) (ran func() bool) {
	t.Helper()
	dir := t.TempDir()
	began, done := filepath.Join(dir, "began"), filepath.Join(dir, "done")
	appendBeforeRemoveConfig(t, root, waitingGate(began, done))
	stop, finished := make(chan struct{}), make(chan bool, 1)
	go func() {
		for {
			if _, err := os.Stat(began); err == nil {
				put()
				finished <- os.WriteFile(done, nil, 0o644) == nil
				return
			}
			select {
			case <-stop:
				finished <- false
				return
			case <-time.After(10 * time.Millisecond):
			}
		}
	}()
	return func() bool {
		close(stop)
		return <-finished
	}
}

// putLate writes a file at p, making its directory, without ending the test:
// it runs beside the test's own goroutine.
func putLate(t *testing.T, p string) {
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Error(err)
	}
	if err := os.WriteFile(p, []byte("work\n"), 0o644); err != nil {
		t.Error(err)
	}
}

// lateClone makes a clone outside the instance that holds a commit nothing
// else has, ready to be moved in with one rename.
func lateClone(t *testing.T, from string) string {
	t.Helper()
	dir := filepath.Join(canonicalTempDir(t), "late")
	passGit(t, filepath.Dir(dir), "clone", "-q", from, dir)
	passGit(t, dir, "commit", "-q", "--allow-empty", "-m", "only here")
	return dir
}

func TestReap_WorkThatArrivesWhileBeforeRemoveRunsKeepsTheInstance(t *testing.T) {
	for _, c := range []struct {
		name, want string
		put        func(t *testing.T, f passFixture, clone string)
	}{
		{"a file in the root", "changed during the pass: loose.txt", func(t *testing.T, f passFixture, _ string) {
			putLate(t, filepath.Join(f.inst, "loose.txt"))
		}},
		{"a file in a new folder", "changed during the pass: notes/plan.txt", func(t *testing.T, f passFixture, _ string) {
			putLate(t, filepath.Join(f.inst, "notes", "plan.txt"))
		}},
		{"a new clone with a commit of its own", "changed during the pass: late: ", func(t *testing.T, f passFixture, clone string) {
			if err := os.Rename(clone, filepath.Join(f.inst, "late")); err != nil {
				t.Error(err)
			}
		}},
		{"an untracked file in a clone that was there", "changed during the pass: tools/app/new.txt", func(t *testing.T, f passFixture, _ string) {
			putLate(t, filepath.Join(f.clone, "new.txt"))
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newPassFixture(t)
			clone := lateClone(t, f.clone)
			ran := whileTheGateRuns(t, f.root, func() { c.put(t, f, clone) })

			n, err := reapWorkspace(f.root, f.jobsDir, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			if !ran() {
				t.Fatalf("the before_remove command never waited for the work\n%s", f.stderr.String())
			}
			if n != 0 || len(*f.destroyed) != 0 {
				t.Errorf("reaped %d, destroyed %v; want the instance kept: %q", n, *f.destroyed, c.want)
			}
			if out := f.stderr.String(); !strings.Contains(out, "niwa: kept test-ws-pass:") || !strings.Contains(out, c.want) {
				t.Errorf("reap output %q; want the kept line saying %q", out, c.want)
			}
		})
	}
}

// With nothing put in, a removal whose before_remove command waits goes
// through: nothing niwa writes on the way counts as new.
func TestReap_ACommandThatWaitsWithNothingPutInRemovesTheInstance(t *testing.T) {
	f := newPassFixture(t)
	ran := whileTheGateRuns(t, f.root, func() { time.Sleep(2 * time.Second) })
	n, err := reapWorkspace(f.root, f.jobsDir, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if !ran() {
		t.Fatal("the before_remove command never ran")
	}
	if n != 1 || len(*f.destroyed) != 1 || (*f.destroyed)[0] != f.inst {
		t.Errorf("reaped %d, destroyed %v; want %s removed\n%s", n, *f.destroyed, f.inst, f.stderr.String())
	}
}
