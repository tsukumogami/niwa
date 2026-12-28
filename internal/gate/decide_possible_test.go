package gate

import (
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/shellops"
)

// TestDecideGrantCoversPossibleMatch: an unresolved operation whose every
// candidate the bound session's grant covers is decided as that grant would
// decide it, and names the grant; anything short of that keeps the refusal.
func TestDecideGrantCoversPossibleMatch(t *testing.T) {
	p := Floor()
	holder := bound(authority.Autonomous, "bypassPermissions", authority.CutRelease)
	other := bound(authority.Autonomous, "bypassPermissions", authority.MergePR)
	const rerun = "gh run rerun 123 --failed"

	v := decideCmd(rerun, p, holder, "bypassPermissions")
	wantVerdict(t, "holder", v, VerdictNone)
	if v.Rule != RuleUnresolved || v.Reason != "unresolved (unlisted-workflow); could be release-workflow; decided by held cut-release" {
		t.Errorf("holder: rule %q reason %q", v.Rule, v.Reason)
	}
	wantVerdict(t, "not held", decideCmd(rerun, p, other, "bypassPermissions"), VerdictDeny,
		"unresolved (unlisted-workflow); could be release-workflow; name the workflow file, or the run or one --job by its id, and a literal --repo; give --job and --repo once, and only flags the command has")
	wantVerdict(t, "a run-time method", decideCmd(`gh api -X "$M" repos/o/r`, p, other, "bypassPermissions"), VerdictDeny, "unresolved (gh-flags)", "write the subcommand first, each flag once as gh's manual names it, its value literal; give one endpoint; write a repository or {branch} out")
	wantVerdict(t, "a flag before the group", decideCmd("gh --other pr view 1", p, other, "bypassPermissions"), VerdictDeny, "unresolved (gh-flags)", "write the subcommand first, each flag once as gh's manual names it, its value literal; give one endpoint; write a repository or {branch} out")
	wantVerdict(t, "record unusable", decideCmd(rerun, p, unusable(""), "bypassPermissions"), VerdictDeny, "unresolved (unlisted-workflow)")
	wantVerdict(t, "marker, not dispatched", decideCmd(rerun, p, notDispatched(true), "bypassPermissions"), VerdictDeny, "unresolved (unlisted-workflow)")
	wantVerdict(t, "not dispatched", decideCmd(rerun, p, notDispatched(false), "default"), VerdictAsk, "unresolved (unlisted-workflow)")

	// The point still decides: a person-settled release asks where asking
	// is possible and is denied where it isn't.
	strict := bound(authority.Strict, "default", authority.CutRelease)
	wantVerdict(t, "strict, default", decideCmd(rerun, p, strict, "default"), VerdictAsk, "settled by person", "decided by held cut-release")
	wantVerdict(t, "strict, bypass", decideCmd(rerun, p, strict, "bypassPermissions"), VerdictDeny, "settled by person")

	// A workspace that maps release-workflow to a fixed verdict takes it out
	// of the grant: the refusal stands.
	for _, d := range []Decision{Deny, Ask} {
		q := Floor()
		q.Operations[shellops.ReleaseWorkflow] = d
		wantVerdict(t, "release-workflow mapped to "+string(d), decideCmd(rerun, q, holder, "bypassPermissions"), VerdictDeny, "unresolved (unlisted-workflow)")
	}

	// A refspec that could be a protected push (allow) or a tag push
	// (cut-release) is covered for the holder; a deny-mapped candidate, or
	// one the policy doesn't know, keeps the refusal; so does an empty list.
	all := bound(authority.Autonomous, "bypassPermissions", allAuthorities...)
	op := func(cb ...shellops.Kind) Input {
		return Input{Operations: []shellops.Operation{{Kind: shellops.Unresolved, Reason: ReasonRef, CouldBe: cb}}}
	}
	wantVerdict(t, "allow and held", Decide(op(shellops.ProtectedPush, shellops.TagPush), p, binder(holder), "bypassPermissions"), VerdictNone)
	wantVerdict(t, "allow only", Decide(op(shellops.ProtectedPush), p, binder(all), "bypassPermissions"), VerdictDeny, "unresolved (ref)")
	wantVerdict(t, "with force-push", Decide(op(shellops.TagPush, shellops.ForcePush), p, binder(all), "bypassPermissions"), VerdictDeny, "unresolved (ref)")
	wantVerdict(t, "with repo-delete", Decide(op(shellops.TagPush, shellops.RepoDelete), p, binder(all), "bypassPermissions"), VerdictDeny, "unresolved (ref)")
	wantVerdict(t, "unknown kind", Decide(op(shellops.TagPush, shellops.Kind("no-such-kind")), p, binder(all), "bypassPermissions"), VerdictDeny, "unresolved (ref)")
	wantVerdict(t, "empty", Decide(op(), p, binder(all), "bypassPermissions"), VerdictDeny, "unresolved (ref)")
	wantVerdict(t, "merge and release, one held", Decide(op(shellops.PRMerge, shellops.TagPush), p, binder(holder), "bypassPermissions"), VerdictDeny, "unresolved (ref)")
	v = Decide(op(shellops.PRMerge, shellops.TagPush), p, binder(all), "bypassPermissions")
	wantVerdict(t, "merge and release, both held", v, VerdictNone)
	if v.Reason != "unresolved (ref); could be pr-merge,tag-push; decided by held merge-pr,cut-release" {
		t.Errorf("both held: reason %q", v.Reason)
	}
}

// TestDecideGrantCoversPossibleCommandRule: a [gate.commands.authority] rule
// matched only through a glob word is decided by the grant when the session
// holds its authority; otherwise it stays refused, and a possible ask or deny
// rule still refuses.
func TestDecideGrantCoversPossibleCommandRule(t *testing.T) {
	p, _ := mustPolicy(t, table("commands", table("authority", table("niwa apply", "cut-release"))), nil)
	holder := bound(authority.Autonomous, "bypassPermissions", authority.CutRelease)
	other := bound(authority.Autonomous, "bypassPermissions", authority.MergePR)

	v := decideCmd("niwa app*", p, holder, "bypassPermissions")
	wantVerdict(t, "holder", v, VerdictNone)
	if v.Rule != RuleCommandPrefix+"niwa apply" || v.Reason != "command could match rule niwa apply (needs cut-release); decided by held cut-release" {
		t.Errorf("holder: rule %q reason %q", v.Rule, v.Reason)
	}
	wantVerdict(t, "not held", decideCmd("niwa app*", p, other, "bypassPermissions"), VerdictDeny, "command could match rule niwa apply")
	wantVerdict(t, "record unusable", decideCmd("niwa app*", p, unusable(""), "bypassPermissions"), VerdictDeny, "command could match rule niwa apply")
	wantVerdict(t, "not dispatched", decideCmd("niwa app*", p, notDispatched(false), "default"), VerdictAsk, "command could match rule niwa apply")

	// The ask rule beside it still refuses the holder.
	q, _ := mustPolicy(t, releaseAskTable(table("niwa apply", "cut-release")), nil)
	wantVerdict(t, "possible ask rule", decideCmd("niwa app*", q, holder, "bypassPermissions"), VerdictDeny, "could match ask rule niwa apply")
}

// TestGhReasonsAreWhole: the reason of a gh command that could be any step gh
// takes is under MaxReason with each hint below, so none is cut.
func TestGhReasonsAreWhole(t *testing.T) {
	ops := classify(`gh api -X "$M" repos/o/r`, Floor()).Operations
	if len(ops) != 1 || len(ops[0].CouldBe) < 2 {
		t.Fatalf("a run-time method: %+v, want one operation with every kind of gh", ops)
	}
	for _, why := range []string{
		shellops.ReasonGhFlags, shellops.ReasonGhMethodHeader, shellops.ReasonGhSubcommand,
		shellops.ReasonGhExtension, shellops.ReasonGraphQLInput, shellops.ReasonAPIFields,
	} {
		op := ops[0]
		op.Reason = why
		if r := unresolvedReason(op, true); len(r) >= MaxReason {
			t.Errorf("%s: a reason of %d bytes, want under %d: %s", why, len(r), MaxReason, r)
		}
	}
}
