package cli

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// claudeCommandWords matches a Claude Code command a message could send a
// reader to run.
var claudeCommandWords = regexp.MustCompile(`claude (rm|stop|attach|logs|agents)\b`)

// teardownMessageSources is every source file whose messages a caller of
// stop, cleanup, retire, destroy, reap, the removal pass, resume or retask
// reads: their refusals, warnings and hints. The job-directory vet and the
// reason table are included, since their text reaches those refusals.
var teardownMessageSources = []string{
	"cleanup.go",
	"cleanup_aside.go",
	"destroy.go",
	"destroy_preflight.go",
	"destroy_refusal.go",
	"destroy_session.go",
	"destroy_worktrees.go",
	"pass_act.go",
	"pass_marked.go",
	"pass_over.go",
	"pass_trim.go",
	"pass_unit.go",
	"reap.go",
	"reap_worktrees.go",
	"resume.go",
	"resumed_session.go",
	"retask.go",
	"retask_decline.go",
	"retask_deliver.go",
	"retask_guard.go",
	"retask_hold.go",
	"retask_notice.go",
	"retask_worktree.go",
	"retire.go",
	"stop.go",
	"../removal/claude.go",
	"../clidoc/reasons.go",
}

// teardownWordsAllowed is the string literals on those paths that may hold
// a Claude Code command's name because no reader is told to run it: a
// machine word written to the removal ledger, which stored ledgers still
// carry.
var teardownWordsAllowed = map[string]bool{
	"claude rm": true, // markStepClaudeRm, the ledger's step word
}

// No refusal, warning or hint on the teardown paths names a claude command
// as the way out: a manager removes its own workers with niwa commands, and
// the gate asks before any claude call. Every string literal in the files
// above is checked, apart from the long help of a cobra command, which
// describes the claude calls niwa makes itself, and the allowed machine
// words. A message that has to talk about one of those calls names it as
// Claude Code's stop, removal or listing instead.
func TestTeardownMessagesNameNoClaudeCommand(t *testing.T) {
	fset := token.NewFileSet()
	for _, name := range teardownMessageSources {
		f, err := parser.ParseFile(fset, filepath.FromSlash(name), nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		help := map[ast.Node]bool{}
		ast.Inspect(f, func(n ast.Node) bool {
			kv, ok := n.(*ast.KeyValueExpr)
			if !ok {
				return true
			}
			if id, ok := kv.Key.(*ast.Ident); ok && id.Name == "Long" {
				ast.Inspect(kv.Value, func(m ast.Node) bool {
					if m != nil {
						help[m] = true
					}
					return true
				})
			}
			return true
		})
		ast.Inspect(f, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING || help[lit] {
				return true
			}
			s, err := strconv.Unquote(lit.Value)
			if err != nil {
				s = lit.Value
			}
			if teardownWordsAllowed[s] {
				return true
			}
			if m := claudeCommandWords.FindString(s); m != "" {
				t.Errorf("%s: a message names %q: %s", fset.Position(lit.Pos()), m, strings.TrimSpace(s))
			}
			return true
		})
	}
}

// Where a teardown message suggests listing sessions, it names niwa
// sessions.
func TestTeardownMessagesListWithNiwaSessions(t *testing.T) {
	fset := token.NewFileSet()
	listing := regexp.MustCompile(`(?i)\b(check|list|look at|see) (niwa list|the sessions|its sessions|the listing)\b`)
	for _, name := range teardownMessageSources {
		f, err := parser.ParseFile(fset, filepath.FromSlash(name), nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			s, _ := strconv.Unquote(lit.Value)
			if m := listing.FindString(s); m != "" && !strings.Contains(s, "niwa sessions") {
				t.Errorf("%s: a message suggests listing sessions (%q) without naming niwa sessions: %s", fset.Position(lit.Pos()), m, strings.TrimSpace(s))
			}
			return true
		})
	}
}
