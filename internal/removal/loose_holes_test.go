package removal

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func writeLoose(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func statusPaths(t *testing.T, f fixture) []string {
	t.Helper()
	p := f.policy(t)
	dirs := repoDirs{GitDir: filepath.Join(f.clone, ".git"), WorkTree: f.clone}
	entries, warn, err := repoStatus(context.Background(), p.Env, dirs, callOpts{})
	if err != nil || warn != "" {
		t.Fatalf("status: %v %q", err, warn)
	}
	var out []string
	for _, en := range entries {
		out = append(out, en.Kind+" "+en.Path)
	}
	return out
}

func TestStatusSeesAnUntrackedDirectoryUnderACaseVariantGitFolder(t *testing.T) {
	f := newFixture(t)
	gitRun(t, f.clone, "config", "core.ignorecase", "true")
	writeLoose(t, filepath.Join(f.clone, "U", ".Git", "notes.txt"), "keep me\n")
	writeLoose(t, filepath.Join(f.clone, "V", "ok.txt"), "ok\n")
	got := strings.Join(statusPaths(t, f), "\n")
	if !strings.Contains(got, "untracked U/.Git/notes.txt") {
		t.Fatalf("status %q; want U/.Git/notes.txt reported as untracked", got)
	}
	if !strings.Contains(got, "untracked V/ok.txt") {
		t.Fatalf("status %q; want V/ok.txt listed as before", got)
	}
	// The repository's own setting is untouched: the override is on the
	// command line only.
	if v := gitRun(t, f.clone, "config", "core.ignorecase"); v != "true" {
		t.Fatalf("core.ignorecase is now %q; the repository's setting must not change", v)
	}
	v := Evaluate(context.Background(), f.unit(), f.policy(t))
	if v.Kind == Reap || !containsCheck(v, "U/.Git/notes.txt") {
		t.Fatalf("verdict %s checks %+v; want a keep naming U/.Git/notes.txt", v.Kind, v.Checks)
	}
}

func containsCheck(v Verdict, part string) bool {
	for _, c := range v.Checks {
		if strings.Contains(c.Evidence, part) {
			return true
		}
	}
	return false
}

func TestEveryStatusReadOverridesIgnoreCaseOnTheCommandLineOnly(t *testing.T) {
	f := newFixture(t)
	e := f.policy(t).Env
	dirs := repoDirs{GitDir: filepath.Join(f.clone, ".git"), WorkTree: f.clone}
	has := func(args []string) bool {
		for i := 0; i+1 < len(args); i++ {
			if args[i] == "-c" && args[i+1] == "core.ignorecase=false" {
				return true
			}
		}
		return false
	}
	cmd, err := e.gitCommand(context.Background(), dirs, callOpts{}, "status", "--porcelain=v2", "-z", "--ignored=matching")
	if err != nil || !has(cmd.Args) {
		t.Fatalf("the removal status read lacks the override: %v %q", err, cmd.Args)
	}
	scan, err := e.ScanCommand(context.Background(), f.clone, nil, "status", "--porcelain")
	if err != nil || !has(scan.Args) {
		t.Fatalf("the scan's status read lacks the override: %v %v", err, scan)
	}
	other, err := e.gitCommand(context.Background(), dirs, callOpts{}, "ls-files", "-v", "-z")
	if err != nil || has(other.Args) {
		t.Fatalf("a call that isn't a status carries the override: %v %q", err, other.Args)
	}
	gitRun(t, f.clone, "config", "core.ignorecase", "true")
	before, _ := os.ReadFile(filepath.Join(f.clone, ".git", "config"))
	statusPaths(t, f)
	after, _ := os.ReadFile(filepath.Join(f.clone, ".git", "config"))
	if string(before) != string(after) {
		t.Fatal("a status read wrote the repository's configuration")
	}
}

func TestRealGitFolderAndCaseSensitiveRepositoryAreJudgedAsBefore(t *testing.T) {
	f := newFixture(t)
	writeLoose(t, filepath.Join(f.clone, "V", "ok.txt"), "ok\n")
	got := strings.Join(statusPaths(t, f), "\n")
	if got != "untracked V/ok.txt" {
		t.Fatalf("status %q; want only V/ok.txt", got)
	}
}

// looseVerdict evaluates the fixture with an ignored file counted as unique.
func looseVerdict(t *testing.T, f fixture, p Policy) Verdict {
	t.Helper()
	p.IgnoredUnique = true
	checkoutMain(t, f)
	writeLoose(t, filepath.Join(f.clone, ".git", "info", "exclude"), "*.log\n")
	writeLoose(t, filepath.Join(f.clone, "cache.log"), "first bytes\n")
	v := Evaluate(context.Background(), f.unit(), p)
	if len(v.Repos) != 1 || !v.Repos[0].read {
		t.Fatalf("verdict %s repos %+v; want one finished read", v.Kind, v.Repos)
	}
	return v
}

func TestRewritingAnIgnoredFileInPlaceIsADifference(t *testing.T) {
	f := newFixture(t)
	p := f.policy(t)
	v := looseVerdict(t, f, p)
	snap := p.Env.TakeSnapshot(context.Background(), v, f.instance, f.instance, nil)
	if d := snap.RuleDifferences(v); len(d) != 0 {
		t.Fatalf("differences with the file left alone: %v", d)
	}
	writeLoose(t, filepath.Join(f.clone, "cache.log"), "other bytes!\n")
	d := p.Env.TakeSnapshot(context.Background(), v, f.instance, f.instance, nil).RuleDifferences(v)
	if !containsPart(d, "cache.log") {
		t.Fatalf("differences %v; want one naming cache.log", d)
	}
}

// TestASameLengthRewriteWithItsTimeRestoredIsADifference rewrites the file
// with other bytes of the same length and puts its modification time back,
// so only a comparison of content sees it: a size-and-time comparison would
// report no difference.
func TestASameLengthRewriteWithItsTimeRestoredIsADifference(t *testing.T) {
	f := newFixture(t)
	p := f.policy(t)
	v := looseVerdict(t, f, p)
	path := filepath.Join(f.clone, "cache.log")
	before, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	writeLoose(t, path, "FIRST BYTES\n")
	if err := os.Chtimes(path, before.ModTime(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
	after, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
		t.Fatalf("size %d time %v; want %d and %v", after.Size(), after.ModTime(), before.Size(), before.ModTime())
	}
	d := p.Env.TakeSnapshot(context.Background(), v, f.instance, f.instance, nil).RuleDifferences(v)
	if !containsPart(d, "cache.log") {
		t.Fatalf("differences %v; want one naming cache.log", d)
	}
}

func TestCompareSnapshotsSeesAnInPlaceRewrite(t *testing.T) {
	f := newFixture(t)
	p := f.policy(t)
	v := looseVerdict(t, f, p)
	before := p.Env.TakeSnapshot(context.Background(), v, f.instance, f.instance, nil)
	writeLoose(t, filepath.Join(f.clone, "cache.log"), "other bytes!\n")
	after := p.Env.TakeSnapshot(context.Background(), v, f.instance, f.instance, nil)
	if d := CompareSnapshots(before, after, nil); !containsPart(d, "cache.log") {
		t.Fatalf("differences %v; want one naming cache.log", d)
	}
}

// TestFingerprintKinds covers each file type the fingerprint tells apart. A
// FIFO is fingerprinted by type without being opened, so the call returns
// with no writer on the other end; /dev/null stands in for a device node,
// which a test can't make without root.
func TestFingerprintKinds(t *testing.T) {
	dir := t.TempDir()
	writeLoose(t, filepath.Join(dir, "reg"), "hello\n")
	if err := os.Symlink("/nonexistent/target", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "fifo"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := fingerprintLoose(dir, []string{"reg", "link", "fifo", "missing"})
	if !strings.HasPrefix(got["reg"], "sha256 ") {
		t.Errorf("regular file: %q", got["reg"])
	}
	if got["link"] != "symlink to /nonexistent/target" {
		t.Errorf("link: %q", got["link"])
	}
	if !strings.HasPrefix(got["fifo"], "type ") {
		t.Errorf("fifo: %q", got["fifo"])
	}
	if dev := fingerprintLoose("/dev", []string{"null"})["null"]; !strings.HasPrefix(dev, "type ") {
		t.Errorf("device node: %q", dev)
	}
	if got["missing"] != "absent" {
		t.Errorf("missing: %q", got["missing"])
	}
	// A link in place of a directory on the way is never followed.
	other := t.TempDir()
	writeLoose(t, filepath.Join(other, "x"), "secret\n")
	if err := os.Symlink(other, filepath.Join(dir, "sub")); err != nil {
		t.Fatal(err)
	}
	if fp := fingerprintLoose(dir, []string{"sub/x"})["sub/x"]; !fingerprintIsUnread(fp) {
		t.Errorf("a path through a link read as %q; want it refused", fp)
	}
	// Link text that mentions the marker is still a link, not a failed read.
	if err := os.Symlink("unreadable: nothing", filepath.Join(dir, "tricky")); err != nil {
		t.Fatal(err)
	}
	if fp := fingerprintLoose(dir, []string{"tricky"})["tricky"]; fingerprintIsUnread(fp) {
		t.Errorf("a link whose text names the marker read as a failed read: %q", fp)
	}
}

// The file is readable at the rule's read and unreadable at the re-read.
func TestUnreadableLooseFileIsCouldNotCheck(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads everything")
	}
	f := newFixture(t)
	p := f.policy(t)
	v := looseVerdict(t, f, p)
	path := filepath.Join(f.clone, "cache.log")
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	snap := p.Env.TakeSnapshot(context.Background(), v, f.instance, f.instance, nil)
	if !containsPart(snap.Failed(), "cache.log") {
		t.Fatalf("failed reads %v; want cache.log among them", snap.Failed())
	}
	if d := snap.RuleDifferences(v); !containsPart(d, "cache.log") {
		t.Fatalf("differences %v; want cache.log kept", d)
	}
}

// The file is unreadable at the rule's read, so the read is unfinished and
// the re-read has nothing to compare with: unreadable in both reads.
func TestRuleReadOfAnUnreadableLooseFileIsUnfinished(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads everything")
	}
	f := newFixture(t)
	p := f.policy(t)
	p.IgnoredUnique = true
	checkoutMain(t, f)
	writeLoose(t, filepath.Join(f.clone, ".git", "info", "exclude"), "*.log\n")
	writeLoose(t, filepath.Join(f.clone, "cache.log"), "x\n")
	if err := os.Chmod(filepath.Join(f.clone, "cache.log"), 0); err != nil {
		t.Fatal(err)
	}
	v := Evaluate(context.Background(), f.unit(), p)
	if v.Kind == Reap || len(v.Repos) != 1 || v.Repos[0].read {
		t.Fatalf("verdict %s repos %+v; want a keep with an unfinished read", v.Kind, v.Repos)
	}
	// The re-read can't read it either: could-not-check, never removable.
	snap := p.Env.TakeSnapshot(context.Background(), v, f.instance, f.instance, nil)
	if !containsPart(snap.Failed(), "cache.log") {
		t.Fatalf("failed reads %v; want cache.log among them", snap.Failed())
	}
	if d := snap.RuleDifferences(v); !containsPart(d, RuleUnfinished(v.Repos[0].Rel)) {
		t.Fatalf("differences %v; want the unfinished read named", d)
	}
}
