package cli

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/worktree"
)

// pasteWord is s as one word of a command a person may paste into sh, bash
// or zsh, and whether it can be one.
func pasteWord(s string) (string, bool) {
	return s, s != ""
}

// pasteCommand is format with each word in place of a %s, as pasteWord
// writes it, or false when a word can't be pasted as it is. format is fixed
// text niwa writes; only the words come from records and directory names.
func pasteCommand(format string, words ...string) (string, bool) {
	args := make([]any, len(words))
	for i, w := range words {
		q, ok := pasteWord(w)
		if !ok {
			return "", false
		}
		args[i] = q
	}
	return fmt.Sprintf(format, args...), true
}

// pasteHint is what a kept-branch line ends with: lead and the command, or,
// when a word of it can't be pasted as it is, a note that no command is
// printed, with the branch's name in Go's escaped form so a person can still
// tell which branch it is. The name is scrubbed like the rest of the line,
// since it comes from a record.
func pasteHint(lead, branch, format string, words ...string) string {
	if cmd, ok := pasteCommand(format, words...); ok {
		return lead + cmd
	}
	return "; no command is printed, because a name it would hold doesn't show as it is in a terminal; the branch's name, with escapes, is " +
		removal.ScrubEvidence(strconv.QuoteToASCII(branch), 400)
}

// branchHint is the end of the line for a destroy's kept-branch warning: the
// command to delete the branch by hand when the warning asks for that
// (worktree.SessionLifecycleState.BranchByHand), the release command when p
// wrote the warning, or "". Neither command is in the warning itself, so the
// cleaning and cutting the warning goes through never change one.
func branchHint(st worktree.SessionLifecycleState, p *worktreeBranchProver) string {
	if h := st.BranchByHand; h != nil {
		return pasteHint("; to delete it: ", h.Branch, "git -C %s branch -D -- %s", h.RepoPath, h.Branch)
	}
	return p.keptHint(st.BranchWarning)
}

// plainWord reports whether s can stand bare in sh, bash and zsh: letters,
// digits and ._/+@,:- only, and = anywhere but first, where zsh expands it.
func plainWord(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9':
		case strings.IndexByte("._/+@,:-", c) >= 0:
		case c == '=' && i > 0:
		default:
			return false
		}
	}
	return true
}
