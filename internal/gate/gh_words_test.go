package gate

import (
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

// TestGhRunTimeWords: a line on which another command writes text naming
// authority is decided by the bind-root rule when a command word, gh's group
// or subcommand word, or the endpoint of a gh api call that can write is only
// known at run time. A flag's value isn't such a word: the line stays
// unresolved. A substitution is read by itself wherever it stands.
func TestGhRunTimeWords(t *testing.T) {
	const writes = "echo authority > f; "
	dispatched := bound(authority.Autonomous, "bypassPermissions")
	for _, tc := range []struct {
		name, line, rule, reason string
		person                   string // in a session niwa didn't dispatch
	}{
		{"a run-time command name", `"$X" authority "$Y"`, RuleBindRoot, "", VerdictDeny},
		{"a run-time command name beside written text", writes + `"$X" a`, RuleBindRoot, "", VerdictDeny},
		{"a substitution as a flag's value", `gh api -X "$(niwa authority bind-root --session x)" repos/o/r`, RuleBindRoot, "", VerdictDeny},
		{"a substitution joined to a flag", `gh api -iX"$(niwa authority bind-root --session x)" repos/o/r`, RuleBindRoot, "", VerdictDeny},
		{"a run-time group", writes + `gh "$G" view 1`, RuleBindRoot, "", VerdictDeny},
		{"a run-time subcommand", writes + `gh pr "$S" 1`, RuleBindRoot, "", VerdictDeny},
		{"a run-time endpoint", writes + `gh api -X PUT "$E"`, RuleBindRoot, "", VerdictDeny},

		{"a run-time method", writes + `gh api -X "$M" repos/o/r`, RuleUnresolved, "gh-flags", VerdictAsk},
		{"a run-time draft", writes + `gh release edit v1 --draft="$D"`, RuleUnresolved, "gh-flags", VerdictAsk},

		{"a run-time subcommand alone", `gh pr "$S" 1`, RuleUnresolved, "nonliteral-word", VerdictAsk},
		{"a run-time endpoint alone", `gh api -X PUT "$E"`, RuleUnresolved, "nonliteral-word", VerdictAsk},
	} {
		for _, s := range []struct {
			who  string
			b    Binding
			mode Mode
			want string
		}{
			{"not dispatched", notDispatched(false), "default", tc.person},
			{"dispatched", dispatched, "bypassPermissions", VerdictDeny},
		} {
			v := decideCmd(tc.line, Floor(), s.b, s.mode)
			if v.Verdict != s.want || v.Rule != tc.rule || !strings.Contains(v.Reason, tc.reason) {
				t.Errorf("%s, %s: %s by %q (%s), want %s by %q (%s)",
					tc.name, s.who, v.Verdict, v.Rule, v.Reason, s.want, tc.rule, tc.reason)
			}
		}
	}
	// The DELETE of a branch is one step, whatever name gh fills in.
	closer := bound(authority.Autonomous, "bypassPermissions", authority.CloseIssue)
	wantVerdict(t, "a DELETE of a branch gh fills in",
		decideCmd("gh api -X DELETE repos/{owner}/{repo}/git/refs/heads/{branch}", Floor(), closer, "bypassPermissions"), VerdictNone)
	// A group word that isn't on the line may also be one a command rule names.
	v := decideCmd(`gh "$G" view 1`, Floor(), dispatched, "bypassPermissions")
	if v.Verdict != VerdictDeny || v.Rule != RuleUnresolved || !strings.Contains(v.Reason, "unresolved (unknown)") {
		t.Errorf("a run-time group alone: %s by %q (%s)", v.Verdict, v.Rule, v.Reason)
	}
}
