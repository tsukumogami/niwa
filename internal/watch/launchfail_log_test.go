package watch

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLaunchFailureWaiting(t *testing.T) {
	last := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	f := LaunchFailure{Head: "h1", Attempts: 2, LastAt: last}
	for _, tc := range []struct {
		name string
		head string
		now  time.Time
		want bool
	}{
		{"same head inside the backoff", "h1", last.Add(LaunchRetryBase - time.Second), true},
		{"same head once the backoff ran out", "h1", last.Add(LaunchRetryBase), false},
		{"another head", "h2", last.Add(time.Minute), false},
	} {
		if got := f.Waiting(tc.head, tc.now); got != tc.want {
			t.Errorf("%s: Waiting = %v, want %v", tc.name, got, tc.want)
		}
	}
	// One refusal is retried by the next pass.
	if (LaunchFailure{Head: "h1", Attempts: 1, LastAt: last}).Waiting("h1", last.Add(time.Second)) {
		t.Error("a single refusal holds the next pass; want it retried")
	}
}

// TestLaunchFailureLogsAreSeparate pins that the review and document records
// are two files: the review record stays where the package functions have
// always kept it, a document record never lands in it, and pruning one never
// drops the other's items.
func TestLaunchFailureLogsAreSeparate(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	if _, err := RecordLaunchFailure(root, "acme/widget#7", "h1", "refused", "", now); err != nil {
		t.Fatal(err)
	}
	if _, err := DocumentLaunchFailures.Record(root, "acme/app:docs/briefs/BRIEF-a.md", "c1", "no plugin", "", now); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, ".niwa", "watch-launch-failures.json")); err != nil {
		t.Errorf("the review record isn't at .niwa/watch-launch-failures.json: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".niwa", "watch-document-failures.json")); err != nil {
		t.Errorf("the document record isn't at .niwa/watch-document-failures.json: %v", err)
	}
	reviews, err := LoadLaunchFailures(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(reviews) != 1 || reviews["acme/widget#7"].Attempts != 1 {
		t.Errorf("review record %+v; want only the PR", reviews)
	}

	// The review prune keeps only requested PRs; the document is untouched.
	if err := PruneLaunchFailures(root, map[string]bool{}); err != nil {
		t.Fatal(err)
	}
	docs, err := DocumentLaunchFailures.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if f := docs["acme/app:docs/briefs/BRIEF-a.md"]; f.Head != "c1" || f.Attempts != 1 || f.Error != "no plugin" {
		t.Errorf("document record after the review prune: %+v; want it kept", docs)
	}

	if err := DocumentLaunchFailures.Clear(root, "acme/app:docs/briefs/BRIEF-a.md"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, ".niwa", "watch-document-failures.json")); !os.IsNotExist(err) {
		t.Errorf("the emptied document record is still on disk: %v", err)
	}
}
