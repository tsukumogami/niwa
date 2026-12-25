package removal

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removal/removaltest"
)

func TestGitEntryOf(t *testing.T) {
	for name, want := range map[string]gitEntryKind{
		".git":  gitEntryExact,
		".GIT":  gitEntryVariant,
		".Git":  gitEntryVariant,
		".gIt":  gitEntryVariant,
		"git":   notGitEntry,
		".git2": notGitEntry,
		"..git": notGitEntry,
		".gıt":  notGitEntry, // a dotless i: no disk opens it as .git
		"":      notGitEntry,
	} {
		if got := gitEntryOf(name); got != want {
			t.Errorf("gitEntryOf(%q) = %d, want %d", name, got, want)
		}
	}
}

// wantVariantKeep fails unless v keeps the unit with the variant reason for
// the entry at label.
func wantVariantKeep(t *testing.T, v Verdict, label string) {
	t.Helper()
	if v.Kind == Reap {
		t.Fatalf("the unit was let go with %s in it; checks %+v", label, v.Checks)
	}
	want := gitVariantReason(label)
	for _, c := range v.Checks {
		if c.Name == CheckRepository && c.Evidence == want && slices.Equal(c.Paths, []string{label}) {
			return
		}
	}
	t.Fatalf("no repository keep %q; checks %+v", want, v.Checks)
}

// A clean, pushed clone whose .git directory is stored as .GIT stays kept.
// Today's structural reading holds it for a work tree it can't place;
// judging .GIT as .git would let it go, so a variant keeps instead.
func TestEvaluateKeepsACleanPushedCloneWhoseGitDirectoryIsInAnotherCase(t *testing.T) {
	f := newFixture(t)
	if v := Evaluate(context.Background(), f.unit(), f.policy(t)); v.Kind != Reap {
		t.Fatalf("with .git: verdict %s %+v; want reap", v.Kind, v.Checks)
	}
	removaltest.RespellGit(t, f.clone)
	wantVariantKeep(t, Evaluate(context.Background(), f.unit(), f.policy(t)), "tools/app/.GIT")
	wantVariantKeep(t, EvaluateHand(context.Background(), f.unit(), f.policy(t)), "tools/app/.GIT")
}

// A repository nested in a clone, its .git directory stored as .GIT, keeps
// the unit naming the entry, even when it holds nothing of its own.
func TestEvaluateKeepsAGitDirectoryInAnotherCaseNestedInAClone(t *testing.T) {
	f := newFixture(t)
	nested := filepath.Join(f.clone, "vendor", "lib")
	gitRun(t, f.clone, "init", "-q", nested)
	// The outer clone ignores it, so only the walk can keep on it.
	writeFile(t, filepath.Join(f.clone, ".git", "info", "exclude"), "vendor/\n")
	removaltest.RespellGit(t, nested)
	wantVariantKeep(t, Evaluate(context.Background(), f.unit(), f.policy(t)), "tools/app/vendor/lib/.GIT")
}

// A path the walk can't read doesn't hide a .GIT entry, nor the entry the
// path, whichever the walk meets first: the unit is kept on both.
func TestEvaluateKeepsOnAnUnreadablePathAndAGitEntryInAnotherCase(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read any directory")
	}
	// The walk goes in name order, and the entry is in tools/app.
	for name, dir := range map[string]string{
		"the unreadable path first": "tools/aaa",
		"the .GIT entry first":      "tools/zzz",
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			locked := filepath.Join(f.instance, filepath.FromSlash(dir))
			if err := os.Mkdir(locked, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
			removaltest.RespellGit(t, f.clone)

			v := Evaluate(context.Background(), f.unit(), f.policy(t))
			wantVariantKeep(t, v, "tools/app/.GIT")
			unreadable := "unreadable: " + dir + ": permission denied"
			if !slices.ContainsFunc(v.Checks, func(c Check) bool {
				return c.Name == CheckRepository && c.Evidence == unreadable
			}) {
				t.Fatalf("no repository keep %q; checks %+v", unreadable, v.Checks)
			}
		})
	}
}

// On a disk that ignores letter case a lookup of .git finds .GIT. The walk
// sorts the entry by the name its listing returns, so the variant still
// keeps.
func TestAGitVariantALookupOfDotGitFindsIsSortedByItsListedName(t *testing.T) {
	f := newFixture(t)
	removaltest.RespellGit(t, f.clone)
	removaltest.LookupFolds(t, f.clone)
	wantVariantKeep(t, Evaluate(context.Background(), f.unit(), f.policy(t)), "tools/app/.GIT")
}

// The clone listing that finishes interrupted worktree removals looks .git
// up, so it takes a directory for a clone when the lookup finds its entry,
// in whatever case, and doesn't look below a top-level one it took. It runs
// before any verdict: skipping a .GIT there would reach a clone below it,
// and finish a removal there with nothing checked first.
func TestCloneDirsStopsAtATopLevelClone(t *testing.T) {
	ownClone := func(t *testing.T) (fixture, string) {
		f := newFixture(t)
		top := filepath.Join(f.instance, "tools")
		gitRun(t, f.instance, "init", "-q", top)
		return f, top
	}
	check := func(t *testing.T, f fixture) {
		t.Helper()
		if got := cloneDirs(f.instance); len(got) != 1 || got[0] != "tools" {
			t.Fatalf("cloneDirs = %q; want only tools, not the clone below it", got)
		}
	}
	t.Run(".git", func(t *testing.T) {
		f, _ := ownClone(t)
		check(t, f)
	})
	// Only a disk that ignores letter case finds .GIT by a lookup of .git.
	t.Run(".GIT", func(t *testing.T) {
		f, top := ownClone(t)
		removaltest.RespellGit(t, top)
		removaltest.LookupFolds(t, top)
		check(t, f)
	})
}

// A linked worktree in an idle build tree, its .git file stored as .GIT
// and an uncommitted file in it: the trim leaves the tree, and the
// deletion walk stops at the entry if it is asked to remove the tree.
func TestTrimLeavesABuildTreeHoldingAGitFileInAnotherCase(t *testing.T) {
	f := trimFixture(t)
	target := filepath.Join(f.clone, "target")
	wt := filepath.Join(target, "wt")
	gitRun(t, f.clone, "worktree", "add", "-q", "--detach", wt, "HEAD")
	work := filepath.Join(wt, "notes.txt")
	writeFile(t, work, "uncommitted\n")
	removaltest.RespellGit(t, wt)
	ageTree(t, target, 48*time.Hour)

	v := Evaluate(context.Background(), f.stoppedUnit(), f.trimPolicy(t))
	wantVariantKeep(t, v, "tools/app/target/wt/.GIT")
	wantTrimKept(t, v, "tools/app/target/", "a repository at tools/app/target/wt/.GIT")
	// The trim itself, over every tree the verdict offers.
	for _, tree := range v.Trim {
		if err := TrimTree(f.instance, tree); err != nil {
			t.Fatalf("TrimTree(%s): %v", tree, err)
		}
	}
	if _, err := os.Lstat(work); err != nil {
		t.Fatalf("the trim deleted the uncommitted file: %v", err)
	}

	// Asked anyway, the deletion walk stops at the entry before removing
	// anything.
	wantStop(t, TrimTree(f.instance, "tools/app/target/"), "a repository at tools/app/target/wt/.GIT", false)
	for _, p := range []string{work, filepath.Join(wt, ".GIT"), filepath.Join(target, "CACHEDIR.TAG")} {
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("%s was removed: %v", p, err)
		}
	}
}

// The deletion walk stops at a .git entry in any letter case, a file or a
// directory, as it does at .git.
func TestTrimTreeStopsAtAGitEntryInAnotherCase(t *testing.T) {
	for _, tc := range []struct {
		name string
		make func(t *testing.T, dir string)
	}{
		{"file", func(t *testing.T, dir string) { writeFile(t, filepath.Join(dir, ".GIT"), "gitdir: elsewhere\n") }},
		{"directory", func(t *testing.T, dir string) {
			writeFile(t, filepath.Join(dir, ".Git", "HEAD"), "ref: refs/heads/main\n")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := trimFixture(t)
			dir := filepath.Join(f.clone, "target", "zz")
			writeFile(t, filepath.Join(dir, "keep.txt"), "keep\n")
			tc.make(t, dir)
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			var name string
			for _, e := range entries {
				if isGitEntry(e.Name()) {
					name = e.Name()
				}
			}
			wantStop(t, TrimTree(f.instance, "tools/app/target/"), "a repository at tools/app/target/zz/"+name, false)
			if _, err := os.Lstat(filepath.Join(dir, "keep.txt")); err != nil {
				t.Fatalf("keep.txt was removed: %v", err)
			}
		})
	}
}

// A discarded directory holding a .git entry in another letter case, a file
// or a directory, is treated as one holding .git: the unit keeps, nothing in
// the directory is released (git on Linux, which doesn't see the variant,
// lists each file in it), and the discard prompt's listing doesn't enter the
// entry.
func TestDiscardOfADirectoryHoldingAGitEntryInAnotherCase(t *testing.T) {
	for _, where := range []struct{ name, dir, record string }{
		{"loose in the instance", "bench", "bench"},
		{"untracked in a clone", "tools/app/out", "tools/app/out"},
	} {
		for _, tc := range []struct {
			name, entry string
			make        func(t *testing.T, at string)
		}{
			{"file .GIT", ".GIT", func(t *testing.T, at string) { writeFile(t, at, "gitdir: elsewhere\n") }},
			{"directory .GIT", ".GIT", func(t *testing.T, at string) { writeFile(t, filepath.Join(at, "config"), "[core]\n") }},
		} {
			t.Run(where.name+"/"+tc.name, func(t *testing.T) {
				f := newDiscardFixture(t)
				dir := filepath.Join(f.instance, filepath.FromSlash(where.dir))
				writeFile(t, filepath.Join(dir, "results.csv"), "a,b\n")
				tc.make(t, filepath.Join(dir, tc.entry))
				f.discard(t, nil, where.record)
				v := f.evaluate(t)
				if v.Kind == Reap {
					t.Fatalf("the unit was let go; released %q", v.Discard.Files)
				}
				wantVariantKeep(t, v, where.dir+"/"+tc.entry)
				for _, p := range v.Discard.Files {
					if strings.HasPrefix(p, where.dir+"/") {
						t.Fatalf("released %q from a directory holding %s", v.Discard.Files, tc.entry)
					}
				}
				listed, err := ListDiscard(f.base(), where.record)
				if err != nil {
					t.Fatal(err)
				}
				for _, l := range listed {
					if strings.HasPrefix(l.Path, where.dir+"/"+tc.entry+"/") {
						t.Fatalf("the prompt counts %s, inside the git entry", l.Path)
					}
				}
			})
		}
	}
}

// The walk's keep for a variant names the entry and what clears it.
func TestGitVariantReasonSaysWhatClearsIt(t *testing.T) {
	r := gitVariantReason("tools/app/.GIT")
	for _, want := range []string{"tools/app/.GIT", "rename it to .git", "remove it if it isn't a repository"} {
		if !strings.Contains(r, want) {
			t.Errorf("reason %q doesn't say %q", r, want)
		}
	}
}

// A clone the walk doesn't judge, for its .git entry's letter case, is
// missing from what the walk found, so the instance's branches and worktrees
// can't be told: both readings fail with the variant's own reason.
func TestReadingsFailOnAGitEntryInAnotherCase(t *testing.T) {
	read := func(t *testing.T, f fixture) map[string]error {
		t.Helper()
		env := f.policy(t).Env
		_, branches := env.ReadBranches(context.Background(), f.instance)
		_, heads := env.ReadWorktreeHeads(context.Background(), f.instance)
		return map[string]error{"ReadBranches": branches, "ReadWorktreeHeads": heads}
	}
	for _, tc := range []struct {
		name, label string
		// make puts the variant in the instance, given its clone.
		make func(t *testing.T, f fixture)
	}{
		{"a clone's directory", "tools/app/.GIT", func(t *testing.T, f fixture) {
			removaltest.RespellGit(t, f.clone)
		}},
		{"a linked worktree's file", "wt/.GIT", func(t *testing.T, f fixture) {
			wt := filepath.Join(f.instance, "wt")
			gitRun(t, f.clone, "worktree", "add", "-q", "--detach", wt, "origin/main")
			removaltest.RespellGit(t, wt)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			tc.make(t, f)
			for fn, err := range read(t, f) {
				if err == nil || err.Error() != gitVariantReason(tc.label) {
					t.Errorf("%s = %v; want the error %q", fn, err, gitVariantReason(tc.label))
				}
			}
		})
	}
	// Any other keep the walk makes leaves the readings as they were.
	t.Run("another keep", func(t *testing.T) {
		f := newFixture(t)
		link := filepath.Join(f.instance, "linked", ".git")
		if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(f.clone, ".git"), link); err != nil {
			t.Fatal(err)
		}
		if w := walkUnit(context.Background(), Unit{InstancePath: f.instance}, Policy{}); len(w.keeps) == 0 {
			t.Fatal("the walk kept on nothing, so this tests nothing")
		}
		for fn, err := range read(t, f) {
			if err != nil {
				t.Errorf("%s = %v; want no error for a keep that isn't a variant", fn, err)
			}
		}
	})
}
