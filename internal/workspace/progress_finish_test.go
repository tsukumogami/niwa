package workspace

import (
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/mirror"
)

// heldMirrorSink holds one repository's mirror lock, as another niwa command
// would, so that repository's mirror fill can't end. It lets the lock go when
// the other repository is reported finished, recording that the lock was still
// held then, or after a deadline, so a run that never reports the other
// repository first still ends.
type heldMirrorSink struct {
	recordingSink
	fast    string
	release func()
	once    sync.Once
	// finishedWhileHeld is set when fast's repo-finished arrived while the
	// slow repository's mirror fill was still waiting on the lock.
	finishedWhileHeld bool
}

func (s *heldMirrorSink) RepoFinished(name, outcome, reason, detail string) {
	s.recordingSink.RepoFinished(name, outcome, reason, detail)
	if name == s.fast {
		s.once.Do(func() {
			s.finishedWhileHeld = true
			s.release()
		})
	}
}

// createHoldingMirror runs a KeepGoing create of app and lib from sb with
// lib's mirror lock held until app is reported finished, and returns the
// create and the sink.
func createHoldingMirror(t *testing.T, sb borrowSandbox) (settingCreate, *heldMirrorSink) {
	t.Helper()
	sink := &heldMirrorSink{fast: "app"}
	c := createWithSettingOpts(t, sb, "", func(c settingCreate) CreateOptions {
		release, err := filelock.TryFileLock(mirror.LockPath(c.home, c.workspaceRoot, "lib"), "another niwa command")
		if err != nil {
			t.Fatal(err)
		}
		sink.release = release
		// The deadline lets go of the lock in a run that waits on lib's mirror
		// before it reports app; the run then fails below rather than waiting
		// out mirror.DefaultLockWait.
		timer := time.AfterFunc(10*time.Second, func() { sink.once.Do(release) })
		t.Cleanup(func() {
			timer.Stop()
			sink.once.Do(release)
		})
		return CreateOptions{Progress: sink, KeepGoing: true}
	})
	return c, sink
}

// A repository whose clone ends is reported finished then, not once every
// other repository's clone has ended: lib's mirror fill is held up behind
// another command's lock, and app's repo-finished still arrives while it
// waits (tsukumogami/niwa#880). lib then fills its mirror and borrows from
// it, which it could not have done had its wait run out first.
func TestCreateWith_AFastRepoFinishesBeforeASlowOnesCloneEnds(t *testing.T) {
	c, sink := createHoldingMirror(t, newBorrowSandbox(t))
	if c.err != nil {
		t.Fatalf("CreateWith: %v\n%s", c.err, c.stderr)
	}
	if !sink.finishedWhileHeld {
		t.Fatalf("app's finished or failed event arrived only after lib's mirror fill had ended: %q", sink.calls)
	}
	c.requireBorrows(t, "app")
	c.requireBorrows(t, "lib")
	requireOneStartBeforeFinish(t, sink.calls)
}

// A repository whose clone fails is reported failed when it fails, while a
// slower repository's mirror fill is still under way.
func TestCreateWith_AFailedRepoIsReportedBeforeASlowOnesCloneEnds(t *testing.T) {
	sb := newBorrowSandbox(t)
	sb.remotes["app"] = filepath.Join(t.TempDir(), "missing.git")
	c, sink := createHoldingMirror(t, sb)
	if c.err != nil {
		t.Fatalf("CreateWith: %v\n%s", c.err, c.stderr)
	}
	if !sink.finishedWhileHeld {
		t.Fatalf("app's finished or failed event arrived only after lib's mirror fill had ended: %q", sink.calls)
	}
	failed := false
	for _, call := range sink.calls {
		if strings.HasPrefix(call, "repo-finished app failed ") {
			failed = true
		}
	}
	if !failed {
		t.Fatalf("app was not reported failed: %q", sink.calls)
	}
	c.requireBorrows(t, "lib")
	requireOneStartBeforeFinish(t, sink.calls)
}
