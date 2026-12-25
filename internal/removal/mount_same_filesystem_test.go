package removal

import (
	"os"
	"path/filepath"
	"testing"
)

// A folder mounted from the same filesystem has its tree's device number, so
// only the list of mounts tells it from an ordinary directory. The list is a
// prepared one: a real mount takes root.
func TestRemovalStopsAtAMountFromTheSameFilesystem(t *testing.T) {
	for name, tc := range map[string]struct {
		// at is the mount point, relative to the instance.
		at     string
		remove func(f wtFixture) error
	}{
		"in a worktree": {
			at:     "wt/deep/a",
			remove: func(f wtFixture) error { return RemoveWorktree(f.instance, f.wt, f.admin) },
		},
		"at a worktree": {
			at:     "wt",
			remove: func(f wtFixture) error { return RemoveWorktree(f.instance, f.wt, f.admin) },
		},
		"in a worktree's admin directory": {
			at:     "app/.git/worktrees/wt/logs",
			remove: func(f wtFixture) error { return RemoveWorktree(f.instance, f.wt, f.admin) },
		},
		"in a build tree": {
			at:     "app/target/debug",
			remove: func(f wtFixture) error { return TrimTree(f.instance, "app/target/") },
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newWorktreeFixture(t)
			built := filepath.Join(f.clone, "target", "app.o")
			writeFile(t, built, "object")
			point := filepath.Join(f.instance, filepath.FromSlash(tc.at))
			theirs := filepath.Join(point, "theirs")
			writeFile(t, theirs, "theirs\n")
			useMountInfo(t, rootMount+mountLine(point))

			err := tc.remove(f)
			if _, statErr := os.Lstat(theirs); statErr != nil {
				t.Errorf("The files in the original folder are gone: %v", statErr)
			}
			wantStop(t, err, "unmount "+point+" first", false)
			f.assertKept(t)
			assertThere(t, built)
		})
	}
}
