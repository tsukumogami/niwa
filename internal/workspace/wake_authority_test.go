package workspace

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const wakeTestSession = "abcdef12-3456-7890-abcd-ef1234567890"

// TestWakeAuthoritySingleUse: a fresh marker is taken once; the second take
// finds nothing.
func TestWakeAuthoritySingleUse(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	if err := MarkWakeAuthority(context.Background(), root, wakeTestSession, now); err != nil {
		t.Fatal(err)
	}
	path, _ := WakeAuthorityPath(root, wakeTestSession)
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("marker stat = %v, %v; want a 0600 file", info, err)
	}
	if !TakeWakeAuthority(root, wakeTestSession, now.Add(time.Second), time.Minute) {
		t.Fatal("a fresh marker wasn't taken")
	}
	if TakeWakeAuthority(root, wakeTestSession, now.Add(time.Second), time.Minute) {
		t.Fatal("a marker was taken twice")
	}
}

// TestWakeAuthorityWindow: a marker older than the window, or dated further
// ahead than it, doesn't count, and is removed either way.
func TestWakeAuthorityWindow(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	for _, at := range []time.Time{now.Add(-2 * time.Minute), now.Add(2 * time.Minute)} {
		if err := MarkWakeAuthority(context.Background(), root, wakeTestSession, at); err != nil {
			t.Fatal(err)
		}
		if TakeWakeAuthority(root, wakeTestSession, now, time.Minute) {
			t.Errorf("a marker dated %v counted at %v", at, now)
		}
		if path, _ := WakeAuthorityPath(root, wakeTestSession); fileExists(path) {
			t.Errorf("the marker dated %v was left behind", at)
		}
	}
	if err := MarkWakeAuthority(context.Background(), root, wakeTestSession, now.Add(10*time.Second)); err != nil {
		t.Fatal(err)
	}
	if !TakeWakeAuthority(root, wakeTestSession, now, time.Minute) {
		t.Error("a marker a few seconds ahead didn't count")
	}
}

// TestWakeAuthorityUnreadable: a marker that doesn't parse, a symlink and a
// directory never count; the first two are removed, and the symlink's
// target is left alone.
func TestWakeAuthorityUnreadable(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(SessionStateDir(root), 0o700); err != nil {
		t.Fatal(err)
	}
	path, _ := WakeAuthorityPath(root, wakeTestSession)
	if err := os.WriteFile(path, []byte("not a time\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if TakeWakeAuthority(root, wakeTestSession, time.Now(), time.Minute) || fileExists(path) {
		t.Error("an unparsable marker counted or was left behind")
	}
	target := filepath.Join(t.TempDir(), "target")
	if err := os.WriteFile(target, []byte(time.Now().UTC().Format(time.RFC3339Nano)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if TakeWakeAuthority(root, wakeTestSession, time.Now(), time.Minute) {
		t.Error("a symlinked marker counted")
	}
	if _, err := os.Lstat(path); err == nil {
		t.Error("the symlink was left behind")
	}
	if !fileExists(target) {
		t.Error("the symlink's target was removed")
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if TakeWakeAuthority(root, wakeTestSession, time.Now(), time.Minute) {
		t.Error("a directory counted as a marker")
	}
}

// TestWakeAuthorityClear: a cleared marker is gone; clearing none is no
// error; an invalid id builds no path.
func TestWakeAuthorityClear(t *testing.T) {
	root := t.TempDir()
	if err := ClearWakeAuthority(root, wakeTestSession); err != nil {
		t.Fatalf("clearing no marker: %v", err)
	}
	if err := MarkWakeAuthority(context.Background(), root, wakeTestSession, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := ClearWakeAuthority(root, wakeTestSession); err != nil {
		t.Fatal(err)
	}
	if TakeWakeAuthority(root, wakeTestSession, time.Now(), time.Minute) {
		t.Error("a cleared marker was taken")
	}
	if _, err := WakeAuthorityPath(root, "../escape"); err == nil {
		t.Error("an invalid session id built a path")
	}
	if err := MarkWakeAuthority(context.Background(), root, "../escape", time.Now()); err == nil {
		t.Error("an invalid session id was marked")
	}
}

// TestRemoveSessionStateRemovesWakeMarker: reaping a session's state takes
// its marker with it.
func TestRemoveSessionStateRemovesWakeMarker(t *testing.T) {
	root := t.TempDir()
	if err := MarkWakeAuthority(context.Background(), root, wakeTestSession, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := RemoveSessionState(root, wakeTestSession); err != nil {
		t.Fatal(err)
	}
	if path, _ := WakeAuthorityPath(root, wakeTestSession); fileExists(path) {
		t.Error("the wake marker survived RemoveSessionState")
	}
}

func fileExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}
