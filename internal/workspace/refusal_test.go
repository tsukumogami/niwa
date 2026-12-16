package workspace

import (
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestParsePorcelainV1Z(t *testing.T) {
	out := " M README.md\x00A  new dir/a b.txt\x00R  to.txt\x00from.txt\x00?? notes.local\x00?? sub/x\x00"
	dirty, untracked, err := parsePorcelainV1Z(out)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"README.md", "new dir/a b.txt", "to.txt"}; !reflect.DeepEqual(dirty, want) {
		t.Errorf("dirty = %q, want %q", dirty, want)
	}
	if want := []string{"notes.local", "sub/x"}; !reflect.DeepEqual(untracked, want) {
		t.Errorf("untracked = %q, want %q", untracked, want)
	}
}

func TestParsePorcelainV1Z_Empty(t *testing.T) {
	dirty, untracked, err := parsePorcelainV1Z("")
	if err != nil || dirty != nil || untracked != nil {
		t.Errorf("got %q %q %v, want nothing", dirty, untracked, err)
	}
}

func TestParsePorcelainV1Z_Malformed(t *testing.T) {
	if _, _, err := parsePorcelainV1Z("XYZ\x00"); err == nil {
		t.Error("a malformed entry parsed")
	}
}

func refusalScan() InstanceScan {
	return InstanceScan{
		InstanceName: "alpha",
		InstanceDir:  "/ws/alpha",
		Repos: []RepoScan{
			{Name: "myrepo", Losses: []Loss{
				{Kind: LossLocalOnlyBranch, Branch: "session/abc", Path: ".niwa/worktrees/myrepo-abc", Detail: "1 commit not on origin/main"},
				{Kind: LossWorkingTreeDirty, Files: []string{"a", "b", "c", "d", "e"}},
				{Kind: LossUntracked, Path: ".niwa/worktrees/myrepo-abc", Files: []string{"notes.local", "seen.txt"}},
				{Kind: LossStash, Detail: "2 stash entries"},
			}},
			{Name: "other", Skipped: "couldn't read it"},
		},
	}
}

func TestLossLines(t *testing.T) {
	got := refusalScan().LossLines()
	want := []string{
		"myrepo: branch session/abc (checked out at .niwa/worktrees/myrepo-abc): 1 commit not on origin/main",
		"myrepo: 5 modified or staged files: a, b, c and 2 more",
		".niwa/worktrees/myrepo-abc: 2 untracked files: notes.local, seen.txt",
		"myrepo: 2 stash entries",
		"other: couldn't read it",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("LossLines =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestMarkHidden(t *testing.T) {
	s := refusalScan()
	var asked []string
	s.MarkHidden(func(tree string, files []string) ([]string, error) {
		asked = append(asked, tree)
		return []string{"notes.local"}, nil
	})
	if want := []string{filepath.Join("/ws/alpha", ".niwa/worktrees/myrepo-abc")}; !reflect.DeepEqual(asked, want) {
		t.Errorf("asked about %q, want only the untracked finding's tree %q", asked, want)
	}
	if !s.HasHidden() {
		t.Fatal("HasHidden is false after marking")
	}
	lines := s.LossLines()
	if want := ".niwa/worktrees/myrepo-abc: 2 untracked files: notes.local, seen.txt; 1 of them hidden from your git status, ignored only by your own ignore file: notes.local"; lines[2] != want {
		t.Errorf("untracked line = %q, want %q", lines[2], want)
	}
	if got, want := s.HiddenLines(), []string{".niwa/worktrees/myrepo-abc: notes.local"}; !reflect.DeepEqual(got, want) {
		t.Errorf("HiddenLines = %q, want %q", got, want)
	}
	if len(lines) != len(refusalScan().LossLines()) {
		t.Error("marking changed how many findings there are")
	}
}

func TestMarkHidden_ErrorMarksNothing(t *testing.T) {
	s := refusalScan()
	s.MarkHidden(func(string, []string) ([]string, error) {
		return []string{"notes.local"}, errors.New("no git")
	})
	if s.HasHidden() {
		t.Error("an unanswered question marked files hidden")
	}
}

// A lookup that fails is recorded on its finding, and named per working
// tree with why, on one line.
func TestMarkHidden_ErrorIsReported(t *testing.T) {
	s := refusalScan()
	s.MarkHidden(func(string, []string) ([]string, error) {
		return nil, errors.New("fatal: bad config line 1\n\tin file \x1b[31mx")
	})
	if !s.HasHiddenUnchecked() {
		t.Fatal("HasHiddenUnchecked is false after a failed lookup")
	}
	lines := s.LossLines()
	if want := ".niwa/worktrees/myrepo-abc: 2 untracked files: notes.local, seen.txt; couldn't check which of them only your own ignore file hides"; lines[2] != want {
		t.Errorf("untracked line = %q, want %q", lines[2], want)
	}
	if got, want := s.HiddenUncheckedLines(), []string{".niwa/worktrees/myrepo-abc: fatal: bad config line 1 in file [31mx"}; !reflect.DeepEqual(got, want) {
		t.Errorf("HiddenUncheckedLines = %q, want %q", got, want)
	}

	// Asked again and answered, the finding is no longer unchecked.
	s.MarkHidden(func(string, []string) ([]string, error) { return nil, nil })
	if s.HasHiddenUnchecked() {
		t.Error("a lookup that later answered is still reported unchecked")
	}
}

func TestStashEntries(t *testing.T) {
	if got := stashEntries(1); got != "1 stash entry" {
		t.Errorf("stashEntries(1) = %q", got)
	}
	if got := stashEntries(3); got != "3 stash entries" {
		t.Errorf("stashEntries(3) = %q", got)
	}
}
