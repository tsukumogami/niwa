package workspace_test

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const (
	watchedOwner  = "acme"
	watchedRepo   = "widgets"
	watchedNumber = 42
	watchedHead   = "0123456789abcdef0123456789abcdef01234567"
	watchedHandle = "acme-widgets-42"
)

// fileState is what a refresh must leave unchanged about one path.
type fileState struct {
	data []byte
	perm os.FileMode
}

func readFileState(t *testing.T, path string) fileState {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	var data []byte
	if !info.IsDir() {
		if data, err = os.ReadFile(path); err != nil {
			t.Fatal(err)
		}
	}
	return fileState{data: data, perm: info.Mode().Perm()}
}

// TestEnsureConfigSnapshot_PreservesWatchStateAcrossRefresh is niwa#299: niwa
// watch keeps its handled set at .niwa/watch-handled and its staged review
// records under .niwa/watch/, inside the config dir the snapshot swap rotates.
// If a refresh drops them, the next watch pass sees every open pull request as
// never handled and stages a second review of one it already reviewed at the
// same head.
//
// The state is written and read with niwa watch's own functions, and two
// refreshes run: the first from a snapshot that predates the manifest, the
// second from the one the first wrote.
func TestEnsureConfigSnapshot_PreservesWatchStateAcrossRefresh(t *testing.T) {
	root, configDir := workspace.PlanSnapshotWorkspaceForTest(t)

	if err := watch.AppendHandled(root, watchedOwner, watchedRepo, watchedNumber, watchedHead); err != nil {
		t.Fatal(err)
	}
	staged := watch.StagedRecord{
		Handle:        watchedHandle,
		Owner:         watchedOwner,
		Repo:          watchedRepo,
		Number:        watchedNumber,
		URL:           "https://github.com/acme/widgets/pull/42",
		InstancePath:  filepath.Join(root, "ws+review-42"),
		DispatchedSHA: watchedHead,
	}
	if err := watch.SaveStagedRecord(root, staged); err != nil {
		t.Fatal(err)
	}

	paths := map[string]string{
		"watch-handled":       filepath.Join(configDir, "watch-handled"),
		"watch/":              filepath.Join(configDir, "watch"),
		"watch/<handle>.json": filepath.Join(configDir, "watch", watchedHandle+".json"),
	}
	before := map[string]fileState{}
	for name, p := range paths {
		before[name] = readFileState(t, p)
	}

	for i, oid := range []string{"new-oid", "newer-oid"} {
		content := "name = " + oid
		var report bytes.Buffer
		if err := workspace.RefreshSnapshotForTest(t, configDir, oid,
			map[string]string{"workspace.toml": content}, workspace.NewReporter(&report)); err != nil {
			t.Fatalf("refresh %d: %v", i+1, err)
		}
		// Upstream content landed, so the swap really happened.
		if got, err := os.ReadFile(filepath.Join(configDir, "workspace.toml")); err != nil || string(got) != content {
			t.Fatalf("refresh %d did not swap in the new snapshot: %q, %v", i+1, got, err)
		}
		// niwa's own state is not something the user should be told to
		// consider deleting.
		if strings.Contains(report.String(), "watch") {
			t.Errorf("refresh %d reported niwa watch's state as a kept local path: %q", i+1, report.String())
		}
		for name, p := range paths {
			after := readFileState(t, p)
			if !bytes.Equal(after.data, before[name].data) {
				t.Errorf("refresh %d changed %s\n  was: %q\n  now: %q", i+1, name, before[name].data, after.data)
			}
			if after.perm != before[name].perm {
				t.Errorf("refresh %d changed the mode of %s from %v to %v", i+1, name, before[name].perm, after.perm)
			}
		}
	}

	// The staged record still resolves through its handle.
	handles, err := watch.ListStagedHandles(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(handles) != 1 || handles[0] != watchedHandle {
		t.Fatalf("staged handles after refresh = %v, want [%s]", handles, watchedHandle)
	}
	if got, err := watch.LoadStagedRecord(root, watchedHandle); err != nil || !reflect.DeepEqual(got, staged) {
		t.Fatalf("staged record after refresh = %+v, %v; want %+v", got, err, staged)
	}

	// And a watch pass at the same head leaves the pull request alone.
	handled, err := watch.LoadHandledSet(root)
	if err != nil {
		t.Fatal(err)
	}
	id := watch.HandledIdentity(watchedOwner, watchedRepo, watchedNumber)
	plans := watch.Decide(
		[]github.PRRef{{Owner: watchedOwner, Repo: watchedRepo, Number: watchedNumber, CreatedAt: "2026-12-01T00:00:00Z"}},
		watch.NewWorkspaceScope([]string{watchedOwner + "/" + watchedRepo}, nil),
		handled, nil, nil, map[string]string{id: watchedHead}, 0)
	if len(plans) != 1 || plans[0].Kind != watch.Noop {
		t.Fatalf("watch pass after refresh planned %+v; want a single Noop for a pull request already handled at its head", plans)
	}
}
