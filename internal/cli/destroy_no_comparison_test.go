package cli

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The remote's main has moved on and the scan can't fetch its new commit, so
// it couldn't compare anything with it. The rule's own checks read the remote
// and find nothing, so that one finding is all that refuses the removal, and
// it gives no count of commits against a branch nobody could read. With the
// fetch working the same instance goes.
func TestDestroyRefusesWhenOnlyTheComparisonCouldNotBeMade(t *testing.T) {
	for _, broken := range []bool{true, false} {
		t.Run(map[bool]string{true: "the fetch fails", false: "the fetch works"}[broken], func(t *testing.T) {
			lockTestHome(t)
			root, clone := destroyScanInstance(t, nil)
			url := strings.TrimSpace(passGitOut(t, clone, "config", "--get", "remote.origin.url"))
			tmp := canonicalTempDir(t)
			other := filepath.Join(tmp, "other")
			passGit(t, tmp, "clone", "-q", url, other)
			writeTestFile(t, filepath.Join(other, "last.txt"), "last\n")
			passGit(t, other, "add", "last.txt")
			passGit(t, other, "commit", "-q", "-m", "main moves on")
			passGit(t, other, "push", "-q", "origin", "main")
			if broken {
				prev := removalpass.ExtraScanOptions
				t.Cleanup(func() { removalpass.ExtraScanOptions = prev })
				removalpass.ExtraScanOptions = append(prev[:len(prev):len(prev)],
					workspace.WithRemoteFetch(func(context.Context, string, string, []string) (string, error) {
						return "", errors.New("fetching from origin: fatal: unable to access")
					}))
			}

			stderr := quietDestroyCmd()
			err := runDestroy(destroyCmd, []string{"alpha"})
			if !broken {
				if err != nil {
					t.Fatalf("destroy with the fetch working: %v\n%s", err, stderr)
				}
				return
			}
			if err == nil {
				t.Fatal("destroy went ahead; want it refused, since nothing could be compared")
			}
			assertInstancesExist(t, root, "alpha")
			said := stderr.String() + err.Error()
			if n := strings.Count(said, "could not check: "); n != 1 {
				t.Errorf("destroy names %d checks; the test needs the comparison to be the only one:\n%s", n, said)
			}
			if !strings.Contains(said, "couldn't compare with origin/main: fetching from origin: fatal: unable to access") {
				t.Errorf("destroy doesn't say that nothing could be compared:\n%s", said)
			}
			if strings.Contains(said, "not on any remote default branch") {
				t.Errorf("destroy counts commits against a branch it couldn't read:\n%s", said)
			}
		})
	}
}
