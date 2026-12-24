package removal

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// caseInsensitiveDir reports whether the file system under dir ignores case,
// by making a file and looking it up under another case.
func caseInsensitiveDir(t *testing.T, dir string) bool {
	t.Helper()
	writeLoose(t, filepath.Join(dir, "CaseProbe"), "x\n")
	defer os.Remove(filepath.Join(dir, "CaseProbe"))
	_, err := os.Lstat(filepath.Join(dir, "caseprobe"))
	return err == nil
}

// requireCaseInsensitive skips a test that needs a disk that ignores case, on
// one that doesn't. On macOS in CI (GOOS darwin with CI set) it fails instead:
// the runners' disk ignores case, a skip there wouldn't show in the log, and
// no other job runs the test.
func requireCaseInsensitive(t *testing.T, dir string) {
	t.Helper()
	if caseInsensitiveDir(t, dir) {
		return
	}
	if runtime.GOOS == "darwin" && os.Getenv("CI") != "" {
		t.Fatalf("the file system under %s is case-sensitive, so this tests nothing", dir)
	}
	t.Skipf("the file system under %s is case-sensitive", dir)
}

func commitAll(t *testing.T, dir, msg string) {
	t.Helper()
	gitRun(t, dir, "add", "-A")
	gitRun(t, dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", msg)
}

// ruleRead is the work tree read of the rule, as keys: the status with the
// case-twin filter the rule's check applies.
func ruleRead(t *testing.T, e *Env, dirs repoDirs) []string {
	t.Helper()
	entries, warn, err := repoStatus(context.Background(), e, dirs, callOpts{})
	if err != nil || warn != "" {
		t.Fatalf("status: %v %q", err, warn)
	}
	index, ierr := listIndex(context.Background(), e, dirs, callOpts{})
	return statusKeys(dropCaseTwinEntries(dirs.WorkTree, entries, index, ierr))
}

// caseFixture is a fixture whose clone also tracks Readme.md and Docs/x.txt,
// committed and pushed, so it is clean.
func caseFixture(t *testing.T) fixture {
	t.Helper()
	f := newFixture(t)
	checkoutMain(t, f)
	writeLoose(t, filepath.Join(f.clone, "Readme.md"), "readme\n")
	writeLoose(t, filepath.Join(f.clone, "Docs", "x.txt"), "x\n")
	commitAll(t, f.clone, "case")
	gitRun(t, f.clone, "push", "-q", "origin", "HEAD:refs/heads/main")
	return f
}

func renameOnDisk(t *testing.T, from, to string) {
	t.Helper()
	if err := os.Rename(from, to); err != nil {
		t.Fatal(err)
	}
}

func TestCaseTwin_AFileRenamedOnDiskReadsCleanInTheRule(t *testing.T) {
	f := caseFixture(t)
	requireCaseInsensitive(t, f.clone)
	p := f.policy(t)
	dirs := repoDirs{GitDir: filepath.Join(f.clone, ".git"), WorkTree: f.clone}
	base := Evaluate(context.Background(), f.unit(), p)

	renameOnDisk(t, filepath.Join(f.clone, "Readme.md"), filepath.Join(f.clone, "README.md"))
	if raw := statusPaths(t, f); !strings.Contains(strings.Join(raw, "\n"), "untracked README.md") {
		t.Logf("raw status %q does not list the twin; the filter has nothing to do", raw)
	}
	if got := ruleRead(t, p.Env, dirs); len(got) != 0 {
		t.Fatalf("read %q; want clean", got)
	}
	v := Evaluate(context.Background(), f.unit(), p)
	if v.Kind != base.Kind || containsCheck(v, "README.md") {
		t.Fatalf("verdict %s checks %+v; want %s with no check naming README.md", v.Kind, v.Checks, base.Kind)
	}
	// The re-read filters the same way: no difference appears.
	snap := p.Env.TakeSnapshot(context.Background(), v, f.instance, f.instance, nil)
	if d := snap.RuleDifferences(v); len(d) != 0 {
		t.Fatalf("differences %v; want none", d)
	}
}

func TestCaseTwin_ADirectoryRenamedOnDiskReadsClean(t *testing.T) {
	f := caseFixture(t)
	requireCaseInsensitive(t, f.clone)
	p := f.policy(t)
	dirs := repoDirs{GitDir: filepath.Join(f.clone, ".git"), WorkTree: f.clone}
	renameOnDisk(t, filepath.Join(f.clone, "Docs"), filepath.Join(f.clone, "docs-tmp"))
	renameOnDisk(t, filepath.Join(f.clone, "docs-tmp"), filepath.Join(f.clone, "docs"))
	if got := ruleRead(t, p.Env, dirs); len(got) != 0 {
		t.Fatalf("read %q; want clean", got)
	}
}

func TestCaseTwin_AnExtraFileUnderTheTwinDirectoryIsStillHeld(t *testing.T) {
	f := caseFixture(t)
	requireCaseInsensitive(t, f.clone)
	p := f.policy(t)
	dirs := repoDirs{GitDir: filepath.Join(f.clone, ".git"), WorkTree: f.clone}
	renameOnDisk(t, filepath.Join(f.clone, "Docs"), filepath.Join(f.clone, "docs-tmp"))
	renameOnDisk(t, filepath.Join(f.clone, "docs-tmp"), filepath.Join(f.clone, "docs"))
	writeLoose(t, filepath.Join(f.clone, "docs", "extra.txt"), "mine\n")
	got := strings.Join(ruleRead(t, p.Env, dirs), "\n")
	if !strings.Contains(got, "extra.txt") {
		t.Fatalf("read %q; want docs/extra.txt held", got)
	}
	v := Evaluate(context.Background(), f.unit(), p)
	if v.Kind == Reap || !containsCheck(v, "extra.txt") {
		t.Fatalf("verdict %s checks %+v; want a keep naming extra.txt", v.Kind, v.Checks)
	}
}

func TestCaseTwin_ACaseVariantGitFolderUnderTheTwinDirectoryIsStillHeld(t *testing.T) {
	f := caseFixture(t)
	requireCaseInsensitive(t, f.clone)
	p := f.policy(t)
	dirs := repoDirs{GitDir: filepath.Join(f.clone, ".git"), WorkTree: f.clone}
	renameOnDisk(t, filepath.Join(f.clone, "Docs"), filepath.Join(f.clone, "docs-tmp"))
	renameOnDisk(t, filepath.Join(f.clone, "docs-tmp"), filepath.Join(f.clone, "docs"))
	writeLoose(t, filepath.Join(f.clone, "docs", ".Git", "notes.txt"), "keep me\n")
	got := strings.Join(ruleRead(t, p.Env, dirs), "\n")
	if !strings.Contains(got, "docs/.Git/notes.txt") {
		t.Fatalf("read %q; want docs/.Git/notes.txt held", got)
	}
	v := Evaluate(context.Background(), f.unit(), p)
	if v.Kind == Reap || !containsCheck(v, "docs/.Git/notes.txt") {
		t.Fatalf("verdict %s checks %+v; want a keep naming docs/.Git/notes.txt", v.Kind, v.Checks)
	}
}

func TestCaseTwin_ContentModifiedUnderTheTwinNameIsStillReported(t *testing.T) {
	f := caseFixture(t)
	requireCaseInsensitive(t, f.clone)
	p := f.policy(t)
	dirs := repoDirs{GitDir: filepath.Join(f.clone, ".git"), WorkTree: f.clone}
	renameOnDisk(t, filepath.Join(f.clone, "Readme.md"), filepath.Join(f.clone, "README.md"))
	writeLoose(t, filepath.Join(f.clone, "README.md"), "changed\n")
	got := strings.Join(ruleRead(t, p.Env, dirs), "\n")
	if !strings.Contains(got, "changed Readme.md") {
		t.Fatalf("read %q; want Readme.md reported modified", got)
	}
	if v := Evaluate(context.Background(), f.unit(), p); v.Kind == Reap {
		t.Fatalf("verdict %s; want a keep for the modified file", v.Kind)
	}
}

func TestCaseTwin_ALinkedWorktreeReadsCleanAndKeepsRealWork(t *testing.T) {
	f := newWorktreeFixture(t)
	requireCaseInsensitive(t, f.wt)
	if err := os.RemoveAll(filepath.Join(f.wt, "deep")); err != nil {
		t.Fatal(err)
	}
	writeLoose(t, filepath.Join(f.wt, "Readme.md"), "readme\n")
	writeLoose(t, filepath.Join(f.wt, "Docs", "x.txt"), "x\n")
	commitAll(t, f.wt, "case")
	e := worktreeEnv(t, f)
	w := Worktree{Rel: "wt", WorkTree: f.wt, AdminDir: f.admin}
	renameOnDisk(t, filepath.Join(f.wt, "Readme.md"), filepath.Join(f.wt, "README.md"))
	renameOnDisk(t, filepath.Join(f.wt, "Docs"), filepath.Join(f.wt, "docs-tmp"))
	renameOnDisk(t, filepath.Join(f.wt, "docs-tmp"), filepath.Join(f.wt, "docs"))
	got, err := e.WorktreeStatus(context.Background(), w)
	if err != nil || len(got) != 0 {
		t.Fatalf("status = %q, %v; want no entry", got, err)
	}
	writeLoose(t, filepath.Join(f.wt, "docs", "extra.txt"), "mine\n")
	got, err = e.WorktreeStatus(context.Background(), w)
	if err != nil || !strings.Contains(strings.Join(got, ","), "extra.txt") {
		t.Fatalf("status = %q, %v; want docs/extra.txt", got, err)
	}
	os.Remove(filepath.Join(f.wt, "docs", "extra.txt"))
	writeLoose(t, filepath.Join(f.wt, "README.md"), "changed\n")
	got, err = e.WorktreeStatus(context.Background(), w)
	if err != nil || !strings.Contains(strings.Join(got, ","), "Readme.md") {
		t.Fatalf("status = %q, %v; want Readme.md modified", got, err)
	}
}

func TestCaseTwin_TwoDistinctFilesOnACaseSensitiveDiskKeepTheUntrackedOne(t *testing.T) {
	f := caseFixture(t)
	if caseInsensitiveDir(t, f.clone) {
		t.Skip("the file system is case-insensitive")
	}
	p := f.policy(t)
	dirs := repoDirs{GitDir: filepath.Join(f.clone, ".git"), WorkTree: f.clone}
	writeLoose(t, filepath.Join(f.clone, "README.md"), "a different file\n")
	got := strings.Join(ruleRead(t, p.Env, dirs), "\n")
	if !strings.Contains(got, "untracked README.md") {
		t.Fatalf("read %q; want README.md reported untracked", got)
	}
}

func TestDropCaseTwins_KeepsWhatItCannotMatch(t *testing.T) {
	dir := t.TempDir()
	writeLoose(t, filepath.Join(dir, "a.txt"), "a\n")
	got := DropCaseTwins(dir, nil, []string{"A.txt"})
	if len(got) != 1 {
		t.Fatalf("no index: got %q; want the path kept", got)
	}
	got = DropCaseTwins(dir, []string{"a.txt"}, []string{"gone/"})
	if len(got) != 1 {
		t.Fatalf("a path with no tracked twin: got %q; want it kept", got)
	}
}

// TestDropCaseTwinEntries_OnlyUntrackedEntriesAreDropped runs on any disk: a
// second name for the tracked file is made with a hard link where the disk
// tells the two names apart, and is the same name where it doesn't, so
// os.SameFile holds either way. Only the untracked entry may be dropped; an
// ignored or changed entry under the same name stays, and an index that
// wasn't read drops nothing.
func TestDropCaseTwinEntries_OnlyUntrackedEntriesAreDropped(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Readme.md"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(dir, "Readme.md"), filepath.Join(dir, "README.md")); err != nil && !os.IsExist(err) {
		t.Fatal(err)
	}
	index := []indexEntry{{Tag: 'H', Path: "Readme.md"}}
	for _, tc := range []struct {
		kind string
		drop bool
	}{{"untracked", true}, {"ignored", false}, {"changed", false}} {
		in := []statusEntry{{Kind: tc.kind, Path: "README.md"}}
		got := dropCaseTwinEntries(dir, in, index, nil)
		if dropped := len(got) == 0; dropped != tc.drop {
			t.Errorf("%s entry: dropped %v; want %v", tc.kind, dropped, tc.drop)
		}
	}
	in := []statusEntry{{Kind: "untracked", Path: "README.md"}}
	if got := dropCaseTwinEntries(dir, in, index, errors.New("index read failed")); len(got) != 1 {
		t.Errorf("with a failed index read got %+v; want the entry kept", got)
	}
	if got := dropCaseTwinEntries(dir, []statusEntry{{Kind: "untracked", Path: "OTHER.md"}}, index, nil); len(got) != 1 {
		t.Errorf("an untracked file with no tracked twin was dropped")
	}
}
