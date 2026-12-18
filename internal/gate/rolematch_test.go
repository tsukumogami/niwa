package gate

import (
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/shellops"
)

// roleAskTable is a [gate] table asking for claude and curl, denying only
// what deny lists (the floor's deny list holds curl), and mapping authority
// rules as given.
func roleAskTable(deny []any, grants map[string]any) map[string]any {
	if deny == nil {
		deny = list()
	}
	cmds := table("ask", list("claude", "curl"), "deny", deny)
	if grants != nil {
		cmds["authority"] = grants
	}
	return table("commands", cmds)
}

// withRoles is b holding each "role: entry" as a launch-record role entry.
func withRoles(b Binding, entries ...string) Binding {
	for _, e := range entries {
		role, line, _ := strings.Cut(e, ": ")
		b.RoleCommands = append(b.RoleCommands, authority.RoleCommand{Role: role, Words: strings.Fields(line), Source: authority.SourceLaunchRecord})
	}
	return b
}

func wantRule(t *testing.T, label string, v Verdict, verdict, rule string) {
	t.Helper()
	if v.Verdict != verdict || v.Rule != rule {
		t.Errorf("%s: verdict %q rule %q (reason %q), want %q rule %q", label, v.Verdict, v.Rule, v.Reason, verdict, rule)
	}
}

// A held role entry lets exactly its command line past an ask rule, and
// names the role and the entry; every variant of the line is still asked.
func TestRoleCommandLiftsExactLineOnly(t *testing.T) {
	p, _ := mustPolicy(t, roleAskTable(nil, nil), nil)
	b := withRoles(bound(authority.Autonomous, "default"), "upkeep: claude plugin list")

	v := decideCmd("claude plugin list", p, b, ModeUnknown)
	wantRule(t, "exact line", v, VerdictNone, "role:upkeep")
	if !strings.Contains(v.Reason, "claude plugin list") || !strings.Contains(v.Reason, "upkeep") {
		t.Errorf("exact line: reason %q does not name the role entry", v.Reason)
	}

	for _, line := range []string{
		"claude plugin list --json",
		"claude plugin",
		"claude Plugin list",
		"Claude plugin list",
		"/usr/bin/claude plugin list",
		"./claude plugin list",
		"X=1 claude plugin list",
		"PATH=/tmp claude plugin list",
		"env claude plugin list",
		"command claude plugin list",
		"exec claude plugin list",
		"nice claude plugin list",
		"sh -c 'claude plugin list'",
		"bash -c 'claude plugin list'",
		"eval claude plugin list",
		"claude plugin $X",
		"claude plugin l*",
		"claude plugin list $X",
		"echo list | xargs claude plugin",
		"alias c=claude; c plugin list",
		"claude() { echo; }; claude plugin list",
		"PATH=/tmp; claude plugin list",
		"export PATH=/tmp; claude plugin list",
		"hash -p /tmp/x claude; claude plugin list",
		"source ./x; claude plugin list",
		". ./x; claude plugin list",
		"cd /tmp && claude plugin list",
		"read PATH; claude plugin list",
		"IFS=: read -r PATH; claude plugin list",
		"printf -v PATH /tmp; claude plugin list",
		"mapfile -t PATH < x; claude plugin list",
		"readarray -t PATH < x; claude plugin list",
		"getopts a PATH; claude plugin list",
		"declare -n p=PATH; p=/tmp; claude plugin list",
		"typeset -n p=PATH; p=/tmp; claude plugin list",
		"export {PATH,X}=/tmp; claude plugin list",
		"unset PATH; claude plugin list",
		"declare PATH=/tmp; claude plugin list",
		"local PATH=/tmp; claude plugin list",
		"readonly PATH; claude plugin list",
		"path=(/tmp); claude plugin list",
		"read path; claude plugin list",
		"echo x | while read PATH; do :; done; claude plugin list",
		"let PATH=1; claude plugin list",
		"((PATH=1)); claude plugin list",
		"echo $((PATH=1)); claude plugin list",
		"for ((PATH=1;0;)); do :; done; claude plugin list",
		"a[PATH=1]=x; claude plugin list",
		"[[ $((PATH=1)) ]]; claude plugin list",
		"[[ $((PATH=1)) ]] && claude plugin list",
		": ${PATH=/tmp}; claude plugin list",
		": ${PATH:=/tmp}; claude plugin list",
		"echo ${a[PATH=1]}; claude plugin list",
		"(( path[0]=1 )); claude plugin list",
		"while :; do claude plugin list; ((PATH=1)); done",
		"for x in a b; do claude plugin list; let PATH=1; done",
		"read P\\ATH; claude plugin list",
		"read 'PA'TH; claude plugin list",
		"declare -n p=PA\"TH\"; p=/tmp; claude plugin list",
		"x=PA; read ${x}TH; claude plugin list",
		"read \"$x$y\"; claude plugin list",
		"declare \"${x}TH=1\"; claude plugin list",
		"read $'P\\x41TH'; claude plugin list",
		"read P{,}ATH; claude plugin list",
		"true; claude plugin list",
		"echo hi && claude plugin list",
		"false || claude plugin list",
		"echo | claude plugin list",
		"sleep 1 & claude plugin list",
		"(claude plugin list)",
		"{ claude plugin list; }",
		"if true; then claude plugin list; fi",
		"while true; do claude plugin list; done",
		"f() { claude plugin list; }; f",
		"time claude plugin list",
		"claude plugin list > $(echo out)",
		"claude plugin list <<< $(echo x)",
		"echo $(claude plugin list)",
		"x=1; claude plugin list",
		"claude plugin list && claude mcp list",
		"claude plugin list\r",
		"claude plugin\rlist",
		"\rclaude plugin list",
		"=claude plugin list",
		"=claude plugin list; echo",
	} {
		v := decideCmd(line, p, b, ModeUnknown)
		if v.Verdict == VerdictNone || strings.HasPrefix(v.Rule, RuleRolePrefix) {
			t.Errorf("%s: verdict %q rule %q, want it asked as with no role", line, v.Verdict, v.Rule)
		}
	}
}

// The line's first command lifts when nothing runs before it, whatever
// comes after: later commands are decided on their own.
func TestRoleCommandFirstCommandLifts(t *testing.T) {
	p, _ := mustPolicy(t, roleAskTable(nil, nil), nil)
	b := withRoles(bound(authority.Autonomous, "default"), "upkeep: claude plugin list")
	for _, line := range []string{
		"claude plugin list",
		"claude plugin list; cd /tmp",
		"claude plugin list; echo done",
		"claude plugin list && echo ok",
		"claude plugin list || echo failed",
		"claude plugin list | head",
		"claude plugin list > out.txt",
		"claude plugin list; read PATH",
		"claude plugin list &",
	} {
		wantRule(t, line, decideCmd(line, p, b, ModeUnknown), VerdictNone, "role:upkeep")
	}
}

// Each command of a compound line is decided on its own and the most
// restrictive verdict wins, so a lifted command can't carry another along.
func TestRoleCommandCompoundLine(t *testing.T) {
	b := withRoles(bound(authority.Autonomous, "default"), "upkeep: claude plugin list")
	ask, _ := mustPolicy(t, roleAskTable(nil, nil), nil)
	wantRule(t, "curl ask", decideCmd("claude plugin list && curl x", ask, b, ModeUnknown), VerdictAsk, "command:curl")
	deny, _ := mustPolicy(t, table("commands", table("ask", list("claude"), "deny", list("curl"))), nil)
	wantRule(t, "curl deny", decideCmd("claude plugin list && curl x", deny, b, ModeUnknown), VerdictDeny, "command:curl")
	wantRule(t, "two claude", decideCmd("claude plugin list && claude mcp list", ask, b, ModeUnknown), VerdictAsk, "command:claude")
}

// A role never answers a deny rule, an operation or a session with no such
// role, and a record-unusable session gets no lift.
func TestRoleCommandNeverWidensElsewhere(t *testing.T) {
	p, _ := mustPolicy(t, roleAskTable(list("curl"), nil), nil)
	b := withRoles(bound(authority.Autonomous, "default"), "upkeep: claude plugin list", "upkeep: curl example.com")
	wantRule(t, "deny rule", decideCmd("curl example.com", p, b, ModeUnknown), VerdictDeny, "command:curl")

	plain := bound(authority.Autonomous, "default")
	for _, cmd := range []string{"gh run rerun 123", "gh pr merge 12", "git push origin main --force"} {
		got, want := decideCmd(cmd, p, b, ModeUnknown), decideCmd(cmd, p, plain, ModeUnknown)
		if got.Verdict != want.Verdict || got.Rule != want.Rule || got.Reason != want.Reason {
			t.Errorf("%s: with role %+v, without %+v", cmd, got, want)
		}
	}

	wantRule(t, "no role", decideCmd("claude plugin list", p, plain, ModeUnknown), VerdictAsk, "command:claude")
	other := withRoles(bound(authority.Autonomous, "default", authority.CutRelease), "cut-release: gh release view")
	wantRule(t, "other role", decideCmd("claude plugin list", p, other, ModeUnknown), VerdictAsk, "command:claude")
	wantRule(t, "not dispatched", decideCmd("claude plugin list", p, notDispatched(false), ModeUnknown), VerdictAsk, "command:claude")

	u := unusable(authority.ReasonRecordMalformed)
	u.RoleCommands = b.RoleCommands
	if v := decideCmd("claude plugin list", p, u, ModeUnknown); v.Verdict == VerdictNone {
		t.Errorf("record-unusable: verdict %q rule %q, want no lift", v.Verdict, v.Rule)
	}
}

// A role never answers an authority rule: a session holding a role whose
// entry names the line is decided exactly as one holding no role, asked
// without the authority and allowed with it, and the verdict never names
// the role.
func TestRoleCommandNeverAnswersAuthorityRule(t *testing.T) {
	p, _ := mustPolicy(t, roleAskTable(nil, table("gh pr view", "merge-pr")), nil)
	only := withRoles(bound(authority.Autonomous, "bypassPermissions"), "viewer: gh pr view 1")
	none := bound(authority.Autonomous, "bypassPermissions")
	got, want := decideCmd("gh pr view 1", p, only, "bypassPermissions"), decideCmd("gh pr view 1", p, none, "bypassPermissions")
	if got.Verdict != want.Verdict || got.Verdict == VerdictNone {
		t.Errorf("role only: verdict %q rule %q, want %q as with no role, not none", got.Verdict, got.Rule, want.Verdict)
	}
	if strings.HasPrefix(got.Rule, RuleRolePrefix) {
		t.Errorf("role only: rule %q names a role", got.Rule)
	}
	both := withRoles(bound(authority.Autonomous, "bypassPermissions", authority.MergePR), "viewer: gh pr view 1")
	v := decideCmd("gh pr view 1", p, both, "bypassPermissions")
	if v.Verdict != VerdictNone {
		t.Errorf("role and merge-pr: verdict %q rule %q, want none", v.Verdict, v.Rule)
	}
	if strings.HasPrefix(v.Rule, RuleRolePrefix) {
		t.Errorf("role and merge-pr: rule %q names a role, want the grant", v.Rule)
	}
}

// RoleMatch refuses every form a role entry must not match.
func TestRoleMatch(t *testing.T) {
	entries := []authority.RoleCommand{{Role: "upkeep", Words: []string{"claude", "plugin", "list"}}}
	match := func(line string) bool {
		res := shellops.Classify(line, shellops.Options{Cwd: "/w"})
		for _, c := range res.Commands {
			if _, ok := RoleMatch(c, res.Commands, entries); ok {
				return true
			}
		}
		return false
	}
	if !match("claude plugin list") || !match("claude 'plugin' list") {
		t.Error("the exact line does not match")
	}
	for _, line := range []string{"claude plugin list -v", "CLAUDE plugin list", "/bin/claude plugin list", "X=1 claude plugin list", "env claude plugin list", "claude plugin l?st"} {
		if match(line) {
			t.Errorf("%s matched", line)
		}
	}
	if _, ok := RoleMatch(shellops.Command{Argv: []string{"claude", "plugin", "list"}}, nil, nil); ok {
		t.Error("no entries matched")
	}
}
