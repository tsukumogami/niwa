package removal

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

// The vet only reads: it never removes, follows for removal or changes a
// link or its target. Each test below also checks the link and the binary
// are still in place after the vet, since claude rm, given a job directory
// that passed, removes the link and never descends through it.

// sysBinFixture is a vet fixture with a stand-in system binary directory
// outside the home, sys/bin holding a 0755 regular file tool, and a vet
// whose system set is that directory alone, owned by the test's uid. A test
// host can't make a root-owned directory, so the owner the vet asks for is
// the test's.
type sysBinFixture struct {
	vetFixture
	sys, bin, tool string
	v              jobDirVet
}

func newSysBinFixture(t *testing.T) sysBinFixture {
	t.Helper()
	f := sysBinFixture{vetFixture: newVetFixture(t)}
	f.sys = filepath.Join(f.base, "sys")
	f.bin = filepath.Join(f.sys, "bin")
	f.tool = filepath.Join(f.bin, "tool")
	for _, d := range []string{f.sys, f.bin, filepath.Join(f.sys, "binx"), filepath.Join(f.sys, "etc"), filepath.Join(f.bin, "sub")} {
		mkdirMode(t, d, 0o755)
	}
	for _, p := range []string{f.tool, filepath.Join(f.sys, "binx", "tool"), filepath.Join(f.sys, "etc", "tool"), filepath.Join(f.bin, "sub", "tool")} {
		writeMode(t, p, 0o755)
	}
	f.v = defaultJobDirVet()
	f.v.binDirs = []string{f.bin}
	f.v.binOwner = uint32(os.Getuid())
	return f
}

// shim makes the job directory's tmp/bash32 and a link named sh in it to
// target, and returns the link's path.
func (f vetFixture) shim(t *testing.T, target string) string {
	t.Helper()
	dir := filepath.Join(f.jobDir, "tmp", "bash32")
	for _, d := range []string{filepath.Join(f.jobDir, "tmp"), dir} {
		mkdirMode(t, d, 0o700)
	}
	link := filepath.Join(dir, "sh")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	return link
}

func mkdirMode(t *testing.T, d string, mode os.FileMode) {
	t.Helper()
	if err := os.Mkdir(d, mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(d, mode); err != nil {
		t.Fatal(err)
	}
}

func writeMode(t *testing.T, p string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(p, []byte("bin"), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
}

// stillThere fails the test unless every path is still in place, read with
// Lstat so a link is checked as a link.
func stillThere(t *testing.T, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if _, err := os.Lstat(p); err != nil {
			t.Fatalf("the vet disturbed %s: %v", p, err)
		}
	}
}

// TestVetJobDirPassesAShimToARealSystemBinary: the case the vet was refusing
// at reap, a PATH shim tmp/bash32/sh -> /bin/sh, passes with the built-in
// system set. On Linux with a merged /usr, /bin/sh resolves into /usr/bin.
func TestVetJobDirPassesAShimToARealSystemBinary(t *testing.T) {
	skipUnlessSystemShell(t)
	f := newVetFixture(t)
	link := f.shim(t, "/bin/sh")
	if err := VetJobDir(context.Background(), f.jobs, f.home, f.id, f.id); err != nil {
		t.Fatalf("the vet refused a shim to /bin/sh: %v", err)
	}
	stillThere(t, link, "/bin/sh")
}

// skipUnlessSystemShell skips a test that shims the host's real /bin/sh
// unless /bin/sh resolves to a file directly inside a directory of the
// built-in set, with the file and the directory both owned by uid 0. A host
// where it doesn't, such as NixOS or a rootless container that shows files
// as nobody, would refuse the shim by design.
func skipUnlessSystemShell(t *testing.T) {
	t.Helper()
	resolved, err := filepath.EvalSymlinks("/bin/sh")
	if err != nil {
		t.Skipf("skipping: /bin/sh doesn't resolve on this host: %v", err)
	}
	dir := filepath.Dir(resolved)
	if !slices.Contains(systemBinaryDirs, dir) {
		t.Skipf("skipping: /bin/sh resolves to %s, outside the system binary set", resolved)
	}
	for _, p := range []string{dir, resolved} {
		info, err := os.Lstat(p)
		if err != nil {
			t.Skipf("skipping: %s can't be read: %v", p, err)
		}
		if uid, _, ok := statIDs(info); !ok || uid != 0 {
			t.Skipf("skipping: %s isn't owned by uid 0 on this host", p)
		}
	}
}

// TestVetJobDirRefusesRealEscapesPastTheSystemSet: with the built-in set, a
// link to a system directory itself, a .. back out of one, and a path under
// a system binary as if it were a directory are refused with today's
// reason and way out.
func TestVetJobDirRefusesRealEscapesPastTheSystemSet(t *testing.T) {
	for _, target := range []string{"/bin", "/usr/bin", "/bin/../etc/hosts", "/bin/sh/x"} {
		t.Run(target, func(t *testing.T) {
			f := newVetFixture(t)
			link := f.shim(t, target)
			err := VetJobDir(context.Background(), f.jobs, f.home, f.id, f.id)
			ve := vetErr(t, err)
			if ve.Path != link || !strings.HasPrefix(ve.Reason, "a symbolic link at "+link+", which doesn't end at a file inside the job directory: ") {
				t.Fatalf("vet named %q (%s); want the link at %s refused as before", ve.Path, ve.Reason, link)
			}
			if ve.Remedy != linkWayOut(f.jobDir, link) {
				t.Fatalf("the link named the way out %q; want %q", ve.Remedy, linkWayOut(f.jobDir, link))
			}
		})
	}
}

// TestVetJobDirPassesAShimToASystemBinary: a link that ends, resolved on
// disk, at a regular file directly inside a system binary directory passes,
// however it gets there: absolute, by .. out of the job directory, or
// through a chain whose middle hop is an ordinary link outside, which the
// vet doesn't judge (only the file and directory the chain ends at are
// checked). Removal never follows the link: the vet leaves it and the
// binary as they were.
func TestVetJobDirPassesAShimToASystemBinary(t *testing.T) {
	cases := []struct {
		name string
		// target is the shim's target; hop, when set, is made first as a
		// link outside the home, at base/hop/l, to the returned target.
		target func(f sysBinFixture) string
		hop    func(f sysBinFixture) string
	}{
		{"absolute", func(f sysBinFixture) string { return f.tool }, nil},
		{"by .. out of the job directory", func(f sysBinFixture) string {
			rel, err := filepath.Rel(filepath.Join(f.jobDir, "tmp", "bash32"), f.tool)
			if err != nil {
				panic(err)
			}
			return rel
		}, nil},
		{"through a link outside, to the binary", func(f sysBinFixture) string { return filepath.Join(f.base, "hop", "l") },
			func(f sysBinFixture) string { return f.tool }},
		{"through a link inside the system directory, to the binary", func(f sysBinFixture) string { return filepath.Join(f.bin, "alias") },
			nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newSysBinFixture(t)
			if err := os.Symlink("tool", filepath.Join(f.bin, "alias")); err != nil {
				t.Fatal(err)
			}
			if c.hop != nil {
				mkdirMode(t, filepath.Join(f.base, "hop"), 0o700)
				if err := os.Symlink(c.hop(f), filepath.Join(f.base, "hop", "l")); err != nil {
					t.Fatal(err)
				}
			}
			link := f.shim(t, c.target(f))
			if err := f.v.run(context.Background(), f.jobs, f.home, f.id, f.id); err != nil {
				t.Fatalf("the vet refused a shim to a system binary: %v", err)
			}
			stillThere(t, link, f.tool)
			if b, err := os.ReadFile(f.tool); err != nil || string(b) != "bin" {
				t.Fatalf("the vet disturbed the binary: %q, %v", b, err)
			}
		})
	}
}

// TestVetJobDirRefusesEveryOtherShimOutsideWithTheWayOut: a link that
// leaves the job directory and doesn't end at a regular file directly in a
// system binary directory is refused exactly as before: the same reason,
// the same way out, and nothing touched. The set is matched on the resolved
// path, so a prefix (sys/binx), a .. back out of the directory (bin/../etc)
// and a subdirectory (bin/sub) don't match.
func TestVetJobDirRefusesEveryOtherShimOutsideWithTheWayOut(t *testing.T) {
	cases := []struct {
		name   string
		target func(f sysBinFixture) string
		hop    func(f sysBinFixture) string
	}{
		{"a directory whose name starts with the system one's", func(f sysBinFixture) string { return filepath.Join(f.sys, "binx", "tool") }, nil},
		// Spelled out: filepath.Join would clean it to sys/etc/tool.
		{"a .. back out of the system directory", func(f sysBinFixture) string { return f.bin + "/../etc/tool" }, nil},
		{"a file in a subdirectory of it", func(f sysBinFixture) string { return filepath.Join(f.bin, "sub", "tool") }, nil},
		{"a directory inside it", func(f sysBinFixture) string { return filepath.Join(f.bin, "sub") }, nil},
		// This one fails on the set match, since the directory a link to
		// sys/bin ends in is sys. The regular-file check is pinned by the
		// directory and named pipe cases, which do sit in the set.
		{"the system directory itself, which ends in its parent", func(f sysBinFixture) string { return f.bin }, nil},
		{"nothing in it (dangling)", func(f sysBinFixture) string { return filepath.Join(f.bin, "missing") }, nil},
		{"a named pipe in it", func(f sysBinFixture) string { return filepath.Join(f.bin, "pipe") }, nil},
		{"a group-writable file in it", func(f sysBinFixture) string { return filepath.Join(f.bin, "gw") }, nil},
		{"a file outside the set", func(f sysBinFixture) string { return filepath.Join(f.base, "outside", "marker") }, nil},
		{"through a link outside, to a file outside the set", func(f sysBinFixture) string { return filepath.Join(f.base, "hop", "l") },
			func(f sysBinFixture) string { return filepath.Join(f.base, "outside", "marker") }},
		{"through a link outside, to a directory in the set's place", func(f sysBinFixture) string { return filepath.Join(f.base, "hop", "l") },
			func(f sysBinFixture) string { return f.bin }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newSysBinFixture(t)
			outside := f.outside(t, "outside")
			if err := syscall.Mkfifo(filepath.Join(f.bin, "pipe"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(filepath.Join(f.bin, "pipe"), 0o644); err != nil {
				t.Fatal(err)
			}
			writeMode(t, filepath.Join(f.bin, "gw"), 0o775)
			if c.hop != nil {
				mkdirMode(t, filepath.Join(f.base, "hop"), 0o700)
				if err := os.Symlink(c.hop(f), filepath.Join(f.base, "hop", "l")); err != nil {
					t.Fatal(err)
				}
			}
			link := f.shim(t, c.target(f))
			err := f.v.run(context.Background(), f.jobs, f.home, f.id, f.id)
			ve := vetErr(t, err)
			if ve.Path != link || !strings.HasPrefix(ve.Reason, "a symbolic link at "+link+", which doesn't end at a file inside the job directory: ") {
				t.Fatalf("vet named %q (%s); want the link at %s refused as before", ve.Path, ve.Reason, link)
			}
			if ve.Remedy != linkWayOut(f.jobDir, link) || VetRemedy(err) != linkWayOut(f.jobDir, link) {
				t.Fatalf("the link named the way out %q; want %q", ve.Remedy, linkWayOut(f.jobDir, link))
			}
			stillThere(t, link, f.tool, filepath.Join(outside, "marker"))
		})
	}
}

// TestVetJobDirRefusesAShimOutsideWithTheExactReason pins the whole reason
// text, so a later edit to the refusal shows up here: an absolute link out
// of the job directory to a file outside the system set.
func TestVetJobDirRefusesAShimOutsideWithTheExactReason(t *testing.T) {
	f := newSysBinFixture(t)
	link := f.shim(t, filepath.Join(f.sys, "binx", "tool"))
	ve := vetErr(t, f.v.run(context.Background(), f.jobs, f.home, f.id, f.id))
	want := "a symbolic link at " + link + ", which doesn't end at a file inside the job directory: path escapes from parent"
	if ve.Path != link || ve.Reason != want {
		t.Fatalf("vet named %q (%q); want %q", ve.Path, ve.Reason, want)
	}
	if ve.Remedy != linkWayOut(f.jobDir, link) {
		t.Fatalf("the link named the way out %q; want %q", ve.Remedy, linkWayOut(f.jobDir, link))
	}
}

// TestVetJobDirRefusesAShimWhoseBinaryOrDirectoryIsntSystemOwned: the
// owner and mode are checked on the file and the directory the link ends
// at, each on its own. A directory or file with another owner, or a
// directory writable by group or others, fails as before.
func TestVetJobDirRefusesAShimWhoseBinaryOrDirectoryIsntSystemOwned(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, f *sysBinFixture)
	}{
		{"the directory has another owner", func(t *testing.T, f *sysBinFixture) { f.v.ids = otherOwnerFor(t, f.bin) }},
		{"the binary has another owner", func(t *testing.T, f *sysBinFixture) { f.v.ids = otherOwnerFor(t, f.tool) }},
		{"the directory is group-writable", func(t *testing.T, f *sysBinFixture) {
			if err := os.Chmod(f.bin, 0o775); err != nil {
				t.Fatal(err)
			}
		}},
		{"the directory is writable by others", func(t *testing.T, f *sysBinFixture) {
			if err := os.Chmod(f.bin, 0o757); err != nil {
				t.Fatal(err)
			}
		}},
		{"the binary is writable by others", func(t *testing.T, f *sysBinFixture) {
			if err := os.Chmod(f.tool, 0o757); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newSysBinFixture(t)
			c.setup(t, &f)
			link := f.shim(t, f.tool)
			ve := vetErr(t, f.v.run(context.Background(), f.jobs, f.home, f.id, f.id))
			if ve.Path != link || !strings.HasPrefix(ve.Reason, "a symbolic link at "+link+", which doesn't end at a file inside the job directory: ") {
				t.Fatalf("vet named %q (%s); want the link at %s refused as before", ve.Path, ve.Reason, link)
			}
			if ve.Remedy != linkWayOut(f.jobDir, link) {
				t.Fatalf("the link named the way out %q; want %q", ve.Remedy, linkWayOut(f.jobDir, link))
			}
			stillThere(t, link, f.tool)
		})
	}
}

// TestVetJobDirRefusesAShimWithNoSystemSet: a vet with no system set
// accepts no link that leaves the job directory.
func TestVetJobDirRefusesAShimWithNoSystemSet(t *testing.T) {
	f := newSysBinFixture(t)
	f.v.binDirs = nil
	link := f.shim(t, f.tool)
	ve := vetErr(t, f.v.run(context.Background(), f.jobs, f.home, f.id, f.id))
	if ve.Path != link {
		t.Fatalf("vet named %q (%s); want the link at %s", ve.Path, ve.Reason, link)
	}
}

// otherOwnerFor returns an ids seam that reports another uid for the file
// at p and the real owner for everything else.
func otherOwnerFor(t *testing.T, p string) func(os.FileInfo) (uint32, uint64, bool) {
	t.Helper()
	want, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	return func(info os.FileInfo) (uint32, uint64, bool) {
		uid, dev, ok := statIDs(info)
		if sameInode(info, want) {
			uid++
		}
		return uid, dev, ok
	}
}
