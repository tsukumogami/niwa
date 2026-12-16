// Package workspace, file refusal.go: names, one line each, what a scan
// counted, so a command that refuses over an instance's work can say what it
// refused over in the refusal itself.
package workspace

import (
	"fmt"
	"path/filepath"
	"strings"
)

// shownFiles is how many paths a line names before it says how many more
// there are.
const shownFiles = 3

// HiddenFunc answers, for the working tree at tree, which of files (relative
// to its root) the person's own `git status` doesn't show. An error leaves
// the files unmarked.
type HiddenFunc func(tree string, files []string) ([]string, error)

// MarkHidden sets Hidden on every untracked finding of s: the files that
// hidden says the person's own status doesn't show. Dirty files are tracked,
// so no ignore rule hides them, and they are never asked about. It changes
// no finding's kind and adds or drops none, so what s counts is the same
// before and after.
func (s *InstanceScan) MarkHidden(hidden HiddenFunc) {
	for i := range s.Repos {
		r := &s.Repos[i]
		for j := range r.Losses {
			l := &r.Losses[j]
			if l.Kind != LossUntracked || len(l.Files) == 0 {
				continue
			}
			rel := l.Path
			if rel == "" {
				rel = r.Name
			}
			got, err := hidden(filepath.Join(s.InstanceDir, rel), l.Files)
			if err != nil {
				continue
			}
			l.Hidden = got
		}
	}
}

// HasHidden reports whether any finding of s names a file the person's own
// status doesn't show.
func (s InstanceScan) HasHidden() bool {
	for _, r := range s.Repos {
		for _, l := range r.Losses {
			if len(l.Hidden) > 0 {
				return true
			}
		}
	}
	return false
}

// HiddenLines names, one line per working tree, the counted files the
// person's own git status doesn't show: where they are, and the first few
// paths with how many more there are.
func (s InstanceScan) HiddenLines() []string {
	var out []string
	for _, r := range s.Repos {
		for _, l := range r.Losses {
			if len(l.Hidden) == 0 {
				continue
			}
			where := r.Name
			if l.Path != "" {
				where = l.Path
			}
			out = append(out, fmt.Sprintf("%s: %s", where, someFiles(l.Hidden)))
		}
	}
	return out
}

// LossLines names every finding of s, one line each: where it is (the
// repository, or the worktree's path inside the instance), and what it is:
// a branch by name with why its commits are at risk, modified or untracked
// files by count with the first few paths, a stash by count. Files only the
// person's own ignore file hides are named again on the same line as such.
// A repository the scan couldn't read is named with the reason.
func (s InstanceScan) LossLines() []string {
	var out []string
	for _, r := range s.Repos {
		if r.Skipped != "" {
			out = append(out, r.Name+": "+r.Skipped)
		}
		for _, l := range r.Losses {
			out = append(out, lossLine(r.Name, l))
		}
	}
	return out
}

func lossLine(repo string, l Loss) string {
	where := repo
	if l.Path != "" && l.Branch == "" {
		where = l.Path
	}
	switch l.Kind {
	case LossWorkingTreeDirty:
		return fmt.Sprintf("%s: %s: %s", where, countFiles(len(l.Files), "modified or staged file"), someFiles(l.Files))
	case LossUntracked:
		line := fmt.Sprintf("%s: %s: %s", where, countFiles(len(l.Files), "untracked file"), someFiles(l.Files))
		if len(l.Hidden) > 0 {
			line += fmt.Sprintf("; %d of them hidden from your git status, ignored only by your own ignore file: %s", len(l.Hidden), someFiles(l.Hidden))
		}
		return line
	case LossStash:
		return fmt.Sprintf("%s: %s", where, l.Detail)
	case LossUnpushedCommits, LossLocalOnlyBranch, LossUnlanded, LossUnverified:
		at := ""
		if l.Path != "" {
			at = " (checked out at " + l.Path + ")"
		}
		return fmt.Sprintf("%s: branch %s%s: %s", where, l.Branch, at, l.Detail)
	case LossDetachedOrphan:
		return fmt.Sprintf("%s: detached HEAD: %s", where, l.Detail)
	case LossScanError:
		if l.Branch != "" {
			return fmt.Sprintf("%s: branch %s couldn't be checked: %s", where, l.Branch, l.Detail)
		}
		return fmt.Sprintf("%s: couldn't be checked: %s", where, l.Detail)
	case LossExternalWorktree:
		return fmt.Sprintf("%s: %s at %s", repo, l.Detail, l.Path)
	}
	return fmt.Sprintf("%s: %s: %s", where, l.Kind, l.Detail)
}

func countFiles(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

// someFiles names the first shownFiles paths and how many more there are.
func someFiles(files []string) string {
	if len(files) <= shownFiles {
		return strings.Join(files, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(files[:shownFiles], ", "), len(files)-shownFiles)
}
