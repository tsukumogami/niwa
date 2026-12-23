package mirror

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// goneFrom asks GoneFrom about topic's commit for clone.
func (f lostFixture) goneFrom(clone string) (map[string]bool, error) {
	return GoneFrom(context.Background(), f.home, f.root, "app", clone, []string{f.topic})
}

// GoneFrom says a commit is gone once the mirror that kept it was lost and
// restored without it, changes nothing in the clone, and says it isn't while
// the mirror still holds it.
func TestGoneFrom(t *testing.T) {
	f := newLostFixture(t, lostSetup{})
	f.dropTopic(t, f.remote, false)
	if gone, err := f.goneFrom(f.a); err != nil || gone[f.topic] {
		t.Fatalf("while the mirror holds the commit: gone %v, err %v; want it held", gone, err)
	}
	f.deleteMirror(t)
	if gone, err := f.goneFrom(f.a); err == nil {
		t.Fatalf("with the mirror missing: gone %v, want an error", gone)
	}
	f.ensure(t, f.opts())
	before := f.borrowerSnap(t)
	if gone, err := f.goneFrom(f.a); err != nil || !gone[f.topic] {
		t.Fatalf("after the restore: gone %v, err %v; want the commit gone", gone, err)
	}
	f.requireBorrowersUnchanged(t, before)
}

// A retired store counts: one that holds the commit says it isn't gone, and
// one that can't be read in full gives no answer.
func TestGoneFrom_RetiredStores(t *testing.T) {
	f := newLostFixture(t, lostSetup{})
	f.dropTopic(t, f.remote, false)
	old := f.store(t)
	name := filepath.Base(old)
	retired := filepath.Join(filepath.Dir(old), name[:len(name)-8]+"00000000")
	if err := os.CopyFS(retired, os.DirFS(old)); err != nil {
		t.Fatal(err)
	}
	f.deleteMirror(t)
	// Set aside for the restore, which would salvage the commit from it.
	aside := filepath.Join(t.TempDir(), "aside")
	if err := os.Rename(retired, aside); err != nil {
		t.Fatal(err)
	}
	f.ensure(t, f.opts())
	if err := os.Rename(aside, retired); err != nil {
		t.Fatal(err)
	}
	if gone, err := f.goneFrom(f.a); err != nil || gone[f.topic] {
		t.Fatalf("a retired store holds the commit: gone %v, err %v; want it held", gone, err)
	}

	// Git would follow a link in a store, so the files it leads to are no
	// evidence of what this one holds.
	objects := filepath.Join(retired, "objects")
	elsewhere := filepath.Join(t.TempDir(), "objects")
	if err := os.Rename(objects, elsewhere); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, objects); err != nil {
		t.Fatal(err)
	}
	if gone, err := f.goneFrom(f.a); err == nil {
		t.Fatalf("a retired store whose objects are a link: gone %v, want an error", gone)
	}
	if err := os.Remove(objects); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(elsewhere, objects); err != nil {
		t.Fatal(err)
	}

	idx, err := filepath.Glob(filepath.Join(retired, "objects", "pack", "*.idx"))
	if err != nil || len(idx) == 0 {
		t.Fatalf("the retired store's pack indexes = %v (%v)", idx, err)
	}
	for _, p := range idx {
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
	if gone, err := f.goneFrom(f.a); err == nil {
		t.Fatalf("a retired store that can't be read: gone %v, want an error", gone)
	}
}

// An object file that's there but can't be read is never "gone", in a store
// or in the clone itself, though git says "missing" for it and exits 0.
func TestGoneFrom_UnreadableObjects(t *testing.T) {
	f := newLostFixture(t, lostSetup{})
	f.dropTopic(t, f.remote, false)
	f.deleteMirror(t)
	f.ensure(t, f.opts())
	store := f.store(t)
	requireGone := func(when string) {
		t.Helper()
		if gone, err := f.goneFrom(f.a); err != nil || !gone[f.topic] {
			t.Fatalf("%s: gone %v, err %v; want the commit gone", when, gone, err)
		}
	}
	requireGone("before anything is damaged")

	for name, objects := range map[string]string{
		"store": filepath.Join(store, "objects"),
		"clone": filepath.Join(f.a, ".git", "objects"),
	} {
		dir := filepath.Join(objects, f.topic[:2])
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, f.topic[2:])
		if err := os.WriteFile(path, []byte("not an object"), 0o644); err != nil {
			t.Fatal(err)
		}
		if gone, err := f.goneFrom(f.a); err == nil {
			t.Errorf("a damaged object in the %s: gone %v, want an error", name, gone)
		}
		// Root opens any file, whatever its mode.
		if os.Geteuid() != 0 {
			if err := os.Chmod(path, 0); err != nil {
				t.Fatal(err)
			}
			if gone, err := f.goneFrom(f.a); err == nil {
				t.Errorf("an object in the %s that can't be opened: gone %v, want an error", name, gone)
			}
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		requireGone("once the file in the " + name + " is removed")
	}

	// A second pack whose index opens but holds garbage.
	pack := filepath.Join(store, "objects", "pack", "pack-"+f.topic)
	for _, ext := range []string{".pack", ".idx"} {
		if err := os.WriteFile(pack+ext, []byte(strings.Repeat("garbage ", 512)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if gone, err := f.goneFrom(f.a); err == nil {
		t.Errorf("a pack index that can't be read: gone %v, want an error", gone)
	}
}

// GoneFrom gives no answer for a clone the mirror never served, or for
// something that isn't a commit id.
func TestGoneFrom_Refuses(t *testing.T) {
	f := newLostFixture(t, lostSetup{})
	full := filepath.Join(t.TempDir(), "full")
	testGit(t, filepath.Dir(full), "clone", "--quiet", f.remote, full)
	if gone, err := f.goneFrom(full); err == nil {
		t.Errorf("a clone that doesn't borrow: gone %v, want an error", gone)
	}
	if gone, err := GoneFrom(context.Background(), f.home, f.root, "app", f.a, []string{"--all"}); err == nil {
		t.Errorf("an id that isn't one: gone %v, want an error", gone)
	}
}
