package workspace

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// ignoreCaseOffGit builds a scan's git calls the way the removal builder
// does: core.ignorecase=false on every status.
func ignoreCaseOffGit(ctx context.Context, dir string, env []string, args ...string) (*exec.Cmd, error) {
	argv := []string{"-C", dir}
	if len(args) > 0 && args[0] == "status" {
		argv = append(argv, "-c", "core.ignorecase=false")
	}
	argv = append(argv, args...)
	if len(args) > 0 && args[0] == "status" {
		argv = append(argv, "--untracked-files=all")
	}
	cmd := exec.CommandContext(ctx, "git", argv...)
	cmd.Env = append(os.Environ(), env...)
	return cmd, nil
}

// dropTestTwins stands in for removal.DropCaseTwins, which this package
// can't import: it drops an untracked path whose name folds to a tracked one
// and names the same file.
func dropTestTwins(workTree string, tracked, untracked []string) []string {
	var out []string
	for _, u := range untracked {
		twin := false
		for _, tp := range tracked {
			if tp != u && strings.EqualFold(tp, u) {
				a, aerr := os.Lstat(filepath.Join(workTree, u))
				b, berr := os.Lstat(filepath.Join(workTree, tp))
				twin = aerr == nil && berr == nil && os.SameFile(a, b)
			}
		}
		if !twin {
			out = append(out, u)
		}
	}
	return out
}

func caseInsensitiveScanDir(t *testing.T, dir string) bool {
	t.Helper()
	p := filepath.Join(dir, "CaseProbe")
	if err := os.WriteFile(p, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(p)
	_, err := os.Lstat(filepath.Join(dir, "caseprobe"))
	return err == nil
}

func TestScanStatus_ATrackedFileRenamedInCaseOnDiskIsNotUntracked(t *testing.T) {
	_, repoDir := setupInstanceWithRepo(t, "alpha", "myrepo")
	if !caseInsensitiveScanDir(t, repoDir) {
		// The macOS runners' disk ignores case. A skip there wouldn't show in
		// the log, and no other job runs this test.
		if runtime.GOOS == "darwin" && os.Getenv("CI") != "" {
			t.Fatal("the file system is case-sensitive, so this tests nothing")
		}
		t.Skip("the file system is case-sensitive")
	}
	for name, body := range map[string]string{"Readme.md": "r\n", "Docs/x.txt": "x\n"} {
		p := filepath.Join(repoDir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitRun(t, repoDir, "add", "-A")
	gitRun(t, repoDir, "commit", "-q", "-m", "case")
	cfg := scanConfig{git: ignoreCaseOffGit, caseTwins: dropTestTwins}

	if err := os.Rename(filepath.Join(repoDir, "Readme.md"), filepath.Join(repoDir, "README.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(repoDir, "Docs"), filepath.Join(repoDir, "docs-tmp")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(repoDir, "docs-tmp"), filepath.Join(repoDir, "docs")); err != nil {
		t.Fatal(err)
	}
	dirty, untracked, err := scanStatus(cfg, repoDir)
	if err != nil || len(dirty) != 0 || len(untracked) != 0 {
		t.Fatalf("scanStatus = %q, %q, %v; want clean", dirty, untracked, err)
	}

	// Real work next to the twins is still reported.
	if err := os.WriteFile(filepath.Join(repoDir, "docs", "extra.txt"), []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, untracked, err = scanStatus(cfg, repoDir)
	if err != nil || !strings.Contains(strings.Join(untracked, ","), "extra.txt") {
		t.Fatalf("untracked = %q, %v; want docs/extra.txt", untracked, err)
	}
	os.Remove(filepath.Join(repoDir, "docs", "extra.txt"))

	// Content changed under the twin name is reported modified.
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dirty, _, err = scanStatus(cfg, repoDir)
	if err != nil || !strings.Contains(strings.Join(dirty, ","), "README.md") {
		t.Fatalf("dirty = %q, %v; want README.md", dirty, err)
	}
}
