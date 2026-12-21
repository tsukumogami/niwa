package cli

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/worktree"
)

// pasteWord is s as one word of a command a person may paste into sh, bash
// or zsh, and whether it can be one. The words come from session records and
// directory names, so a word is used only when it shows as it is: when
// neither cleaner a kept-branch line goes through (stripControlChars and
// removal.ScrubEvidence) would change it. A word that prints as something
// else, with an invisible character dropped, combining marks cut past the
// cap or a token redacted, could name another branch or path than the one
// niwa means. A plain word (plainWord) is used bare; any other goes in single
// quotes, which the three shells read literally; a single quote inside is
// written as a closing quote, a backslash-escaped quote and an opening quote.
// So shell syntax in a branch name (git allows ; $ | & ` and the rest) is
// only ever text, and a word starting with =, # or ~ is quoted too.
func pasteWord(s string) (string, bool) {
	if s == "" || !utf8.ValidString(s) || stripControlChars(s) != s || removal.ScrubEvidence(s, utf8.RuneCountInString(s)) != s {
		return "", false
	}
	if plainWord(s) {
		return s, true
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'", true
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
// printed, with the branch's name in Go's escaped form (escapedName) so a
// person can still tell which branch it is. The escaped name comes from a
// record too, so it is given only when scrubbing would leave it as it is (no
// token in it, no run of spaces, at most 400 characters); otherwise the note
// says it can't be shown exactly either.
func pasteHint(lead, branch, format string, words ...string) string {
	if cmd, ok := pasteCommand(format, words...); ok {
		return lead + cmd
	}
	const note = "; no command is printed, because a name it would hold doesn't show as it is in a terminal"
	if esc := escapedName(branch); removal.ScrubEvidence(esc, 400) == esc {
		return note + "; the branch's name, with escapes, is " + esc
	}
	return note + ", and the branch's name can't be shown exactly either"
}

// escapedName is s as a double-quoted Go string with only printable ASCII in
// it (strconv.QuoteToASCII), and $, ` and ! escaped as well (\x24, \x60,
// \x21), since a shell expands them inside double quotes. It still reads
// back as s with strconv.Unquote.
func escapedName(s string) string {
	return strings.NewReplacer("$", `\x24`, "`", `\x60`, "!", `\x21`).Replace(strconv.QuoteToASCII(s))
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
