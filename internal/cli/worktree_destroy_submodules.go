package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/tsukumogami/niwa/internal/removal"
)

// maxPushed is how many refspecs one printed push command holds, and how many
// commits a line names.
const maxPushed = 10

// keptSubmodulesReason is the reason on the kept line of a gone worktree whose
// branch would let it go.
func keptSubmodulesReason(n int) string {
	if n == 1 {
		return "the removal would delete the repository of one of its submodules, listed below"
	}
	return fmt.Sprintf("the removal would delete the repositories of %d of its submodules, listed below", n)
}

// printKeptSubmodules names each repository that keeps the gone worktree at
// workTree, and how to go on by hand, since no flag is stronger than --force: the
// command that pushes what no remote holds, and the one that moves the repository
// out of what the removal deletes. The repository's configuration names the folder
// that is gone, and git doesn't start there unless --work-tree names another. A
// folder this user can't write to can't be moved, so its line gives access first.
func printKeptSubmodules(w io.Writer, instanceRoot, workTree string, kept []removal.KeptSubmodule) {
	if len(kept) == 0 {
		return
	}
	taken := map[string]bool{}
	for _, k := range kept {
		fmt.Fprintf(w, "submodule repository %s:\n", removal.ScrubEvidence(k.Path, 1000))
		for _, ev := range k.Evidence {
			fmt.Fprintf(w, "  %s\n", removal.ScrubEvidence(ev, 600))
		}
		pushed := false
		if len(k.Push) > 0 {
			specs := k.Push[:min(len(k.Push), maxPushed)]
			words := append([]string{k.Path, k.Path, k.PushTo}, specs...)
			pushed = printGoOn(w, "to push the commits", "git --git-dir=%s --work-tree=%s push -- %s"+strings.Repeat(" %s", len(specs)), words...)
			if more := len(k.Push) - len(specs); pushed && more > 0 {
				fmt.Fprintf(w, "  %d more to push aren't in that command; the next run of this one names them\n", more)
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
			fmt.Fprintf(w, "  it is inside %s and moves with it\n", removal.ScrubEvidence(outer, 1000))
			continue
		}
		if syscall.Access(k.Path, 2) != nil {
			printGoOn(w, "to have it read and judged", "chmod -R u+rwX -- %s", k.Path)
			continue
		}
		printGoOn(w, "to put it aside", "mv -- %s %s", k.Path, asidePath(instanceRoot, workTree, k.Path, taken))
	}
	fmt.Fprintln(w, "then run the same command again")
}

// printGoOn prints one command of printKeptSubmodules, or says why there is none
// and returns false.
func printGoOn(w io.Writer, lead, format string, words ...string) bool {
	if cmd, ok := pasteCommand(format, words...); ok {
		fmt.Fprintf(w, "  %s: %s\n", lead, cmd)
		return true
	}
	fmt.Fprintf(w, "  %s, do it by hand; no command is printed, because a name it would hold doesn't show as it is in a terminal\n", lead)
	return false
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
	if _, below, ok := strings.Cut(filepath.ToSlash(store), "/modules/"); ok {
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
