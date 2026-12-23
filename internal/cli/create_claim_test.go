package cli

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// Overlapping creates each claim a different numbered instance: the claim is
// the directory's exclusive mkdir, so creates that scan the root at the same
// moment can't both take one name and build into one directory (issue #1030).
func TestClaimInstanceName_OverlappingClaimsGetDistinctNames(t *testing.T) {
	const creates = 16
	for round := 0; round < 20; round++ {
		root := t.TempDir()
		start := make(chan struct{})
		names := make([]string, creates)
		errs := make([]error, creates)
		var wg sync.WaitGroup
		for i := 0; i < creates; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-start
				name, claimed, err := claimInstanceName("ws", "", "-", root)
				if err == nil && !claimed {
					t.Errorf("claim %d returned %q unclaimed", i, name)
				}
				names[i], errs[i] = name, err
			}(i)
		}
		close(start)
		wg.Wait()

		seen := map[string]int{}
		for i, name := range names {
			if errs[i] != nil {
				t.Fatalf("round %d: claim %d: %v", round, i, errs[i])
			}
			if j, dup := seen[name]; dup {
				t.Fatalf("round %d: claims %d and %d both got %q", round, j, i, name)
			}
			seen[name] = i
			if info, err := os.Stat(filepath.Join(root, name)); err != nil || !info.IsDir() {
				t.Fatalf("round %d: claimed %q has no directory (%v)", round, name, err)
			}
		}
	}
}

// Claims in turn take the first instance's name, then the numbered ones.
func TestClaimInstanceName_SequentialClaimsNumberFromTwo(t *testing.T) {
	root := t.TempDir()
	for _, want := range []string{"ws", "ws-2", "ws-3"} {
		got, claimed, err := claimInstanceName("ws", "", "-", root)
		if err != nil {
			t.Fatal(err)
		}
		if got != want || !claimed {
			t.Fatalf("claim = %q (claimed %v), want %q claimed", got, claimed, want)
		}
	}
}

// A custom name is returned unclaimed, exactly as computeInstanceName gives
// it: no directory is made, and an existing one is left for the caller.
func TestClaimInstanceName_CustomNameIsNotClaimed(t *testing.T) {
	root := t.TempDir()
	got, claimed, err := claimInstanceName("ws", "feature", "+", root)
	if err != nil {
		t.Fatal(err)
	}
	if got != "ws+feature" || claimed {
		t.Fatalf("claim = %q (claimed %v), want %q unclaimed", got, claimed, "ws+feature")
	}
	if _, err := os.Stat(filepath.Join(root, got)); !os.IsNotExist(err) {
		t.Fatalf("custom-name directory exists after the claim (%v), want none", err)
	}
}

// A mkdir that fails for a reason other than the name being taken is the
// claim's error, not a reason to try the next number.
func TestClaimInstanceName_MkdirErrorIsReturned(t *testing.T) {
	root := filepath.Join(t.TempDir(), "missing")
	if _, _, err := claimInstanceName("ws", "", "-", root); err == nil {
		t.Fatal("claim under a missing root succeeded, want the mkdir error")
	}
}
