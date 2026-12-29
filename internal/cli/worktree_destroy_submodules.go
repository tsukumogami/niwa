package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/tsukumogami/niwa/internal/paste"
	"github.com/tsukumogami/niwa/internal/removal"
	"golang.org/x/sys/unix"
)

// maxPushed is how many refspecs one printed push command holds, and how many
// commits a line names.
const maxPushed = 10

// keptSubmodulesReason is the reason printed when only submodules keep a gone
// worktree.
func keptSubmodulesReason(n int) string {
	if n == 1 {
		return "the removal would delete the repository of one of its submodules, listed below"
	}
	return fmt.Sprintf("the removal would delete the repositories of %d of its submodules, listed below", n)
}

// printKeptSubmodules prints, for each repository that keeps the gone worktree at
// workTree, why it does and the commands that let the same destroy go through, since
// no flag is stronger than --force: the one that pushes what no remote holds, when
// that is all that keeps it, and the one that moves the repository out of what the
// removal deletes. The repository's
// configuration names the folder that is gone, and git doesn't start there unless
// --work-tree names another. A folder this user can't write to can't be moved, so its
// line gives access first.
func printKeptSubmodules(w io.Writer, instanceRoot, workTree string, kept []removal.KeptSubmodule) {
	if len(kept) == 0 {
		return
	}
	taken := map[string]bool{}
	for _, k := range kept {
		fmt.Fprintf(w, "submodule repository %s:\n", shownPath(instanceRoot, k.Path))
		for _, ev := range k.Evidence {
			fmt.Fprintf(w, "  %s\n", removal.ScrubEvidence(ev, 600))
		}
		pushed := false
		if len(k.Push) > 0 {
			specs := k.Push[:min(len(k.Push), maxPushed)]
			words := append([]string{k.Path, k.Path, k.PushTo}, specs...)
			pushed = printGoOn(w, instanceRoot, "to push the commits", "git --git-dir=%s --work-tree=%s push -- %s"+strings.Repeat(" %s", len(specs)), words...)
			if more := len(k.Push) - len(specs); pushed && more > 0 {
				fmt.Fprintf(w, "  %d more to push aren't in that command; after it, run the destroy again to get the next one\n", more)
			}
		}
		if n := len(k.Commits); n > 0 && !pushed {
			shown := k.Commits[:min(n, maxPushed)]
			fmt.Fprintf(w, "  the commits in full: %s", strings.Join(shown, " "))
			if n > len(shown) {
				fmt.Fprintf(w, " and %d more", n-len(shown))
			}
			fmt.Fprintln(w)
		}
		if outer := outerKept(k, kept); outer != "" {
			fmt.Fprintf(w, "  it is inside %s and moves with it\n", shownPath(instanceRoot, outer))
			continue
		}
		lead, format, words := "to put it aside", "mv -- %s %s", []string{k.Path, ""}
		if unix.Access(k.Path, unix.W_OK) != nil {
			lead, format, words = "to get access to it", "chmod -R u+rwX -- %s", words[:1]
		} else {
			words[1] = asidePath(instanceRoot, workTree, k.Path, taken)
		}
		if !printGoOn(w, instanceRoot, lead, format, words...) {
			fmt.Fprintf(w, "  %s, do it by hand: a name in its path can't be shown here; look in %s\n", lead, nearestShown(instanceRoot, k.Path))
		}
	}
	fmt.Fprintln(w, "then run the same command again")
}

// printGoOn prints one command of printKeptSubmodules. A command that holds a path
// niwa can't show as it is, such as one with a name that reads as a token, is given
// to run from the instance's root instead. It returns false, with nothing printed,
// when that doesn't show either.
func printGoOn(w io.Writer, instanceRoot, lead, format string, words ...string) bool {
	cmd, ok := pasteCommand(format, words...)
	if !ok {
		below := make([]string, len(words))
		for i, word := range words {
			below[i] = belowRoot(instanceRoot, word)
		}
		cmd, ok = pasteCommand(format, below...)
		lead += ", from the instance's root folder"
	}
	if ok {
		fmt.Fprintf(w, "  %s: %s\n", lead, cmd)
	}
	return ok
}

// belowRoot is path from the instance's root, or path itself when it isn't below that.
func belowRoot(instanceRoot, path string) string {
	if rel, ok := strings.CutPrefix(path, instanceRoot+string(filepath.Separator)); ok {
		return rel
	}
	return path
}

// shownPath is path as a message names it, from the instance's root when it doesn't
// show as it is.
func shownPath(instanceRoot, path string) string {
	if shown := removal.ScrubEvidence(path, 1000); shown == path {
		return shown
	}
	return removal.ScrubEvidence(belowRoot(instanceRoot, path), 1000)
}

// nearestShown is the nearest folder above path that shows as it is.
func nearestShown(instanceRoot, path string) string {
	for dir := filepath.Dir(path); dir != instanceRoot && dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		if word, ok := paste.Word(dir); ok {
			return word
		}
		if word, ok := paste.Word(belowRoot(instanceRoot, dir)); ok {
			return word + ", from the instance's root folder"
		}
	}
	return "the instance's root folder"
}

// outerKept is the outermost other kept repository that k's lies in, or "".
func outerKept(k removal.KeptSubmodule, kept []removal.KeptSubmodule) string {
	outer := ""
	for _, o := range kept {
		if strings.HasPrefix(k.Path, o.Path+string(filepath.Separator)) && (outer == "" || len(o.Path) < len(outer)) {
			outer = o.Path
		}
	}
	return outer
}

// asidePath is a free path at the instance's root for the repository at store,
// where it keeps the instance from being removed. taken holds the ones given.
func asidePath(instanceRoot, workTree, store string, taken map[string]bool) string {
	name := filepath.Base(store)
	if _, below, ok := strings.Cut(belowRoot(instanceRoot, store), "/modules/"); ok {
		name = strings.ReplaceAll(strings.ReplaceAll(below, "/modules/", "/"), "/", "-")
	}
	base := filepath.Join(instanceRoot, filepath.Base(workTree)+"-"+name)
	for n := 1; ; n++ {
		p := base + ".git"
		if n > 1 {
			p = fmt.Sprintf("%s-%d.git", base, n)
		}
		if _, err := os.Lstat(p); os.IsNotExist(err) && !taken[p] {
			taken[p] = true
			return p
		} else if err != nil && !os.IsNotExist(err) {
			return p
		}
	}
}
