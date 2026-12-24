package niwa

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"unicode"

	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/testutil/fixturews"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// inside is a fixture this process reads as niwa would.
func inside(t *testing.T) *fixturews.Workspace {
	t.Helper()
	w := fixturews.New(t)
	w.Use(t)
	return w
}

// lock takes the lock on s's instance and releases it when t ends.
func lock(t *testing.T, s fixturews.Session, holder string) *InstanceLock {
	t.Helper()
	l, err := LockInstance(s.Dir, holder)
	must(t, err)
	t.Cleanup(l.Release)
	return l
}

// swap sets a seam until t ends.
func swap[T any](t *testing.T, seam *T, v T) {
	t.Helper()
	old := *seam
	*seam = v
	t.Cleanup(func() { *seam = old })
}

// reasonOf is the reason an *Error carries, and empty for any other error.
func reasonOf(err error) string {
	var e *Error
	if !errors.As(err, &e) {
		return ""
	}
	return e.Reason
}

// heldBy checks that err is the refusal that names holder.
func heldBy(t *testing.T, err error, holder string) {
	t.Helper()
	var held *LockHeldError
	if !errors.Is(err, ErrLockHeld) || !errors.As(err, &held) || !strings.HasPrefix(held.Holder, holder+" (pid ") {
		t.Errorf("got %v, want the lock held by %s", err, holder)
	}
}

func TestHolderNames(t *testing.T) {
	w := inside(t)
	for _, name := range []string{
		"", " ", strings.Repeat("a", 65), "a\nb", "a\x1bb", "café", "niwa", "niwa resume", "NiWa-tool", " niwa",
	} {
		if l, err := LockInstance(w.Stopped.Dir, name); l != nil || reasonOf(err) != "holder-name-invalid" {
			t.Errorf("the name %q gave %v and %v, want the reason holder-name-invalid", name, l, err)
		}
	}
	name := strings.Repeat("a~! ", 15) + "Zz-9"
	lock(t, w.Stopped, name)
	_, err := LockInstance(w.Stopped.Dir, "second")
	heldBy(t, err, name)
}

// The lock is refused at once to the process that has it, and to nobody after
// Release, however often and by however many that is called.
func TestLockAndRelease(t *testing.T) {
	w := inside(t)
	first := lock(t, w.Stopped, "first")
	_, err := LockInstance(w.Stopped.Dir, "second")
	heldBy(t, err, "first")

	var wg sync.WaitGroup
	for range 2 {
		wg.Go(first.Release)
	}
	wg.Wait()
	lock(t, w.Stopped, "second")
	first.Release()
	_, err = LockInstance(w.Stopped.Dir, "third")
	heldBy(t, err, "second")
}

// The line another program wrote in the lock file is made fit to show.
func TestHolderLineIsCleaned(t *testing.T) {
	w := inside(t)
	lock(t, w.Stopped, "first")
	line := "\x1b[31mred\x07 \u202e" + strings.Repeat("word ", 100)
	must(t, os.WriteFile(instancelock.Path(w.Home, w.Stopped.Dir), []byte(line), 0o600))
	_, err := LockInstance(w.Stopped.Dir, "second")
	var held *LockHeldError
	if !errors.As(err, &held) {
		t.Fatalf("got %v, want the lock held", err)
	}
	// A replaced character can be shorter than the one it stands for.
	if n := len(held.Holder); n > 256 || n < 250 || !strings.Contains(held.Holder, "red? ?word") ||
		strings.ContainsFunc(held.Holder, func(r rune) bool { return unicode.IsControl(r) || r == '\u202e' }) {
		t.Errorf("the holder is %q (%d bytes)", held.Holder, len(held.Holder))
	}
}

func TestLockThatCantBeTaken(t *testing.T) {
	w := inside(t)
	locks := filepath.Dir(instancelock.Path(w.Home, w.Stopped.Dir))
	must(t, os.MkdirAll(locks, 0o700))
	must(t, os.Chmod(locks, 0o500))
	defer os.Chmod(locks, 0o700)
	l, err := LockInstance(w.Stopped.Dir, "first")
	if l != nil || reasonOf(err) != "failed" || errors.Is(err, ErrLockHeld) || errors.Is(err, ErrLockUnsupported) {
		t.Errorf("with the lock directory unwritable, got %v and %v", l, err)
	}

	swap(t, &instancelock.TryFunc, filelock.Unsupported)
	if l, err := LockInstance(w.Stopped.Dir, "first"); l != nil || !errors.Is(err, ErrLockUnsupported) {
		t.Errorf("on a platform without a lock, got %v and %v", l, err)
	}
}
