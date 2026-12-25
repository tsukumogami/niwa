package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/mounts"
)

// useMounts makes list the mounts for this test. A real mount takes root.
func useMounts(t *testing.T, list func() ([]string, error)) {
	t.Helper()
	t.Cleanup(mounts.SetListForTest(list))
}

// mountTestWorkspace is a workspace named as the system lists a mount in it:
// with no link in its path, which macOS's temporary directory has.
func mountTestWorkspace(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(destroySetupWorkspace(t))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func assertStillThere(t *testing.T, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("%s is gone: %v", p, err)
		}
	}
}

func assertStoppedAtMount(t *testing.T, err error, point string) {
	t.Helper()
	var mounted *mounts.MountedError
	if !errors.As(err, &mounted) || mounted.Path != point {
		t.Fatalf("got %v; want it stopped at the mount %s", err, point)
	}
}

func TestDestroyInstanceStopsAtAMount(t *testing.T) {
	root := mountTestWorkspace(t)
	inst := destroySetupInstance(t, root, "alpha")
	point := filepath.Join(inst, "disk")
	theirs := filepath.Join(point, "theirs")
	if err := os.Mkdir(point, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(theirs, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	plan, err := PrepareDestroy(root, inst)
	if err != nil {
		t.Fatal(err)
	}

	useMounts(t, func() ([]string, error) { return []string{"/", point}, nil })
	for name, remove := range map[string]func() error{
		"DestroyInstance": func() error { return DestroyInstance(root, inst) },
		"a prepared plan": func() error { return plan.Remove(inst) },
	} {
		err := remove()
		assertStoppedAtMount(t, err, point)
		var started *RemovalStartedError
		if errors.As(err, &started) {
			t.Errorf("%s: says the removal had started: %v", name, err)
		}
		assertStillThere(t, theirs)
	}
	if st, err := LoadState(inst); err != nil || st.EffectiveLifecycle() != LifecycleReady {
		t.Errorf("the marker changed: %v, %v", st, err)
	}

	useMounts(t, func() ([]string, error) { return nil, errors.New("no such list") })
	if err := DestroyInstance(root, inst); err == nil || !strings.Contains(err.Error(), "no such list") {
		t.Errorf("mounts that can't be read: %v", err)
	}
	assertStillThere(t, theirs)
}

func TestDestroyWorkspaceStopsAtAMountBeforeAnythingGoes(t *testing.T) {
	for _, at := range []string{"", "beta/app", "disk"} {
		t.Run("at root/"+at, func(t *testing.T) {
			root := mountTestWorkspace(t)
			a, b := destroySetupInstance(t, root, "alpha"), destroySetupInstance(t, root, "beta")
			point := filepath.Join(root, filepath.FromSlash(at))
			if err := os.MkdirAll(point, 0o755); err != nil {
				t.Fatal(err)
			}
			useMounts(t, func() ([]string, error) { return []string{"/", point}, nil })
			assertStoppedAtMount(t, DestroyWorkspace(root, DestroyWorkspaceOpts{}), point)
			assertStillThere(t, a, b, point)
		})
	}
}

// Something mounted while the instances go is seen before the next one, and
// before the root.
func TestDestroyWorkspaceLooksForAMountAgain(t *testing.T) {
	root := mountTestWorkspace(t)
	a, b := destroySetupInstance(t, root, "alpha"), destroySetupInstance(t, root, "beta")
	disk := filepath.Join(root, "disk")
	if err := os.Mkdir(disk, 0o755); err != nil {
		t.Fatal(err)
	}
	gone := func(p string) bool {
		_, err := os.Lstat(p)
		return os.IsNotExist(err)
	}
	point := b
	useMounts(t, func() ([]string, error) {
		if gone(a) {
			return []string{"/", point}, nil
		}
		return []string{"/"}, nil
	})
	assertStoppedAtMount(t, DestroyWorkspace(root, DestroyWorkspaceOpts{}), b)
	assertStillThere(t, b, disk)

	point = disk
	useMounts(t, func() ([]string, error) {
		if gone(b) {
			return []string{"/", point}, nil
		}
		return []string{"/"}, nil
	})
	assertStoppedAtMount(t, DestroyWorkspace(root, DestroyWorkspaceOpts{}), disk)
	assertStillThere(t, disk, filepath.Join(root, ".niwa", "workspace.toml"))
}
