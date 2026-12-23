package watch

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/hostdir"
)

func TestRotateWatchLog(t *testing.T) {
	home := t.TempDir()
	root := t.TempDir()
	path := WatchLogPath(home, root)
	if path != filepath.Join(hostdir.WorkspaceDir(home, root), "watch.log") {
		t.Fatalf("log path = %s", path)
	}

	// No log: nothing to do.
	if rotated, err := RotateWatchLog(home, root); err != nil || rotated {
		t.Fatalf("no log: rotated=%v err=%v", rotated, err)
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	small := bytes.Repeat([]byte("s"), WatchLogMax)
	if err := os.WriteFile(path, small, 0o600); err != nil {
		t.Fatal(err)
	}
	if rotated, err := RotateWatchLog(home, root); err != nil || rotated {
		t.Fatalf("a log at the limit: rotated=%v err=%v", rotated, err)
	}

	big := bytes.Repeat([]byte("b"), WatchLogMax+1)
	if err := os.WriteFile(path, big, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".1", []byte("older"), 0o600); err != nil {
		t.Fatal(err)
	}
	rotated, err := RotateWatchLog(home, root)
	if err != nil || !rotated {
		t.Fatalf("a log over the limit: rotated=%v err=%v", rotated, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("watch.log still there after rotation: %v", err)
	}
	got, err := os.ReadFile(path + ".1")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, big) {
		t.Errorf("watch.log.1 holds %d bytes, want the rotated log's %d (the older one replaced)", len(got), len(big))
	}
}

// TestRotateWatchLog_LeavesALinkAlone: a symlink at watch.log is never
// renamed, whatever it points at.
func TestRotateWatchLog_LeavesALinkAlone(t *testing.T) {
	home := t.TempDir()
	root := t.TempDir()
	path := WatchLogPath(home, root)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "big")
	if err := os.WriteFile(target, bytes.Repeat([]byte("b"), WatchLogMax+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if rotated, err := RotateWatchLog(home, root); err != nil || rotated {
		t.Fatalf("a symlinked log: rotated=%v err=%v", rotated, err)
	}
}
