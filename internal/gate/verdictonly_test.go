package gate

import (
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

// The verdict-only line has no row in dotniwa_compare_test.go: that table
// pins the verdicts of a hook copied at one past commit, which denies every
// niwa reap, so a row would only add an exception there. The line and its
// near misses are decided here instead.

// workspaceReapTable is a [gate] table whose own deny list names niwa reap
// beside other entries, with niwa subcommands on its ask list, the shape of
// a workspace that declares its command rules rather than taking the
// floor's.
func workspaceReapTable() map[string]any {
	return table("commands", table(
		"deny", list("curl", "wget", "niwa reap", "gh secret"),
		"ask", list("niwa config", "niwa apply", "claude"),
	))
}

// verdictOnlyPolicies are the policies the verdict-only line is decided
// under: the floor, which denies niwa reap itself, and a workspace table
// whose own deny list names it.
func verdictOnlyPolicies(t *testing.T) []struct {
	name string
	p    Policy
} {
	t.Helper()
	declared, _ := mustPolicy(t, workspaceReapTable(), nil)
	return []struct {
		name string
		p    Policy
	}{{"floor", Floor()}, {"workspace deny list", declared}}
}

// verdictOnlySessions covers each way a session is judged.
func verdictOnlySessions() []struct {
	name string
	b    Binding
} {
	return []struct {
		name string
		b    Binding
	}{
		{"bound autonomous", bound(authority.Autonomous, "bypassPermissions", allAuthorities...)},
		{"bound supervised", bound(authority.Supervised, "default")},
		{"record unusable", unusable("unreadable")},
		{"not dispatched", notDispatched(false)},
		{"not dispatched with marker", notDispatched(true)},
	}
}

// niwa reap --verdict-only, exactly as written, isn't refused by a niwa reap
// deny rule, under the floor and under a workspace's own deny entry, for
// every session and permission mode.
func TestReapVerdictOnlyIsAllowed(t *testing.T) {
	for _, p := range verdictOnlyPolicies(t) {
		for _, s := range verdictOnlySessions() {
			for _, mode := range []Mode{"default", "bypassPermissions", ModeUnknown} {
				for _, line := range []string{
					"niwa reap --verdict-only",
					"  niwa reap --verdict-only\n",
				} {
					label := p.name + " " + s.name + " " + string(mode) + ": " + line
					v := decideCmd(line, p.p, s.b, mode)
					wantRule(t, label, v, VerdictNone, RuleReapVerdictOnly)
				}
			}
		}
	}
}

// Every other niwa reap line is refused as before: another flag or
// argument, the flag repeated or given a value, a word the gate can't read
// literally, a second command, a redirection or pipe, a wrapper, a path,
// an assignment, or quoting.
func TestReapVerdictOnlyNearMissesAreRefused(t *testing.T) {
	refused := []string{
		// niwa reap alone and with other flags.
		"niwa reap",
		"niwa reap --json",
		"niwa reap --no-progress",
		"niwa reap --help",
		"niwa reap -h",
		"niwa reap test-ws-1",
		// --verdict-only with anything else on the command.
		"niwa reap --verdict-only --json",
		"niwa reap --json --verdict-only",
		"niwa reap --verdict-only test-ws-1",
		"niwa reap --verdict-only --no-progress",
		"niwa reap --verdict-only --help",
		"niwa reap --verdict-only -h",
		"niwa reap --verdict-only --",
		"niwa reap --verdict-only -- x",
		"niwa reap --verdict-only --verdict-only",
		"niwa reap --verdict-only=true",
		"niwa reap --verdict-only=false",
		"niwa reap --verdict-only --verdict-only=false",
		"niwa reap --verdict-only=false --verdict-only",
		"niwa reap --Verdict-only",
		"niwa reap -verdict-only",
		"NIWA REAP --verdict-only",
		"niwa REAP --verdict-only",
		// Spacing, quoting, comments and continuations.
		"niwa  reap --verdict-only",
		"niwa reap\t--verdict-only",
		`niwa reap "--verdict-only"`,
		`niwa reap '--verdict-only'`,
		`"niwa" reap --verdict-only`,
		`niwa reap --verdict-o\nly`,
		"niwa reap --verdict-only # a comment",
		"niwa reap \\\n--verdict-only",
		// A variable, glob or substitution.
		"niwa reap $F",
		`niwa reap "$F"`,
		"niwa reap --verdict-only $X",
		`niwa reap --verdict-only "$X"`,
		"niwa $C --verdict-only",
		"niwa reap --verdict-onl*",
		"niwa reap --verdict-only *",
		"niwa reap --verdict-only ?",
		"niwa reap $(echo --verdict-only)",
		"niwa reap --verdict-only $(echo --json)",
		"niwa reap `echo --verdict-only`",
		"niwa reap ${F:---verdict-only}",
		// A compound command, a redirection or a pipe.
		"niwa reap --verdict-only; niwa reap",
		"niwa reap --verdict-only && niwa reap",
		"niwa reap --verdict-only || niwa reap --json",
		"niwa reap; niwa reap --verdict-only",
		"niwa reap && niwa reap --verdict-only",
		"niwa reap --verdict-only | niwa reap",
		"niwa reap --verdict-only & niwa reap",
		"niwa reap --verdict-only; echo done",
		"niwa reap --verdict-only && echo done",
		"echo start; niwa reap --verdict-only",
		"cd /tmp && niwa reap --verdict-only",
		"niwa reap --verdict-only | cat",
		"niwa reap --verdict-only > out.txt",
		"niwa reap --verdict-only >> out.txt",
		"niwa reap --verdict-only 2>&1",
		"niwa reap --verdict-only < in.txt",
		"niwa reap --verdict-only &",
		"(niwa reap --verdict-only)",
		"{ niwa reap --verdict-only; }",
		"if true; then niwa reap --verdict-only; fi",
		"for i in 1; do niwa reap --verdict-only; done",
		"x=$(niwa reap --verdict-only)",
		"echo $(niwa reap --verdict-only)",
		// A wrapper, a path to another binary or a prefix assignment.
		"env niwa reap --verdict-only",
		"env -i niwa reap --verdict-only",
		"sudo niwa reap --verdict-only",
		"command niwa reap --verdict-only",
		"exec niwa reap --verdict-only",
		"nice niwa reap --verdict-only",
		"nohup niwa reap --verdict-only",
		"time niwa reap --verdict-only",
		"timeout 5 niwa reap --verdict-only",
		"xargs niwa reap --verdict-only",
		"echo x | xargs niwa reap --verdict-only",
		"echo --verdict-only | xargs niwa reap",
		"echo reap --verdict-only | xargs niwa",
		"parallel niwa reap ::: --verdict-only",
		"parallel niwa reap --verdict-only ::: x",
		"bash -c 'niwa reap --verdict-only'",
		"sh -c 'niwa reap --verdict-only'",
		"zsh -c 'niwa reap --verdict-only'",
		"eval niwa reap --verdict-only",
		`eval "niwa reap --verdict-only"`,
		"./niwa reap --verdict-only",
		"/usr/local/bin/niwa reap --verdict-only",
		"~/bin/niwa reap --verdict-only",
		"X=1 niwa reap --verdict-only",
		"NIWA_BIN=/tmp/n niwa reap --verdict-only",
	}
	for _, p := range verdictOnlyPolicies(t) {
		for _, s := range verdictOnlySessions() {
			for _, line := range refused {
				label := p.name + " " + s.name + ": " + line
				v := decideCmd(line, p.p, s.b, "default")
				if v.Rule == RuleReapVerdictOnly {
					t.Errorf("%s: decided by %s (%+v)", label, RuleReapVerdictOnly, v)
				}
				for _, it := range v.Items {
					if it.Rule == RuleReapVerdictOnly {
						t.Errorf("%s: an item was lifted by %s (%+v)", label, RuleReapVerdictOnly, it)
					}
				}
				if v.Verdict == VerdictNone {
					t.Errorf("%s: allowed (%+v), want refused", label, v)
				}
				// A dispatched session is denied: niwa reap's deny, or the
				// unresolved rule's deny for a word the gate can't read.
				if s.name == "bound autonomous" && v.Verdict != VerdictDeny {
					t.Errorf("%s: verdict %q (rule %q), want deny", label, v.Verdict, v.Rule)
				}
			}
		}
	}
}

// Only a deny rule whose words are niwa reap is lifted. A workspace that
// denies the verdict-only form itself, or all of niwa, keeps it denied, and
// one whose deny list doesn't name niwa reap doesn't deny it in the first
// place.
func TestReapVerdictOnlyLiftsOnlyTheReapRule(t *testing.T) {
	holder := bound(authority.Autonomous, "bypassPermissions", allAuthorities...)
	for _, tc := range []struct {
		deny []any
		want string
		rule string
	}{
		{list("niwa reap --verdict-only"), VerdictDeny, RuleCommandPrefix + "niwa reap --verdict-only"},
		{list("niwa reap", "niwa reap --verdict-only"), VerdictDeny, RuleCommandPrefix + "niwa reap --verdict-only"},
		{list("niwa"), VerdictDeny, RuleCommandPrefix + "niwa"},
		{list("niwa reap", "niwa"), VerdictDeny, RuleCommandPrefix + "niwa"},
		{list("NIWA REAP"), VerdictNone, RuleReapVerdictOnly},
		{list("curl"), VerdictNone, ""},
	} {
		p, _ := mustPolicy(t, table("commands", table("deny", tc.deny)), nil)
		for _, b := range []Binding{holder, notDispatched(false)} {
			v := decideCmd("niwa reap --verdict-only", p, b, "default")
			label := "deny " + renderList(tc.deny)
			wantRule(t, label, v, tc.want, tc.rule)
		}
	}
}

// An ask rule is decided as before: the lift is for a deny rule only, so a
// workspace that asks for niwa reap or for niwa still asks.
func TestReapVerdictOnlyLeavesAskRules(t *testing.T) {
	for _, ask := range []string{"niwa reap", "niwa"} {
		p, _ := mustPolicy(t, table("commands", table("deny", list("curl"), "ask", list(ask))), nil)
		v := decideCmd("niwa reap --verdict-only", p, notDispatched(false), "default")
		if v.Verdict != VerdictAsk || v.Rule != RuleCommandPrefix+ask {
			t.Errorf("ask %q: %+v, want asked by its rule", ask, v)
		}
	}
}

func renderList(l []any) string {
	s := ""
	for i, e := range l {
		if i > 0 {
			s += ", "
		}
		s += e.(string)
	}
	return s
}
