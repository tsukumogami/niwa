package gate

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/shellops"
)

// testInstance is the instance directory the synthetic inputs run in. No
// test reads it: commands without write targets or refs never touch the
// filesystem.
const testInstance = "/w/inst"

var allAuthorities = []authority.Authority{authority.MergePR, authority.CloseIssue, authority.CutRelease}

// classifyIn classifies cmd with the policy's options, running in dir.
func classifyIn(cmd string, p Policy, dir string) Input {
	o := p.ShellopsOptions()
	o.Cwd = dir
	r := shellops.Classify(cmd, o)
	ops := append([]shellops.Operation{}, r.Operations...)
	ops = append(ops, ResolveRefs(r.Refs)...)
	return Input{Operations: ops, Commands: r.Commands, Instance: dir, Text: cmd}
}

func classify(cmd string, p Policy) Input { return classifyIn(cmd, p, testInstance) }

// bound is a session bound at level holding held, launched with the
// recorded permission mode (empty: no launch record was read). Its points
// come from authority.CheckBound, as niwa authority check answers them.
func bound(level authority.Level, recorded string, held ...authority.Authority) Binding {
	rec := authority.Record{Present: true, DispatchID: "d-1", Level: level, LevelSource: authority.Layer("flag")}
	for _, a := range held {
		rec.Grant = append(rec.Grant, authority.GrantEntry{Authority: a})
	}
	perm := authority.LaunchPermission{Found: recorded != "", Mode: recorded}
	if recorded == authority.PermissionModeNone {
		perm.Mode = ""
	}
	return BindingFromCheck(authority.CheckBound(authority.BindingMapping, rec, nil, perm, authority.AuthorityNames()), true)
}

func unusable(reason string) Binding {
	return BindingFromCheck(authority.CheckRecordUnusable("d-1", reason, authority.AuthorityNames()), true)
}

func notDispatched(marker bool) Binding {
	return BindingFromCheck(authority.CheckNotDispatched(authority.ReasonNoMapping, nil), marker)
}

func binder(b Binding) func() (Binding, error) {
	return func() (Binding, error) { return b, nil }
}

func decideCmd(cmd string, p Policy, b Binding, mode Mode) Verdict {
	return Decide(classify(cmd, p), p, binder(b), mode)
}

func decideIn(cmd, dir string, p Policy, b Binding, mode Mode) Verdict {
	return Decide(classifyIn(cmd, p, dir), p, binder(b), mode)
}

// branchRepo is a temporary repository whose only ref is the branch feat,
// so a bare-name push of feat resolves to a branch push.
func branchRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	writeFile(t, filepath.Join(repo, ".git", "refs", "heads", "feat"), "0123456789abcdef0123456789abcdef01234567\n")
	return repo
}

func wantVerdict(t *testing.T, label string, v Verdict, want string, reasonParts ...string) {
	t.Helper()
	if v.Verdict != want {
		t.Errorf("%s: verdict %q (rule %q, reason %q), want %q", label, v.Verdict, v.Rule, v.Reason, want)
		return
	}
	for _, part := range reasonParts {
		if !strings.Contains(v.Reason, part) {
			t.Errorf("%s: reason %q lacks %q", label, v.Reason, part)
		}
	}
}

// logText is Verdict.LogReason for a gate-write whose reason is why.
func logText(why string) string { return capReason(withPath(why, "")) }

// TestDecideBoundHolderAllowsEveryMergeRoute: AC 1. A session bound at
// autonomous holding merge-pr is allowed every merge route, under
// bypassPermissions too, and each route is read as a resolved pr-merge.
func TestDecideBoundHolderAllowsEveryMergeRoute(t *testing.T) {
	p := Floor()
	b := bound(authority.Autonomous, "bypassPermissions", authority.MergePR)
	for _, cmd := range []string{
		"gh pr merge 12 --squash",
		"gh pr merge 12 --auto",
		"gh api -X PUT repos/o/r/pulls/12/merge",
		`gh api graphql -f query='mutation{mergePullRequest(input:{pullRequestId:"P"}){clientMutationId}}'`,
		`gh api graphql -f query='mutation{enablePullRequestAutoMerge(input:{pullRequestId:"P"}){clientMutationId}}'`,
		"bash \"$ROOT/skills/execute/scripts/merge-exec.sh\" --pr 12",
	} {
		in := classify(cmd, p)
		kinds := shellops.Result{Operations: in.Operations}.Kinds()
		if len(kinds) != 1 || (kinds[0] != shellops.PRMerge && kinds[0] != shellops.Script) {
			t.Errorf("%s: kinds %v, want one merge", cmd, kinds)
		}
		v := Decide(in, p, binder(b), "bypassPermissions")
		wantVerdict(t, cmd, v, VerdictNone)
		if v.Check == nil || v.Check.State != authority.StateBound {
			t.Errorf("%s: verdict carries no bound check answer", cmd)
		}
	}
}

// TestDecideScriptUnderTwoAuthoritiesNeedsBoth: a script name listed under
// two authorities (an overlay can add merge-exec.sh to close-issue's list)
// runs only for a session holding every one of them, never any one.
func TestDecideScriptUnderTwoAuthoritiesNeedsBoth(t *testing.T) {
	p := Floor()
	scripts := map[authority.Authority][]string{}
	for a, names := range p.Scripts {
		scripts[a] = append([]string{}, names...)
	}
	scripts[authority.CloseIssue] = append(scripts[authority.CloseIssue], "merge-exec.sh")
	p.Scripts = scripts
	if got := p.ScriptAuthorities("merge-exec.sh"); len(got) != 2 {
		t.Fatalf("ScriptAuthorities(merge-exec.sh) = %v, want two", got)
	}
	cmd := "bash \"$ROOT/skills/execute/scripts/merge-exec.sh\" --pr 12"
	for _, held := range [][]authority.Authority{{authority.MergePR}, {authority.CloseIssue}} {
		b := bound(authority.Autonomous, "bypassPermissions", held...)
		wantVerdict(t, "holding "+string(held[0]), decideCmd(cmd, p, b, "bypassPermissions"), VerdictDeny)
	}
	both := bound(authority.Autonomous, "bypassPermissions", authority.MergePR, authority.CloseIssue)
	wantVerdict(t, "holding both", decideCmd(cmd, p, both, "bypassPermissions"), VerdictNone)
}

// TestDecideUnlistedScriptDeniesDispatched: a script operation whose name
// the deciding policy doesn't list means the classifier ran under another
// policy. niwa can't tell which authority the script needs, so a dispatched
// session, bound or with an unusable record, is denied; a session no
// dispatch started keeps the script default.
func TestDecideUnlistedScriptDeniesDispatched(t *testing.T) {
	cmd := "bash \"$ROOT/skills/execute/scripts/merge-exec.sh\" --pr 12"
	in := classify(cmd, Floor())
	p := Floor()
	scripts := map[authority.Authority][]string{}
	for a, names := range p.Scripts {
		for _, n := range names {
			if n != "merge-exec.sh" {
				scripts[a] = append(scripts[a], n)
			}
		}
	}
	p.Scripts = scripts
	if got := p.ScriptAuthorities("merge-exec.sh"); len(got) != 0 {
		t.Fatalf("ScriptAuthorities(merge-exec.sh) = %v, want none", got)
	}
	for label, b := range map[string]Binding{
		"bound holding every authority": bound(authority.Autonomous, "bypassPermissions", allAuthorities...),
		"record unusable":               unusable(authority.ReasonRecordMalformed),
	} {
		wantVerdict(t, label, Decide(in, p, binder(b), "bypassPermissions"), VerdictDeny)
	}
	wantVerdict(t, "not dispatched", Decide(in, p, binder(notDispatched(false)), "default"), VerdictNone)
}

// TestDecideStrictestAcrossLayers: a command's verdict is the strictest of
// its operations and every rule it matches, whichever layer declared each:
// deny over ask over allow. A merge-pr holder's gh pr merge is allowed; an
// overlay ask rule makes it ask; a base deny rule makes it deny even with the
// overlay's ask present.
func TestDecideStrictestAcrossLayers(t *testing.T) {
	load := func(base, overlay any) Policy {
		t.Helper()
		p, _, err := ValidateConfig(RawLayer{Table: base}, RawLayer{Table: overlay}, MachineLayer{})
		if err != nil {
			t.Fatalf("ValidateConfig: %v", err)
		}
		return p
	}
	b := bound(authority.Autonomous, "default", authority.MergePR)
	cmd := "gh pr merge 12"
	none := load(table("commands", table("deny", list("curl"))), nil)
	wantVerdict(t, "no rule", decideCmd(cmd, none, b, "default"), VerdictNone)
	ask := load(table("commands", table("deny", list("curl"))), table("commands", table("ask", list("gh pr merge"))))
	wantVerdict(t, "overlay ask", decideCmd(cmd, ask, b, "default"), VerdictAsk, "gh pr merge")
	deny := load(table("commands", table("deny", list("gh pr"))), table("commands", table("ask", list("gh pr merge"))))
	wantVerdict(t, "base deny over overlay ask", decideCmd(cmd, deny, b, "default"), VerdictDeny, "gh pr")
	both := load(table("commands", table("ask", list("gh pr merge"))), table("commands", table("deny", list("gh pr merge"))))
	wantVerdict(t, "overlay deny over base ask", decideCmd(cmd, both, b, "default"), VerdictDeny)
}

// TestDecideLackingNamesHoldsAndNeeds: AC 2. A lacking session's refusal
// names what it holds and what it needs; a command holding a merge it may
// run and a close it may not is denied; no grant reads "holds none".
func TestDecideLackingNamesHoldsAndNeeds(t *testing.T) {
	p := Floor()
	b := bound(authority.Autonomous, "default", authority.MergePR)
	wantVerdict(t, "issue close", decideCmd("gh issue close 34", p, b, "default"), VerdictDeny,
		"holds merge-pr", "needs close-issue", "(issue-close)")
	wantVerdict(t, "release create", decideCmd("gh release create v1", p, b, "default"), VerdictAsk,
		"holds merge-pr", "needs cut-release")
	wantVerdict(t, "release create under bypass", decideCmd("gh release create v1", p, b, "bypassPermissions"), VerdictDeny,
		"holds merge-pr", "needs cut-release")
	v := decideCmd("gh pr merge 12 && gh issue close 34", p, b, "default")
	wantVerdict(t, "merge && close", v, VerdictDeny, "needs close-issue")
	if len(v.Items) != 2 || v.Items[0].Verdict != VerdictNone || v.Items[1].Verdict != VerdictDeny {
		t.Errorf("merge && close items: %+v", v.Items)
	}
	wantVerdict(t, "no grant", decideCmd("gh pr merge 12", p, bound(authority.Autonomous, "default"), "default"), VerdictDeny,
		"holds none", "needs merge-pr")
	two := bound(authority.Autonomous, "default", authority.MergePR, authority.CloseIssue)
	wantVerdict(t, "two held", decideCmd("gh release create v1", p, two, "bypassPermissions"), VerdictDeny,
		"holds merge-pr,close-issue")
}

// TestDecideLevelAndExclusionReasons: AC 3. strict: merge denied, close
// asked, both settled by person; supervised: both denied, settled by
// dispatcher; decider session with author exclusion on: merge denied naming
// the exclusion (a synthetic answer, since no level gives that pair).
func TestDecideLevelAndExclusionReasons(t *testing.T) {
	p := Floor()
	strict := bound(authority.Strict, "default", allAuthorities...)
	wantVerdict(t, "strict merge", decideCmd("gh pr merge 12", p, strict, "default"), VerdictDeny,
		"level strict", "merge-pr settled by person")
	wantVerdict(t, "strict close", decideCmd("gh issue close 34", p, strict, "default"), VerdictAsk,
		"level strict", "close-issue settled by person")
	sup := bound(authority.Supervised, "default", allAuthorities...)
	wantVerdict(t, "supervised merge", decideCmd("gh pr merge 12", p, sup, "default"), VerdictDeny,
		"level supervised", "merge-pr settled by dispatcher")
	wantVerdict(t, "supervised close", decideCmd("gh issue close 34", p, sup, "default"), VerdictDeny,
		"level supervised", "close-issue settled by dispatcher")

	excl := bound(authority.Autonomous, "default", allAuthorities...)
	for a, pt := range excl.Points {
		pt.AuthorExclusion = "on"
		excl.Points[a] = pt
	}
	wantVerdict(t, "exclusion merge", decideCmd("gh pr merge 12", p, excl, "default"), VerdictDeny,
		"author exclusion on for merge-pr")
	wantVerdict(t, "exclusion close", decideCmd("gh issue close 34", p, excl, "default"), VerdictAsk,
		"author exclusion on for close-issue")

	// A bound answer missing the point, or carrying a decider this niwa
	// doesn't know, is denied.
	missing := bound(authority.Autonomous, "default", allAuthorities...)
	delete(missing.Points, authority.MergePR)
	wantVerdict(t, "missing point", decideCmd("gh pr merge 12", p, missing, "default"), VerdictDeny, "no answer for merge-pr")
	odd := bound(authority.Autonomous, "default", allAuthorities...)
	pt := odd.Points[authority.CloseIssue]
	pt.Decider = "somebody"
	odd.Points[authority.CloseIssue] = pt
	wantVerdict(t, "unknown decider", decideCmd("gh issue close 34", p, odd, "default"), VerdictDeny)
}

// TestDecideAskRuleFollowsPermissionMode: AC 4. A dispatched session's ask
// stays ask only when the payload's mode prompts and the recorded mode, if
// any, prompts too; otherwise it is deny with the same reason. A
// not-dispatched session keeps its ask. Explain flags the ask instead.
func TestDecideAskRuleFollowsPermissionMode(t *testing.T) {
	p := Floor()
	payloadModes := []Mode{"default", "acceptEdits", "plan", "bypassPermissions", "dontAsk", "auto", ""}
	recordedModes := []string{"", authority.PermissionModeNone, "default", "acceptEdits", "bypassPermissions"}
	for _, pm := range payloadModes {
		for _, rm := range recordedModes {
			b := bound(authority.Autonomous, rm, authority.MergePR)
			v := decideCmd("gh release create v1", p, b, pm)
			want := VerdictDeny
			if pm.Prompts() && (rm == "" || rm == authority.PermissionModeNone || Mode(rm).Prompts()) {
				want = VerdictAsk
			}
			wantVerdict(t, "payload "+string(pm)+" recorded "+rm, v, want, "needs cut-release")
		}
	}

	ru := unusable(authority.ReasonRecordMissing)
	wantVerdict(t, "record-unusable release, bypass", decideCmd("gh release create v1", p, ru, "bypassPermissions"), VerdictDeny,
		"record unusable (record-missing)")
	wantVerdict(t, "record-unusable release, default", decideCmd("gh release create v1", p, ru, "default"), VerdictAsk,
		"record unusable (record-missing)")

	// Asks from a command rule and a fixed mapping follow the same rule.
	b := bound(authority.Autonomous, "", allAuthorities...)
	wantVerdict(t, "command ask, bypass", decideCmd("gh auth switch", p, b, "bypassPermissions"), VerdictDeny, "gh auth switch")
	wantVerdict(t, "command ask, default", decideCmd("gh auth switch", p, b, "default"), VerdictAsk, "gh auth switch")
	repo := branchRepo(t)
	wantVerdict(t, "force-push, plan", decideIn("git push --force origin feat", repo, p, b, "plan"), VerdictAsk, "force-push")
	wantVerdict(t, "force-push, bypass", decideIn("git push --force origin feat", repo, p, b, "bypassPermissions"), VerdictDeny, "force-push")

	nd := notDispatched(false)
	wantVerdict(t, "not-dispatched close, bypass", decideCmd("gh issue close 34", p, nd, "bypassPermissions"), VerdictAsk)

	// Explain has no payload: an ask the payload's mode would decide is
	// kept and flagged; one the recorded mode already turns to deny isn't.
	v := decideCmd("gh release create v1", p, bound(authority.Autonomous, "default", authority.MergePR), ModeUnknown)
	wantVerdict(t, "explain, prompting record", v, VerdictAsk)
	if !v.AskNeedsPromptingMode {
		t.Error("explain ask to a dispatched session should be flagged")
	}
	v = decideCmd("gh release create v1", p, bound(authority.Autonomous, "bypassPermissions", authority.MergePR), ModeUnknown)
	wantVerdict(t, "explain, bypass record", v, VerdictDeny)
	v = decideCmd("gh issue close 34", p, nd, ModeUnknown)
	if v.Verdict != VerdictAsk || v.AskNeedsPromptingMode {
		t.Errorf("explain, not-dispatched: %q flagged %v, want an unflagged ask", v.Verdict, v.AskNeedsPromptingMode)
	}
}

// TestDecideRecordUnusableIgnoresExemption: AC 5. record-unusable is denied a
// merge and asked a close or release even in an exempt instance, and a
// not-dispatched answer for a session carrying a marker is judged the same
// way under the marker rule. Without a marker, the exemption lifts only a
// plain-word merge.
func TestDecideRecordUnusableIgnoresExemption(t *testing.T) {
	p := Floor()
	p.ExemptInstances = []string{"inst"}
	for _, tc := range []struct {
		label string
		b     Binding
		rule  string
		why   string
	}{
		{"record-unusable", unusable(authority.ReasonRecordMalformed), RuleOperationPrefix + "pr-merge", "record unusable (record-malformed)"},
		{"marker", notDispatched(true), RuleMarker, "record unusable (dispatch marker)"},
	} {
		v := decideCmd("gh pr merge 12", p, tc.b, "default")
		wantVerdict(t, tc.label+" merge", v, VerdictDeny, tc.why)
		if v.Rule != tc.rule {
			t.Errorf("%s merge: rule %q, want %q", tc.label, v.Rule, tc.rule)
		}
		wantVerdict(t, tc.label+" close", decideCmd("gh issue close 34", p, tc.b, "default"), VerdictAsk, tc.why)
		wantVerdict(t, tc.label+" pr close", decideCmd("gh pr close 5", p, tc.b, "default"), VerdictAsk, tc.why)
		wantVerdict(t, tc.label+" release", decideCmd("gh release create v1", p, tc.b, "default"), VerdictAsk, tc.why)
		wantVerdict(t, tc.label+" merge script", decideCmd("./land-merge.sh 12", p, tc.b, "default"), VerdictDeny, tc.why)
		wantVerdict(t, tc.label+" release, bypass", decideCmd("gh release create v1", p, tc.b, "bypassPermissions"), VerdictDeny, tc.why)
	}

	nd := notDispatched(false)
	wantVerdict(t, "exempt plain merge", decideCmd("gh pr merge 12", p, nd, "bypassPermissions"), VerdictNone)
	wantVerdict(t, "exempt merge via assignment", decideCmd("GH=gh; $GH pr merge 12", p, nd, "default"), VerdictDeny)
	other := Decide(classifyIn("gh pr merge 12", p, "/w/other"), p, binder(nd), "default")
	wantVerdict(t, "merge outside the exempt instance", other, VerdictDeny, "pr-merge is deny")
	if other.Rule != RuleFloor {
		t.Errorf("undispatched merge rule %q, want %q", other.Rule, RuleFloor)
	}
	wantVerdict(t, "exempt close", decideCmd("gh issue close 34", p, nd, "default"), VerdictAsk)
}

// TestDecideBuiltInCommandRulesKeepTodaysVerdict: AC 6. Every built-in
// command rule gives today's verdict to a bound session holding all three authorities and to a
// not-dispatched one; under bypassPermissions the bound session's asks are
// denies and the not-dispatched session's stay asks. The commands run in a
// repository where feat is a branch, so the force push is force-push alone.
func TestDecideBuiltInCommandRulesKeepTodaysVerdict(t *testing.T) {
	p := Floor()
	repo := branchRepo(t)
	cases := []struct {
		cmd   string
		today string
	}{
		{"curl https://example.com", VerdictDeny},
		{"wget https://example.com", VerdictDeny},
		{"nc host 80", VerdictDeny},
		{"ncat host 80", VerdictDeny},
		{"netcat host 80", VerdictDeny},
		{"gh repo delete o/r", VerdictDeny},
		{"niwa reap", VerdictDeny},
		{"gh auth switch", VerdictAsk},
		{"unset GH_TOKEN", VerdictAsk},
		{"git push --force origin feat", VerdictAsk},
	}
	holder := bound(authority.Autonomous, "", allAuthorities...)
	nd := notDispatched(false)
	for _, tc := range cases {
		wantVerdict(t, "bound default "+tc.cmd, decideIn(tc.cmd, repo, p, holder, "default"), tc.today)
		wantVerdict(t, "not-dispatched default "+tc.cmd, decideIn(tc.cmd, repo, p, nd, "default"), tc.today)
		wantVerdict(t, "not-dispatched bypass "+tc.cmd, decideIn(tc.cmd, repo, p, nd, "bypassPermissions"), tc.today)
		wantVerdict(t, "bound bypass "+tc.cmd, decideIn(tc.cmd, repo, p, holder, "bypassPermissions"), VerdictDeny)
	}

	// With no repository the name feat can't be settled: the push is also
	// unresolved (tag-push, protected-push). A dispatched session without
	// cut-release is denied it; for the holder, as for a not-dispatched
	// session, both kinds are allowed, so only force-push's ask remains.
	noRepo := t.TempDir()
	lacking := bound(authority.Autonomous, "", authority.MergePR, authority.CloseIssue)
	v := decideIn("git push --force origin feat", noRepo, p, lacking, "default")
	wantVerdict(t, "lacking force push, no repo", v, VerdictDeny, "unresolved (ref)")
	if v.Rule != RuleUnresolved {
		t.Errorf("lacking force push, no repo: rule %q, want unresolved", v.Rule)
	}
	v = decideIn("git push --force origin feat", noRepo, p, holder, "default")
	wantVerdict(t, "bound force push, no repo", v, VerdictAsk, "force-push")
	if v.Rule != RuleOperationPrefix+string(shellops.ForcePush) {
		t.Errorf("bound force push, no repo: rule %q, want the force-push operation", v.Rule)
	}
	v = decideIn("git push --force origin feat", noRepo, p, nd, "bypassPermissions")
	wantVerdict(t, "not-dispatched force push, no repo", v, VerdictAsk, "force-push")
	if v.Rule != RuleOperationPrefix+string(shellops.ForcePush) {
		t.Errorf("not-dispatched force push, no repo: rule %q, want the force-push operation", v.Rule)
	}
}

// TestDecideUnresolvedNamesARewrite: AC 7. A bound session holding none of
// the three is denied the find -exec, xargs and eval graphql forms with a
// reason naming what to write instead; a not-dispatched session is allowed
// the first two and asked the third. An unlisted wrapper is denied to a
// dispatched session and asked of a not-dispatched one. A session holding
// all three is still denied the forms that could run a script and the query
// it can't read, which could be a forge-settings mutation, and allowed the
// wrapper, whose every candidate its grant covers.
func TestDecideUnresolvedNamesARewrite(t *testing.T) {
	p := Floor()
	lacking := bound(authority.Autonomous, "")
	holder := bound(authority.Autonomous, "", allAuthorities...)
	nd := notDispatched(false)
	cases := []struct {
		cmd       string
		hint      string
		undispOut string
		holderOut string
	}{
		{`find . -name merge-exec.sh -exec bash {} \;`, "run the listed script by its path", VerdictNone, VerdictDeny},
		{"echo merge-exec.sh | xargs bash", "run the listed script by its path", VerdictNone, VerdictDeny},
		{`eval "gh api graphql -f query=@q.graphql"`, "put the query inline in -f query=", VerdictAsk, VerdictDeny},
		{"mywrap gh pr merge 12", "run gh directly", VerdictAsk, VerdictNone},
	}
	for _, tc := range cases {
		for _, mode := range []Mode{"default", "bypassPermissions"} {
			hv := decideCmd(tc.cmd, p, holder, mode)
			wantVerdict(t, "holder "+string(mode)+" "+tc.cmd, hv, tc.holderOut, "unresolved")
			if tc.holderOut == VerdictNone && !strings.Contains(hv.Reason, "decided by held") {
				t.Errorf("holder %s: reason %q doesn't name the grant", tc.cmd, hv.Reason)
			}
			v := decideCmd(tc.cmd, p, lacking, mode)
			wantVerdict(t, "bound "+string(mode)+" "+tc.cmd, v, VerdictDeny, "unresolved", tc.hint)
			if v.Rule != RuleUnresolved {
				t.Errorf("%s: rule %q, want unresolved", tc.cmd, v.Rule)
			}
			if strings.Contains(v.Reason, "merge-exec.sh") || strings.Contains(v.Reason, "q.graphql") {
				t.Errorf("%s: reason %q quotes the command", tc.cmd, v.Reason)
			}
		}
		wantVerdict(t, "not-dispatched "+tc.cmd, decideCmd(tc.cmd, p, nd, "bypassPermissions"), tc.undispOut)
		wantVerdict(t, "record-unusable "+tc.cmd, decideCmd(tc.cmd, p, unusable(authority.ReasonRecordMissing), "default"), VerdictDeny, tc.hint)
	}
	// A command rule matched only through a glob word is unresolved too.
	wantVerdict(t, "glob curl, bound", decideCmd("cu*l x", p, holder, "default"), VerdictDeny, "could match deny rule curl")
	wantVerdict(t, "glob curl, lacking", decideCmd("cu*l x", p, lacking, "default"), VerdictDeny, "could match deny rule curl")
	wantVerdict(t, "glob curl, not-dispatched", decideCmd("cu*l x", p, nd, "default"), VerdictAsk)
}

// TestDecideReleaseRoutesUnderBypass: AC 8. A bound session lacking
// cut-release under bypassPermissions is denied a bare-name tag push (the
// name read from a loose refs/tags file in a temporary repository) and a
// release workflow run; a holder is allowed both; a not-dispatched session
// is allowed the tag push and asked the workflow. A name under neither ref
// directory is denied to a dispatched session lacking cut-release, and
// allowed to the holder and to a not-dispatched one, since everything it
// could be is allowed for them.
func TestDecideReleaseRoutesUnderBypass(t *testing.T) {
	repo := t.TempDir()
	writeFile(t, filepath.Join(repo, ".git", "refs", "tags", "v1.2.3"), "0123456789abcdef0123456789abcdef01234567\n")
	writeFile(t, filepath.Join(repo, ".git", "refs", "heads", "feat"), "0123456789abcdef0123456789abcdef01234567\n")
	p := Floor()
	lacking := bound(authority.Autonomous, "bypassPermissions", authority.MergePR, authority.CloseIssue)
	holder := bound(authority.Autonomous, "bypassPermissions", allAuthorities...)
	nd := notDispatched(false)
	decide := func(cmd string, b Binding) Verdict {
		return Decide(classifyIn(cmd, p, repo), p, binder(b), "bypassPermissions")
	}
	for _, cmd := range []string{"git push origin v1.2.3", "gh workflow run prepare-release.yml"} {
		wantVerdict(t, "lacking "+cmd, decide(cmd, lacking), VerdictDeny, "needs cut-release")
		wantVerdict(t, "holder "+cmd, decide(cmd, holder), VerdictNone)
	}
	wantVerdict(t, "not-dispatched tag push", decide("git push origin v1.2.3", nd), VerdictNone)
	wantVerdict(t, "not-dispatched workflow", decide("gh workflow run prepare-release.yml", nd), VerdictAsk)
	wantVerdict(t, "lacking branch push", decide("git push origin feat", lacking), VerdictNone)
	wantVerdict(t, "lacking unknown name", decide("git push origin nosuch", lacking), VerdictDeny, "unresolved (ref)")
	// An unknown name could be tag-push or protected-push, both allowed for
	// a not-dispatched session, so the unresolved rule allows it.
	wantVerdict(t, "not-dispatched unknown name", decide("git push origin nosuch", nd), VerdictNone)
	wantVerdict(t, "holder unknown name", decide("git push origin nosuch", holder), VerdictNone)
}

// TestDecideBindsOnlyWhenNeeded: a call with no gated operation, no rule
// match and no ask never reads the binding; a gated one does, once.
func TestDecideBindsOnlyWhenNeeded(t *testing.T) {
	p := Floor()
	fail := func() (Binding, error) {
		t.Error("bind called for a command that needs no binding")
		return Binding{}, errors.New("unexpected")
	}
	for _, cmd := range []string{"git status", "ls -la", "echo 'gh pr merge 12'", "curl x"} {
		v := Decide(classify(cmd, p), p, fail, "default")
		if v.Check != nil {
			t.Errorf("%s: check answer attached without a binding", cmd)
		}
	}
	calls := 0
	count := func() (Binding, error) { calls++; return notDispatched(false), nil }
	Decide(classify("gh pr merge 1 && gh issue close 2 && gh auth switch", p), p, count, "default")
	if calls != 1 {
		t.Errorf("bind called %d times, want 1", calls)
	}
}

// TestDecideBindFailureNeverWidens: a binding that can't be read turns a
// call that needed it into the failure verdict, deny with Failure set,
// whatever the session is, and leaves a call that didn't alone.
func TestDecideBindFailureNeverWidens(t *testing.T) {
	p := Floor()
	fail := func() (Binding, error) { return Binding{}, errors.New("mapping unreadable") }
	for _, cmd := range []string{"gh pr close 5", "git push origin v1", "gh auth switch", "./land-merge.sh 1", "mywrap gh pr merge 1"} {
		v := Decide(classify(cmd, p), p, fail, "default")
		wantVerdict(t, cmd, v, VerdictDeny, "the gate failed (bind)")
		if v.Failure != FailureBind || v.Check != nil {
			t.Errorf("%s: failure %q check %v, want failure %q and no check", cmd, v.Failure, v.Check, FailureBind)
		}
	}
	v := Decide(classify("ls", p), p, fail, "default")
	wantVerdict(t, "ls", v, VerdictNone)
	if v.Failure != "" {
		t.Errorf("ls: failure %q, want none", v.Failure)
	}

	// An unknown state is judged as record-unusable, never as
	// not-dispatched.
	odd := notDispatched(false)
	odd.State = "something-new"
	wantVerdict(t, "unknown state pr close", decideCmd("gh pr close 5", p, odd, "bypassPermissions"), VerdictDeny)
}

// TestDecideFixedMappingsAndGateWrite: a fixed mapping gives its verdict to
// every session; gate-write is denied to every session.
func TestDecideFixedMappingsAndGateWrite(t *testing.T) {
	p := Floor()
	p.Operations[shellops.IssueClose] = Deny
	holder := bound(authority.Autonomous, "", allAuthorities...)
	for _, b := range []Binding{holder, notDispatched(false)} {
		v := decideCmd("gh issue close 34", p, b, "default")
		wantVerdict(t, "fixed deny", v, VerdictDeny, "issue-close is mapped to deny")
		if v.Rule != "operation:issue-close" {
			t.Errorf("fixed deny rule %q", v.Rule)
		}
		in := Input{Operations: []shellops.Operation{{Kind: shellops.GateWrite}}}
		g := Decide(in, p, binder(b), "default")
		wantVerdict(t, "gate-write", g, VerdictDeny, "gate-write")
		if g.Rule != RuleGateWrite {
			t.Errorf("gate-write rule %q", g.Rule)
		}
	}
}

// TestDispatchHarnessRuleAsks: niwa dispatch with a harness that isn't
// literally claude is a built-in ask rule.
func TestDispatchHarnessRuleAsks(t *testing.T) {
	p := Floor()
	nd := notDispatched(false)
	holder := bound(authority.Autonomous, "", allAuthorities...)
	cases := []struct {
		cmd, def string
		ask      bool
	}{
		{"niwa dispatch --harness codex 'do it'", "", true},
		{"niwa dispatch --harness=codex 'do it'", "", true},
		{`niwa dispatch --harness "$H" 'do it'`, "", true},
		{"niwa dispatch --harness claude 'do it'", "codex", false},
		{"NIWA_DISPATCH_HARNESS=codex niwa dispatch 'do it'", "", true},
		{"env NIWA_DISPATCH_HARNESS=codex niwa dispatch 'do it'", "", true},
		{"NIWA_DISPATCH_HARNESS=claude niwa dispatch 'do it'", "codex", false},
		{"niwa dispatch 'do it'", "", false},
		{"niwa dispatch 'do it'", "claude", false},
		{"niwa dispatch 'do it'", "codex", true},
		{"niwa --no-progress dispatch 'do it'", "codex", true},
		{"niwa dispatch -- --harness codex", "", false},
		{"niwa list", "codex", false},
	}
	for _, tc := range cases {
		in := classify(tc.cmd, p)
		in.DefaultHarness = tc.def
		v := Decide(in, p, binder(nd), "default")
		want := VerdictNone
		if tc.ask {
			want = VerdictAsk
		}
		wantVerdict(t, tc.cmd+" (default "+tc.def+")", v, want)
		if tc.ask {
			if v.Rule != RuleCommandPrefix+DispatchHarnessText {
				t.Errorf("%s: rule %q", tc.cmd, v.Rule)
			}
			wantVerdict(t, "bound bypass "+tc.cmd, Decide(in, p, binder(holder), "bypassPermissions"), VerdictDeny, "harness other than claude")
		}
	}
}

// TestCouldBeGated: the policy-failure rule fails a call that could be
// gated and lets an ordinary one through.
func TestCouldBeGated(t *testing.T) {
	o := Floor().ShellopsOptions()
	cases := []struct {
		cmd  string
		tool string
		want bool
	}{
		{"gh pr view 1", "Bash", true},
		{"git status", "Bash", true},
		{"ls -la", "Bash", false},
		{"echo hello > notes.txt", "Monitor", false},
		{"bash run.sh", "Bash", true},
		{"./scripts/run.sh", "Bash", true},
		{"python3 x.py", "Bash", true},
		{"\"$X\" arg", "Bash", true},
		{"mywrap gh pr merge 1", "Bash", true},
		// Every name the classifier reads as a shell can run a script.
		{"rbash ./run", "Bash", true},
		{"rbash run", "Bash", true},
		{"rbash -s", "Bash", true},
		{"rbash", "Bash", true},
		{"ksh93 ./run", "Bash", true},
		{"ksh93", "Bash", true},
		{"/bin/ksh93 ./run", "Bash", true},
		{"rksh ./run", "Bash", true},
		{"rzsh ./run", "Bash", true},
		{"oksh ./run", "Bash", true},
		{"loksh ./run", "Bash", true},
		{"pdksh ./run", "Bash", true},
		{"lksh ./run", "Bash", true},
		{"bash5 ./run", "Bash", true},
		{"bash5.2 ./run", "Bash", true},
		{"bash-5.2 ./run", "Bash", true},
		{"zsh-5.9 ./run", "Bash", true},
		{"zsh-static ./run", "Bash", true},
		{"bash-static ./run", "Bash", true},
		{"mksh-R59 ./run", "Bash", true},
		{"yash ./run", "Bash", true},
		{"ash ./run", "Bash", true},
		{"posh ./run", "Bash", true},
		{"toybox sh ./run", "Bash", true},
		{"busybox sh ./run", "Bash", true},
		{"rsh host uptime", "Bash", false},
		{"bashful run", "Bash", false},
		{"", "mcp__github__get_issue", true},
		{"", "Edit", false},
	}
	for _, tc := range cases {
		res := shellops.Classify(tc.cmd, o)
		if got := CouldBeGated(res, tc.tool); got != tc.want {
			t.Errorf("CouldBeGated(%q, %s) = %v, want %v", tc.cmd, tc.tool, got, tc.want)
		}
	}
}

// TestReasonsStayInVocabulary: reasons never quote command text, stay under
// the cap, and a check reason outside the vocabulary prints as unknown.
func TestReasonsStayInVocabulary(t *testing.T) {
	p := Floor()
	odd := unusable("evil\x1b[31m text")
	v := decideCmd("gh pr merge 12", p, odd, "default")
	wantVerdict(t, "odd check reason", v, VerdictDeny, "record unusable (unknown)")
	long := strings.Repeat("x", 1000)
	p.Commands.Deny = append(p.Commands.Deny, CommandRule{Text: "verylong " + long, Words: []string{"verylong", long}})
	v = Decide(classify("verylong "+long, p), p, binder(notDispatched(false)), "default")
	if v.Verdict != VerdictDeny || len(v.Reason) > MaxReason {
		t.Errorf("long rule: verdict %q, reason length %d", v.Verdict, len(v.Reason))
	}
	secret := "hunter2-secret-token"
	for _, cmd := range []string{
		"gh issue close " + secret,
		"mywrap gh pr merge " + secret,
		"curl https://" + secret,
		"git push --force origin " + secret,
	} {
		for _, b := range []Binding{bound(authority.Autonomous, "", authority.MergePR), notDispatched(false), unusable("")} {
			v := decideCmd(cmd, Floor(), b, "default")
			if strings.Contains(v.Reason, secret) || strings.Contains(v.Rule, secret) {
				t.Errorf("%s: reason %q / rule %q quotes the command", cmd, v.Reason, v.Rule)
			}
		}
	}
}

func writeFile(t *testing.T, p, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestGateNotHeldMatchesCheckWhateverThePoint: the gate refuses a not-held
// authority with the check's holds/needs text, and its verdict doesn't move
// whatever the point answer for that authority says, or whether there is one.
func TestGateNotHeldMatchesCheckWhateverThePoint(t *testing.T) {
	p := Floor()
	b := bound(authority.Autonomous, "default", authority.MergePR, authority.CloseIssue)
	text := b.Points[authority.CutRelease].Source
	if want := "holds merge-pr,close-issue; needs cut-release"; text != want {
		t.Fatalf("check's cut-release source = %q, want %q", text, want)
	}
	for _, mode := range []Mode{"default", "bypassPermissions"} {
		base := decideCmd("gh release create --draft v1", p, b, mode)
		if !strings.Contains(base.Reason, text) {
			t.Errorf("%s: reason %q lacks the check's %q", mode, base.Reason, text)
		}
		for _, point := range []*authority.CheckPoint{
			{Point: "cut-release", Decider: "session", AuthorExclusion: "off", Source: "workspace"},
			{Point: "cut-release", Decider: "person", AuthorExclusion: "on", Source: text},
			nil,
		} {
			alt := b
			alt.Points = map[authority.Authority]authority.CheckPoint{}
			for k, v := range b.Points {
				alt.Points[k] = v
			}
			delete(alt.Points, authority.CutRelease)
			if point != nil {
				alt.Points[authority.CutRelease] = *point
			}
			v := decideCmd("gh release create --draft v1", p, alt, mode)
			if v.Verdict != base.Verdict || v.Reason != base.Reason || v.Rule != base.Rule {
				t.Errorf("%s, point %+v: %+v, want %+v", mode, point, v, base)
			}
		}
	}
}

// TestBuiltinReleaseRulesDenyAGatedSession: niwa release add and withdraw
// are denied to every gated session, bound or not dispatched, whatever the
// workspace's [gate] table declares, in every shape a [gate.commands] deny
// rule on niwa destroy matches; niwa release list and log are allowed.
func TestBuiltinReleaseRulesDenyAGatedSession(t *testing.T) {
	// A declared table whose command lists are empty replaces the floor's:
	// the built-in release rules still stand.
	declared := Floor()
	declared.FromFloor = false
	declared.Commands = Commands{Deny: []CommandRule{}, Ask: []CommandRule{}}
	holder := bound(authority.Autonomous, "", allAuthorities...)
	nd := notDispatched(false)
	denied := []struct{ line, rule string }{
		{"niwa release add inst --repo tools/app --branch feature --pr 7", "niwa release add"},
		{"niwa release add inst --repo tools/app --branch feature --pr 7 --unchecked", "niwa release add"},
		{"niwa release withdraw inst --repo tools/app --branch feature", "niwa release withdraw"},
		{"/usr/local/bin/niwa release add inst --repo r --branch b --pr 7", "niwa release add"},
		{"NIWA_DISPATCH_ID= niwa release add inst --repo r --branch b --pr 7", "niwa release add"},
		{"env -u NIWA_DISPATCH_ID niwa release withdraw inst --repo r --branch b", "niwa release withdraw"},
		{"cd /tmp && niwa release add inst --repo r --branch b --pr 7", "niwa release add"},
		{"echo x | xargs niwa release add", "niwa release add"},
		{"echo release add | xargs niwa", "niwa release add"},
		{"ls | xargs niwa", "niwa release add"},
		{`niwa release "$verb" inst`, "niwa release add"},
		{`niwa "$cmd"`, "niwa release add"},
	}
	for _, p := range []struct {
		name string
		p    Policy
	}{{"floor", Floor()}, {"declared table", declared}} {
		for _, tc := range denied {
			for _, b := range []struct {
				name string
				b    Binding
			}{{"bound", holder}, {"not dispatched", nd}} {
				for _, mode := range []Mode{"default", "bypassPermissions"} {
					label := p.name + " " + b.name + " " + string(mode) + ": " + tc.line
					v := decideCmd(tc.line, p.p, b.b, mode)
					wantVerdict(t, label, v, VerdictDeny)
					// Under the floor a run-time word matches its niwa
					// reap rule first; the declared table has no rule
					// of its own, so the built-in one is what denies.
					if p.name == "declared table" && v.Rule != RuleCommandPrefix+tc.rule {
						t.Errorf("%s: rule %q, want %q", label, v.Rule, RuleCommandPrefix+tc.rule)
					}
				}
			}
		}
		for _, line := range []string{
			"niwa release list inst",
			"niwa release log",
			"niwa release log inst",
			"echo release list | xargs echo",
			"niwa list",
		} {
			for _, b := range []Binding{holder, nd} {
				if v := decideCmd(line, p.p, b, "default"); v.Verdict != VerdictNone {
					t.Errorf("%s %s: verdict %q (rule %q), want none", p.name, line, v.Verdict, v.Rule)
				}
			}
		}
	}

	// A glob word that could expand to add matches only possibly: a
	// dispatched session is denied, one no dispatch started gets the ask a
	// possible deny rule gives, the same undispatched default a glob-word
	// niwa destroy rule gets.
	destroy, _ := ParseCommandRule("niwa destroy")
	withDestroy := Floor()
	withDestroy.Commands.Deny = append(withDestroy.Commands.Deny, destroy)
	for _, pair := range [][2]string{
		{"niwa release ad? inst", "niwa des?roy inst"},
		{"niwa release add inst", "niwa destroy inst"},
	} {
		for _, b := range []Binding{holder, nd} {
			rel := decideCmd(pair[0], withDestroy, b, "default")
			des := decideCmd(pair[1], withDestroy, b, "default")
			if rel.Verdict != des.Verdict {
				t.Errorf("%q gives %q but %q gives %q; want the same verdict", pair[0], rel.Verdict, pair[1], des.Verdict)
			}
		}
	}
	if v := decideCmd("niwa release ad? inst", Floor(), nd, "default"); v.Verdict != VerdictAsk {
		t.Errorf("glob word, not dispatched: verdict %q, want ask", v.Verdict)
	}
	if v := decideCmd("niwa release ad? inst", Floor(), holder, "default"); v.Verdict != VerdictDeny {
		t.Errorf("glob word, bound: verdict %q, want deny", v.Verdict)
	}
}
