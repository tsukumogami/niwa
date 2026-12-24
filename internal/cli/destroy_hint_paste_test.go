package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/stagedremove"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// destroyHintNames are instance directory names and what a `niwa destroy`
// hint must make of each: the command as a person would paste it, or no
// command at all ("").
var destroyHintNames = []struct {
	name string
	want string
}{
	{"tsuku-3", "niwa destroy tsuku-3"},
	{"inst;x", "niwa destroy 'inst;x'"},
	{"a$(b)", "niwa destroy 'a$(b)'"},
	// destroy would read it as its own flag, so -- comes first (#1613).
	{"--force", "niwa destroy -- --force"},
	{"-x;y", "niwa destroy -- '-x;y'"},
	// Scrubbing drops the zero-width space, so a command would name ab.
	{"a\u200bb", ""},
}

// checkDestroyHint checks that text holds the hint want for name, or, when
// want is empty, says no command is printed and holds no `niwa destroy`
// command that starts with the name or with what it scrubs to.
func checkDestroyHint(t *testing.T, name, want, text string) {
	t.Helper()
	if want != "" {
		if !strings.Contains(text, want) {
			t.Errorf("name %q: want %q in:\n%s", name, want, text)
		}
		return
	}
	if !strings.Contains(text, "no command is printed") {
		t.Errorf("name %q: want a note that no command is printed in:\n%s", name, text)
	}
	for _, bad := range []string{"niwa destroy " + name, "niwa destroy -", "niwa destroy ab", "niwa destroy a\u200bb"} {
		if strings.Contains(text, bad) {
			t.Errorf("name %q: %q is printed as a command in:\n%s", name, bad, text)
		}
	}
}

// TestNotReadyInstanceError_PastesTheNameOrNoCommand covers the three
// refusals of an instance that isn't ready: each ends with `niwa destroy`
// and the directory's name, which pastes as it is or isn't printed.
func TestNotReadyInstanceError_PastesTheNameOrNoCommand(t *testing.T) {
	for _, lc := range []string{workspace.LifecycleProvisioning, workspace.LifecycleRemoving, "unheard-of"} {
		for _, c := range destroyHintNames {
			err := notReadyInstanceError(filepath.Join(t.TempDir(), c.name), &workspace.InstanceState{Lifecycle: lc})
			checkDestroyHint(t, c.name, c.want, err.Error())
		}
	}
}

// TestStagedRemainsReason_PastesTheNameOrNoCommand covers the refusal of a
// half-removed instance that holds an earlier removal's remains.
func TestStagedRemainsReason_PastesTheNameOrNoCommand(t *testing.T) {
	for _, c := range destroyHintNames {
		dir := filepath.Join(t.TempDir(), c.name)
		if err := os.MkdirAll(filepath.Join(dir, filepath.FromSlash(stagedremove.StagingRel)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := workspace.SaveState(dir, &workspace.InstanceState{Lifecycle: workspace.LifecycleRemoving}); err != nil {
			t.Fatal(err)
		}
		reason := removalpass.StagedRemainsReason(dir)
		if reason == "" {
			t.Fatalf("name %q: no reason for a half-removed instance with staging", c.name)
		}
		checkDestroyHint(t, c.name, c.want, reason)
	}
}

// TestWatchKeptInstance_PastesTheNameOrNoCommand covers the two lines a
// watch pass prints for a launch's instance the rollback kept.
func TestWatchKeptInstance_PastesTheNameOrNoCommand(t *testing.T) {
	for _, c := range destroyHintNames {
		kept := filepath.Join(t.TempDir(), c.name)
		setup := (&launchSetupFailedError{err: errors.New("no claude"), kept: kept}).Error()
		checkDestroyHint(t, c.name, c.want, setup)

		var buf bytes.Buffer
		recordRefusedLaunch(&buf, t.TempDir(), github.PRRef{Owner: "acme", Repo: "app", Number: 7},
			&launchRefusedError{err: errors.New("refused"), head: "abc123", kept: kept})
		checkDestroyHint(t, c.name, c.want, buf.String())
	}
}
