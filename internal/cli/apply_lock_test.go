package cli

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A root apply's lock keeps the trim's try from taking the lock until the
// apply releases it, and the try doesn't wait.
func TestApplyLockKeepsTheTrimOut(t *testing.T) {
	home := lockTestHome(t)
	root := t.TempDir()
	var errOut bytes.Buffer
	release, err := takeApplyLock(context.Background(), root, &errOut)
	if err != nil {
		t.Fatalf("takeApplyLock: %v", err)
	}
	start := time.Now()
	if _, err := removalpass.TryApplyLockFunc(root); !errors.Is(err, workspace.ErrLockHeld) {
		t.Fatalf("the trim's try while apply holds the lock = %v, want ErrLockHeld", err)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("the trim's try waited %s", took)
	}
	release()
	trimRelease, err := removalpass.TryApplyLockFunc(root)
	if err != nil {
		t.Fatalf("the trim's try after apply released = %v", err)
	}
	trimRelease()
	if got, want := workspace.ApplyLockPath(home, root), workspace.ApplyLockPath(enginebase.HomeDir(), root); got != want {
		t.Errorf("lock path %s, want %s", got, want)
	}
}

// A root apply waits for a trim holding the lock, and stops with an error
// when its wait runs out.
func TestApplyLockWaitsForATrimAndGivesUp(t *testing.T) {
	lockTestHome(t)
	root := t.TempDir()
	trimRelease, err := removalpass.TryApplyLockFunc(root)
	if err != nil {
		t.Fatal(err)
	}
	defer trimRelease()
	prev := applyLockWait
	applyLockWait = 200 * time.Millisecond
	t.Cleanup(func() { applyLockWait = prev })
	var errOut bytes.Buffer
	if _, err := takeApplyLock(context.Background(), root, &errOut); err == nil {
		t.Fatal("takeApplyLock took the lock a trim holds")
	}
	if !bytes.Contains(errOut.Bytes(), []byte("waiting for the workspace's apply lock")) {
		t.Errorf("stderr %q doesn't say it waited", errOut.String())
	}
}
