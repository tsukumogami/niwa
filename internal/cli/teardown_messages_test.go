package cli

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// teardownMessageSources is every source file whose messages a caller of
// stop, cleanup, retire, destroy, reap, the removal pass, resume or retask
// reads: their refusals, warnings and hints. The job-directory vet and the
// reason table are included, since their text reaches those refusals.
var teardownMessageSources = []string{
	"cleanup.go",
	"cleanup_aside.go",
	"cleanup_blockers.go",
	"destroy.go",
	"destroy_preflight.go",
	"destroy_refusal.go",
	"destroy_session.go",
	"pass_act.go",
	"pass_marked.go",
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
	"../launchplan/env.go",
	"../launchplan/environment.go",
	"../launchplan/permission.go",
	"../launchplan/plugins.go",
	"../launchplan/profile.go",
	"../launchplan/record.go",
	"../launchplan/settings.go",
	"../launchplan/start_dir_hooks.go",
	"../launchplan/start_dir_trust.go",
	"../launchplan/transcript.go",
	"../removal/claude.go",
	"../removalpass/cleanup.go",
	"../removalpass/destroy.go",
	"../removalpass/destroy_preflight.go",
	"../removalpass/destroy_session.go",
	"../removalpass/destroy_worktrees.go",
	"../removalpass/pass.go",
	"../removalpass/pass_act.go",
	"../removalpass/pass_jobdirs.go",
	"../removalpass/pass_marked.go",
	"../removalpass/pass_over.go",
	"../removalpass/pass_trim.go",
	"../removalpass/pass_unit.go",
	"../removalpass/reap.go",
	"../removalpass/resumed_session.go",
	"../removalpass/verdict_ask.go",
	"../sessionlist/state.go",
	"../clidoc/reasons.go",
}

// teardownWordsAllowed is the string literals on those paths that may hold
// a Claude Code command's name because no reader is told to run it: a
// machine word written to the removal ledger, which stored ledgers still
// carry.
var teardownWordsAllowed = map[string]bool{
	"claude rm": true, // removalpass.MarkStepClaudeRm, the ledger's step word
}

// No refusal, warning or hint on the teardown paths names a claude command
// as the way out: a manager removes its own workers with niwa commands, and
// the gate asks before any claude call. Every string literal in the files
// above is checked, apart from the long help of a cobra command, which
// describes the claude calls niwa makes itself, and the allowed machine
// words. A message that has to talk about one of those calls names it as
// Claude Code's stop, removal or listing instead.
func TestTeardownMessagesNameNoClaudeCommand(t *testing.T) {
	checkNoClaudeCommand(t, teardownMessageSources, teardownWordsAllowed)
}

// watchDispatchMessageSources is every source file whose messages a caller
// of niwa watch, or of niwa dispatch, reads.
var watchDispatchMessageSources = []string{
	"dispatch.go",
	"dispatch_reentry.go",
	"watch.go",
	"watch_authority.go",
	"watch_continue.go",
	"watch_decide.go",
	"watch_discard.go",
	"watch_discard_edited.go",
	"watch_discard_one.go",
	"watch_discard_sessions.go",
	"watch_discard_settle.go",
	"watch_discard_unrecorded.go",
	"watch_document_plugin.go",
	"watch_documents.go",
	"watch_draft.go",
	"watch_guard.go",
	"watch_launch_refused.go",
	"watch_notice.go",
	"watch_open.go",
	"watch_pause.go",
	"watch_review_source.go",
	"watch_schedule.go",
	"watch_scheduled.go",
	"watch_staged.go",
	"../launchplan/attributes.go",
	"../launchplan/env.go",
	"../launchplan/environment.go",
	"../launchplan/model.go",
	"../launchplan/permission.go",
	"../launchplan/plugins.go",
	"../launchplan/profile.go",
	"../launchplan/settings.go",
	"../provision/name.go",
	"../removalpass/dispatch.go",
	"../removalpass/gone_review.go",
	"../removalpass/open_hold.go",
	"../removalpass/settle_session.go",
	"../shellword/token.go",
}

// No refusal, warning or hint niwa watch or niwa dispatch prints names a
// claude command either, by the same check.
func TestWatchAndDispatchMessagesNameNoClaudeCommand(t *testing.T) {
	checkNoClaudeCommand(t, watchDispatchMessageSources, nil)
}

// The hints a Claude dispatch prints point at niwa for what niwa can do: the
// last message and a stop. Attaching, which niwa has no command for, is the
// one Claude Code line left.
func TestDispatchHintsNameNiwaCommands(t *testing.T) {
	lines := reentryHints(claudeLaunchSpec(), "a1b2c3d4", t.TempDir())
	text := strings.Join(lines, "\n")
	for _, want := range []string{"niwa sessions a1b2c3d4 --last-message", "niwa stop a1b2c3d4"} {
		if !slices.Contains(lines, want) {
			t.Errorf("reentryHints = %q, want the line %q", lines, want)
		}
	}
	for _, m := range claudeCommandWords.FindAllString(text, -1) {
		if m != "claude attach" {
			t.Errorf("reentryHints = %q, names %q", lines, m)
		}
	}
}

// checkNoClaudeCommand fails for every string literal in sources that names
// a claude command, apart from cobra long help and the allowed words.
// helpAdviceWords is what long help may not hold: a place the reader is sent
// to act in Claude Code's agent listing, which niwa names as Claude Code's
// agent view instead.
var helpAdviceWords = regexp.MustCompile(`\bin claude agents\b`)

func checkNoClaudeCommand(t *testing.T, sources []string, allowed map[string]bool) {
	t.Helper()
	fset := token.NewFileSet()
	for _, name := range sources {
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
			if !ok || lit.Kind != token.STRING {
				return true
			}
			s, err := strconv.Unquote(lit.Value)
			if err != nil {
				s = lit.Value
			}
			if help[lit] {
				// Long help may describe the claude calls niwa makes, but
				// sending the reader to act in the agent listing is advice.
				if m := helpAdviceWords.FindString(s); m != "" {
					t.Errorf("%s: long help sends the reader to %q: %s", fset.Position(lit.Pos()), m, strings.TrimSpace(s))
				}
				return true
			}
			if allowed[s] {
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
