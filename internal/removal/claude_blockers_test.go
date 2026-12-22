package removal

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The vet goes on past an entry it refuses, so one failure names them all, in
// name order, and still names the first one as its path.
func TestVetJobDirNamesEveryBlocker(t *testing.T) {
	f := newVetFixture(t)
	outside := f.outside(t, "outside")
	pipe := filepath.Join(f.jobDir, "apipe")
	link := filepath.Join(f.jobDir, "scratch", "link")
	deep := filepath.Join(f.jobDir, "zdir", "deeper")
	if err := os.MkdirAll(deep, 0o700); err != nil {
		t.Fatal(err)
	}
	last := filepath.Join(deep, "pipe")
	for _, p := range []string{pipe, last} {
		if err := syscall.Mkfifo(p, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	err := VetJobDir(context.Background(), f.jobs, f.home, f.id, f.id)
	ve := vetErr(t, err)
	if ve.Path != pipe {
		t.Errorf("the vet's path is %s, want the first entry, %s", ve.Path, pipe)
	}
	way := VetRemedy(err)
	at := 0
	for _, p := range []string{pipe, link, last} {
		i := strings.Index(way[at:], "`rm "+p+"`")
		if i < 0 {
			t.Fatalf("the way out doesn't name `rm %s` in order:\n%s", p, way)
		}
		at += i
	}
	if VetClass(err) != KeepHeld {
		t.Errorf("the vet's class is %v, want held", VetClass(err))
	}
}

// What a command may do with a refusal turns on all of it: one entry cleanup
// can't clear makes the whole refusal not clearable, a writable directory is
// named alone only when it is alone, and a refusal is a check that couldn't
// run only when nothing was found.
func TestVetJobDirJudgesEveryBlockerTogether(t *testing.T) {
	f := newVetFixture(t)
	tmp := filepath.Join(f.jobDir, "tmp")
	if err := os.Mkdir(tmp, 0o700); err != nil {
		t.Fatal(err)
	}
	mkfifoAt(t, filepath.Join(tmp, "pipe"))
	vet := func() error { return VetJobDir(context.Background(), f.jobs, f.home, f.id, f.id) }
	err := vet()
	if !VetClearable(err) {
		t.Fatalf("a pipe under tmp isn't clearable: %v", err)
	}
	if way := VetRemedyByHand(err); strings.Contains(way, "niwa cleanup") || !strings.Contains(way, "`rm ") {
		t.Errorf("the way out by hand is %q", way)
	}

	blocked := filepath.Join(f.jobDir, "aa")
	if err := os.Mkdir(blocked, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(blocked, 0o700) })
	err = vet()
	if VetClearable(err) {
		t.Error("a refusal holding an unreadable directory is clearable")
	}
	if VetClass(err) != KeepHeld {
		t.Errorf("the pipe was found, yet the class is %v", VetClass(err))
	}
	if ve := vetErr(t, err); ve.Path != filepath.Join(tmp, "pipe") {
		t.Errorf("the vet's path is %s, want what it found", ve.Path)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := VetJobDir(ctx, f.jobs, f.home, f.id, f.id); VetClass(err) != KeepCouldNotCheck || VetClearable(err) {
		t.Errorf("a vet that ran out of time: class %v, clearable %t", VetClass(err), VetClearable(err))
	}
}

func mkfifoAt(t *testing.T, p string) {
	t.Helper()
	if err := syscall.Mkfifo(p, 0o600); err != nil {
		t.Fatal(err)
	}
}

// clearFixture is a job directory with, under tmp, a pipe a, a link b to a
// directory outside, and a pipe c, met in that order.
func clearFixture(t *testing.T) (f vetFixture, outside, a, b, c string) {
	t.Helper()
	f = newVetFixture(t)
	outside = f.outside(t, "outside")
	dir := filepath.Join(f.jobDir, "tmp", "d")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	a, b, c = filepath.Join(dir, "a"), filepath.Join(dir, "b"), filepath.Join(dir, "c")
	mkfifoAt(t, a)
	mkfifoAt(t, c)
	if err := os.Symlink(outside, b); err != nil {
		t.Fatal(err)
	}
	return f, outside, a, b, c
}

func clearJobDir(t *testing.T, f vetFixture) (*ClearedJobDir, error) {
	t.Helper()
	got, err := ClearJobDir(context.Background(), f.jobs, f.home, f.id, f.id, time.Minute)
	if got == nil {
		t.Fatal("ClearJobDir gave no result")
	}
	t.Cleanup(got.Close)
	return got, err
}

func swapOnClear(t *testing.T, at string, swap func()) {
	t.Helper()
	prev := clearHook
	done := false
	clearHook = func(p string) {
		if p == at && !done {
			done = true
			swap()
		}
	}
	t.Cleanup(func() { clearHook = prev })
}

func assertOutside(t *testing.T, outside string) {
	t.Helper()
	if got, err := os.ReadFile(filepath.Join(outside, "marker")); err != nil || string(got) != "keep" {
		t.Errorf("what the link points to was touched: %q, %v", got, err)
	}
}

// An entry swapped after the vet read it isn't unlinked: whatever is there
// now stays, the link cleared before it goes back, and the message names what
// was cleared and what wasn't.
func TestClearJobDirLeavesASwappedEntry(t *testing.T) {
	cases := []struct {
		name string
		put  func(t *testing.T, p, outside string)
	}{
		{"a file", func(t *testing.T, p, _ string) {
			if err := os.WriteFile(p, []byte("work"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"a link", func(t *testing.T, p, outside string) {
			if err := os.Symlink(outside, p); err != nil {
				t.Fatal(err)
			}
		}},
		{"another pipe", func(t *testing.T, p, _ string) { mkfifoAt(t, p) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, outside, a, b, c := clearFixture(t)
			last := filepath.Join(f.jobDir, "tmp", "z")
			mkfifoAt(t, last)
			var want os.FileInfo
			swapOnClear(t, c, func() {
				// Moved away, not removed, so its inode isn't used again.
				if err := os.Rename(c, filepath.Join(f.base, "was-c")); err != nil {
					t.Fatal(err)
				}
				tc.put(t, c, outside)
				want, _ = os.Lstat(c)
			})
			cleared, err := clearJobDir(t, f)
			if err == nil {
				t.Fatal("a swapped entry was cleared")
			}
			for _, s := range []string{"a named pipe " + c + " in its job directory couldn't be removed: it changed after it was checked", "not tried after it: a named pipe " + last} {
				if !strings.Contains(err.Error(), s) {
					t.Errorf("the error %q doesn't say %q", err, s)
				}
			}
			if now, err := os.Lstat(c); err != nil || !os.SameFile(now, want) {
				t.Errorf("what was swapped in is gone: %v", err)
			}
			put := cleared.PutBack()
			for _, s := range []string{"put back a symbolic link " + b, "cleared a named pipe " + a + ", which it doesn't put back"} {
				if !strings.Contains(put, s) {
					t.Errorf("the message %q doesn't say %q", put, s)
				}
			}
			if got, err := os.Readlink(b); err != nil || got != outside {
				t.Errorf("the link reads %q, %v", got, err)
			}
			if _, err := os.Lstat(a); !os.IsNotExist(err) {
				t.Errorf("the pipe came back: %v", err)
			}
			assertOutside(t, outside)
		})
	}
}

// A directory on the way to an entry swapped for a link isn't followed: a
// pipe of the same name behind the link stays.
func TestClearJobDirFollowsNoSwappedDirectory(t *testing.T) {
	f, outside, a, _, _ := clearFixture(t)
	behind := filepath.Join(outside, "a")
	mkfifoAt(t, behind)
	dir := filepath.Dir(a)
	swapOnClear(t, a, func() {
		if err := os.Rename(dir, dir+"-was"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, dir); err != nil {
			t.Fatal(err)
		}
	})
	if _, err := clearJobDir(t, f); err == nil {
		t.Fatal("ClearJobDir went on through a swapped directory")
	}
	if _, err := os.Lstat(behind); err != nil {
		t.Errorf("the pipe behind the link was removed: %v", err)
	}
	assertOutside(t, outside)
}

// An entry that is gone by the time it is cleared is passed over, and the
// clear goes on.
func TestClearJobDirPassesOverAGoneEntry(t *testing.T) {
	f, outside, a, b, c := clearFixture(t)
	swapOnClear(t, b, func() {
		if err := os.Remove(b); err != nil {
			t.Fatal(err)
		}
	})
	cleared, err := clearJobDir(t, f)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{a, b, c} {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Errorf("%s is still there: %v", p, err)
		}
	}
	if put := cleared.PutBack(); strings.Contains(put, "symbolic link") {
		t.Errorf("a link that wasn't cleared is put back: %q", put)
	}
	assertOutside(t, outside)
}

// A cleared link whose place is taken isn't forced back; the message says
// where it pointed.
func TestClearedJobDirNamesALinkItCantPutBack(t *testing.T) {
	f, outside, _, b, _ := clearFixture(t)
	cleared, err := clearJobDir(t, f)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	put := cleared.PutBack()
	if want := "couldn't put back a symbolic link " + b + ", which pointed to " + outside; !strings.Contains(put, want) {
		t.Errorf("the message %q doesn't say %q", put, want)
	}
	if got, err := os.ReadFile(b); err != nil || string(got) != "new" {
		t.Errorf("what took the link's place was changed: %q, %v", got, err)
	}
}

// With an entry cleanup can't clear beside the others, nothing is cleared.
func TestClearJobDirClearsNothingItCantFinish(t *testing.T) {
	f, _, a, b, c := clearFixture(t)
	mkfifoAt(t, filepath.Join(f.jobDir, "elsewhere"))
	if _, err := clearJobDir(t, f); err == nil {
		t.Fatal("ClearJobDir passed a pipe outside tmp")
	}
	for _, p := range []string{a, b, c} {
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("%s was cleared: %v", p, err)
		}
	}
}
