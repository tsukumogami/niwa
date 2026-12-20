package removal

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

// readOnlyDir makes dir and a file in it, then makes both read-only, and
// makes dir writable again when the test ends so the temporary directory
// can go.
func readOnlyDir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module m\n"), 0o444); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
}

// modeOf is the permission bits at p, not following a link.
func modeOf(t *testing.T, p string) os.FileMode {
	t.Helper()
	info, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}

// The pass adds the owner's write bit to each read-only directory of the job
// directory, nothing else: a file keeps its mode and no group or other bit
// is added.
func TestOwnerWritableJobDirAddsOnlyTheOwnersWriteBitOnDirectories(t *testing.T) {
	f := newVetFixture(t)
	outer := filepath.Join(f.jobDir, "tmp", "gomod")
	inner := filepath.Join(outer, "example.com@v1")
	readOnlyDir(t, inner)
	if err := os.Chmod(outer, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(outer, 0o700) })

	n, err := OwnerWritableJobDir(context.Background(), f.jobs, f.home, f.id, f.id)
	if err != nil {
		t.Fatalf("OwnerWritableJobDir: %v", err)
	}
	if n != 2 {
		t.Errorf("changed %d directories, want 2", n)
	}
	for _, d := range []string{outer, inner} {
		if got := modeOf(t, d); got != 0o700 {
			t.Errorf("%s mode %o, want 0700: the owner's write bit only", d, got)
		}
	}
	if got := modeOf(t, filepath.Join(inner, "go.mod")); got != 0o444 {
		t.Errorf("the file's mode is %o, want 0444 kept", got)
	}
}

// A job directory holding a link to a read-only directory outside it fails
// the vet the pass runs first, and nothing changes, inside or outside.
func TestOwnerWritableJobDirChangesNothingWhenTheVetFails(t *testing.T) {
	f := newVetFixture(t)
	out := f.outside(t, "elsewhere")
	if err := os.Chmod(out, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(out, 0o700) })
	inside := filepath.Join(f.jobDir, "tmp", "ro")
	readOnlyDir(t, inside)
	if err := os.Symlink(out, filepath.Join(f.jobDir, "tmp-link")); err != nil {
		t.Fatal(err)
	}

	n, err := OwnerWritableJobDir(context.Background(), f.jobs, f.home, f.id, f.id)
	if err == nil {
		t.Fatal("the pass ran on a job directory whose vet fails")
	}
	if n != 0 {
		t.Errorf("changed %d directories, want none", n)
	}
	if got := modeOf(t, out); got != 0o500 {
		t.Errorf("the directory outside has mode %o, want 0500 kept", got)
	}
	if got := modeOf(t, inside); got != 0o500 {
		t.Errorf("the directory inside has mode %o, want 0500 kept: nothing changes when the vet fails", got)
	}
}

// The walk itself never follows a link: handed a tree holding links to a
// read-only directory and a read-only file outside it, it changes neither
// target, nor the links.
func TestOwnerWritableWalkNeverFollowsALink(t *testing.T) {
	f := newVetFixture(t)
	out := f.outside(t, "elsewhere")
	outFile := filepath.Join(out, "marker")
	if err := os.Chmod(outFile, 0o400); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(out, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(out, 0o700) })
	ro := filepath.Join(f.jobDir, "tmp", "ro")
	readOnlyDir(t, ro)
	for name, target := range map[string]string{"dirlink": out, "filelink": outFile} {
		if err := os.Symlink(target, filepath.Join(f.jobDir, "tmp", name)); err != nil {
			t.Fatal(err)
		}
	}

	fd, err := unix.Open(f.jobDir, dirOpenFlags, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		t.Fatal(err)
	}
	w := writableWalk{ctx: context.Background(), uid: uint32(os.Getuid()), dev: uint64(st.Dev)}
	if err := w.walk(fd, ".", 0); err != nil {
		t.Fatalf("walk: %v", err)
	}
	if w.changed != 1 {
		t.Errorf("changed %d directories, want 1 (tmp/ro)", w.changed)
	}
	if got := modeOf(t, ro); got != 0o700 {
		t.Errorf("tmp/ro mode %o, want 0700", got)
	}
	if got := modeOf(t, out); got != 0o500 {
		t.Errorf("the directory a link names outside has mode %o, want 0500 kept", got)
	}
	if got := modeOf(t, outFile); got != 0o400 {
		t.Errorf("the file a link names outside has mode %o, want 0400 kept", got)
	}
}

// A directory its owner can't open (no read bit) can't be walked without
// following a link, so it is left as it is; when that is all the pass found,
// it says so rather than reporting nothing to do.
func TestOwnerWritableJobDirNamesDirectoriesItCouldNotOpen(t *testing.T) {
	f := newVetFixture(t)
	closed := filepath.Join(f.jobDir, "tmp", "closed")
	if err := os.MkdirAll(closed, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(closed, 0o300); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(closed, 0o700) })

	n, err := OwnerWritableJobDir(context.Background(), f.jobs, f.home, f.id, f.id)
	if err == nil || n != 0 {
		t.Fatalf("OwnerWritableJobDir = %d, %v; want 0 and an error naming the unopened directory", n, err)
	}
	if got := modeOf(t, closed); got != 0o300 {
		t.Errorf("unopened directory mode %o, want 300 kept", got)
	}
}

// The directory the pass opens is checked against the inode the vet's own
// checks were made on. A directory put at the path after the vet looks
// clean to a fresh Lstat, so only the vet's file info refuses it.
func TestOwnerWritableOpensOnlyTheVettedInode(t *testing.T) {
	f := newVetFixture(t)
	vetted, err := defaultJobDirVet().vet(context.Background(), f.jobs, f.home, f.id, f.id)
	if err != nil {
		t.Fatalf("the vet failed on a plain job directory: %v", err)
	}
	if vetted.path != f.jobDir {
		t.Fatalf("the vet passed %s; want %s", vetted.path, f.jobDir)
	}
	fd, _, err := openVetted(vetted)
	if err != nil {
		t.Fatalf("opening the vetted directory: %v", err)
	}
	unix.Close(fd)

	if err := os.Rename(f.jobDir, filepath.Join(f.jobs, "moved")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(f.jobDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if fd, _, err := openVetted(vetted); err == nil {
		unix.Close(fd)
		t.Fatal("a directory swapped in after the vet was opened; want it refused")
	}
}

// A session with no job directory passes the vet, and there is nothing to
// make writable: no error and nothing changed.
func TestOwnerWritableJobDirDoesNothingForAMissingJobDirectory(t *testing.T) {
	f := newVetFixture(t)
	if err := os.RemoveAll(f.jobDir); err != nil {
		t.Fatal(err)
	}
	n, err := OwnerWritableJobDir(context.Background(), f.jobs, f.home, f.id, f.id)
	if err != nil || n != 0 {
		t.Fatalf("OwnerWritableJobDir on a missing job directory: changed %d, err %v; want 0, nil", n, err)
	}
}
