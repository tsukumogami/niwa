// Package workspace, file refusal.go: names, one line each, what a scan
// counted, so a command that refuses over an instance's work can say what it
// refused over in the refusal itself.
package workspace

import (
	"fmt"
	"path/filepath"
	"strings"
	"unicode"
)

// shownFiles is how many paths a line names before it says how many more
// there are.
const shownFiles = 3

// HiddenFunc answers, for the working tree at tree, which of files (relative
// to its root) the person's own `git status` doesn't show. An error leaves
// the files unmarked, and says why the answer couldn't be read.
type HiddenFunc func(tree string, files []string) ([]string, error)

// MarkHidden sets Hidden on every untracked finding of s: the files that
// hidden says the person's own status doesn't show. When hidden can't
// answer, the finding's HiddenUnchecked says why instead, so a listing with
// no hidden files never reads as one where nothing was hidden. Dirty files
// are tracked, so no ignore rule hides them, and they are never asked
// about. It changes no finding's kind and adds or drops none, so what s
// counts is the same before and after.
func (s *InstanceScan) MarkHidden(hidden HiddenFunc) {
	for i := range s.Repos {
		r := &s.Repos[i]
		for j := range r.Losses {
			l := &r.Losses[j]
			if l.Kind != LossUntracked || len(l.Files) == 0 || l.Unseen {
				continue
			}
			rel := l.Path
			if rel == "" {
				rel = r.Name
			}
			got, err := hidden(filepath.Join(s.InstanceDir, rel), l.Files)
			if err != nil {
				l.Hidden = nil
				l.HiddenUnchecked = uncheckedReason(err)
				continue
			}
			l.Hidden = got
			l.HiddenUnchecked = ""
		}
	}
}

// uncheckedReason is err on one line, with every run of whitespace, line
// breaks and other control characters among it, made one space, so a reason
// git wrote can't break the listing it goes into.
func uncheckedReason(err error) string {
	f := strings.FieldsFunc(err.Error(), func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	})
	if len(f) == 0 {
		return "no reason given"
	}
	return strings.Join(f, " ")
}

// HiddenUncheckedLines names, one line per working tree, where the check of
// which counted files the person's own ignore file hides couldn't run, and
// why.
func (s InstanceScan) HiddenUncheckedLines() []string {
	var out []string
	for _, r := range s.Repos {
		for _, l := range r.Losses {
			if l.HiddenUnchecked == "" {
				continue
			}
			out = append(out, fmt.Sprintf("%s: %s", lossWhere(r.Name, l), l.HiddenUnchecked))
		}
	}
	return out
}

// lossWhere is where an untracked finding is: the worktree's path inside
// the instance, or the repository.
func lossWhere(repo string, l Loss) string {
	if l.Path != "" {
		return l.Path
	}
	return repo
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
			out = append(out, fmt.Sprintf("%s: %s", lossWhere(r.Name, l), someFiles(l.Hidden)))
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

// CouldNotCheck reports whether a loss of this kind is a check that couldn't
// run rather than something the scan found: a branch niwa couldn't place
// (unverified) and a part of a repository it couldn't read (scan-error).
func (k LossKind) CouldNotCheck() bool {
	return k == LossUnverified || k == LossScanError
}

// Split divides the scan's findings in two: held is what the scan found, and
// failed is what it couldn't check: the branches it couldn't place and the
// repositories it skipped because it couldn't read them. Each keeps the
// repository order and the repository's name.
func (s InstanceScan) Split() (held, failed InstanceScan) {
	held, failed = s, s
	held.Repos, failed.Repos = nil, nil
	for _, r := range s.Repos {
		h, f := r, r
		// A repository the scan skipped is one it couldn't read: a check
		// that couldn't run.
		h.Skipped, f.Losses, h.Losses = "", nil, nil
		for _, l := range r.Losses {
			if l.Kind.CouldNotCheck() {
				f.Losses = append(f.Losses, l)
			} else {
				h.Losses = append(h.Losses, l)
			}
		}
		if h.HasLoss() {
			held.Repos = append(held.Repos, h)
		}
		if f.HasLoss() {
			failed.Repos = append(failed.Repos, f)
		}
	}
	return held, failed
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
		if l.Unseen {
			return fmt.Sprintf("%s: %s", where, l.Detail)
		}
		line := fmt.Sprintf("%s: %s: %s", where, countFiles(len(l.Files), "untracked file"), someFiles(l.Files))
		if len(l.Hidden) > 0 {
			line += fmt.Sprintf("; %d of them hidden from your git status, ignored only by your own ignore file: %s", len(l.Hidden), someFiles(l.Hidden))
		}
		if l.HiddenUnchecked != "" {
			line += "; couldn't check which of them only your own ignore file hides"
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

// stashEntries is how a stash finding counts its entries.
func stashEntries(n int) string {
	if n == 1 {
		return "1 stash entry"
	}
	return fmt.Sprintf("%d stash entries", n)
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
