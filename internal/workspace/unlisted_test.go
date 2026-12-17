package workspace

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/release"
)

func mkdir(t *testing.T, p string) {
	t.Helper()
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
}

func put(t *testing.T, p, body string) {
	t.Helper()
	mkdir(t, filepath.Dir(p))
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func baseNames(paths []string) []string {
	out := []string{}
	for _, p := range paths {
		out = append(out, filepath.Base(p))
	}
	return out
}

func TestUnlistedDirs(t *testing.T) {
	root := t.TempDir()
	put(t, filepath.Join(root, ".niwa", "workspace.toml"), "")
	put(t, filepath.Join(root, "listed", ".niwa", "instance.json"), "{}")
	put(t, filepath.Join(root, "loose", "clone", "x"), "x")
	put(t, filepath.Join(root, "empty", "keep"), "")
	mkdir(t, filepath.Join(root, ".claude"))
	mkdir(t, filepath.Join(root, ".niwa-tombstone-listed-0123abcd"))
	// A holding directory a crashed destroy left is unlisted, under its own name.
	put(t, filepath.Join(root, ".niwa-holding-lost-0123abcd", "work"), "w")
	// An instance whose name EnumerateInstances refuses is unlisted too.
	put(t, filepath.Join(root, "bad\x01name", ".niwa", "instance.json"), "{}")
	// A file and a link are never one, and the link's target is not read.
	put(t, filepath.Join(root, "afile"), "x")
	outside := t.TempDir()
	put(t, filepath.Join(outside, "clone", "x"), "x")
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}

	got, err := UnlistedDirs(root)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{".niwa-holding-lost-0123abcd", "bad\x01name", "empty", "loose"}
	if !reflect.DeepEqual(baseNames(got), want) {
		t.Fatalf("UnlistedDirs = %q, want %q", baseNames(got), want)
	}
	for _, p := range got {
		if filepath.Dir(p) != root {
			t.Errorf("%s is not directly under the root", p)
		}
	}
}

func TestUnlistedDirsIncludesAnUnreadableDirectory(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a mode 000 directory")
	}
	root := t.TempDir()
	dir := filepath.Join(root, "locked")
	put(t, filepath.Join(dir, ".niwa", "instance.json"), "{}")
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	got, err := UnlistedDirs(root)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(baseNames(got), []string{"locked"}) {
		t.Fatalf("UnlistedDirs = %q, want the directory it can't read", baseNames(got))
	}
}

func TestParseHoldingName(t *testing.T) {
	for _, c := range []struct {
		in   string
		name string
		ok   bool
	}{
		{".niwa-holding-loose-0123abcd", "loose", true},
		{".niwa-holding-a-b-0123abcd", "a-b", true},
		{".niwa-holding-.scratch-0123abcd", ".scratch", true},
		{".niwa-holding-..-0123abcd", "", false},
		{".niwa-holding--0123abcd", "", false},
		{".niwa-holding-loose-0123ABCD", "", false},
		{".niwa-holding-loose-123abcd", "", false},
		{".niwa-tombstone-loose-0123abcd", "", false},
		{"loose", "", false},
	} {
		name, ok := ParseHoldingName(c.in)
		if name != c.name || ok != c.ok {
			t.Errorf("ParseHoldingName(%q) = %q, %v; want %q, %v", c.in, name, ok, c.name, c.ok)
		}
	}
}

func fixedSuffixes(t *testing.T, suffixes ...string) {
	t.Helper()
	prev := holdSuffix
	i := 0
	holdSuffix = func() (string, error) {
		s := suffixes[i%len(suffixes)]
		i++
		return s, nil
	}
	t.Cleanup(func() { holdSuffix = prev })
}

func TestHoldAndRestore(t *testing.T) {
	root := t.TempDir()
	put(t, filepath.Join(root, "loose", "work.txt"), "mine\n")
	held, err := HoldUnlisted(root, "loose")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(filepath.Base(held), HoldingPrefix+"loose-") {
		t.Fatalf("held as %s", held)
	}
	if _, err := os.Lstat(filepath.Join(root, "loose")); !os.IsNotExist(err) {
		t.Fatalf("the directory is still at its own name: %v", err)
	}
	back, err := RestoreHeld(root, held)
	if err != nil {
		t.Fatal(err)
	}
	if back != filepath.Join(root, "loose") {
		t.Fatalf("restored to %s", back)
	}
	if b, err := os.ReadFile(filepath.Join(back, "work.txt")); err != nil || string(b) != "mine\n" {
		t.Fatalf("the directory's file is %q, %v", b, err)
	}
}

// An entry already at the holding name is never replaced: the hold picks
// another name.
func TestHoldPicksAnotherNameWhenOneIsTaken(t *testing.T) {
	root := t.TempDir()
	put(t, filepath.Join(root, "loose", "work.txt"), "mine\n")
	// An empty directory is what a plain rename would replace.
	mkdir(t, filepath.Join(root, HoldingName("loose", "aaaaaaaa")))
	put(t, filepath.Join(root, HoldingName("loose", "bbbbbbbb")), "a file in the way\n")
	fixedSuffixes(t, "aaaaaaaa", "bbbbbbbb", "cccccccc")

	held, err := HoldUnlisted(root, "loose")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(held) != HoldingName("loose", "cccccccc") {
		t.Fatalf("held as %s, want the third name", filepath.Base(held))
	}
	if b, err := os.ReadFile(filepath.Join(root, HoldingName("loose", "bbbbbbbb"))); err != nil || string(b) != "a file in the way\n" {
		t.Fatalf("the entry in the way is %q, %v", b, err)
	}
	if fi, err := os.Lstat(filepath.Join(root, HoldingName("loose", "aaaaaaaa"))); err != nil || !fi.IsDir() {
		t.Fatalf("the empty directory in the way was replaced: %v", err)
	}
}

// When every name it tries is taken, the hold refuses naming the entry, and
// the directory stays where it was.
func TestHoldRefusesWhenEveryNameIsTaken(t *testing.T) {
	root := t.TempDir()
	put(t, filepath.Join(root, "loose", "work.txt"), "mine\n")
	put(t, filepath.Join(root, HoldingName("loose", "aaaaaaaa"), "theirs.txt"), "theirs\n")
	fixedSuffixes(t, "aaaaaaaa")

	_, err := HoldUnlisted(root, "loose")
	if err == nil || !strings.Contains(err.Error(), HoldingName("loose", "aaaaaaaa")) {
		t.Fatalf("HoldUnlisted = %v; want a refusal naming the entry in the way", err)
	}
	if _, err := os.Stat(filepath.Join(root, "loose", "work.txt")); err != nil {
		t.Fatalf("the directory moved: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, HoldingName("loose", "aaaaaaaa"), "theirs.txt")); err != nil {
		t.Fatalf("the entry in the way was changed: %v", err)
	}
}

func TestHoldRefusesALinkAndADotName(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	mkdir(t, filepath.Join(root, ".niwa"))
	mkdir(t, filepath.Join(root, ".claude"))
	mkdir(t, filepath.Join(root, ".niwa-launch"))
	for _, name := range []string{"link", ".niwa", ".claude", ".niwa-launch", ".niwa-tombstone-x-0123abcd", ".", "..", "a/b", ""} {
		if _, err := HoldUnlisted(root, name); err == nil {
			t.Errorf("HoldUnlisted(%q) held it", name)
		}
	}
}

// A rename back that fails is reported with both names and moves nothing.
func TestRestoreHeldFailureNamesBothNames(t *testing.T) {
	root := t.TempDir()
	put(t, filepath.Join(root, "loose", "work.txt"), "mine\n")
	held, err := HoldUnlisted(root, "loose")
	if err != nil {
		t.Fatal(err)
	}
	// Something took the name while the directory was held.
	put(t, filepath.Join(root, "loose"), "an entry that arrived\n")

	_, err = RestoreHeld(root, held)
	if err == nil {
		t.Fatal("RestoreHeld replaced an entry")
	}
	if !strings.Contains(err.Error(), filepath.Base(held)) || !strings.Contains(err.Error(), "back to loose") {
		t.Fatalf("error %q; want the holding name and the original name", err)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "loose")); string(b) != "an entry that arrived\n" {
		t.Fatalf("the entry at the original name is %q", b)
	}
	if _, err := os.Stat(filepath.Join(held, "work.txt")); err != nil {
		t.Fatalf("the held directory moved: %v", err)
	}
}

func TestRestoreHeldWithAFailingRename(t *testing.T) {
	root := t.TempDir()
	put(t, filepath.Join(root, "loose", "work.txt"), "mine\n")
	held, err := HoldUnlisted(root, "loose")
	if err != nil {
		t.Fatal(err)
	}
	prev := holdRename
	holdRename = func(from, to string) error {
		return &fs.PathError{Op: "rename", Path: from, Err: errors.New("disk on fire")}
	}
	t.Cleanup(func() { holdRename = prev })
	_, err = RestoreHeld(root, held)
	if err == nil || !strings.Contains(err.Error(), "disk on fire") || !strings.Contains(err.Error(), filepath.Base(held)) || !strings.Contains(err.Error(), "loose") {
		t.Fatalf("RestoreHeld = %v; want both names and the cause", err)
	}
}

func TestScanDirectoryReadsADirectoryWithNoInstanceRecord(t *testing.T) {
	instanceDir, repoDir := setupInstanceWithRepo(t, "alpha", "myrepo")
	if err := os.Remove(filepath.Join(instanceDir, ".niwa", "instance.json")); err != nil {
		t.Fatal(err)
	}
	// ScanInstance lists a directory it can't load a state for as one
	// skipped entry and reads nothing.
	scan, _ := ScanInstance(instanceDir, withPlainGit())
	if len(scan.Repos) != 1 || !strings.Contains(scan.Repos[0].Skipped, "loading instance state") {
		t.Fatalf("ScanInstance = %+v; want the orphan listing", scan.Repos)
	}

	gitRun(t, repoDir, "checkout", "-q", "-b", "feature")
	put(t, filepath.Join(repoDir, "work.txt"), "w\n")
	gitRun(t, repoDir, "add", "work.txt")
	gitRun(t, repoDir, "commit", "-q", "-m", "work")
	scan, err := ScanDirectory(instanceDir, "alpha", withPlainGit())
	if err != nil {
		t.Fatal(err)
	}
	if scan.InstanceName != "alpha" || scan.InstanceDir != instanceDir {
		t.Fatalf("scan names %q at %q", scan.InstanceName, scan.InstanceDir)
	}
	found := false
	for _, r := range scan.Repos {
		if r.Skipped != "" {
			t.Fatalf("repo %s skipped: %s", r.Name, r.Skipped)
		}
		for _, l := range r.Losses {
			found = found || l.Branch == "feature"
		}
	}
	if !found {
		t.Fatalf("the scan did not list the unpushed branch: %+v", scan.Repos)
	}
}

func TestWithReleasesForGivesEachInstanceItsOwnSet(t *testing.T) {
	a, repoA := setupInstanceWithRepo(t, "alpha", "myrepo")
	b, repoB := setupInstanceWithRepo(t, "beta", "myrepo")
	tipA := pushedThenDeleted(t, repoA, "feature")
	pushedThenDeleted(t, repoB, "feature")
	item := release.Item{Repo: "myrepo", Kind: release.KindBranch, Name: "feature"}
	set := release.NewSet(release.Release{Item: item, Commit: tipA, Proof: "https://github.com/o/r/pull/1", Checked: true})
	var asked []string
	scans, err := ScanInstancesParallel(filepath.Dir(a), []string{a, b}, 1, withPlainGit(),
		WithReleasesFor(func(dir string) release.Set {
			asked = append(asked, filepath.Base(dir))
			if dir == a {
				return set
			}
			return release.Set{}
		}))
	if err != nil {
		t.Fatal(err)
	}
	if scans[0].HasLoss() {
		t.Errorf("alpha's released branch is a loss: %+v", scans[0].Repos)
	}
	if !scans[1].HasLoss() {
		t.Errorf("beta has no release and lists nothing")
	}
	if !reflect.DeepEqual(asked, []string{"alpha", "beta"}) {
		t.Errorf("releases read for %q", asked)
	}
}

// A dot-named directory a person keeps at the root is unlisted like any other;
// only niwa's and the root's own names are left out, and a dot name holds and
// restores like the rest.
func TestUnlistedDirsListsADotDirectoryButNotNiwasOwn(t *testing.T) {
	root := t.TempDir()
	put(t, filepath.Join(root, ".niwa", "workspace.toml"), "")
	mkdir(t, filepath.Join(root, ".claude"))
	mkdir(t, filepath.Join(root, ".niwa-launch"))
	mkdir(t, filepath.Join(root, ".niwa-lineage"))
	mkdir(t, filepath.Join(root, ".niwa-lineage-authority"))
	mkdir(t, filepath.Join(root, ".niwa-tombstone-a-0123abcd"))
	put(t, filepath.Join(root, ".scratch", "x"), "x")
	put(t, filepath.Join(root, ".notes", "x"), "x")
	put(t, filepath.Join(root, ".envrc"), "file")

	got, err := UnlistedDirs(root)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{".notes", ".scratch"}; !reflect.DeepEqual(baseNames(got), want) {
		t.Errorf("UnlistedDirs = %v; want %v", baseNames(got), want)
	}

	held, err := HoldUnlisted(root, ".scratch")
	if err != nil {
		t.Fatalf("HoldUnlisted(.scratch): %v", err)
	}
	if name, ok := ParseHoldingName(filepath.Base(held)); !ok || name != ".scratch" {
		t.Errorf("ParseHoldingName(%q) = %q, %v", filepath.Base(held), name, ok)
	}
	back, err := RestoreHeld(root, held)
	if err != nil || back != filepath.Join(root, ".scratch") {
		t.Errorf("RestoreHeld = %q, %v", back, err)
	}
	if _, err := os.Stat(filepath.Join(root, ".scratch", "x")); err != nil {
		t.Errorf("the directory isn't back under its own name: %v", err)
	}
}
