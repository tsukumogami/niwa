package cli

import (
	"errors"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/worktree"
)

// stripControlChars removes what watch's cleaner removes: every control
// character, the bidi marks and zero-width characters (U+061C, U+2060 and
// U+180E among them), the line and paragraph separators, and each escape
// sequence whole, not just its ESC byte (#1489).
func TestStripControlCharsRemovesWholeSequences(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"a\u061cb", "ab"},
		{"a\u2060b", "ab"},
		{"a\u180eb", "ab"},
		{"a\u202eb\u2066c", "abc"},
		{"a\u2028b\u2029c", "abc"},
		{"a\tb\nc\rd", "abcd"},
		{"x\x1b[31mred\x1b[0m", "xred"},
		{"x\x1b]8;;https://example.com\x07link\x1b]8;;\x07", "xlink"},
		{"x\x1b]0;title\x1b\\y", "xy"},
		{"x\u009b2Jy", "xy"},
		{"x\x1b]8;;no terminator", "x8;;no terminator"},
		{"x\xffy", "x\ufffdy"},
		{"x\u00ady", "xy"},
		{"session/feature-1", "session/feature-1"},
		{"naïve café", "naïve café"},
	} {
		if got := stripControlChars(c.in); got != c.want {
			t.Errorf("stripControlChars(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// A rolled-back worktree create carries DestroySession's kept-branch warning
// into its error, which root.go prints as it is. The branch name and path in
// it come from a record, so the warning is cleaned first (#1489). Cleaning
// changes this name, so the line prints no command that would delete the
// branch session/ab instead: it gives the name escaped (#1603).
func TestRolledBackErrorCleansTheBranchWarning(t *testing.T) {
	base := errors.New("niwa: error: installing content into worktree s1: boom")
	branch := "session/a\x1b[2K\u202eb"
	st := worktree.SessionLifecycleState{
		BranchWarning: "branch " + branch + " was not deleted: nothing was asked to show its commits are merged; review it and delete it by hand",
		BranchByHand:  &worktree.BranchByHand{RepoPath: "/r", Branch: branch},
	}
	got := rolledBackError(base, st.BranchWarning, branchHint(st, nil)).Error()
	// The escaped name in the note spells the sequence out as text; the
	// cleaned warning before it holds none of it.
	if strings.ContainsAny(got, "\x1b\u202e") || strings.Contains(strings.Split(got, "; no command")[0], "[2K") {
		t.Errorf("rolledBackError = %q, want the warning cleaned", got)
	}
	if !strings.Contains(got, "branch session/ab was not deleted") {
		t.Errorf("rolledBackError = %q, want the cleaned warning kept", got)
	}
	if strings.Contains(got, "branch -D") || !strings.Contains(got, `"session/a\x1b[2K\u202eb"`) {
		t.Errorf("rolledBackError = %q, want no command and the name escaped", got)
	}
	st.BranchWarning = "branch session/x was not deleted: nothing was asked to show its commits are merged; review it and delete it by hand"
	st.BranchByHand.Branch = "session/x"
	if got := rolledBackError(base, st.BranchWarning, branchHint(st, nil)).Error(); !strings.HasSuffix(got, "; to delete it: git -C /r branch -D -- session/x)") {
		t.Errorf("rolledBackError = %q, want the command last", got)
	}
	if got := rolledBackError(base, "", "").Error(); !strings.HasSuffix(got, "(the partially created worktree was rolled back)") {
		t.Errorf("rolledBackError with no warning = %q", got)
	}
}
