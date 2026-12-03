package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/removal"
)

// TestDestroyVetRefusalKeepsTheWayOutPastTheScrubBound: a job directory
// holding a link deep enough that the vet's failure runs past the 400-byte
// bound destroy puts on it still stops destroy with the whole way out, after
// the bounded text.
func TestDestroyVetRefusalKeepsTheWayOutPastTheScrubBound(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, "home")
	jobs := filepath.Join(home, ".claude", "jobs")
	deep := filepath.Join(jobs, "abcdef12", "tmp")
	for i := 0; i < 6; i++ {
		deep = filepath.Join(deep, strings.Repeat("d", 60))
	}
	if err := os.MkdirAll(deep, 0o700); err != nil {
		t.Fatal(err)
	}
	for d := deep; d != base; d = filepath.Dir(d) {
		if err := os.Chmod(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(deep, "file"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("file", filepath.Join(deep, "link")); err != nil {
		t.Fatal(err)
	}

	cc := &claudeCalls{home: home, jobsRoot: jobs}
	err = vetBeforeRemoval(context.Background(), cc, []claudeSessionRow{{ID: "abcdef12", SessionID: "abcdef12"}})
	if err == nil {
		t.Fatal("the vet passed a job directory holding a link")
	}
	if len(err.Error()) <= 400 {
		t.Fatalf("the failure is %d bytes; the test needs one past the 400-byte bound", len(err.Error()))
	}
	way := removal.VetRemedy(err)
	if way == "" || !strings.Contains(way, "claude rm abcdef12") {
		t.Fatalf("the failure named the way out %q", way)
	}
	got := destroyVetRefusal(err).Error()
	if !strings.HasPrefix(got, "nothing was destroyed: the job directory of Claude session abcdef12 failed its check: a symbolic link at ") {
		t.Fatalf("destroy stopped with %q", got)
	}
	if !strings.HasSuffix(got, ". "+way) {
		t.Fatalf("destroy stopped with %q; want it to end with the whole way out %q", got, way)
	}
}
