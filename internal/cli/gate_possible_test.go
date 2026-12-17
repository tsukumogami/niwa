package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
)

// A command the gate can't resolve to one operation, but whose every
// candidate the session's grant covers, is decided by that grant: a session
// holding cut-release re-runs a run, which could be a release workflow, and
// a session without it is refused as before.
func TestGateHookGrantDecidesPossibleRelease(t *testing.T) {
	gateTestEnv(t)
	_, holder := gateWorkspace(t, authority.Autonomous, authority.MergePR, authority.CutRelease)
	for _, c := range []string{
		"gh run rerun 123 --failed",
		"gh run rerun 123",
		"gh workflow run Nightly -f version=latest",
	} {
		for _, mode := range []string{"default", "bypassPermissions"} {
			doc := bash(t, holder, showSessionA, c, mode)
			wantVerdict(t, c+" holding cut-release under "+mode, doc, gate.VerdictNone)
		}
	}

	_, other := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	for c, why := range map[string]string{
		// No gh answers here, so the run can't be looked up.
		"gh run rerun 123 --failed": "unresolved (run-lookup); could be release-workflow",
		"gh workflow run Nightly":   "unresolved (unlisted-workflow); could be release-workflow",
	} {
		wantVerdict(t, c+" without cut-release", bash(t, other, showSessionA, c, "bypassPermissions"),
			gate.VerdictDeny, why)
	}
}

// A grant decides a possible match only when it covers every candidate: an
// unresolved command that could be a deny-mapped operation stays refused
// with every authority held, and so does one decided by a person.
func TestGateHookGrantDoesNotCoverDenyCandidate(t *testing.T) {
	gateTestEnv(t)
	all := []authority.Authority{authority.MergePR, authority.CloseIssue, authority.CutRelease}
	_, inst := gateWorkspace(t, authority.Autonomous, all...)
	for _, c := range []string{`"$GH" run rerun 123 --failed`, `$TOOL x`} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"),
			gate.VerdictDeny, "unresolved", "could be any gated operation")
	}

	_, strict := gateWorkspace(t, authority.Strict, all...)
	wantVerdict(t, "strict rerun", bash(t, strict, showSessionA, "gh run rerun 123 --failed", "bypassPermissions"),
		gate.VerdictDeny, "level strict", "settled by person")
}

// niwa gate explain names the grant that decided a possible match.
func TestGateExplainNamesGrantForPossibleMatch(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.CutRelease)
	stubRunGH(t, ".github/workflows/ci.yml", "CI", 0)
	resetGHCalls(t)
	r := runGate(t, "", "explain", "--json", "--session", showSessionA, "-C", inst,
		"--command", "gh run rerun 123 --failed", "--command", "ls")
	if calls := ghCalls(t); len(calls) != 0 {
		t.Errorf("the grant decides the re-run, but gh was called: %q", calls)
	}
	if r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.stderr)
	}
	var doc gate.ExplainDoc
	if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil {
		t.Fatalf("%v\n%s", err, r.stdout)
	}
	if len(doc.Results) != 2 {
		t.Fatalf("%d results, want 2: %+v", len(doc.Results), doc.Results)
	}
	got := doc.Results[0]
	if got.Verdict != gate.VerdictNone || got.Rule != gate.RuleUnresolved {
		t.Errorf("rerun = %+v, want verdict none, rule %q", got, gate.RuleUnresolved)
	}
	// The grant decides the re-run whatever its workflow is, so the gate
	// doesn't look it up.
	for _, s := range []string{"unresolved (unlisted-workflow)", "decided by held cut-release"} {
		if !strings.Contains(got.Reason, s) {
			t.Errorf("rerun reason %q lacks %q", got.Reason, s)
		}
	}
	if ls := doc.Results[1]; ls.Verdict != gate.VerdictNone || ls.Rule != "" || ls.Reason != "" {
		t.Errorf("ls = %+v, want an allow with no rule or reason", ls)
	}
}
