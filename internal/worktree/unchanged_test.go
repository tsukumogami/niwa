package worktree

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// fingerprintFile opens a regular file without following a link and without
// blocking, checks what it opened is the file it lstat'd, and reads it in
// chunks under the context. Every file here is under t.TempDir().

// swapAfterLstat replaces the file at path, between the lstat and the open,
// with what swap makes there.
func swapAfterLstat(t *testing.T, swap func(path string)) {
	t.Helper()
	prev := fingerprintAfterLstat
	fingerprintAfterLstat = func(path string) {
		if err := os.Remove(path); err != nil {
			t.Error(err)
		}
		swap(path)
	}
	t.Cleanup(func() { fingerprintAfterLstat = prev })
}

func TestFingerprintFile_AnUnchangedFileGivesTheSameText(t *testing.T) {
	p := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(p, []byte(strings.Repeat("x", 200000)), 0o640); err != nil {
		t.Fatal(err)
	}
	a, err := fingerprintFile(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	b, err := fingerprintFile(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	if a != b || !strings.HasPrefix(a, "sha256:") || !strings.HasSuffix(a, " 0640") {
		t.Errorf("fingerprints %q and %q; want the same sha256 text ending in the mode", a, b)
	}
}

func TestFingerprintFile_AFIFOSwappedInErrorsWithoutBlocking(t *testing.T) {
	p := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	swapAfterLstat(t, func(path string) {
		if err := syscall.Mkfifo(path, 0o644); err != nil {
			t.Skipf("mkfifo: %v", err)
		}
	})
	done := make(chan error, 1)
	go func() {
		_, err := fingerprintFile(context.Background(), p)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Errorf("fingerprinting a FIFO swapped in succeeded; want an error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("fingerprinting a FIFO swapped in blocked")
	}
}

func TestFingerprintFile_ALinkSwappedInIsNotFollowed(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "f")
	target := filepath.Join(dir, "target")
	for _, f := range []string{p, target} {
		if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	swapAfterLstat(t, func(path string) {
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
	})
	if got, err := fingerprintFile(context.Background(), p); err == nil {
		t.Errorf("fingerprinting a link swapped in gave %q; want an error", got)
	}
}

func TestFingerprintFile_AnExpiredContextStops(t *testing.T) {
	p := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got, err := fingerprintFile(ctx, p); err == nil {
		t.Errorf("fingerprinting under an expired context gave %q; want an error", got)
	}
}
