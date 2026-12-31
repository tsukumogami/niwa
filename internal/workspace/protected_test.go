package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/protect"
)

// protectedFixture is a workspace in a home of the test's own, with the
// instances ws+x-1, which is protected, and ws+x-2, which isn't.
func protectedFixture(t *testing.T) (home, root, kept, free string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	root = filepath.Join(home, "ws+x")
	kept, free = filepath.Join(root, "ws+x-1"), filepath.Join(root, "ws+x-2")
	for i, dir := range []string{kept, free} {
		if err := os.MkdirAll(filepath.Join(dir, StateDir), 0o755); err != nil {
			t.Fatal(err)
		}
		st := &InstanceState{InstanceName: filepath.Base(dir), Created: time.Date(2030, 1, 1, i, 0, 0, 0, time.UTC)}
		if err := SaveState(dir, st); err != nil {
			t.Fatal(err)
		}
	}
	protectInstance(t, home, root, kept)
	return home, root, kept, free
}

func protectInstance(t *testing.T, home, root, dir string) {
	t.Helper()
	f := ProtectFacts(dir)
	e := protect.Entry{Instance: f.Folder, Name: f.Name, Created: f.Created, At: time.Date(2030, 2, 1, 0, 0, 0, 0, time.UTC), Reason: "only copy",
		By: attribution.Attribution{Kind: attribution.Person, Evidence: "a terminal"}}
	if _, err := protect.Add(home, root, f, e); err != nil {
		t.Fatal(err)
	}
}

func stillThere(t *testing.T, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("%s is gone: %v", p, err)
		}
	}
}

func TestDestroyInstance_KeepsProtected(t *testing.T) {
	home, root, kept, free := protectedFixture(t)
	if err := DestroyInstance(root, kept); !errors.Is(err, protect.ErrProtected) {
		t.Errorf("err = %v", err)
	}
	if st, err := LoadState(kept); err != nil || st.EffectiveLifecycle() == LifecycleRemoving {
		t.Errorf("the marker was changed: %+v, %v", st, err)
	}

	// Protected between the plan and the deletion.
	p, err := PrepareDestroy(root, free)
	if err != nil {
		t.Fatal(err)
	}
	protectInstance(t, home, root, free)
	if err := p.Remove(free); !errors.Is(err, protect.ErrProtected) {
		t.Errorf("err = %v", err)
	}
	stillThere(t, kept, free, statePath(kept), statePath(free))
}

// An entry whose instance niwa doesn't find keeps the whole workspace, since the
// instance may be on a disk that isn't mounted. It doesn't keep the folder of a
// create that failed, which is a new one.
func TestAnEntryWithoutAnInstance(t *testing.T) {
	home, root, kept, free := protectedFixture(t)
	away := filepath.Join(home, "away")
	if err := os.Rename(kept, away); err != nil {
		t.Fatal(err)
	}
	opts := DestroyWorkspaceOpts{Home: home, BeforeInstanceRemoval: func(dir string) error {
		t.Errorf("the removal of %s began", dir)
		return nil
	}}
	if err := DestroyWorkspace(root, opts); !errors.Is(err, protect.ErrProtected) || !strings.Contains(err.Error(), "ws+x-1") || !strings.Contains(err.Error(), "finds no such instance") {
		t.Errorf("err = %v", err)
	}
	stillThere(t, free, protectedPath(home, root))

	made := filepath.Join(root, "ws+x-3")
	if err := os.Mkdir(made, 0o755); err != nil {
		t.Fatal(err)
	}
	failed := errors.New("the create failed")
	if err := (createFolder{path: made, owned: true}).discard(failed); !errors.Is(err, failed) {
		t.Errorf("err = %v", err)
	}
	if _, err := os.Lstat(made); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the failed create's folder stayed: %v", err)
	}
}

func protectedPath(home, root string) string {
	return filepath.Join(home, ".niwa", hostdir.WorkspaceKey(root), "protected.json")
}

func TestDestroyInstance_RenamedFolderStaysProtected(t *testing.T) {
	_, root, kept, _ := protectedFixture(t)
	renamed := filepath.Join(root, "other")
	if err := os.Rename(kept, renamed); err != nil {
		t.Fatal(err)
	}
	if err := DestroyInstance(root, renamed); !errors.Is(err, protect.ErrProtected) {
		t.Errorf("err = %v", err)
	}
	stillThere(t, renamed)
}

func TestDestroyInstance_UnreadableListKeepsAll(t *testing.T) {
	home, root, kept, free := protectedFixture(t)
	list := filepath.Join(home, ".niwa", hostdir.WorkspaceKey(root), "protected.json")
	if err := os.WriteFile(list, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{kept, free} {
		if err := DestroyInstance(root, dir); !errors.Is(err, protect.ErrProtected) {
			t.Errorf("%s: err = %v", dir, err)
		}
	}
	stillThere(t, kept, free)

	// Without a list nothing changes.
	if err := os.Remove(list); err != nil {
		t.Fatal(err)
	}
	if err := DestroyInstance(root, kept); err != nil {
		t.Error(err)
	}
}

// A workspace whose folder was moved finds its list under the old path.
func TestDestroyInstance_MovedWorkspace(t *testing.T) {
	home, root, _, _ := protectedFixture(t)
	moved := filepath.Join(home, "moved")
	if err := os.Rename(root, moved); err != nil {
		t.Fatal(err)
	}
	free := filepath.Join(moved, "ws+x-2")
	if err := DestroyInstance(moved, free); !errors.Is(err, protect.ErrProtected) || !strings.Contains(err.Error(), "--take-over") {
		t.Errorf("err = %v", err)
	}
	stillThere(t, free)
}

func TestDestroyWorkspace_KeepsProtected(t *testing.T) {
	home, root, kept, free := protectedFixture(t)
	opts := DestroyWorkspaceOpts{Home: home, BeforeInstanceRemoval: func(dir string) error {
		t.Errorf("the removal of %s began", dir)
		return nil
	}}
	err := DestroyWorkspace(root, opts)
	if !errors.Is(err, protect.ErrProtected) || !strings.Contains(err.Error(), "ws+x-1 is protected") {
		t.Errorf("err = %v", err)
	}
	stillThere(t, kept, free)

	// Protected while the removal runs: that instance and the root stay.
	list := filepath.Join(home, ".niwa", hostdir.WorkspaceKey(root), "protected.json")
	if err := os.Remove(list); err != nil {
		t.Fatal(err)
	}
	opts.BeforeInstanceRemoval = func(dir string) error {
		if dir == free {
			protectInstance(t, home, root, free)
		}
		return nil
	}
	if err := DestroyWorkspace(root, opts); !errors.Is(err, protect.ErrProtected) {
		t.Errorf("err = %v", err)
	}
	stillThere(t, free, list)

	if err := os.Remove(list); err != nil {
		t.Fatal(err)
	}
	opts.BeforeInstanceRemoval = nil
	if err := DestroyWorkspace(root, opts); err != nil {
		t.Error(err)
	}
}

// The list goes with a workspace that was removed whole, and no earlier.
func TestDestroyWorkspace_RemovesTheList(t *testing.T) {
	home, root, kept, _ := protectedFixture(t)
	w := protect.Withdrawal{By: attribution.Attribution{Kind: attribution.Person, Evidence: "a terminal"}, At: time.Now(), Reason: "done"}
	all := func(protect.Entry) bool { return true }
	if _, _, err := protect.Withdraw(home, root, all, all, w); err != nil {
		t.Fatal(err)
	}
	if err := DestroyWorkspace(root, DestroyWorkspaceOpts{Home: home}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(kept); err == nil {
		t.Error("the instance stayed")
	}
	if _, err := os.Lstat(hostdir.WorkspaceDir(home, root)); err == nil {
		t.Error("niwa's folder for the workspace stayed")
	}
}

func TestTakeBackInstance_KeepsProtected(t *testing.T) {
	home, root, kept, free := protectedFixture(t)
	failed := errors.New("the create failed")
	remove := func() error { t.Error("the removal ran"); return nil }
	keep := func(string) string { t.Error("the workspace was asked"); return "" }
	var left *LeftoverError
	if err := TakeBackInstance(root, kept, false, keep, remove, failed); !errors.As(err, &left) || !errors.Is(err, failed) || !strings.Contains(left.Kept, "is protected") {
		t.Errorf("err = %v", err)
	}

	// Protected while the workspace was asked.
	keep = func(string) string { protectInstance(t, home, root, free); return "" }
	if err := TakeBackInstance(root, free, false, keep, remove, failed); !errors.As(err, &left) || !strings.Contains(left.Kept, "is protected") {
		t.Errorf("err = %v", err)
	}

	if err := (createFolder{path: kept, owned: true}).discard(failed); !errors.As(err, &left) {
		t.Errorf("err = %v", err)
	}
	stillThere(t, kept, free)
}
