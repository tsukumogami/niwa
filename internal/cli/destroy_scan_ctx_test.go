package cli

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The question's scan, unforced, runs every git call under the unit's
// context, so a unit whose budget ends stops scanning there. A scan whose
// context ended is an error, which keeps the unit, even though the calls the
// deadline killed read as repositories the scan couldn't read.
func TestDestroyScan_UnforcedEndsWithItsContext(t *testing.T) {
	instanceDir, _, _ := forkFixture(t)
	root := filepath.Dir(instanceDir)
	env := removal.NewEnv(root, canonicalTempDir(t), os.Getenv("PATH"))
	defer env.Close()

	ctx, cancel := context.WithCancel(context.Background())
	var mu sync.Mutex
	calls, live := 0, 0
	prev := removalpass.ExtraScanOptions
	removalpass.ExtraScanOptions = []workspace.ScanOption{
		workspace.WithNetworkTimeout(10 * time.Second),
		workspace.WithGitCommand(func(c context.Context, dir string, e []string, args ...string) (*exec.Cmd, error) {
			mu.Lock()
			calls++
			if calls == 3 {
				// The unit's budget ends part-way through the scan.
				cancel()
			}
			if calls > 3 && c.Err() == nil {
				live++
			}
			mu.Unlock()
			return plainScanGit(c, dir, e, args...)
		}),
	}
	t.Cleanup(func() { removalpass.ExtraScanOptions = prev })

	wt := removalpass.NewDestroyWorktrees(context.Background(), root, instanceDir, false)
	defer wt.Close()
	res := removalpass.RunDestroyScan(ctx, env, root, instanceDir, wt, release.Set{}, false)
	if res.Judging != nil && res.Judging != wt {
		defer res.Judging.Close()
	}
	if calls <= 3 {
		t.Fatalf("the fixture's scan made only %d git calls; the test needs more", calls)
	}
	if live > 0 {
		t.Errorf("the scan check ran out of time, yet %d git calls after that were built under a context that hadn't ended", live)
	}
	if res.Err == nil {
		t.Fatal("a scan whose context ended returned no error, so nothing keeps the unit")
	}
}
