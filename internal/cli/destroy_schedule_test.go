package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/watch"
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

// A destroy that keeps the workspace after the schedule went says so, with the
// command that puts the same one back.
func TestDestroySchedule_AKeptWorkspaceSaysHowToPutItBack(t *testing.T) {
	const note = "niwa watch schedule install --every 10m0s --allow-endpoints"
	for _, scheduled := range []bool{true, false} {
		home := lockTestHome(t)
		root := destroyTestSetup(t, []string{"alpha", "beta"})
		stubScheduleRemoval(t, root, nil)
		installFakeClaudeSessions(t, &fakeClaudeSessions{})
		if scheduled {
			rec := watch.ScheduleRecord{Schema: 1, ID: "testws-00000000", Root: root, Driver: "systemd", IntervalSeconds: 600, AllowEndpoints: true}
			if err := watch.SaveScheduleRecord(home, root, rec); err != nil {
				t.Fatal(err)
			}
		}
		clone := cloneAt(t, root, root, filepath.Join("alpha", "tools"))
		prev := afterDestroyLook
		afterDestroyLook = func(string) { commitUnpushed(t, clone) }
		t.Cleanup(func() { afterDestroyLook = prev })

		err, stderr := runWorkspaceDestroy(t, root)
		if err == nil {
			t.Fatalf("destroy --workspace went ahead:\n%s", stderr)
		}
		if strings.Contains(stderr, note) != scheduled {
			t.Errorf("scheduled %v: stderr %q, want the note %q only with a schedule", scheduled, stderr, note)
		}
	}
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
