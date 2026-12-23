package cli

import (
	"strconv"
	"strings"

	"github.com/tsukumogami/niwa/internal/paste"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/worktree"
)

// pasteWord and pasteCommand write a word of a command a person may paste,
// or say it can't be one (paste.Word, paste.Command). The package is shared
// with sessionattach, which prints a command of its own.
var (
	pasteWord    = paste.Word
	pasteCommand = paste.Command
)

// noCommandNote is what a line says in place of a command one of whose
// words, from a record or a directory name, can't be pasted as it is.
const noCommandNote = "no command is printed, because its name doesn't show as it is in a terminal"

// destroyPasteCommand is `niwa destroy [flags] <name>` for the instance
// directory name, or false when the name can't be pasted as it is. A name
// starting with a dash, which destroy would read as one of its flags, gets
// -- before it. flags are niwa's own fixed words.
func destroyPasteCommand(name string, flags ...string) (string, bool) {
	return instancePasteCommand("niwa destroy", name, flags...)
}

// instancePasteCommand is destroyPasteCommand for command, any niwa command
// that takes an instance's directory name.
func instancePasteCommand(command, name string, flags ...string) (string, bool) {
	q, ok := paste.Word(name)
	if !ok {
		return "", false
	}
	words := append([]string{command}, flags...)
	if strings.HasPrefix(name, "-") {
		words = append(words, "--")
	}
	return strings.Join(append(words, q), " "), true
}

// destroyWay is how a refusal ends that sends a person to `niwa destroy`:
// the command, or, when the name can't be pasted as it is, the subcommand
// and a note that no command is printed.
func destroyWay(name string) string {
	if cmd, ok := destroyPasteCommand(name); ok {
		return cmd
	}
	return "niwa destroy, naming the instance; " + noCommandNote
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
