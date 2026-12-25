package mounts

import (
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

// fakeFsstat answers as getfsstat does for the number of mounts total returns
// at each call: it fills what fits and says how many it filled.
func fakeFsstat(total func() int) func([]unix.Statfs_t, int) (int, error) {
	return func(buf []unix.Statfs_t, _ int) (int, error) {
		n := total()
		if buf == nil {
			return n, nil
		}
		n = min(n, len(buf))
		for i := range n {
			copy(buf[i].Mntonname[:], fmt.Sprintf("/m%d", i))
		}
		return n, nil
	}
}

func TestListWithAsksAgainWhenMountsWereAdded(t *testing.T) {
	calls := 0
	got, err := listWith(fakeFsstat(func() int {
		calls++
		if calls == 1 {
			return 2
		}
		return 15
	}))
	if err != nil || len(got) != 15 || got[14] != "/m14" {
		t.Fatalf("got %q, %v; want all 15", got, err)
	}
}

func TestListWithRefusesAListItCantReadWhole(t *testing.T) {
	calls := 0
	if got, err := listWith(fakeFsstat(func() int { calls++; return 1000 * calls * calls })); err == nil {
		t.Fatalf("got %d mounts; want an error", len(got))
	}
	failed := errors.New("refused")
	if _, err := listWith(func([]unix.Statfs_t, int) (int, error) { return 0, failed }); !errors.Is(err, failed) {
		t.Fatalf("got %v; want %v", err, failed)
	}
}

// A small disk image, attached inside a temporary directory, is a real mount.
func TestUnderFindsAnAttachedDiskImage(t *testing.T) {
	dir := realTemp(t)
	point := mkdir(t, filepath.Join(dir, "unit", "Volume"))
	image := filepath.Join(dir, "image.dmg")
	run := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("/usr/bin/hdiutil", args...).CombinedOutput(); err != nil {
			t.Fatalf("hdiutil %s: %v\n%s", args[0], err, out)
		}
	}
	run("create", "-size", "2m", "-fs", "HFS+", "-volname", "niwamounts", image)
	run("attach", image, "-nobrowse", "-mountpoint", point)
	t.Cleanup(func() { run("detach", point, "-force") })

	for _, asked := range []string{
		filepath.Join(dir, "unit"),
		point,
		filepath.Join(dir, "UNIT"),
		filepath.Join(dir, "UNIT", "VOLUME"),
	} {
		var mounted *MountedError
		if err := Under(asked); !errors.As(err, &mounted) {
			t.Errorf("Under(%s): %v; want the attached image", asked, err)
		} else {
			t.Logf("Under(%s) names %s", asked, mounted.Path)
		}
	}
	if err := Under(mkdir(t, filepath.Join(dir, "beside"))); err != nil {
		t.Errorf("a directory beside it: %v", err)
	}
}
