package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// writeDeadClaimDir makes a directory holding a dead claimer's marker plus
// the given entries under .niwa/ (a nil slice means no .niwa/ at all).
func writeDeadClaimDir(t *testing.T, root, name string, niwaEntries []string) string {
	t.Helper()
	dir := filepath.Join(root, name)
	writeMarker(t, dir, claimMarker{PID: deadPID(t), StartTime: 1, Host: thisHost(t)})
	if niwaEntries != nil {
		nd := filepath.Join(dir, workspace.StateDir)
		if err := os.MkdirAll(nd, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, e := range niwaEntries {
			if err := os.WriteFile(filepath.Join(nd, e), []byte("{"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	return dir
}

// A dead claim whose create was killed in its first marker write (an empty
// .niwa/, or one holding only temp files) is still a dead claim and is
// removed; anything else under .niwa/ makes it a half-made instance, which
// stays.
func TestReclaimIfDeadClaim_KilledMarkerWrite(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	cases := []struct {
		name    string
		entries []string
		reclaim bool
	}{
		{"claim-only", nil, true},
		{"empty-niwa", []string{}, true},
		{"temp-only", []string{workspace.StateTempPrefix + "abc"}, true},
		{"marker-written", []string{workspace.StateFile}, false},
		{"marker-and-temp", []string{workspace.StateFile, workspace.StateTempPrefix + "abc"}, false},
		{"other-file", []string{"other"}, false},
	}
	for _, tc := range cases {
		dir := writeDeadClaimDir(t, root, tc.name, tc.entries)
		got := reclaimIfDeadClaim(dir)
		_, statErr := os.Stat(dir)
		if got != tc.reclaim {
			t.Errorf("%s: reclaimed = %v, want %v", tc.name, got, tc.reclaim)
		}
		if tc.reclaim && statErr == nil {
			t.Errorf("%s: the directory survived", tc.name)
		}
		if !tc.reclaim && statErr != nil {
			t.Errorf("%s: the directory was removed", tc.name)
		}
	}
}

// A dead claim whose name is on the workspace's list of protected instances
// stays, and so does one whose lock another command holds.
func TestReclaimIfDeadClaim_Protected(t *testing.T) {
	shortLockWait(t, 50*time.Millisecond)
	root := t.TempDir()
	dir := writeDeadClaimDir(t, root, "protected", []string{})
	putOnList(t, root, dir)
	busy := writeDeadClaimDir(t, root, "busy", []string{})
	release, err := instancelock.Take(busy, "another command")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	for _, d := range []string{dir, busy} {
		if reclaimIfDeadClaim(d) || pathGone(d) {
			t.Errorf("%s was reclaimed", filepath.Base(d))
		}
	}
	// An entry that matches no instance can't mean a create that never finished.
	putOnList(t, root, filepath.Join(root, "missing"))
	if other := writeDeadClaimDir(t, root, "other", []string{}); !reclaimIfDeadClaim(other) || !pathGone(other) {
		t.Error("an entry without an instance kept another dead claim")
	}
}

// A live claimer's directory is not reclaimed even with a temp file in .niwa/.
func TestReclaimIfDeadClaim_LiveClaimerWithTemp(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	dir := filepath.Join(root, "live")
	writeMarker(t, dir, claimMarker{PID: os.Getpid(), StartTime: thisStart(t), Host: thisHost(t)})
	if err := os.MkdirAll(filepath.Join(dir, workspace.StateDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if reclaimIfDeadClaim(dir) {
		t.Error("a live claimer's directory was reclaimed")
	}
}

func TestMarkBeingMade(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	free := seedInstance(t, root, "free", 1)
	held := seedInstance(t, root, "held", 2)
	ready := seedInstance(t, root, "ready", 3)
	for _, d := range []string{free, held} {
		setLifecycle(t, d, workspace.LifecycleProvisioning)
	}
	removing := seedInstance(t, root, "removing", 4)
	setLifecycle(t, removing, workspace.LifecycleRemoving)

	hold, err := instancelock.Take(held, "create")
	if err != nil {
		t.Fatal(err)
	}
	records, err := workspace.EnumerateInstanceRecords(root)
	if err != nil {
		t.Fatal(err)
	}
	markBeingMade(records)
	hold()

	want := map[string]string{
		"free":     workspace.ListStateHalfMade,
		"held":     workspace.ListStateBeingMade,
		"ready":    "",
		"removing": workspace.ListStateHalfRemoved,
	}
	for _, r := range records {
		if r.State != want[r.Name] {
			t.Errorf("%s: state = %q, want %q", r.Name, r.State, want[r.Name])
		}
	}
	_ = ready

	// The probe released its try: the lock is takeable again.
	release, err := instancelock.Take(free, "check")
	if err != nil {
		t.Fatalf("the list probe kept the lock: %v", err)
	}
	release()
}

func TestListStateLabel(t *testing.T) {
	for state, want := range map[string]string{
		"":                           "",
		workspace.ListStateHalfMade:  " (half-made)",
		workspace.ListStateBeingMade: " (being made)",
	} {
		if got := listStateLabel(state); got != want {
			t.Errorf("listStateLabel(%q) = %q, want %q", state, got, want)
		}
	}
}

// unpushedRefusal makes an instance with the given lifecycle whose clone holds
// a commit no remote has, runs niwa destroy on it by name, and returns the
// refusal. The instance and the commit are left whole.
func unpushedRefusal(t *testing.T, lifecycle string) string {
	t.Helper()
	inst, repo, _ := noUpstreamFixture(t)
	if lifecycle != "" {
		setLifecycle(t, inst, lifecycle)
	}
	if err := os.WriteFile(filepath.Join(repo, "work.txt"), []byte("local only\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRunForCLITest(t, repo, "add", "work.txt")
	gitRunForCLITest(t, repo, "commit", "-q", "-m", "local only")

	err, stderr := runDestroyQuiet(t, []string{"alpha"})
	if err == nil || !strings.Contains(err.Error(), "nothing was destroyed") {
		t.Fatalf("want an unpushed-work refusal; got %v\nstderr: %s", err, stderr)
	}
	if _, statErr := os.Stat(filepath.Join(inst, workspace.StateDir, "instance.json")); statErr != nil {
		t.Errorf("the refused destroy took the marker: %v", statErr)
	}
	if _, statErr := os.Stat(filepath.Join(repo, "work.txt")); statErr != nil {
		t.Errorf("the unpushed work is gone: %v", statErr)
	}
	return err.Error() + "\n" + stderr
}

// niwa destroy <name> finds a half-made directory and treats it like any other
// instance: a clone holding a commit no remote has keeps the directory, the
// refusal names the repository and the unpushed commit, and it is the very
// refusal a ready instance gets.
func TestRunDestroy_HalfMadeInstanceKeepsUnpushedWork(t *testing.T) {
	// The refusal names the commit, so both instances' commits need one date.
	now := time.Now().Format(time.RFC3339)
	t.Setenv("GIT_AUTHOR_DATE", now)
	t.Setenv("GIT_COMMITTER_DATE", now)
	half := unpushedRefusal(t, workspace.LifecycleProvisioning)
	for _, want := range []string{"myrepo: branch main: 1 commit not on origin/main", "1 commit beyond origin/main not pushed", "niwa release add"} {
		if !strings.Contains(half, want) {
			t.Errorf("the refusal doesn't say %q:\n%s", want, half)
		}
	}
	if ready := unpushedRefusal(t, ""); ready != half {
		t.Errorf("a half-made instance's refusal differs from a ready one's:\nhalf-made:\n%s\nready:\n%s", half, ready)
	}
}

// A half-made instance with nothing at risk is removed by niwa destroy.
func TestRunDestroy_HalfMadeInstanceWithNothingAtRiskDestroys(t *testing.T) {
	inst, _, _ := noUpstreamFixture(t)
	setLifecycle(t, inst, workspace.LifecycleProvisioning)

	if err, stderr := runDestroyQuiet(t, []string{"alpha"}); err != nil {
		t.Fatalf("destroy refused a clean half-made instance: %v\nstderr: %s", err, stderr)
	}
	if _, err := os.Stat(inst); !os.IsNotExist(err) {
		t.Errorf("instance should be removed; Stat err = %v", err)
	}
}

// A temp file a killed marker write left in .niwa/ never holds an instance:
// niwa destroy removes it with the rest.
func TestRunDestroy_InstanceWithAStaleStateTempDestroys(t *testing.T) {
	inst, _, _ := noUpstreamFixture(t)
	setLifecycle(t, inst, workspace.LifecycleProvisioning)
	tmp := filepath.Join(inst, workspace.StateDir, workspace.StateTempPrefix+"killed")
	if err := os.WriteFile(tmp, []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err, stderr := runDestroyQuiet(t, []string{"alpha"}); err != nil {
		t.Fatalf("destroy refused an instance holding only a stale temp file: %v\nstderr: %s", err, stderr)
	}
	if _, err := os.Stat(inst); !os.IsNotExist(err) {
		t.Errorf("instance should be removed; Stat err = %v", err)
	}
}
