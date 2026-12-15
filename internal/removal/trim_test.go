package removal

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/tsukumogami/niwa/internal/removal/removaltest"
)

// trimFixture is a clean, pushed clone whose stopped unit holds an ignored
// target/ carrying a CACHEDIR.TAG, an ignored dist/ the workspace declares
// as a build tree, and an ignored cache/ that is neither, every entry
// written two days ago.
func trimFixture(t *testing.T) fixture {
	t.Helper()
	f := checkedOut(t)
	writeFile(t, filepath.Join(f.clone, ".gitignore"), "target/\ndist/\ncache/\n")
	gitRun(t, f.clone, "add", ".gitignore")
	gitRun(t, f.clone, "commit", "-q", "-m", "ignore")
	gitRun(t, f.clone, "push", "-q", "origin", "HEAD")
	writeFile(t, filepath.Join(f.clone, "target", "CACHEDIR.TAG"), cacheDirSignature+"\n# made by a build\n")
	writeFile(t, filepath.Join(f.clone, "target", "debug", "deps", "app.o"), "object")
	writeFile(t, filepath.Join(f.clone, "dist", "bundle.js"), "bundle")
	writeFile(t, filepath.Join(f.clone, "cache", "blob"), "blob")
	for _, d := range []string{"target", "dist", "cache"} {
		ageTree(t, filepath.Join(f.clone, d), 48*time.Hour)
	}
	return f
}

// ageTree sets every entry under dir, dir included, to have been written
// age ago.
func ageTree(t *testing.T, dir string, age time.Duration) {
	t.Helper()
	at := time.Now().Add(-age)
	var paths []string
	if err := filepath.WalkDir(dir, func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		paths = append(paths, p)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Deepest first, so setting a child's time doesn't move its parent's.
	for i := len(paths) - 1; i >= 0; i-- {
		if err := os.Chtimes(paths[i], at, at); err != nil {
			t.Fatal(err)
		}
	}
}

func (f fixture) trimPolicy(t *testing.T) Policy {
	t.Helper()
	p := f.policy(t)
	p.BuildTrees = func(repo string) []string {
		if repo == "app" {
			return []string{"dist/"}
		}
		return nil
	}
	p.Trim = true
	p.TrimAfter = 24 * time.Hour
	p.Now = time.Now()
	return p
}

// stoppedUnit is the fixture's unit with its session stopped and no mark:
// the liveness check keeps it.
func (f fixture) stoppedUnit() Unit {
	u := f.unit()
	u.Liveness = LivenessStopped
	return u
}

func trimKeptFor(v Verdict, tree string) (TrimKept, bool) {
	for _, k := range v.TrimKept {
		if k.Tree == tree {
			return k, true
		}
	}
	return TrimKept{}, false
}

func wantTrim(t *testing.T, v Verdict, want ...string) {
	t.Helper()
	if strings.Join(v.Trim, ",") != strings.Join(want, ",") {
		t.Fatalf("Trim = %q, want %q (kept %+v)", v.Trim, want, v.TrimKept)
	}
	wantKind := Keep
	if len(want) > 0 {
		wantKind = KeepAndTrim
	}
	if v.Kind != wantKind {
		t.Fatalf("verdict %d (%s), want %d; checks %+v", v.Kind, v.Kind, wantKind, v.Checks)
	}
}

func wantTrimKept(t *testing.T, v Verdict, tree, reason string) {
	t.Helper()
	k, ok := trimKeptFor(v, tree)
	if !ok {
		t.Fatalf("%s isn't listed as kept from the trim; kept %+v, trim %q", tree, v.TrimKept, v.Trim)
	}
	if !strings.Contains(k.Reason, reason) {
		t.Fatalf("%s kept for %q, want it to say %q", tree, k.Reason, reason)
	}
}

// The idle case: a kept stopped unit's CACHEDIR.TAG tree and its declared
// build tree are both offered; an ignored directory that is neither isn't.
func TestEvaluateTrimsIdleBuildTreesOfAKeptUnit(t *testing.T) {
	f := trimFixture(t)
	v := Evaluate(context.Background(), f.stoppedUnit(), f.trimPolicy(t))
	wantTrim(t, v, "tools/app/dist/", "tools/app/target/")
	if first, _ := v.First(); first.Name != CheckLiveness || first.Evidence != EvidenceStoppedUnmarked {
		t.Fatalf("first keeping check %+v; want the stopped-and-unmarked liveness keep", first)
	}
	if v.Kind.String() != "keep" {
		t.Fatalf("KeepAndTrim prints as %q, want keep", v.Kind)
	}
	for _, p := range []string{"target/debug/deps/app.o", "dist/bundle.js", "cache/blob"} {
		if _, err := os.Lstat(filepath.Join(f.clone, p)); err != nil {
			t.Errorf("Evaluate removed %s: %v", p, err)
		}
	}
}

func TestEvaluateTrimsNothingWithTrimOff(t *testing.T) {
	f := trimFixture(t)
	p := f.trimPolicy(t)
	p.Trim = false
	v := Evaluate(context.Background(), f.stoppedUnit(), p)
	wantTrim(t, v)
	if len(v.TrimKept) != 0 {
		t.Fatalf("TrimKept = %+v with the trim off, want none", v.TrimKept)
	}
}

func TestEvaluateKeepsABuildTreeWrittenWithinTrimAfter(t *testing.T) {
	f := trimFixture(t)
	// A file deep in the tree is new; the tree's own directory is old.
	writeFile(t, filepath.Join(f.clone, "target", "debug", "fresh.o"), "new")
	ageTree(t, filepath.Join(f.clone, "target", "debug"), 48*time.Hour)
	now := time.Now()
	if err := os.Chtimes(filepath.Join(f.clone, "target", "debug", "fresh.o"), now, now); err != nil {
		t.Fatal(err)
	}
	v := Evaluate(context.Background(), f.stoppedUnit(), f.trimPolicy(t))
	wantTrim(t, v, "tools/app/dist/")
	wantTrimKept(t, v, "tools/app/target/", "written within trim_after")
}

func TestEvaluateKeepsABuildTreeAProcessUses(t *testing.T) {
	f := trimFixture(t)
	p := f.trimPolicy(t)
	p.Processes = &Listing{Procs: []Process{
		{PID: 4242, Cwd: filepath.Join(f.clone, "target", "debug")},
		{PID: 4343, Cwd: "/", Files: []string{filepath.Join(f.clone, "dist", "bundle.js")}},
	}}
	v := Evaluate(context.Background(), f.stoppedUnit(), p)
	wantTrim(t, v)
	wantTrimKept(t, v, "tools/app/target/", "process 4242")
	wantTrimKept(t, v, "tools/app/dist/", "process 4343")
}

func TestEvaluateTrimsNothingWhenTheListingFailed(t *testing.T) {
	f := trimFixture(t)
	p := f.trimPolicy(t)
	p.Processes = &Listing{Err: errors.New("lsof exited 2")}
	v := Evaluate(context.Background(), f.stoppedUnit(), p)
	wantTrim(t, v)
	wantTrimKept(t, v, "tools/app/target/", "the process listing failed")
}

func TestEvaluateKeepsABuildTreeHoldingARepository(t *testing.T) {
	for _, tc := range []struct {
		name  string
		make  func(t *testing.T, target string)
		named string
	}{
		{"git file", func(t *testing.T, target string) {
			writeFile(t, filepath.Join(target, "vendored", ".git"), "gitdir: ../../../.git\n")
		}, "tools/app/target/vendored/.git"},
		{"git directory", func(t *testing.T, target string) {
			gitRun(t, target, "init", "-q", "nested")
		}, "tools/app/target/nested/.git"},
		{"git directory by structure", func(t *testing.T, target string) {
			writeFile(t, filepath.Join(target, "store", "HEAD"), "ref: refs/heads/main\n")
			for _, d := range []string{"objects", "refs"} {
				if err := os.MkdirAll(filepath.Join(target, "store", d), 0o755); err != nil {
					t.Fatal(err)
				}
			}
		}, "tools/app/target/store"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := trimFixture(t)
			target := filepath.Join(f.clone, "target")
			tc.make(t, target)
			ageTree(t, target, 48*time.Hour)
			v := Evaluate(context.Background(), f.stoppedUnit(), f.trimPolicy(t))
			if v.Kind == Reap {
				t.Fatal("a unit with a repository inside a build tree was let go")
			}
			for _, tree := range v.Trim {
				if tree == "tools/app/target/" {
					t.Fatalf("target/ offered for the trim with a repository inside: %q", v.Trim)
				}
			}
			wantTrimKept(t, v, "tools/app/target/", "a repository at "+tc.named)
		})
	}
}

// Only a unit whose session is gone or stopped is trimmed, and only one the
// rule keeps: a unit it reaps loses everything anyway.
func TestEvaluateTrimsOnlyAKeptUnitWhoseSessionIsDone(t *testing.T) {
	f := trimFixture(t)
	p := f.trimPolicy(t)
	live := f.unit()
	live.Liveness = LivenessLive
	wantTrim(t, Evaluate(context.Background(), live, p))
	unread := f.unit()
	unread.Liveness = LivenessUnreadable
	wantTrim(t, Evaluate(context.Background(), unread, p))

	gone := Evaluate(context.Background(), f.unit(), p)
	if gone.Kind != Reap || len(gone.Trim) != 0 {
		t.Fatalf("a clean gone unit: verdict %s trim %q, want reap with no trim", gone.Kind, gone.Trim)
	}
	// The same gone unit kept for an untracked file is trimmed.
	writeFile(t, filepath.Join(f.clone, "notes.txt"), "mine\n")
	wantTrim(t, Evaluate(context.Background(), f.unit(), p), "tools/app/dist/", "tools/app/target/")
}

func TestTrimTreeRemovesTheTreeAndNothingElse(t *testing.T) {
	f := trimFixture(t)
	out := removaltest.NewOutside(t)
	if err := os.Symlink(out.Dir, filepath.Join(f.clone, "target", "link")); err != nil {
		t.Fatal(err)
	}
	if err := TrimTree(f.instance, "tools/app/target/"); err != nil {
		t.Fatalf("TrimTree: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(f.clone, "target")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("target/ is still there: %v", err)
	}
	out.AssertUnchanged(t)
	for _, p := range []string{"README", ".git/HEAD", "dist/bundle.js", "cache/blob"} {
		if _, err := os.Lstat(filepath.Join(f.clone, p)); err != nil {
			t.Errorf("%s was removed: %v", p, err)
		}
	}
}

// A repository that appears in the tree after the checks stops the walk
// there, keeping it and what the walk hadn't reached.
func TestTrimTreeStopsAtARepositoryCreatedAfterTheChecks(t *testing.T) {
	f := trimFixture(t)
	target := filepath.Join(f.clone, "target")
	writeFile(t, filepath.Join(target, "zz", "late", "keep.txt"), "late\n")
	ageTree(t, target, 48*time.Hour)
	v := Evaluate(context.Background(), f.stoppedUnit(), f.trimPolicy(t))
	wantTrim(t, v, "tools/app/dist/", "tools/app/target/")

	// Made once the walk's read is done and its removal is under way.
	late := filepath.Join(target, "zz", "late")
	opens := 0
	t.Cleanup(SetBeforeOpenHook(func(p string) {
		if p == filepath.Join(target, "zz") {
			opens++
			if opens == 2 {
				writeFile(t, filepath.Join(late, ".git"), "gitdir: elsewhere\n")
			}
		}
	}))
	wantStop(t, TrimTree(f.instance, "tools/app/target/"), "a repository at tools/app/target/zz/late/.git", false)
	for _, p := range []string{filepath.Join(late, ".git"), filepath.Join(late, "keep.txt")} {
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("%s was removed: %v", p, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(target, "debug")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("target/debug, reached before the stop, is still there: %v", err)
	}
}

func TestTrimTreeStopsAtAnotherFilesystem(t *testing.T) {
	f := trimFixture(t)
	var st unix.Stat_t
	if err := unix.Stat(filepath.Join(f.clone, "target", "debug"), &st); err != nil {
		t.Fatal(err)
	}
	prev := statDevice
	statDevice = func(s *unix.Stat_t) uint64 {
		if s.Ino == st.Ino && s.Dev == st.Dev {
			return uint64(s.Dev) + 1
		}
		return prev(s)
	}
	t.Cleanup(func() { statDevice = prev })
	wantStop(t, TrimTree(f.instance, "tools/app/target/"), "another filesystem at tools/app/target/debug", false)
	if _, err := os.Lstat(filepath.Join(f.clone, "target", "debug", "deps", "app.o")); err != nil {
		t.Errorf("the tree on the other device was touched: %v", err)
	}
}

func TestTrimTreeRefusesAPathOutsideTheInstance(t *testing.T) {
	f := trimFixture(t)
	wantStop(t, TrimTree(f.instance, "../ws-1"), "not a path below the instance", false)
	wantStop(t, TrimTree(f.instance, "/etc"), "not a path below the instance", false)
}
