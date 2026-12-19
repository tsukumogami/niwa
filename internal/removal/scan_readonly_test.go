package removal

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A repository over the copy cap is never read through a copy that is
// missing objects: the call is refused, and the scan keeps the unit.
func TestReadOnlyScan_ACopyOverTheCapRefusesTheCall(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(base, "ws", "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"-c", "user.email=a@b", "-c", "user.name=a", "commit", "-q", "--allow-empty", "-m", "one"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	prev := storeCap
	storeCap = 1
	t.Cleanup(func() { storeCap = prev })

	e := NewEnv(filepath.Join(base, "ws"), t.TempDir(), os.Getenv("PATH"))
	defer e.Close()
	e.ReadOnlyScan()
	_, err = e.ScanCommand(context.Background(), repo, nil, "merge-tree", "--write-tree", "HEAD", "HEAD")
	if err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("merge-tree over the cap: err = %v, want a refusal naming the size", err)
	}
	// Not read-only: the same call is built as before.
	e2 := NewEnv(filepath.Join(base, "ws"), t.TempDir(), os.Getenv("PATH"))
	defer e2.Close()
	if _, err := e2.ScanCommand(context.Background(), repo, nil, "merge-tree", "--write-tree", "HEAD", "HEAD"); err != nil {
		t.Fatalf("destroy's merge-tree call: %v", err)
	}
}
