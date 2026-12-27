package cli

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// gitTemplateRoot is where the shared repository scanInitGitRepoForCLITest
// copies is built, inside the directory TestMain removes when the run ends.
var gitTemplateRoot string

// gitTemplate is the repository scanInitGitRepoForCLITest used to build for
// each test with six git processes: a clone with one commit, its README.md,
// pushed to a bare repository beside it. It is built once per test binary and
// then made read-only. Tests get a copy through scanInitGitRepoForCLITest
// and never its path; only TestSharedGitRepoCopiesAreIndependent reads the
// path, to check the template is unchanged.
var gitTemplate struct {
	once sync.Once
	dir  string // holds app and app.bare
	head string
	err  error
}

// gitTemplateRepo builds the shared repository the first time it is asked
// for and returns where it is and its commit. A build that failed returns its
// error to every caller, so each test that needs the repository fails with it
// rather than building one of its own.
func gitTemplateRepo() (dir, head string, err error) {
	gitTemplate.once.Do(func() {
		gitTemplate.dir, gitTemplate.head, gitTemplate.err = buildGitTemplate()
	})
	return gitTemplate.dir, gitTemplate.head, gitTemplate.err
}

func buildGitTemplate() (string, string, error) {
	if gitTemplateRoot == "" {
		return "", "", fmt.Errorf("TestMain did not set the shared git repository's directory")
	}
	if _, err := exec.LookPath("git"); err != nil {
		return "", "", err
	}
	dir := filepath.Join(gitTemplateRoot, "repo")
	home := filepath.Join(gitTemplateRoot, "home")
	src, bare := filepath.Join(dir, "app"), filepath.Join(dir, "app.bare")
	for _, d := range []string{src, bare, home} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return "", "", err
		}
	}
	git := func(args ...string) (string, error) {
		cmd := exec.Command("git", args...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=t@example.com",
			"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=t@example.com",
			"HOME="+home,
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("git %v: %v: %s", args, err, out)
		}
		return string(out), nil
	}
	if _, err := git("init", "--bare", "--initial-branch=main", bare); err != nil {
		return "", "", err
	}
	// The push below would start a background run in this repository, where
	// gitquiet's settings don't reach, and setTreeWritable then walks it: a file
	// gone between its listing and its stat would fail every test that uses the
	// template. Each copy's bare repository has the settings too.
	for _, setting := range [][]string{{"receive.autogc", "false"}, {"maintenance.auto", "false"}, {"gc.auto", "0"}} {
		if _, err := git("-C", bare, "config", setting[0], setting[1]); err != nil {
			return "", "", err
		}
	}
	if _, err := git("-C", src, "init", "--initial-branch=main"); err != nil {
		return "", "", err
	}
	if err := os.WriteFile(filepath.Join(src, "README.md"), []byte("hello\n"), 0o644); err != nil {
		return "", "", err
	}
	for _, args := range [][]string{
		{"add", "README.md"},
		{"commit", "-m", "initial"},
		{"remote", "add", "origin", bare},
		{"push", "-u", "origin", "main"},
	} {
		if _, err := git(append([]string{"-C", src}, args...)...); err != nil {
			return "", "", err
		}
	}
	head, err := git("-C", src, "rev-parse", "HEAD")
	if err != nil {
		return "", "", err
	}
	// Read-only, directories included, so a test that wrote into the template
	// by mistake would fail there instead of changing every later test's copy.
	// Permissions don't bind root, so under root this is no guard; no test is
	// handed the template's path, which is what keeps it unchanged, and
	// TestSharedGitRepoCopiesAreIndependent checks a copy can't reach it.
	if err := setTreeWritable(dir, false); err != nil {
		return "", "", err
	}
	return dir, strings.TrimSpace(head), nil
}

// setTreeWritable takes the owner's write bit off every file and directory
// under root, or puts it back.
func setTreeWritable(root string, writable bool) error {
	var dirs []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			dirs = append(dirs, p)
			return nil
		}
		return chmodWrite(p, writable)
	})
	if err != nil {
		return err
	}
	// Directories after the files they hold, deepest first.
	for i := len(dirs) - 1; i >= 0; i-- {
		if err := chmodWrite(dirs[i], writable); err != nil {
			return err
		}
	}
	return nil
}

func chmodWrite(p string, writable bool) error {
	info, err := os.Lstat(p)
	if err != nil {
		return err
	}
	mode := info.Mode().Perm()
	if writable {
		mode |= 0o200
	} else {
		mode &^= 0o222
	}
	return os.Chmod(p, mode)
}

// unlockGitTemplate makes the shared repository writable again so TestMain's
// removal of its directory can delete it.
func unlockGitTemplate() {
	if gitTemplate.dir != "" {
		_ = setTreeWritable(gitTemplate.dir, true)
	}
}

// copyGitTemplate puts a writable copy of the shared repository at dir, with
// its bare repository at dir+".bare", points the copy's origin at that bare
// copy, and returns the commit both hold. Every copy holds the same commit.
func copyGitTemplate(t *testing.T, dir string) string {
	t.Helper()
	tmpl, head, err := gitTemplateRepo()
	if err != nil {
		t.Fatalf("building the shared git repository: %v", err)
	}
	// os.CopyFS creates each file with mode 0666 plus the source's execute
	// bits, and each directory with 0777, before the umask: the copy is
	// writable though the template isn't.
	if err := os.CopyFS(dir, os.DirFS(filepath.Join(tmpl, "app"))); err != nil {
		t.Fatalf("copying the shared git repository: %v", err)
	}
	if err := os.CopyFS(dir+".bare", os.DirFS(filepath.Join(tmpl, "app.bare"))); err != nil {
		t.Fatalf("copying the shared bare repository: %v", err)
	}
	// The clone's config is the one file that names a path: its origin.
	// TestSharedGitRepoCopiesAreIndependent checks no other file in a copy
	// names the template.
	config := filepath.Join(dir, ".git", "config")
	data, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	from := "url = " + filepath.Join(tmpl, "app.bare") + "\n"
	if n := strings.Count(string(data), from); n != 1 {
		t.Fatalf("the shared repository's config names its origin %d times, want once:\n%s", n, data)
	}
	if strings.Contains(strings.Replace(string(data), from, "", 1), tmpl) {
		t.Fatalf("the shared repository's config names the template outside its origin:\n%s", data)
	}
	data = []byte(strings.Replace(string(data), from, "url = "+dir+".bare\n", 1))
	if err := os.WriteFile(config, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return head
}

// TestSharedGitRepoCopiesAreIndependent shows a test can't change the shared
// repository for another: a copy takes a commit and a push to its own bare
// copy, no file in a copy names the template, a second copy still holds the
// template's commit, and the template refuses a write.
func TestSharedGitRepoCopiesAreIndependent(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	root := t.TempDir()
	a := filepath.Join(root, "a")
	head := scanInitGitRepoForCLITest(t, a)
	tmpl, _, err := gitTemplateRepo()
	if err != nil {
		t.Fatal(err)
	}

	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if strings.Contains(string(data), tmpl) {
			t.Errorf("%s names the shared repository's path", p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(a, "README.md"), []byte("changed\n"), 0o644); err != nil {
		t.Fatalf("a copy should be writable: %v", err)
	}
	gitRunForCLITest(t, a, "commit", "-am", "change")
	gitRunForCLITest(t, a, "push", "origin", "main")
	if got := revParseForCLITest(t, a+".bare", "main"); got == head {
		t.Fatalf("the push didn't reach the copy's own bare repository")
	}

	b := filepath.Join(root, "b")
	if got := scanInitGitRepoForCLITest(t, b); got != head {
		t.Fatalf("second copy's commit = %s, want %s", got, head)
	}
	for _, repo := range []string{b, b + ".bare", filepath.Join(tmpl, "app"), filepath.Join(tmpl, "app.bare")} {
		if got := revParseForCLITest(t, repo, "main"); got != head {
			t.Errorf("%s main = %s, want the shared commit %s", repo, got, head)
		}
	}
	data, err := os.ReadFile(filepath.Join(b, "README.md"))
	if err != nil || string(data) != "hello\n" {
		t.Errorf("second copy's README.md = %q, %v; want the shared content", data, err)
	}

	if os.Geteuid() != 0 {
		if err := os.WriteFile(filepath.Join(tmpl, "app", "README.md"), []byte("x\n"), 0o644); err == nil {
			t.Errorf("the shared repository took a write")
		}
	}
}

func revParseForCLITest(t *testing.T, dir, rev string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", dir, "rev-parse", rev).Output()
	if err != nil {
		t.Fatalf("git -C %s rev-parse %s: %v", dir, rev, err)
	}
	return strings.TrimSpace(string(out))
}
