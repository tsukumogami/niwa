package watch

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLaunchFailureNextRetry(t *testing.T) {
	last := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		attempts int
		wait     time.Duration
	}{
		{1, 0},
		{2, 15 * time.Minute},
		{3, 30 * time.Minute},
		{4, time.Hour},
		{5, 2 * time.Hour},
		{6, 4 * time.Hour},
		{7, 6 * time.Hour},
		{50, 6 * time.Hour},
	} {
		f := LaunchFailure{Attempts: tc.attempts, LastAt: last}
		if got := f.NextRetry(); !got.Equal(last.Add(tc.wait)) {
			t.Errorf("%d attempts: next retry %s, want %s after the last", tc.attempts, got, tc.wait)
		}
	}
}

func TestLaunchFailureRecordClearPrune(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

	m, err := LoadLaunchFailures(root)
	if err != nil || len(m) != 0 {
		t.Fatalf("missing record: %v, %v; want empty", m, err)
	}

	if _, err := RecordLaunchFailure(root, "acme/widget#7", "aaa", "exit status 1: Workspace not trusted", "/i/one", now); err != nil {
		t.Fatal(err)
	}
	f, err := RecordLaunchFailure(root, "acme/widget#7", "aaa", "exit status 1: Workspace not trusted", "", now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if f.Attempts != 2 || !f.FirstAt.Equal(now) || !f.LastAt.Equal(now.Add(time.Minute)) || len(f.KeptInstances) != 1 {
		t.Errorf("second refusal at the same head: %+v", f)
	}

	// A new head starts over.
	f, err = RecordLaunchFailure(root, "acme/widget#7", "bbb", "refused", "/i/two", now.Add(2*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if f.Head != "bbb" || f.Attempts != 1 || len(f.KeptInstances) != 1 || f.KeptInstances[0] != "/i/two" {
		t.Errorf("refusal at a new head: %+v", f)
	}

	if _, err := RecordLaunchFailure(root, "acme/widget#8", "ccc", "refused", "", now); err != nil {
		t.Fatal(err)
	}
	if err := PruneLaunchFailures(root, map[string]bool{"acme/widget#8": true}); err != nil {
		t.Fatal(err)
	}
	m, _ = LoadLaunchFailures(root)
	if _, ok := m["acme/widget#7"]; ok || len(m) != 1 {
		t.Errorf("after pruning to #8: %v", m)
	}

	if err := ClearLaunchFailure(root, "acme/widget#8"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, launchFailuresRelPath)); !os.IsNotExist(err) {
		t.Errorf("record file still there once empty (stat %v)", err)
	}
	if err := ClearLaunchFailure(root, "acme/widget#8"); err != nil {
		t.Errorf("clearing a PR with no record: %v", err)
	}
}

func TestLoadLaunchFailuresReadsABrokenRecordAsEmpty(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, launchFailuresRelPath)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := LoadLaunchFailures(root)
	if err != nil || len(m) != 0 {
		t.Errorf("broken record: %v, %v; want empty and no error", m, err)
	}
}
