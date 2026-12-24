package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/worktree"
)

// newRefusedLaunchFixture makes the sweep fixture's instance the one instance
// of a workspace, which a listed session holds, installs the dispatch fakes
// and moves into the workspace root. The instance has n finished worktrees
// whose branches are up to GitHub.
func newRefusedLaunchFixture(t *testing.T, n int) (*dispatchFakes, *createFlowFixture, []worktree.SessionLifecycleState) {
	t.Helper()
	f, sts, jobs := newSweepLimitFixture(t, n)
	root, err := filepath.EvalSymlinks(filepath.Dir(f.root))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := os.ReadFile(sessionlist.WorkspaceConfigPath(f.root))
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, sessionlist.WorkspaceConfigPath(root), string(cfg))
	mapEphemeral(t, root, heldSessionID, filepath.Join(root, filepath.Base(f.root)), true)
	listJob(t, jobs, heldSessionID)
	t.Setenv("NIWA_INSTANCE_ROOT", "")
	t.Setenv("NIWA_DISPATCH_HARNESS", "")
	t.Setenv("NIWA_AGENT", "")
	setHostConfig(t, "")
	chdir(t, root)
	fakes := installDispatchFakes(t, root)
	// The fakes name a Claude Code directory of their own.
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Dir(jobs))
	return fakes, f, sts
}

func assertWorktreesGone(t *testing.T, sts []worktree.SessionLifecycleState) {
	t.Helper()
	for _, st := range sts {
		if _, err := os.Stat(st.WorktreePath); !os.IsNotExist(err) {
			t.Errorf("worktree %s wasn't removed (%v)", st.WorktreePath, err)
		}
	}
}

// A launch refused for low disk sends GitHub nothing over its whole path, the
// sweep in front of the check included, and still lists the instances.
func TestRefusedLaunch_SendsNoLookups(t *testing.T) {
	for _, tc := range []struct {
		name   string
		launch func(t *testing.T) error
	}{
		{"dispatch", func(t *testing.T) error {
			_, _, err := runDispatchCmd(t, "do a thing")
			return err
		}},
		{"create", func(*testing.T) error {
			cmd := &cobra.Command{}
			cmd.SetOut(&bytes.Buffer{})
			cmd.SetErr(&bytes.Buffer{})
			cmd.SetContext(context.Background())
			return runCreate(cmd, nil)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakes, f, sts := newRefusedLaunchFixture(t, 2)
			stubFree(t, 1<<30, nil)
			gh := newFakeGitHub(t, noPullRequests)

			var err error
			stderr := captureOSStderr(t, func() { err = tc.launch(t) })
			if err == nil || !strings.Contains(err.Error(), "free disk is under this machine's launch floor") {
				t.Fatalf("the launch wasn't refused for low disk: %v\n%s", err, stderr)
			}
			var refusal *dispatchRefusal
			if tc.name == "dispatch" && (!errors.As(err, &refusal) || refusal.reason != clidoc.ReasonDiskFloor) {
				t.Errorf("the refusal's reason isn't %s: %v", clidoc.ReasonDiskFloor, err)
			}
			if fakes.provisionCalled != 0 {
				t.Error("a refused launch made an instance")
			}
			if got := gh.asked(); len(got) != 0 {
				t.Errorf("a launch refused for low disk sent %d requests: %q", len(got), got)
			}
			for _, want := range []string{"reap keeps 1 instance:", "    " + filepath.Base(f.root) + ": ", "pull requests weren't checked"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the refusal doesn't contain %q:\n%v", want, err)
				}
			}
			assertWorktreesGone(t, sts)
			assertBranchesKept(t, f, sts)
			if c := strings.Count(stderr, "this sweep asked GitHub nothing about pull requests"); c != 1 {
				t.Errorf("the sweep says %d times that it asked nothing, want once:\n%s", c, stderr)
			}
		})
	}
}

// A launch that isn't refused has a sweep that asks as before: one with disk
// to spare, and one that skips the check.
func TestRefusedLaunch_OneThatGoesAheadAsks(t *testing.T) {
	for _, tc := range []struct {
		name string
		free uint64
		skip bool
	}{
		{"with disk to spare", 1000 << 30, false},
		{"with --skip-admission under the floor", 1 << 30, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, f, sts := newRefusedLaunchFixture(t, 2)
			dispatchDetach = true
			prev := dispatchSkipAdmission
			dispatchSkipAdmission = tc.skip
			t.Cleanup(func() { dispatchSkipAdmission = prev })
			stubFree(t, tc.free, nil)
			gh := newFakeGitHub(t, noPullRequests)

			var err error
			stderr := captureOSStderr(t, func() { _, _, err = runDispatchCmd(t, "do a thing") })
			if err != nil {
				t.Fatalf("dispatch: %v\n%s", err, stderr)
			}
			if got := gh.asked(); len(got) != len(sts) {
				t.Errorf("the sweep sent %d requests, want one a branch: %q", len(got), got)
			}
			assertWorktreesGone(t, sts)
			assertBranchesKept(t, f, sts)
			if strings.Contains(stderr, "asked GitHub nothing") {
				t.Errorf("a sweep that asked says it didn't:\n%s", stderr)
			}
		})
	}
}

// create passes its own --skip-admission to the sweep, as dispatch does. The
// new instance's lock is held, so create stops right after the disk check: a
// create that went on would clone the fixture's repository from github.com.
func TestRefusedLaunch_CreateSkippingTheCheckAsks(t *testing.T) {
	shortLockWait(t, 100*time.Millisecond)
	_, f, sts := newRefusedLaunchFixture(t, 2)
	root, err := filepath.EvalSymlinks(filepath.Dir(f.root))
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, "testws+held")
	unlock, err := instancelock.Take(target, "removal")
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	prevName := createName
	createName = "held"
	t.Cleanup(func() { createName = prevName })
	stubFree(t, 1<<30, nil)
	gh := newFakeGitHub(t, noPullRequests)
	prev := createSkipAdmission
	createSkipAdmission = true
	t.Cleanup(func() { createSkipAdmission = prev })

	cmd := &cobra.Command{}
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetContext(context.Background())
	stderr := captureOSStderr(t, func() { err = runCreate(cmd, nil) })
	if err == nil || !strings.Contains(err.Error(), "busy") {
		t.Fatalf("create didn't stop at the held lock: %v\n%s", err, stderr)
	}
	if _, statErr := os.Stat(target); !os.IsNotExist(statErr) {
		t.Errorf("create went on past the held lock and made %s (%v)", target, statErr)
	}
	if got := gh.asked(); len(got) != len(sts) {
		t.Errorf("the sweep sent %d requests, want one a branch: %q", len(got), got)
	}
}
