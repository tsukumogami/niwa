//go:build unix

package workspace

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
)

// waitedForRefresh returns a function that starts a refresh of dir and comes back
// when it is between its two renames. The refresh goes on once something waits for
// dir's snapshot lock, or when the test ends.
func waitedForRefresh(t *testing.T, dir string) (begin func()) {
	t.Helper()
	marks := t.TempDir()
	mid, wait := filepath.Join(marks, "mid"), filepath.Join(marks, "wait")
	t.Setenv("NIWA_TEST_FAULT", "hold:"+mid+"@snapshot-swap-mid,hold:"+wait+"@snapshot-lock-wait")
	over := make(chan struct{})
	var ended sync.WaitGroup
	t.Cleanup(func() {
		close(over)
		ended.Wait()
	})
	return func() {
		if err := os.CopyFS(dir+".next", os.DirFS(dir)); err != nil {
			t.Error(err)
		}
		release, err := config.AcquireSnapshotLock(dir)
		if err != nil {
			t.Error(err)
			return
		}
		swapped := make(chan error, 1)
		go func() { swapped <- SwapSnapshotAtomic(dir, dir+".next", nil) }()
		for !faultFileExists(mid + ".held") {
			select {
			case err := <-swapped:
				release()
				t.Errorf("the refresh wasn't held: %v", err)
				return
			case <-time.After(5 * time.Millisecond):
			}
		}
		ended.Add(1)
		go func() {
			defer ended.Done()
			for held := true; held; {
				select {
				case <-over:
					held = false
				case <-time.After(5 * time.Millisecond):
					held = !faultFileExists(wait + ".held")
				}
			}
			_ = os.WriteFile(mid, nil, 0o600)
			if err := <-swapped; err != nil {
				t.Errorf("the refresh: %v", err)
			}
			release()
			_ = os.WriteFile(wait, nil, 0o600)
		}()
	}
}

// The look reads the workspace's config and its env files by their paths, and
// these reads don't wait for a refresh. One that begins after the overlays were
// looked up makes the look start again, and its first read is the one that waits.
func TestLookIsMadeAgainWhenARefreshBeginsInTheMiddle(t *testing.T) {
	for _, before := range []string{config.ConfigFile, "env files"} {
		t.Run(before, func(t *testing.T) {
			req := optionalRequest(t, projectVault{"team": teamAnswers}, optionalDecls)
			req.Timeout = time.Minute
			useOverlay(t, &req, "[env.vars]\nX = \"x\"\n")
			putText(t, configFile(&req, "env/workspace.env"), "X=1\n")

			begin := waitedForRefresh(t, configFile(&req, ""))
			var steps []string
			prev := lookReads
			lookReads = func(what string) {
				if what == before && !slices.Contains(steps, before) {
					begin()
				}
				steps = append(steps, what)
			}
			t.Cleanup(func() { lookReads = prev })

			l, err := lookForNames(req, []string{"OPT_KEY"})
			if err != nil {
				t.Fatalf("the look failed: %v", err)
			}
			if _, ok := l.files[configFile(&req, "env/workspace.env")]; !ok {
				t.Error("the look that stands read no env file")
			}
			if n := len(steps) - slices.Index(steps, before) - 1; n < 1 {
				t.Errorf("the look wasn't made again: %q", steps)
			}

			lookReads = prev
			assertOptional(t, ResolveHookSecrets(context.Background(), req), true, "", CauseSecretNoValue)
		})
	}
}
