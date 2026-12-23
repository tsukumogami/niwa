package removal

import "strings"

// A repository's .git entry in any letter case.
//
// Git always writes .git, but on a disk that ignores letter case it also
// opens an entry stored as .GIT or .Git, so a repository whose entry was
// renamed that way still works there. On a disk that tells the cases apart
// git doesn't see such an entry at all. Every walk in this package sorts an
// entry through gitEntryOf, by the name its directory listing returns: a
// stat or an open of a path ending in .git would find .GIT too on a
// case-insensitive disk, and so sort a variant as the exact name. The clone
// listing that finishes interrupted worktree removals (cloneDirs) isn't such
// a walk and does look .git up: see TestCloneDirsStopsAtATopLevelClone.
//
// The exact name is judged as it always was. A variant is never judged as a
// repository: whether git uses it depends on the disk, and judging it as one
// could let go of what niwa keeps today (a clone whose .GIT directory is
// found by its structure is held for a work tree the walk can't place, and
// a .GIT directory nested in a clone is untracked work in it). So a variant
// keeps the unit, with a reason that names it and says what clears it, and
// every walk that removes or classes files stops at it as it does at .git.

// gitEntryKind is what gitEntryOf makes of a directory entry's name.
type gitEntryKind int

const (
	// notGitEntry is any name other than .git in some letter case.
	notGitEntry gitEntryKind = iota
	// gitEntryExact is .git spelled exactly.
	gitEntryExact
	// gitEntryVariant is .git in another letter case, such as .GIT.
	gitEntryVariant
)

// gitEntryOf sorts name, an entry's name as its directory listing returns
// it, into .git, a case variant of it, or neither.
func gitEntryOf(name string) gitEntryKind {
	switch {
	case name == ".git":
		return gitEntryExact
	case len(name) == len(".git") && strings.EqualFold(name, ".git"):
		return gitEntryVariant
	}
	return notGitEntry
}

// isGitEntry reports whether name is .git in any letter case.
func isGitEntry(name string) bool { return gitEntryOf(name) != notGitEntry }

// gitVariantReason is the keep reason for a .git entry in another letter
// case at label.
func gitVariantReason(label string) string {
	return "git entry not spelled .git: " + label + " (rename it to .git, or remove it if it isn't a repository)"
}
