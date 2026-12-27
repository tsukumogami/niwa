package cli

import (
	"fmt"
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"

	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// waivedItem is one item of waived with all it is for. The record's evidence
// names only the first few names and is scrubbed of what may be a secret,
// which an ordinary long name can look like. The list a person confirms needs
// every name as it is.
type waivedItem struct {
	release.Waived
	// what says what the item is. When it names nothing itself (nameless),
	// an item whose names were all shown needn't be shown again.
	what     string
	nameless bool
	// listed are the refs, stashes and commits, and paths the files, as a
	// check's paths name them.
	listed []removal.Listed
	paths  []string
}

// checkItem is the item of the rule's check c.
func checkItem(w release.Waived, c removal.Check) waivedItem {
	switch {
	case c.What == "":
		return waivedItem{Waived: w, what: removal.ScrubEvidence(c.Evidence, math.MaxInt), paths: c.Paths}
	case c.Listed != nil:
		return waivedItem{Waived: w, what: c.What, nameless: true, listed: c.Listed}
	}
	return waivedItem{Waived: w, what: c.What, nameless: true, paths: c.Paths}
}

// lossItem is the item of the scan's loss l in repo; line is the loss as a
// refusal words it.
func lossItem(w release.Waived, repo string, l workspace.Loss, line string) waivedItem {
	it := waivedItem{Waived: w, nameless: true}
	where := repo
	if l.Path != "" && l.Branch == "" {
		where = l.Path
	}
	clone := filepath.ToSlash(repo)
	switch l.Kind {
	case workspace.LossWorkingTreeDirty, workspace.LossUntracked:
		it.what = where + ": modified or staged files"
		if l.Kind == workspace.LossUntracked {
			it.what = where + ": untracked files"
		}
		it.paths = under(where, l.Files)
		return it
	case workspace.LossStash:
		// The rule's check of the same repository lists each stash.
		it.what = where + ": stashes"
		it.listed = []removal.Listed{{Key: removal.StashKey(clone, "stash@{0}"), Text: l.Detail}}
		return it
	case workspace.LossDetachedOrphan:
		it.what = where + ": detached HEAD: " + l.Detail
	case workspace.LossUnpushedCommits, workspace.LossLocalOnlyBranch, workspace.LossUnlanded:
		it.what = where + ": " + l.Detail
		it.listed = []removal.Listed{{Key: removal.RefKey(clone, "refs/heads/"+l.Branch), Text: "branch " + l.Branch}}
	default:
		return waivedItem{Waived: w, what: line}
	}
	for _, c := range l.Commits {
		it.listed = append(it.listed, removal.Listed{Key: removal.CommitKey(c.ID), Text: removal.CommitText(c.ID, c.Subject)})
	}
	return it
}

// worktreeItem is the item of the finding line about the worktree at name,
// whose status listed entries, each "<kind> <path>".
func worktreeItem(w release.Waived, name, line string, entries []string) waivedItem {
	if len(entries) == 0 {
		return waivedItem{Waived: w, what: line}
	}
	var files []string
	for _, en := range entries {
		_, file, _ := strings.Cut(en, " ")
		files = append(files, file)
	}
	return waivedItem{Waived: w, what: name + ": the worktree has changes", nameless: true, paths: under(name, files)}
}

// under is files, each relative to dir, relative to the instance.
func under(dir string, files []string) []string {
	var out []string
	for _, f := range files {
		out = append(out, filepath.ToSlash(filepath.Join(dir, f)))
	}
	return out
}

// lines is the work --discard-unpushed lets go, for the prompt: every commit,
// ref, stash and file, each once, under the check that found it first, and
// last, so that it stays in sight above the code, how many of each there are.
func (s *cleanupSeen) lines() string {
	if s == nil || len(s.waived) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "With --%s this goes too, and can't be brought back. What niwa never keeps a session for goes as in any cleanup and isn't listed: git-ignored files, for example, or commits whose changes are on the remote or in another commit:\n", cleanupDiscardUnpushedFlag)
	shown, counts := map[string]bool{}, map[string]int{}
	files := s.files.Paths()
	for _, w := range s.waived {
		var names []string
		show := func(key, text string) {
			if !shown[key] {
				shown[key] = true
				counts[kindOf(key)]++
				names = append(names, terminalText(text))
			}
		}
		for _, l := range w.listed {
			show(l.Key, l.Text)
		}
		for _, p := range w.paths {
			if !w.nameless {
				if !strings.Contains(w.what, p) {
					names = append(names, terminalText(p))
				}
				continue
			}
			for _, f := range removal.FilesUnder(files, s.abs(p)) {
				show("file:"+f, s.name(f))
			}
		}
		if w.nameless && len(names) == 0 {
			continue
		}
		if !w.nameless {
			counts["other item"]++
		}
		fmt.Fprintf(&b, "  %s check: %s\n", w.Check, terminalText(w.what))
		for _, n := range names {
			b.WriteString("    " + n + "\n")
		}
	}
	var in []string
	for _, k := range listedKinds {
		switch n := counts[k.one]; n {
		case 0:
		case 1:
			in = append(in, "1 "+k.one)
		default:
			in = append(in, fmt.Sprintf("%d %s", n, k.many))
		}
	}
	fmt.Fprintf(&b, "In all this deletes %s. Every one is listed above: scroll up to read them. Anything but the code removes nothing.\n", strings.Join(in, ", "))
	return b.String()
}

// listedKinds are the kinds the prompt counts, in the order it names them.
var listedKinds = []struct{ one, many string }{
	{"branch", "branches"}, {"tag", "tags"}, {"other ref", "other refs"}, {"detached HEAD", "detached HEADs"},
	{"stash", "stashes"}, {"commit", "commits"}, {"file", "files"}, {"other item", "other items"},
}

// kindOf is the kind of what key, a removal.Listed's or a file's, stands for.
func kindOf(key string) string {
	kind, name, _ := strings.Cut(key, ":")
	switch kind {
	case "ref":
		_, name, _ = strings.Cut(name, ":refs/")
		if strings.HasPrefix(name, "heads/") {
			return "branch"
		}
		if strings.HasPrefix(name, "tags/") {
			return "tag"
		}
		return "other ref"
	case "head":
		return "detached HEAD"
	case "stash", "commit":
		return kind
	}
	return "file"
}

// abs is where the path p of a check is.
func (s *cleanupSeen) abs(p string) string {
	if rel, ok := strings.CutPrefix(p, removalpass.JobPathPrefix); ok && len(s.jobDirs) > 0 {
		return filepath.Join(s.jobDirs[0], filepath.FromSlash(rel))
	}
	return filepath.Join(s.dir, filepath.FromSlash(p))
}

// name is the file at path as the prompt names it: relative to the instance,
// or in full in the job directory.
func (s *cleanupSeen) name(path string) string {
	if rel, err := filepath.Rel(s.dir, path); err == nil && filepath.IsLocal(rel) {
		return rel
	}
	return path
}

// terminalText is s as it is, or quoted when it holds anything that could
// move the cursor, hide or reorder text.
func terminalText(s string) string {
	if strings.ContainsFunc(s, func(r rune) bool { return !unicode.IsPrint(r) || r == unicode.ReplacementChar }) {
		return strconv.Quote(s)
	}
	return s
}
