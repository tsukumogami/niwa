//go:build unix

package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/workspace"
)

// runApplyAtRootCapturing drives a cascading runApply (--cascade) with cwd at
// the given workspace root, like runApplyAtRoot, and also returns what the
// command wrote to its stderr.
func runApplyAtRootCapturing(t *testing.T, workspaceRoot string) (error, string) {
	t.Helper()

	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	stderr, runErr := runApplyIn(t, workspaceRoot, nil, withCascade)
	return runErr, stderr
}

// writeHook keeps what is written to it and calls do once, inside the first
// write that holds all of want.
type writeHook struct {
	bytes.Buffer
	want []string
	do   func()
	done bool
}

func (w *writeHook) Write(p []byte) (int, error) {
	n, err := w.Buffer.Write(p)
	if w.done {
		return n, err
	}
	for _, s := range w.want {
		if !strings.Contains(string(p), s) {
			return n, err
		}
	}
	w.done = true
	w.do()
	return n, err
}

// TestRunApply_RootScopeSkipsInstanceRemovedMidRun covers an instance that is
// removed after the root apply enumerated it but before the loop reaches it
// (#485). Nothing is left to apply to it, so the run warns and exits cleanly
// instead of failing on ENOENT for the removed instance's .gitignore.
//
// The removal happens inside the run, at a step the run itself takes: inst-1
// is half-removed, so the loop passes over it with a warning, and inst-3 is
// removed while that warning is being written. The loop goes on only when the
// write returns. By then every instance is listed and inst-3's turn is still
// to come, since instances are listed by name.
func TestRunApply_RootScopeSkipsInstanceRemovedMidRun(t *testing.T) {
	root, halfRemoved := setupRootScopeFixture(t)
	kept := addFixtureInstance(t, root, "inst-2")
	removed := addFixtureInstance(t, root, "inst-3")
	setLifecycle(t, halfRemoved, workspace.LifecycleRemoving)

	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	var staging error
	stderr := &writeHook{want: []string{"warning: skipped ", halfRemoved}, do: func() {
		// Lstat first: RemoveAll says nothing about a directory that isn't there.
		if _, staging = os.Lstat(removed); staging == nil {
			staging = os.RemoveAll(removed)
		}
	}}
	runErr := runApplyWriting(t, root, nil, withCascade, stderr)

	if !stderr.done {
		t.Fatalf("the apply never said that it passed over %s, so %s was not removed mid-run; runApply returned %v, stderr:\n%s", halfRemoved, removed, runErr, stderr)
	}
	if staging != nil {
		t.Fatalf("staging the removal: %v", staging)
	}

	if runErr != nil {
		t.Fatalf("runApply returned an error for an instance removed mid-run: %v", runErr)
	}
	if want := "warning: skipped " + removed + ": the instance was removed during apply\n"; !strings.Contains(stderr.String(), want) {
		t.Errorf("stderr should say %q, got:\n%s", want, stderr)
	}
	if _, err := os.Stat(removed); !os.IsNotExist(err) {
		t.Errorf("the removed instance should stay removed, stat returned %v", err)
	}

	st, err := workspace.LoadState(kept)
	if err != nil {
		t.Fatalf("loading inst-2 state: %v", err)
	}
	if st.LastApplied.IsZero() {
		t.Error("inst-2 should still converge when another instance is removed, LastApplied is zero")
	}
}

// TestRunApply_RootScopeFailsWhenExistingInstanceFails pins the other half of
// #485: a failure on an instance that still exists keeps failing the run, even
// when it is the same ENOENT on .gitignore a removed instance would produce.
// inst-1's .gitignore is a dangling symlink into a missing directory, so
// writing it fails with ENOENT while inst-1 is still there.
func TestRunApply_RootScopeFailsWhenExistingInstanceFails(t *testing.T) {
	root, first := setupRootScopeFixture(t)

	if err := os.Symlink(filepath.Join(first, "missing", "gitignore"), filepath.Join(first, ".gitignore")); err != nil {
		t.Fatalf("creating dangling symlink: %v", err)
	}

	runErr, stderr := runApplyAtRootCapturing(t, root)
	if runErr == nil {
		t.Fatalf("runApply should fail for an instance that still exists, stderr:\n%s", stderr)
	}
	// The wrapped error holds the path too, so look for the words before it.
	if want := "apply failed for " + first + ":"; !strings.Contains(runErr.Error(), want) {
		t.Errorf("the error should say %q, got: %v", want, runErr)
	}
	if strings.Contains(stderr, "removed during apply") {
		t.Errorf("an instance that still exists must not be reported as removed, stderr:\n%s", stderr)
	}
}
