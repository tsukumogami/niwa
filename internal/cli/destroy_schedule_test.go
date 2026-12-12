package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The watch schedule and `niwa destroy`: a whole-workspace destroy removes
// the schedule before any instance and stops when the removal fails; a
// single-instance destroy leaves it alone.

func stubScheduleRemoval(t *testing.T, root string, fail error) *[]string {
	t.Helper()
	var calls []string
	prev := destroyRemoveSchedule
	destroyRemoveSchedule = func(_ context.Context, _, _ io.Writer, r string) error {
		// Every instance is still there when the schedule goes.
		for _, name := range []string{"alpha", "beta"} {
			if _, err := os.Stat(filepath.Join(root, name)); err != nil {
				t.Errorf("instance %s was gone before the schedule removal", name)
			}
		}
		calls = append(calls, r)
		return fail
	}
	t.Cleanup(func() { destroyRemoveSchedule = prev })
	return &calls
}

func TestDestroySchedule_WorkspaceRemovesItFirst(t *testing.T) {
	root := destroyTestSetup(t, []string{"alpha", "beta"})
	calls := stubScheduleRemoval(t, root, nil)
	installFakeClaudeSessions(t, &fakeClaudeSessions{})
	chdirTo(t, root)
	stderr := quietDestroyCmd()
	setDestroyFlags(t, false, true, "testws")

	if err := runDestroy(destroyCmd, nil); err != nil {
		t.Fatalf("destroy --workspace: %v\n%s", err, stderr.String())
	}
	if len(*calls) != 1 || (*calls)[0] != root {
		t.Errorf("schedule removal calls %v, want one for %s", *calls, root)
	}
	if _, err := os.Stat(filepath.Join(root, "alpha")); !os.IsNotExist(err) {
		t.Errorf("alpha survived: %v", err)
	}
}

func TestDestroySchedule_WorkspaceStopsWhenRemovalFails(t *testing.T) {
	root := destroyTestSetup(t, []string{"alpha", "beta"})
	calls := stubScheduleRemoval(t, root, errors.New("a pass is still running after 1m0s (pid 42)"))
	installFakeClaudeSessions(t, &fakeClaudeSessions{})
	chdirTo(t, root)
	quietDestroyCmd()
	setDestroyFlags(t, false, true, "testws")

	err := runDestroy(destroyCmd, nil)
	if err == nil || !strings.Contains(err.Error(), "nothing was destroyed") || !strings.Contains(err.Error(), "still running") {
		t.Fatalf("err = %v, want the removal's failure", err)
	}
	if len(*calls) != 1 {
		t.Errorf("schedule removal calls %v", *calls)
	}
	assertInstancesExist(t, root, "alpha", "beta")
}

func TestDestroySchedule_SingleInstanceLeavesIt(t *testing.T) {
	root := destroyTestSetup(t, []string{"alpha", "beta"})
	calls := stubScheduleRemoval(t, root, nil)
	installFakeClaudeSessions(t, &fakeClaudeSessions{})
	chdirTo(t, root)
	stderr := quietDestroyCmd()
	setDestroyFlags(t, false, false, "")

	if err := runDestroy(destroyCmd, []string{"alpha"}); err != nil {
		t.Fatalf("destroy alpha: %v\n%s", err, stderr.String())
	}
	if len(*calls) != 0 {
		t.Errorf("a single-instance destroy removed the schedule: %v", *calls)
	}
}
