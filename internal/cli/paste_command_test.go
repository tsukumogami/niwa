package cli

import (
	"bytes"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/worktree"
)

// pasteRows are record-supplied words and what a pasted command holds for
// each: the word bare, single-quoted, or no command at all ("").
var pasteRows = []struct {
	name, word, want string
}{
	{"plain", "session/abc-1.2_x", "session/abc-1.2_x"},
	{"plain path", "/ws/inst/public/app", "/ws/inst/public/app"},
	{"= inside", "session/a=b", "session/a=b"},
	{"shell syntax", "session/x;y$(z)", "'session/x;y$(z)'"},
	{"pipe, ampersand and backticks", "session/a|b&c`d`", "'session/a|b&c`d`'"},
	{"braces and bang", "session/{a,b}!", "'session/{a,b}!'"},
	{"single quote", "session/it's", `'session/it'\''s'`},
	{"leading =, which zsh expands", "=x", "'=x'"},
	{"leading #, a comment", "#x", "'#x'"},
	{"leading ~, a home directory", "~/r", "'~/r'"},
	{"a space", "/ws/my repo", "'/ws/my repo'"},
	{"non-ASCII that shows as it is", "session/caf\u00e9", "'session/caf\u00e9'"},
	{"30 stacked marks show as they are", "session/e" + strings.Repeat("\u0301", 30), "'session/e" + strings.Repeat("\u0301", 30) + "'"},
	{"250 characters", "session/" + strings.Repeat("a", 242), "session/" + strings.Repeat("a", 242)},
	// Each of these would print as something else.
	{"Hangul filler, dropped", "session/a\u3164b", ""},
	{"variation selector, dropped", "session/a\ufe0fb", ""},
	{"31 stacked marks, one cut", "session/e" + strings.Repeat("\u0301", 31), ""},
	{"escape sequence", "session/a\x1b[2Kb", ""},
	{"bidi override", "session/a\u202eb", ""},
	{"token shape, redacted", "session/ghp_" + strings.Repeat("A1b2", 6), ""},
	{"secret pair, redacted", "session/token=abc", ""},
	{"double space, collapsed", "/ws/a  b", ""},
	{"invalid UTF-8", "session/a\xffb", ""},
	{"empty", "", ""},
}

func TestPasteWord(t *testing.T) {
	for _, r := range pasteRows {
		t.Run(r.name, func(t *testing.T) {
			got, ok := pasteWord(r.word)
			if r.want == "" {
				if ok {
					t.Errorf("pasteWord(%q) = %q, want no word: it doesn't show as it is", r.word, got)
				}
				return
			}
			if !ok || got != r.want {
				t.Errorf("pasteWord(%q) = %q, %v, want %q", r.word, got, ok, r.want)
			}
		})
	}
}

// Every kept-branch line ends with a command that names exactly the
// record's branch and clone, or with no command and the branch's name
// escaped. The three printers and both commands are checked for each word,
// as the branch and as the clone's path.
func TestKeptBranchLinesPasteExactlyOrNotAtAll(t *testing.T) {
	for _, r := range pasteRows {
		if r.word == "" {
			continue
		}
		for _, as := range []string{"branch", "clone"} {
			t.Run(r.name+"/"+as, func(t *testing.T) {
				branch, clone := "session/ok", "/ws/inst/app"
				wantBranch, wantClone := branch, clone
				if as == "branch" {
					branch, wantBranch = r.word, r.want
				} else {
					clone, wantClone = r.word, r.want
				}
				byHand := worktree.SessionLifecycleState{
					BranchWarning: "branch " + branch + " was not deleted: nothing was asked to show its commits are merged; review it and delete it by hand",
					BranchByHand:  &worktree.BranchByHand{RepoPath: clone, Branch: branch},
				}
				byHand.BranchName = branch
				p := &worktreeBranchProver{instanceRoot: "/ws/inst"}
				p.keptWarning = "branch " + branch + " was not deleted: no pull request. If a merged pull request holds its commits, release the branch"
				p.keptWords, p.keptPR = []string{"inst", clone, branch}, "7"
				released := byHand
				released.BranchWarning, released.BranchByHand = p.keptWarning, nil

				for _, c := range []struct {
					what string
					st   worktree.SessionLifecycleState
					cmd  string
				}{
					{"by hand", byHand, "git -C " + wantClone + " branch -D -- " + wantBranch},
					{"release", released, "`niwa release add inst --repo " + wantClone + " --branch " + wantBranch + " --pr 7`"},
				} {
					hint := branchHint(c.st, p)
					var warn, kept bytes.Buffer
					printBranchWarning(&warn, c.st.BranchWarning, hint)
					printKeptBranch(&kept, c.st, c.st.BranchWarning, hint)
					rolled := rolledBackError(errors.New("boom"), c.st.BranchWarning, hint).Error()
					for printer, line := range map[string]string{"printBranchWarning": warn.String(), "printKeptBranch": kept.String(), "rolledBackError": rolled} {
						if wantBranch == "" || wantClone == "" {
							if strings.Contains(line, "branch -D") || strings.Contains(line, "niwa release add") {
								t.Errorf("%s %s: %q prints a command for a word that doesn't show as it is", printer, c.what, line)
							}
							esc := strconv.QuoteToASCII(branch)
							if !strings.Contains(line, "no command is printed") || (!strings.Contains(line, "with escapes, is "+esc) && !strings.Contains(line, "can't be shown exactly")) {
								t.Errorf("%s %s: %q, want the note and the branch's name escaped as %s", printer, c.what, line, esc)
							}
							continue
						}
						if !strings.Contains(line, c.cmd) {
							t.Errorf("%s %s: %q, want it to hold the command %s", printer, c.what, line, c.cmd)
						}
					}
				}
			})
		}
	}
}

// A warning the destroy wrote itself, such as a proof past its deadline,
// names no command, even when the prover recorded one.
func TestKeptHintOnlyForTheProversOwnWarning(t *testing.T) {
	p := &worktreeBranchProver{keptWarning: "branch b was not deleted: x", keptWords: []string{"inst", "app", "b"}, keptPR: "7"}
	st := worktree.SessionLifecycleState{BranchWarning: "branch b was not deleted: the proof that its commits are merged didn't finish within 30s"}
	if got := branchHint(st, p); got != "" {
		t.Errorf("branchHint = %q, want none for a warning the prover didn't write", got)
	}
	if got := branchHint(worktree.SessionLifecycleState{BranchWarning: "branch b was not deleted: x"}, nil); got != "" {
		t.Errorf("branchHint with no prover = %q, want none", got)
	}
}
