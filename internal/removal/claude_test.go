package removal

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// vetFixture is a home directory with ~/.claude/jobs/<id> holding a file
// and a subdirectory with a file, every directory 0700.
type vetFixture struct {
	base, home, jobs, id, jobDir string
}

func newVetFixture(t *testing.T) vetFixture {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := vetFixture{base: base, home: filepath.Join(base, "home"), id: "abcdef12"}
	f.jobs = filepath.Join(f.home, ".claude", "jobs")
	f.jobDir = filepath.Join(f.jobs, f.id)
	for _, d := range []string{f.home, filepath.Join(f.home, ".claude"), f.jobs, f.jobDir, filepath.Join(f.jobDir, "scratch")} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{filepath.Join(f.jobDir, "state.json"), filepath.Join(f.jobDir, "scratch", "out")} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

// outside makes a directory outside the home holding a marker file.
func (f vetFixture) outside(t *testing.T, name string) string {
	t.Helper()
	dir := filepath.Join(f.base, name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "marker"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// vetErr runs v and returns its *VetError, failing the test on a pass or
// another error type.
func vetErr(t *testing.T, err error) *VetError {
	t.Helper()
	if err == nil {
		t.Fatal("the vet passed; want it to fail")
	}
	var ve *VetError
	if !errors.As(err, &ve) {
		t.Fatalf("the vet failed with %T %v; want a *VetError", err, err)
	}
	return ve
}

func TestVetJobDirPassesAPlainJobDirectory(t *testing.T) {
	f := newVetFixture(t)
	if err := VetJobDir(context.Background(), f.jobs, f.home, f.id, f.id); err != nil {
		t.Fatalf("the vet failed on a plain job directory: %v", err)
	}
	// The full session id finds the leading-slice directory Claude Code
	// writes.
	if err := VetJobDir(context.Background(), f.jobs, f.home, f.id+"-3456-4789-8abc-def012345678", f.id); err != nil {
		t.Fatalf("the vet failed on the leading-slice layout: %v", err)
	}
}

func TestVetJobDirPassesAMissingJobDirectory(t *testing.T) {
	// No job directory: nothing on disk for claude rm to remove, so the vet
	// passes and the instance's other checks decide.
	f := newVetFixture(t)
	if err := VetJobDir(context.Background(), f.jobs, f.home, "99999999", "99999999"); err != nil {
		t.Fatalf("a missing job directory refused: %v", err)
	}
}

// With no directory under the full id and more than one directory whose
// name is a leading slice of it, the vet can't tell which one Claude Code
// will remove, so it keeps, naming the jobs root, though JobDirFor (the
// rule's lookup) still picks the first.
func TestVetJobDirRefusesAnAmbiguousLeadingSlice(t *testing.T) {
	f := newVetFixture(t)
	second := filepath.Join(f.jobs, f.id+"3")
	if err := os.Mkdir(second, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(second, 0o700); err != nil {
		t.Fatal(err)
	}
	full := f.id + "3456-4789-8abc-def012345678"
	ve := vetErr(t, VetJobDir(context.Background(), f.jobs, f.home, full, f.id))
	if ve.Path != f.jobs || !strings.Contains(ve.Reason, "more than one job directory") {
		t.Fatalf("an ambiguous leading slice: %q (%s); want the jobs root named", ve.Path, ve.Reason)
	}
	if got := JobDirFor(f.jobs, full); got != f.jobDir {
		t.Fatalf("JobDirFor changed: %q; want %q", got, f.jobDir)
	}
	// A directory under the full id beside them doesn't settle it: the vet
	// still keeps, naming the jobs root, though JobDirFor picks the full
	// id's.
	exact := filepath.Join(f.jobs, full)
	if err := os.Mkdir(exact, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(exact, 0o700); err != nil {
		t.Fatal(err)
	}
	ve = vetErr(t, VetJobDir(context.Background(), f.jobs, f.home, full, f.id))
	if ve.Path != f.jobs || !strings.Contains(ve.Reason, "more than one job directory") {
		t.Fatalf("a full id's directory beside two leading slices: %q (%s); want the jobs root named", ve.Path, ve.Reason)
	}
	if got := JobDirFor(f.jobs, full); got != exact {
		t.Fatalf("JobDirFor changed: %q; want %q", got, exact)
	}
	// Alone, the directory under the full id is the one, as for the rule,
	// but claude rm given the short id acts on jobs/<short id>, which is now
	// missing, so the vet keeps naming that path. Given the full id, claude
	// rm acts on the directory the vet checked, and the vet passes.
	for _, d := range []string{f.jobDir, second} {
		if err := os.RemoveAll(d); err != nil {
			t.Fatal(err)
		}
	}
	ve = vetErr(t, VetJobDir(context.Background(), f.jobs, f.home, full, f.id))
	if ve.Path != f.jobDir || !strings.Contains(ve.Reason, f.jobDir+", where Claude Code's removal of "+f.id+" acts, is missing") {
		t.Fatalf("only a directory under the full id, claude rm given the short id: %q (%s); want %s named missing", ve.Path, ve.Reason, f.jobDir)
	}
	if err := VetJobDir(context.Background(), f.jobs, f.home, full, full); err != nil {
		t.Fatalf("the vet with only a directory under the full id, claude rm given it: %v", err)
	}
}

// Claude Code writes the job directory under the short id. An empty
// directory under the full id beside it, which anything running as the
// person can make, must not stand in for it: the vet keeps, naming the
// jobs root, rather than pass the empty directory while claude rm deletes
// the short id's, here holding a link. JobDirFor, the rule's lookup, is
// unchanged and picks the full id's.
func TestVetJobDirRefusesAFullIDDirectoryBesideTheShortIDOne(t *testing.T) {
	f := newVetFixture(t)
	out := filepath.Join(f.jobDir, "scratch", "out")
	if err := os.Remove(out); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(f.outside(t, "outside"), out); err != nil {
		t.Fatal(err)
	}
	full := f.id + "-0000-4000-8000-000000000000"
	decoy := filepath.Join(f.jobs, full)
	if err := os.Mkdir(decoy, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(decoy, 0o700); err != nil {
		t.Fatal(err)
	}
	ve := vetErr(t, VetJobDir(context.Background(), f.jobs, f.home, full, f.id))
	if ve.Path != f.jobs || !strings.Contains(ve.Reason, "more than one job directory") || !strings.Contains(ve.Reason, f.id+", "+full) {
		t.Fatalf("an empty full id's directory beside the short id's: %q (%s); want the jobs root and both names", ve.Path, ve.Reason)
	}
	if got := JobDirFor(f.jobs, full); got != decoy {
		t.Fatalf("JobDirFor changed: %q; want %q", got, decoy)
	}
}

// The path claude rm acts on, jobs/<short id>, must be the directory the
// vet checked, by device and inode. A stat seam makes the second Lstat of
// the job directory, the one that confirms it, read another inode or
// another device, and the vet keeps naming that path. On a real tree, a
// short id that names a directory other than the full id's keeps the same
// way, with no change to the directory it names.
func TestVetJobDirRefusesWhenClaudeRmsPathIsAnotherDirectory(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(*syscall.Stat_t)
	}{
		{"another inode", func(st *syscall.Stat_t) { st.Ino++ }},
		{"another device", func(st *syscall.Stat_t) { st.Dev++ }},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newVetFixture(t)
			v := defaultJobDirVet()
			reads := 0
			v.lstat = func(p string) (os.FileInfo, error) {
				info, err := os.Lstat(p)
				if err != nil || p != f.jobDir {
					return info, err
				}
				reads++
				if reads == 1 {
					return info, nil
				}
				st := *info.Sys().(*syscall.Stat_t)
				c.change(&st)
				return statOverride{FileInfo: info, st: st}, nil
			}
			ve := vetErr(t, v.run(context.Background(), f.jobs, f.home, f.id+"-0000-4000-8000-000000000000", f.id))
			if ve.Path != f.jobDir || !strings.Contains(ve.Reason, "isn't the job directory the vet checked") {
				t.Fatalf("vet named %q (%s); want %s named as not the checked directory", ve.Path, ve.Reason, f.jobDir)
			}
			if reads != 2 {
				t.Fatalf("the job directory was read %d times; want 2", reads)
			}
		})
	}

	t.Run("a confirming Lstat that fails", func(t *testing.T) {
		f := newVetFixture(t)
		v := defaultJobDirVet()
		reads := 0
		v.lstat = func(p string) (os.FileInfo, error) {
			if p == f.jobDir {
				reads++
				if reads > 1 {
					return nil, errors.New("input/output error")
				}
			}
			return os.Lstat(p)
		}
		ve := vetErr(t, v.run(context.Background(), f.jobs, f.home, f.id, f.id))
		if ve.Path != f.jobDir || !strings.Contains(ve.Reason, "input/output error") {
			t.Fatalf("vet named %q (%s); want %s named with the error", ve.Path, ve.Reason, f.jobDir)
		}
	})

	t.Run("a short id naming another directory", func(t *testing.T) {
		f := newVetFixture(t)
		other := filepath.Join(f.jobs, "zzzzzzzz")
		if err := os.Mkdir(other, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(other, 0o700); err != nil {
			t.Fatal(err)
		}
		outside := f.outside(t, "outside")
		if err := os.Symlink(outside, filepath.Join(other, "out")); err != nil {
			t.Fatal(err)
		}
		ve := vetErr(t, VetJobDir(context.Background(), f.jobs, f.home, f.id+"-0000-4000-8000-000000000000", "zzzzzzzz"))
		if ve.Path != other || !strings.Contains(ve.Reason, "isn't the job directory the vet checked, "+f.jobDir) {
			t.Fatalf("vet named %q (%s); want %s named as not the checked directory", ve.Path, ve.Reason, other)
		}
		if _, err := os.Stat(filepath.Join(outside, "marker")); err != nil {
			t.Fatalf("the link's target changed: %v", err)
		}
	})
}

// caseFolds reports whether the volume holding dir resolves a name that
// differs from an entry's only in case to that entry.
func caseFolds(t *testing.T, dir string) bool {
	t.Helper()
	probe := filepath.Join(dir, "CaseProbe")
	if err := os.WriteFile(probe, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(probe)
	_, err := os.Lstat(filepath.Join(dir, "caseprobe"))
	return err == nil
}

// On a volume that folds case, the macOS default, a short-id directory
// renamed to differ from the short id only in case isn't counted by the
// vet's name match, so it would pass a lone, empty directory under the full
// id while claude rm, resolving the short id, removes the renamed one, here
// holding a link. The vet keeps, naming the path claude rm acts on.
func TestVetJobDirRefusesACaseOnlyRenamedShortIDDirectory(t *testing.T) {
	f := newVetFixture(t)
	if !caseFolds(t, f.base) {
		t.Skipf("the temp directory %s is case-sensitive: a short-id directory differing only in case is a different path, which claude rm given the short id doesn't reach", f.base)
	}
	renamed := filepath.Join(f.jobs, strings.ToUpper(f.id))
	if err := os.Rename(f.jobDir, renamed); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(renamed, "scratch", "out")
	if err := os.Remove(out); err != nil {
		t.Fatal(err)
	}
	outside := f.outside(t, "outside")
	if err := os.Symlink(outside, out); err != nil {
		t.Fatal(err)
	}
	full := f.id + "-0000-4000-8000-000000000000"
	decoy := filepath.Join(f.jobs, full)
	if err := os.Mkdir(decoy, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(decoy, 0o700); err != nil {
		t.Fatal(err)
	}
	ve := vetErr(t, VetJobDir(context.Background(), f.jobs, f.home, full, f.id))
	if ve.Path != f.jobDir || !strings.Contains(ve.Reason, "isn't the job directory the vet checked, "+decoy) {
		t.Fatalf("a case-only renamed short-id directory: %q (%s); want %s named as not the checked directory", ve.Path, ve.Reason, f.jobDir)
	}
	if _, err := os.Stat(filepath.Join(outside, "marker")); err != nil {
		t.Fatalf("the link's target changed: %v", err)
	}
}

func TestVetJobDirRefusesAnIDThatIsAPath(t *testing.T) {
	f := newVetFixture(t)
	for _, id := range []string{"", ".", "..", "../abcdef12", "a/b", "a\x00b"} {
		if err := VetJobDir(context.Background(), f.jobs, f.home, id, id); err == nil {
			t.Errorf("the vet passed id %q", id)
		}
		if err := VetJobDir(context.Background(), f.jobs, f.home, f.id, id); err == nil {
			t.Errorf("the vet passed claude rm's id %q", id)
		}
	}
}

func TestVetJobDirRefusesALinkAtEachLevel(t *testing.T) {
	cases := []struct {
		name string
		// link replaces the directory at this path with a link to a copy
		// of it outside the home, and returns the path the vet must name.
		at func(f vetFixture) string
	}{
		{"config directory", func(f vetFixture) string { return filepath.Join(f.home, ".claude") }},
		{"jobs root", func(f vetFixture) string { return f.jobs }},
		{"job directory", func(f vetFixture) string { return f.jobDir }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newVetFixture(t)
			at := c.at(f)
			target := filepath.Join(f.base, "outside")
			if err := os.Rename(at, target); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(target, "marker"), []byte("keep"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, at); err != nil {
				t.Fatal(err)
			}
			err := VetJobDir(context.Background(), f.jobs, f.home, f.id, f.id)
			ve := vetErr(t, err)
			if ve.Path != at || !strings.Contains(ve.Reason, "symbolic link") {
				t.Fatalf("vet named %q (%s); want the link at %s", ve.Path, ve.Reason, at)
			}
			// The jobs root's link is met on the chain to it; the job
			// directory's in checkDir. Both name the same way out.
			want := "niwa won't hand a job directory reached through a symbolic link to Claude Code's removal. " +
				"Only a person can go on: run niwa destroy --keep-session, check where the link points, then remove session abcdef12 in Claude Code."
			if ve.Remedy != want || VetRemedy(err) != want {
				t.Fatalf("the link at %s named the way out %q; want %q", at, ve.Remedy, want)
			}
			if _, err := os.Stat(filepath.Join(target, "marker")); err != nil {
				t.Fatalf("the vet disturbed the link's target: %v", err)
			}
		})
	}
}

func TestVetJobDirAllowsAHomeThatIsALink(t *testing.T) {
	f := newVetFixture(t)
	linked := filepath.Join(f.base, "home-link")
	if err := os.Symlink(f.home, linked); err != nil {
		t.Fatal(err)
	}
	if err := VetJobDir(context.Background(), filepath.Join(linked, ".claude", "jobs"), linked, f.id, f.id); err != nil {
		t.Fatalf("a home reached through a link failed the vet: %v", err)
	}
}

func TestVetJobDirChecksAConfigDirectoryOutsideTheHomeFromItsOwnRoot(t *testing.T) {
	f := newVetFixture(t)
	cfg := filepath.Join(f.base, "cfg")
	if err := os.Rename(filepath.Join(f.home, ".claude"), cfg); err != nil {
		t.Fatal(err)
	}
	jobs := filepath.Join(cfg, "jobs")
	if err := VetJobDir(context.Background(), jobs, f.home, f.id, f.id); err != nil {
		t.Fatalf("a real config directory outside the home failed the vet: %v", err)
	}
	linked := filepath.Join(f.base, "cfg-link")
	if err := os.Symlink(cfg, linked); err != nil {
		t.Fatal(err)
	}
	ve := vetErr(t, VetJobDir(context.Background(), filepath.Join(linked, "jobs"), f.home, f.id, f.id))
	if ve.Path != linked {
		t.Fatalf("vet named %q (%s); want the linked config directory %s", ve.Path, ve.Reason, linked)
	}
}

func TestVetJobDirRefusesGroupOrOtherWrite(t *testing.T) {
	// A write bit passes when no other account can reach the directory, so
	// the directories on the way are open to search here, and the bits are
	// others' (no group test can pass them) or a group that isn't private.
	for _, mode := range []os.FileMode{0o757, 0o777, 0o775} {
		for _, level := range []string{"jobs root", "job directory"} {
			f := newVetFixture(t)
			for _, d := range []string{filepath.Join(f.home, ".claude"), f.jobs} {
				if err := os.Chmod(d, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			at := f.jobs
			if level == "job directory" {
				at = f.jobDir
			}
			if err := os.Chmod(at, mode); err != nil {
				t.Fatal(err)
			}
			v := defaultJobDirVet()
			v.groupIsPrivate = func(uint32) (bool, error) { return false, nil }
			ve := vetErr(t, v.run(context.Background(), f.jobs, f.home, f.id, f.id))
			if ve.Path != at || !strings.Contains(ve.Reason, "writable by group or others") {
				t.Errorf("%s at mode %o: vet named %q (%s)", level, mode, ve.Path, ve.Reason)
			}
			// The refusal names the fix: the one directory's group and
			// other write, not recursive. The vet changes no mode itself.
			if want := "chmod go-w " + at; !strings.Contains(VetRemedy(ve), want) {
				t.Errorf("%s at mode %o: remedy %q doesn't name %q", level, mode, VetRemedy(ve), want)
			}
			if got := VetWritablePath(ve); got != at {
				t.Errorf("%s at mode %o: VetWritablePath = %q, want %s", level, mode, got, at)
			}
			if info, err := os.Lstat(at); err != nil || info.Mode().Perm() != mode {
				t.Errorf("%s: the vet changed its mode to %v (%v)", level, info.Mode().Perm(), err)
			}
		}
	}
}

// TestVetWritablePathIsEmptyForOtherRefusals: only a refusal for group or
// other write names a directory to tighten.
func TestVetWritablePathIsEmptyForOtherRefusals(t *testing.T) {
	f := newVetFixture(t)
	ve := vetErr(t, VetJobDir(context.Background(), f.jobs, f.home, "../x", "../x"))
	if got := VetWritablePath(ve); got != "" {
		t.Errorf("VetWritablePath = %q for %q; want empty", got, ve.Reason)
	}
	if got := VetWritablePath(errors.New("other")); got != "" {
		t.Errorf("VetWritablePath of a plain error = %q", got)
	}
}

func TestVetJobDirRefusesAJobsRootThatIsNotADirectory(t *testing.T) {
	f := newVetFixture(t)
	if err := os.RemoveAll(f.jobs); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.jobs, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	ve := vetErr(t, VetJobDir(context.Background(), f.jobs, f.home, f.id, f.id))
	if ve.Path != f.jobs {
		t.Fatalf("vet named %q (%s); want %s", ve.Path, ve.Reason, f.jobs)
	}
}

// statOverride is a FileInfo whose stat result is changed, for the
// other-uid and other-device cases a test host can't make without root.
type statOverride struct {
	fs.FileInfo
	st syscall.Stat_t
}

func (s statOverride) Sys() any { return &s.st }

// vetWithOverride is the default vet whose lstat of path reports change's
// edit of the real stat result.
func vetWithOverride(path string, change func(*syscall.Stat_t)) jobDirVet {
	v := defaultJobDirVet()
	v.lstat = func(p string) (os.FileInfo, error) {
		info, err := os.Lstat(p)
		if err != nil || p != path {
			return info, err
		}
		st := *info.Sys().(*syscall.Stat_t)
		change(&st)
		return statOverride{FileInfo: info, st: st}, nil
	}
	return v
}

func TestVetJobDirKeepsAJobDirectoryOfAnotherUID(t *testing.T) {
	f := newVetFixture(t)
	for _, at := range []string{f.jobs, f.jobDir} {
		v := vetWithOverride(at, func(st *syscall.Stat_t) { st.Uid++ })
		ve := vetErr(t, v.run(context.Background(), f.jobs, f.home, f.id, f.id))
		if ve.Path != at || !strings.Contains(ve.Reason, "owned by uid") {
			t.Errorf("another uid at %s: vet named %q (%s)", at, ve.Path, ve.Reason)
		}
	}
}

func TestVetJobDirKeepsAJobDirectoryOnAnotherDevice(t *testing.T) {
	f := newVetFixture(t)
	nested := filepath.Join(f.jobDir, "scratch")
	for _, at := range []string{f.jobDir, nested, filepath.Join(nested, "out")} {
		v := vetWithOverride(at, func(st *syscall.Stat_t) { st.Dev++ })
		ve := vetErr(t, v.run(context.Background(), f.jobs, f.home, f.id, f.id))
		if ve.Path != at || ve.Reason != "another filesystem at "+at {
			t.Errorf("another device at %s: vet named %q (%s)", at, ve.Path, ve.Reason)
		}
	}
}

func TestVetJobDirKeepsOnEveryNonRegularEntry(t *testing.T) {
	cases := []struct {
		name string
		mode fs.FileMode
		want string
	}{
		{"named pipe", fs.ModeNamedPipe, "a named pipe"},
		{"socket", fs.ModeSocket, "a socket"},
		{"device", fs.ModeDevice, "a device"},
		{"character device", fs.ModeDevice | fs.ModeCharDevice, "a device"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newVetFixture(t)
			at := filepath.Join(f.jobDir, "scratch", "out")
			v := defaultJobDirVet()
			v.lstat = func(p string) (os.FileInfo, error) {
				info, err := os.Lstat(p)
				if err != nil || p != at {
					return info, err
				}
				return modeOverride{FileInfo: info, mode: c.mode | 0o600}, nil
			}
			ve := vetErr(t, v.run(context.Background(), f.jobs, f.home, f.id, f.id))
			if ve.Path != at || ve.Reason != c.want+" at "+at {
				t.Fatalf("vet named %q (%s); want %s at %s", ve.Path, ve.Reason, c.want, at)
			}
		})
	}
}

// modeOverride is a FileInfo reporting another file type.
type modeOverride struct {
	fs.FileInfo
	mode fs.FileMode
}

func (m modeOverride) Mode() fs.FileMode { return m.mode }
func (m modeOverride) IsDir() bool       { return m.mode.IsDir() }

func TestVetJobDirKeepsOnARealLinkAndPipeInside(t *testing.T) {
	f := newVetFixture(t)
	outside := f.outside(t, "outside")
	out := filepath.Join(f.jobDir, "scratch", "out")
	if err := os.Remove(out); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, out); err != nil {
		t.Fatal(err)
	}
	ve := vetErr(t, VetJobDir(context.Background(), f.jobs, f.home, f.id, f.id))
	if ve.Path != out || !strings.HasPrefix(ve.Reason, "a symbolic link at "+out) {
		t.Fatalf("vet named %q (%s); want the link at %s", ve.Path, ve.Reason, out)
	}
	if err := os.Remove(out); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(out, 0o600); err != nil {
		t.Fatal(err)
	}
	ve = vetErr(t, VetJobDir(context.Background(), f.jobs, f.home, f.id, f.id))
	if ve.Path != out || ve.Reason != "a named pipe at "+out {
		t.Fatalf("vet named %q (%s); want the pipe at %s", ve.Path, ve.Reason, out)
	}
	if ve.Remedy != "" {
		t.Fatalf("a pipe named the way out %q; only a link names one", ve.Remedy)
	}
}

// inDirWayOut is the way out a refused link inside the job directory names.
const inDirWayOut = "niwa hands a job directory to Claude Code's removal only when each symbolic link in it ends at a regular file inside it. " +
	"Remove what holds this link (a scratch clone, say) from the job directory and run this again. " +
	"Otherwise only a person can go on: check where the link points, run niwa destroy --keep-session, then remove session abcdef12 in Claude Code."

// TestVetJobDirPassesALinkToARegularFileInside: a link that ends, on disk,
// at a regular file inside the job directory passes the vet, and neither
// the link nor its target is disturbed.
func TestVetJobDirPassesALinkToARegularFileInside(t *testing.T) {
	cases := []struct {
		name string
		// links are made in order inside the job directory's scratch
		// directory, name to target.
		links [][2]string
	}{
		{"a file beside it, relative", [][2]string{{"link", "out"}}},
		{"a file inside, by a .. that stays inside", [][2]string{{"link", filepath.Join("..", "state.json")}}},
		// Spelled out: filepath.Join would clean it to ../state.json.
		{"a file inside, by a .. back out of a real directory", [][2]string{{"link", "../scratch/../state.json"}}},
		{"a chain of links inside, ending at a file", [][2]string{{"l2", "out"}, {"l1", "l2"}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newVetFixture(t)
			for _, l := range c.links {
				if err := os.Symlink(l[1], filepath.Join(f.jobDir, "scratch", l[0])); err != nil {
					t.Fatal(err)
				}
			}
			if err := VetJobDir(context.Background(), f.jobs, f.home, f.id, f.id); err != nil {
				t.Fatalf("the vet refused a link to a regular file inside: %v", err)
			}
			for _, l := range c.links {
				if _, err := os.Lstat(filepath.Join(f.jobDir, "scratch", l[0])); err != nil {
					t.Fatalf("the vet disturbed the link: %v", err)
				}
			}
			if b, err := os.ReadFile(filepath.Join(f.jobDir, "scratch", "out")); err != nil || string(b) != "x" {
				t.Fatalf("the vet disturbed the target: %q, %v", b, err)
			}
		})
	}
}

// TestVetJobDirRefusesEveryOtherLinkInsideWithTheWayOut: a link inside the
// job directory that doesn't end at a regular file inside it fails the vet,
// its target untouched, and the refusal names the way out: remove what
// holds the link, or check the link before claude rm. An absolute link to
// a file inside fails too: the os.Root that resolves it takes no absolute
// target.
func TestVetJobDirRefusesEveryOtherLinkInsideWithTheWayOut(t *testing.T) {
	cases := []struct {
		name string
		// target is the link's target, given the fixture and a directory
		// outside the home holding a marker file.
		target func(f vetFixture, outside string) string
	}{
		{"a file inside, absolute", func(f vetFixture, _ string) string { return filepath.Join(f.jobDir, "state.json") }},
		{"a directory inside", func(vetFixture, string) string { return ".." }},
		{"the directory it sits in", func(vetFixture, string) string { return "." }},
		{"the job directory itself", func(f vetFixture, _ string) string { return f.jobDir }},
		{"the jobs root", func(f vetFixture, _ string) string { return f.jobs }},
		{"nothing (dangling)", func(vetFixture, string) string { return "missing" }},
		{"itself (a loop)", func(vetFixture, string) string { return "link" }},
		{"through a file as if it were a directory", func(vetFixture, string) string { return filepath.Join("out", "x") }},
		{"outside, absolute", func(_ vetFixture, outside string) string { return outside }},
		{"outside, absolute to a file", func(_ vetFixture, outside string) string { return filepath.Join(outside, "marker") }},
		{"outside, by ..", func(vetFixture, string) string { return filepath.Join("..", "..", "..", "..", "..", "outside") }},
		{"outside, by .. to a file", func(vetFixture, string) string {
			return filepath.Join("..", "..", "..", "..", "..", "outside", "marker")
		}},
		{"the jobs root's other entry, by ..", func(vetFixture, string) string {
			return filepath.Join("..", "..", "sibling")
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newVetFixture(t)
			outside := f.outside(t, "outside")
			sibling := filepath.Join(f.jobs, "sibling")
			if err := os.WriteFile(sibling, []byte("keep"), 0o600); err != nil {
				t.Fatal(err)
			}
			link := filepath.Join(f.jobDir, "scratch", "link")
			if err := os.Symlink(c.target(f, outside), link); err != nil {
				t.Fatal(err)
			}
			err := VetJobDir(context.Background(), f.jobs, f.home, f.id, f.id)
			ve := vetErr(t, err)
			if ve.Path != link || !strings.HasPrefix(ve.Reason, "a symbolic link at "+link) {
				t.Fatalf("vet named %q (%s); want the link at %s", ve.Path, ve.Reason, link)
			}
			if ve.Remedy != inDirWayOut || VetRemedy(err) != inDirWayOut {
				t.Fatalf("the link named the way out %q; want %q", ve.Remedy, inDirWayOut)
			}
			for _, keep := range []string{filepath.Join(outside, "marker"), sibling} {
				if b, err := os.ReadFile(keep); err != nil || string(b) != "keep" {
					t.Fatalf("the vet disturbed %s: %q, %v", keep, b, err)
				}
			}
			if _, err := os.Lstat(link); err != nil {
				t.Fatalf("the vet disturbed the link: %v", err)
			}
		})
	}
}

// TestVetJobDirRefusesALinkThatLeavesThroughAnotherLink: with J/b -> . and
// J/a -> b/../x, a lexical join puts a at J/x, a regular file inside, but on
// disk b resolves before the .., so a ends at x beside the job directory.
// The vet resolves on disk and refuses a.
func TestVetJobDirRefusesALinkThatLeavesThroughAnotherLink(t *testing.T) {
	f := newVetFixture(t)
	for _, p := range []string{filepath.Join(f.jobDir, "x"), filepath.Join(f.jobs, "x")} {
		if err := os.WriteFile(p, []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(".", filepath.Join(f.jobDir, "b")); err != nil {
		t.Fatal(err)
	}
	a := filepath.Join(f.jobDir, "a")
	// Spelled out: filepath.Join would clean it to "x".
	if err := os.Symlink("b/../x", a); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.jobs, "x"), []byte("beside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(a); err != nil || string(got) != "beside" {
		t.Fatalf("the kernel doesn't resolve %s beside the job directory: %q, %v", a, got, err)
	}
	err := VetJobDir(context.Background(), f.jobs, f.home, f.id, f.id)
	ve := vetErr(t, err)
	if ve.Path != a || !strings.HasPrefix(ve.Reason, "a symbolic link at "+a+", which doesn't end at a file inside the job directory") {
		t.Fatalf("vet named %q (%s); want the link at %s refused for where it ends", ve.Path, ve.Reason, a)
	}
	if ve.Remedy != inDirWayOut {
		t.Fatalf("the link named the way out %q; want %q", ve.Remedy, inDirWayOut)
	}
	if b, err := os.ReadFile(filepath.Join(f.jobs, "x")); err != nil || string(b) != "beside" {
		t.Fatalf("the vet disturbed what lies beside the job directory: %q, %v", b, err)
	}
}

// TestVetJobDirRefusesALinkToAPipeInside: a link to an entry inside that
// isn't a regular file fails, naming what it ends at.
func TestVetJobDirRefusesALinkToAPipeInside(t *testing.T) {
	f := newVetFixture(t)
	if err := syscall.Mkfifo(filepath.Join(f.jobDir, "zpipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(f.jobDir, "scratch", "link")
	if err := os.Symlink(filepath.Join("..", "zpipe"), link); err != nil {
		t.Fatal(err)
	}
	ve := vetErr(t, VetJobDir(context.Background(), f.jobs, f.home, f.id, f.id))
	if ve.Path != link || ve.Reason != "a symbolic link at "+link+" to a named pipe" {
		t.Fatalf("vet named %q (%s); want the link at %s to a named pipe", ve.Path, ve.Reason, link)
	}
	if ve.Remedy != inDirWayOut {
		t.Fatalf("the link named the way out %q; want %q", ve.Remedy, inDirWayOut)
	}
}

// TestVetJobDirRefusesALinkToAFileOnAnotherDevice: a link's target must sit
// on the jobs root's device. A test host can't mount one, so the device the
// vet reads for the link's resolved target is changed.
func TestVetJobDirRefusesALinkToAFileOnAnotherDevice(t *testing.T) {
	f := newVetFixture(t)
	if err := os.WriteFile(filepath.Join(f.jobDir, "scratch", "target"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(f.jobDir, "scratch", "link")
	if err := os.Symlink("target", link); err != nil {
		t.Fatal(err)
	}
	want, err := os.Lstat(filepath.Join(f.jobDir, "scratch", "target"))
	if err != nil {
		t.Fatal(err)
	}
	v := defaultJobDirVet()
	v.ids = func(info os.FileInfo) (uint32, uint64, bool) {
		uid, dev, ok := statIDs(info)
		// The walk reaches link before target, so the device read for the
		// link's resolved target is the first that differs.
		if sameInode(info, want) {
			dev++
		}
		return uid, dev, ok
	}
	ve := vetErr(t, v.run(context.Background(), f.jobs, f.home, f.id, f.id))
	if ve.Path != link || ve.Reason != "a symbolic link at "+link+" to a file on another filesystem" {
		t.Fatalf("vet named %q (%s); want the link at %s to another filesystem", ve.Path, ve.Reason, link)
	}
	if ve.Remedy != inDirWayOut {
		t.Fatalf("the link named the way out %q; want %q", ve.Remedy, inDirWayOut)
	}
}

// TestVetJobDirRefusesARootThatIsntTheCheckedJobDirectory: the os.Root links
// are resolved through must be the job directory the vet Lstat'd. When it
// isn't, the vet fails plainly, with no way out for a link, since none was
// refused.
func TestVetJobDirRefusesARootThatIsntTheCheckedJobDirectory(t *testing.T) {
	f := newVetFixture(t)
	elsewhere := f.outside(t, "elsewhere")
	v := defaultJobDirVet()
	v.openRoot = func(string) (*os.Root, error) { return os.OpenRoot(elsewhere) }
	ve := vetErr(t, v.run(context.Background(), f.jobs, f.home, f.id, f.id))
	if ve.Path != f.jobDir || ve.Reason != "the job directory at "+f.jobDir+" changed while it was checked" {
		t.Fatalf("vet named %q (%s); want the job directory named as changed", ve.Path, ve.Reason)
	}
	if ve.Remedy != "" {
		t.Fatalf("a refusal that isn't about a link named the way out %q", ve.Remedy)
	}
}

// TestVetJobDirsWayOutNeverSendsToClaudeRmFirst: each way out a link
// refusal names checks where the link points before it names the session's
// removal in Claude Code, says only a person can go on, names no claude
// command, and an id that can't name a session isn't printed as one.
func TestVetJobDirsWayOutNeverSendsToClaudeRmFirst(t *testing.T) {
	for _, place := range []linkPlace{linkInJobDir, linkOnTheWay} {
		r := linkRemedy(place, "abcdef12")
		check, rm := strings.Index(r, "check where"), strings.Index(r, "remove session abcdef12 in Claude Code")
		if check < 0 || rm < 0 || rm < check {
			t.Errorf("place %d: the way out %q doesn't check the link before the removal", place, r)
		}
		if !strings.Contains(r, "only a person can go on") && !strings.Contains(r, "Only a person can go on") {
			t.Errorf("place %d: the way out %q doesn't say only a person can go on", place, r)
		}
		if strings.Contains(r, "claude rm") {
			t.Errorf("place %d: the way out %q names claude rm", place, r)
		}
		if !strings.Contains(r, "niwa destroy --keep-session") {
			t.Errorf("place %d: the way out %q doesn't name --keep-session", place, r)
		}
		for _, bad := range []string{"", "a/b", ".."} {
			if r := linkRemedy(place, bad); !strings.Contains(r, "remove the session in Claude Code") {
				t.Errorf("place %d, id %q: the way out is %q", place, bad, r)
			}
		}
	}
	if r := linkRemedy(noLink, "abcdef12"); r != "" {
		t.Errorf("a refusal that isn't about a link named the way out %q", r)
	}
	if r := VetRemedy(errors.New("not a vet failure")); r != "" {
		t.Errorf("VetRemedy of a plain error is %q", r)
	}
}

func TestVetJobDirNamesTheFirstEntryByNameOnEveryRun(t *testing.T) {
	f := newVetFixture(t)
	outside := f.outside(t, "outside")
	for _, name := range []string{"zz-link", "mm-link", "aa-link"} {
		if err := os.Symlink(outside, filepath.Join(f.jobDir, name)); err != nil {
			t.Fatal(err)
		}
	}
	want := filepath.Join(f.jobDir, "aa-link")
	for i := 0; i < 5; i++ {
		ve := vetErr(t, VetJobDir(context.Background(), f.jobs, f.home, f.id, f.id))
		if ve.Path != want {
			t.Fatalf("run %d named %q; want %s", i, ve.Path, want)
		}
	}
}

func TestVetJobDirKeepsOnAFailingReadOrLstat(t *testing.T) {
	f := newVetFixture(t)
	nested := filepath.Join(f.jobDir, "scratch")

	v := defaultJobDirVet()
	v.readNames = func(dir string, want os.FileInfo) ([]string, error) {
		if dir == nested {
			return nil, errors.New("permission denied")
		}
		return vetDirNames(dir, want)
	}
	ve := vetErr(t, v.run(context.Background(), f.jobs, f.home, f.id, f.id))
	if ve.Path != nested || !strings.Contains(ve.Reason, "permission denied") {
		t.Fatalf("a failing read: vet named %q (%s)", ve.Path, ve.Reason)
	}

	file := filepath.Join(f.jobDir, "state.json")
	v = defaultJobDirVet()
	v.lstat = func(p string) (os.FileInfo, error) {
		if p == file {
			return nil, errors.New("input/output error")
		}
		return os.Lstat(p)
	}
	ve = vetErr(t, v.run(context.Background(), f.jobs, f.home, f.id, f.id))
	if ve.Path != file || !strings.Contains(ve.Reason, "input/output error") {
		t.Fatalf("a failing Lstat: vet named %q (%s)", ve.Path, ve.Reason)
	}

	// A real directory the person can't read.
	if err := os.Chmod(nested, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(nested, 0o700) })
	if os.Getuid() != 0 {
		ve = vetErr(t, VetJobDir(context.Background(), f.jobs, f.home, f.id, f.id))
		if ve.Path != nested {
			t.Fatalf("an unreadable directory: vet named %q (%s)", ve.Path, ve.Reason)
		}
	}
}

func TestVetJobDirKeepsWhenItsContextEnds(t *testing.T) {
	f := newVetFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ve := vetErr(t, VetJobDir(ctx, f.jobs, f.home, f.id, f.id))
	if !strings.Contains(ve.Reason, "ran out of time") {
		t.Fatalf("an ended context: %s", ve.Reason)
	}

	// A deadline that passes part-way through the walk stops it there.
	v := defaultJobDirVet()
	ctx, cancel = context.WithTimeout(context.Background(), time.Hour)
	defer cancel()
	v.lstat = func(p string) (os.FileInfo, error) {
		if strings.HasPrefix(p, f.jobDir+string(filepath.Separator)) {
			cancel()
		}
		return os.Lstat(p)
	}
	ve = vetErr(t, v.run(ctx, f.jobs, f.home, f.id, f.id))
	if !strings.Contains(ve.Reason, "ran out of time") {
		t.Fatalf("a deadline mid-walk: %s", ve.Reason)
	}
}

func TestVetJobDirRefusesAJobsRootThatIsNotClean(t *testing.T) {
	f := newVetFixture(t)
	for _, root := range []string{"", "relative/jobs", f.jobs + "/", f.home + "/./.claude/jobs"} {
		if err := VetJobDir(context.Background(), root, f.home, f.id, f.id); err == nil {
			t.Errorf("the vet passed jobs root %q", root)
		}
	}
}

func TestJobDirForRefusesIDsThatArePaths(t *testing.T) {
	f := newVetFixture(t)
	for _, id := range []string{"", ".", "..", "../x", "a/b"} {
		if got := JobDirFor(f.jobs, id); got != "" {
			t.Errorf("JobDirFor(%q) = %q", id, got)
		}
	}
	if got := JobDirFor(f.jobs, f.id); got != f.jobDir {
		t.Errorf("JobDirFor(%q) = %q, want %s", f.id, got, f.jobDir)
	}
}

// claudeEnvFixture is a workspace root, a home and a PATH directory holding
// an executable claude.
func claudeEnvFixture(t *testing.T) (root, home, bin string) {
	t.Helper()
	home, root = newScratchFixture(t)
	bin = filepath.Join(filepath.Dir(home), "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return root, home, bin
}

func TestClaudeCommandRunsFromTheScratchDirectoryWithTheFilteredPATH(t *testing.T) {
	root, home, bin := claudeEnvFixture(t)
	e := NewClaudeEnv(root, home, bin)
	defer e.Close()
	cmd, err := e.ClaudeCommand(context.Background(), "agents", "--json", "--all")
	if err != nil {
		t.Fatal(err)
	}
	if cmd.Path != filepath.Join(bin, "claude") {
		t.Errorf("claude started as %q", cmd.Path)
	}
	if cmd.Dir != filepath.Join(e.Scratch.Dir, scratchClaude) {
		t.Errorf("claude runs from %q, want the scratch directory's empty claude directory", cmd.Dir)
	}
	entries, err := os.ReadDir(cmd.Dir)
	if err != nil || len(entries) != 0 {
		t.Errorf("claude's directory is not empty: %v %v", entries, err)
	}
	if !slices.Contains(cmd.Env, "PATH="+bin) {
		t.Errorf("claude's PATH isn't the filtered one: %q", cmd.Env)
	}
	n := 0
	for _, kv := range cmd.Env {
		if strings.HasPrefix(kv, "PATH=") {
			n++
		}
	}
	if n != 1 {
		t.Errorf("claude's environment sets PATH %d times", n)
	}
	if !slices.Equal(cmd.Args[1:], []string{"agents", "--json", "--all"}) {
		t.Errorf("claude's arguments are %q", cmd.Args[1:])
	}
	if cmd.SysProcAttr == nil || !cmd.SysProcAttr.Setpgid {
		t.Error("claude doesn't run in its own process group")
	}
}

func TestClaudeCommandRefusesTheOverrideFlags(t *testing.T) {
	root, home, bin := claudeEnvFixture(t)
	e := NewClaudeEnv(root, home, bin)
	defer e.Close()
	for _, flag := range []string{"--discard-unpushed", "--force-remove-worktree", "--force-remove-worktree=true"} {
		if _, err := e.ClaudeCommand(context.Background(), "rm", flag, "abcdef12"); err == nil {
			t.Errorf("a claude call with %s was built", flag)
		}
	}
}

func TestClaudeCommandRefusesAClaudeInsideTheWorkspaceAndABadScratchDirectory(t *testing.T) {
	root, home, _ := claudeEnvFixture(t)
	inside := filepath.Join(root, "bin")
	if err := os.Mkdir(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(inside, "claude"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	e := NewClaudeEnv(root, home, inside)
	defer e.Close()
	if _, err := e.ClaudeCommand(context.Background(), "agents"); err == nil {
		t.Fatal("a claude inside the workspace root was used")
	}

	root, home, bin := claudeEnvFixture(t)
	e = NewClaudeEnv(root, home, bin)
	defer e.Close()
	if err := os.WriteFile(filepath.Join(e.Scratch.Dir, scratchClaude, "settings.json"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := e.ClaudeCommand(context.Background(), "agents"); err == nil {
		t.Fatal("a claude call was built from a scratch directory that isn't empty")
	}
	if err := os.Chmod(e.Scratch.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := e.ClaudeCommand(context.Background(), "agents"); err == nil {
		t.Fatal("a claude call was built from a scratch directory with a wrong mode")
	}
}

func TestNewScratchMakesThePrivateClaudeDirectory(t *testing.T) {
	home, root := newScratchFixture(t)
	s, err := NewScratch(home, root)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Remove()
	info, err := os.Lstat(filepath.Join(s.Dir, scratchClaude))
	if err != nil {
		t.Fatal(err)
	}
	if !info.IsDir() || info.Mode().Perm() != 0o700 {
		t.Fatalf("the claude directory is %v", info.Mode())
	}
}

func TestShellWordQuotesOnlyWhatAShellWouldSplit(t *testing.T) {
	for in, want := range map[string]string{
		"/home/me/.claude/jobs/abc-1":  "/home/me/.claude/jobs/abc-1",
		"/home/my user/.claude/jobs/x": "'/home/my user/.claude/jobs/x'",
		"/tmp/it's/$HOME":              `'/tmp/it'\''s/$HOME'`,
		"":                             "''",
	} {
		if got := ShellWord(in); got != want {
			t.Errorf("ShellWord(%q) = %q, want %q", in, got, want)
		}
	}
}
