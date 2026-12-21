package workspace

import (
	"context"
	"os/exec"
	"testing"
	"time"
)

// A scan given a context stops when the context ends. A slow merge-tree
// stands in for a large repository: each one takes two seconds, and the
// unmerged branch's check needs forty-one of them asked one at a time. The
// deadline is one second, so the scan returns within a few seconds rather
// than eighty, and every branch whose answer it never finished is still
// listed: the unit keeps.
func TestDurable_ScanEndsWithItsContext(t *testing.T) {
	f := contentFixture(t)
	withEachOnly(t)
	slow := func(c *scanConfig) {
		c.git = func(ctx context.Context, dir string, env []string, args ...string) (*exec.Cmd, error) {
			if len(args) > 0 && args[0] == "merge-tree" {
				argv := append([]string{"-c", `sleep 2; exec git -C "$0" "$@"`, dir}, args...)
				cmd := exec.CommandContext(ctx, "sh", argv...)
				cmd.Env = append(cmd.Environ(), env...)
				return cmd, nil
			}
			return plainGitCommand(ctx, dir, env, args...)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	start := time.Now()
	s := f.scan(slow, WithContext(ctx))
	if took := time.Since(start); took > 15*time.Second {
		t.Fatalf("the scan ran %s past a one-second context", took)
	}
	for _, b := range []string{"merged-plus-one", "merged-plus-one-copy", "unmerged"} {
		if len(branchLosses(s, b)) == 0 {
			t.Errorf("branch %s holds a commit main lacks, and a cut-short scan didn't list it", b)
		}
	}
	if len(allLosses(s)) == 0 {
		t.Fatal("a scan cut short reported the instance clean")
	}
}
