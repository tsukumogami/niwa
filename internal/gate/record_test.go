package gate

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gaterecord"
	"github.com/tsukumogami/niwa/internal/shellops"
)

func need(a authority.Authority, held bool) gaterecord.Need {
	return gaterecord.Need{Authority: string(a), Held: held}
}

// oneStep is v's only step.
func oneStep(t *testing.T, label string, v Verdict) gaterecord.Step {
	t.Helper()
	if len(v.Steps) != 1 {
		t.Fatalf("%s: steps %+v, want one", label, v.Steps)
	}
	return v.Steps[0]
}

// Every outcome of a guarded step is recorded with the operation, its
// verdict, the authorities it needs and niwa's own words for why.
func TestStepsRecorded(t *testing.T) {
	const bypass = Mode("bypassPermissions")
	p := Floor()
	holder := bound(authority.Autonomous, "default", authority.MergePR)
	merge := func(verdict, reason string, needs ...gaterecord.Need) gaterecord.Step {
		return gaterecord.Step{Operation: "pr-merge", Verdict: verdict, Needs: needs, Reason: reason}
	}
	for _, tc := range []struct {
		name, cmd string
		b         Binding
		mode      Mode
		want      gaterecord.Step
	}{
		{"passed", "gh pr merge 12", holder, bypass, merge(VerdictNone, "holds merge-pr", need(authority.MergePR, true))},
		{"not held", "gh pr merge 12", bound(authority.Autonomous, "default"), bypass,
			merge(VerdictDeny, "holds none; needs merge-pr (pr-merge)", need(authority.MergePR, false))},
		{"asked", "gh release create v1", holder, "default", gaterecord.Step{Operation: "release-create", Verdict: VerdictAsk,
			Needs: []gaterecord.Need{need(authority.CutRelease, false)}, Reason: "holds merge-pr; needs cut-release (release-create)"}},
		{"ask in a mode that doesn't prompt", "gh release create v1", holder, bypass, gaterecord.Step{Operation: "release-create", Verdict: VerdictDeny,
			Needs: []gaterecord.Need{need(authority.CutRelease, false)}, Reason: "holds merge-pr; needs cut-release (release-create)" + recordNoPrompt}},
		{"could be a release workflow", "gh run rerun 123 --failed", holder, bypass, gaterecord.Step{Operation: "unresolved", Verdict: VerdictDeny,
			Possible: true, Needs: []gaterecord.Need{need(authority.CutRelease, false)}, Reason: "unresolved (unlisted-workflow); could be release-workflow"}},
	} {
		if got := oneStep(t, tc.name, decideCmd(tc.cmd, p, tc.b, tc.mode)); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s:\n got %+v\nwant %+v", tc.name, got, tc.want)
		}
	}

	// The point's decider, an unusable record and a dispatch marker each
	// have their own reason, and only a bound session holds anything.
	for name, tc := range map[string]struct {
		b    Binding
		held bool
		has  string
	}{
		"strict":          {bound(authority.Strict, "default", authority.MergePR), true, "settled by person"},
		"unusable":        {unusable("record-missing"), false, "record unusable"},
		"dispatch marker": {notDispatched(true), false, "dispatch marker"},
	} {
		st := oneStep(t, name, decideCmd("gh pr merge 12", p, tc.b, "default"))
		if st.Verdict != VerdictDeny || !strings.Contains(st.Reason, tc.has) || !slices.Equal(st.Needs, []gaterecord.Need{need(authority.MergePR, tc.held)}) {
			t.Errorf("%s: %+v, want a deny saying %q", name, st, tc.has)
		}
	}
}

// A call with no guarded step has none to record, and one with several has
// one for each, whatever each one's verdict.
func TestStepsOfOneCall(t *testing.T) {
	p := Floor()
	b := bound(authority.Autonomous, "default", authority.MergePR)
	for _, cmd := range []string{"ls -la", "git status", "gh pr view 12", "echo gh pr merge 12"} {
		if v := decideCmd(cmd, p, b, "default"); v.Steps != nil {
			t.Errorf("%s: steps %+v, want none", cmd, v.Steps)
		}
	}
	v := decideCmd("gh pr merge 12 && gh issue close 34", p, b, "default")
	if len(v.Steps) != 2 || v.Steps[0].Operation != "pr-merge" || v.Steps[0].Verdict != VerdictNone ||
		v.Steps[1].Operation != "issue-close" || v.Steps[1].Verdict != VerdictDeny {
		t.Errorf("steps %+v, want the merge passed and the close denied", v.Steps)
	}
}

// One item can stand for several operations: each has a step of its own,
// with its own authorities.
func TestStepsOfAnItemWithTwoGuards(t *testing.T) {
	p := Floor()
	merge, tag := shellops.Operation{Kind: shellops.PRMerge}, shellops.Operation{Kind: shellops.TagPush}
	it := &item{op: &merge, rule: "operation:pr-merge", sev: sevDeny, guards: func() []guard { return []guard{opGuard(&merge, p), opGuard(&tag, p)} }}
	b := bound(authority.Autonomous, "", authority.MergePR)
	got := recordSteps([]*item{it}, reading{ok: true, b: b, s: sessBound})
	want := []gaterecord.Step{
		{Operation: "pr-merge", Verdict: VerdictDeny, Needs: []gaterecord.Need{need(authority.MergePR, true)}, Reason: "holds merge-pr"},
		{Operation: "tag-push", Verdict: VerdictDeny, Needs: []gaterecord.Need{need(authority.CutRelease, false)}, Reason: "holds merge-pr; needs cut-release (tag-push)"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("steps\n got %+v\nwant %+v", got, want)
	}
	if got := failedSteps([]*item{it}); len(got) != 2 || got[0].Operation != "pr-merge" || got[1].Operation != "tag-push" {
		t.Errorf("failed steps %+v, want both", got)
	}
}

// A fault while the steps are built leaves the verdict and the document the
// hook prints as they were, and no steps.
func TestStepFaultChangesNoVerdict(t *testing.T) {
	p := Floor()
	b := bound(authority.Autonomous, "default", authority.MergePR)
	commands := []string{"gh pr merge 12", "gh pr merge 12 && gh issue close 34", "gh release create v1", "niwa authority bind-root", "ls"}
	decide := func(cmd string) (Verdict, string) {
		v := decideCmd(cmd, p, b, "default")
		doc, err := json.Marshal(NewHookDoc(v))
		if err != nil {
			t.Fatal(err)
		}
		return v, string(doc)
	}
	type decided struct {
		v   Verdict
		doc string
	}
	var want []decided
	for _, cmd := range commands {
		v, doc := decide(cmd)
		if cmd != "ls" && len(v.Steps) == 0 {
			t.Fatalf("%s: no steps without a fault", cmd)
		}
		v.Steps = nil
		want = append(want, decided{v, doc})
	}

	faults := 0
	old := guardStep
	t.Cleanup(func() { guardStep = old })
	guardStep = func(guard, *item, reading) gaterecord.Step {
		faults++
		panic("building a step")
	}
	for i, cmd := range commands {
		if v, doc := decide(cmd); !reflect.DeepEqual(v, want[i].v) || doc != want[i].doc {
			t.Errorf("%s: decided %+v and prints %s, want %+v and %s", cmd, v, doc, want[i].v, want[i].doc)
		}
	}
	if faults != len(commands)-1 {
		t.Errorf("%d faults, want one for each guarded command", faults)
	}

	// The operations an item stands for are read in the same place.
	it := &item{rule: "operation:pr-merge", sev: sevDeny, guards: func() []guard { panic("naming the operations") }}
	if got := recordSteps([]*item{it}, reading{}); got != nil {
		t.Errorf("steps %+v, want none", got)
	}
	if got := failedSteps([]*item{it}); got != nil {
		t.Errorf("failed steps %+v, want none", got)
	}
}

// The record can't import the gate, so its limit for a reason and its word for
// an unread grant are its own, and must agree with the gate's.
func TestRecordAgreesWithTheGate(t *testing.T) {
	if MaxReason > gaterecord.MaxReason {
		t.Errorf("a gate reason has up to %d bytes and the record keeps %d", MaxReason, gaterecord.MaxReason)
	}
	if FailureBind != gaterecord.FailureBind {
		t.Errorf("the gate's word for an unread grant is %q and the record's %q", FailureBind, gaterecord.FailureBind)
	}
}

// A script listed under two authorities needs both, and the step says which
// one is held.
func TestStepOfAScriptUnderTwoAuthorities(t *testing.T) {
	p := Floor()
	p.Scripts = map[authority.Authority][]string{authority.MergePR: {"merge-exec.sh"}, authority.CloseIssue: {"merge-exec.sh"}}
	st := oneStep(t, "script", decideCmd("bash /x/merge-exec.sh --pr 12", p, bound(authority.Autonomous, "", authority.MergePR), "default"))
	slices.SortFunc(st.Needs, func(a, b gaterecord.Need) int { return strings.Compare(b.Authority, a.Authority) })
	if st.Operation != "script" || st.Verdict != VerdictDeny || !slices.Equal(st.Needs, []gaterecord.Need{need(authority.MergePR, true), need(authority.CloseIssue, false)}) {
		t.Errorf("step %+v, want both authorities and merge-pr held", st)
	}
}

// A step that could be anything names no authority, since the list would say
// nothing.
func TestStepThatCouldBeAnything(t *testing.T) {
	in := Input{Operations: []shellops.Operation{{Kind: shellops.Unresolved, Reason: ReasonRef, CouldBe: shellops.Catalog}}}
	st := oneStep(t, "any", Decide(in, Floor(), binder(bound(authority.Autonomous, "", allAuthorities...)), "default"))
	if !st.Possible || st.Needs != nil || st.Verdict != VerdictDeny {
		t.Errorf("step %+v, want a possible step with no authority", st)
	}
}

// A grant that can't be read denies the call, and the steps say so and name
// no authority as missing.
func TestStepsWhenTheGrantCannotBeRead(t *testing.T) {
	p := Floor()
	v := Decide(classify("gh pr merge 12", p), p, func() (Binding, error) { return Binding{}, errors.New("/secret/path") }, "default")
	want := gaterecord.Step{Operation: "pr-merge", Verdict: VerdictDeny, Reason: recordNoGrant}
	if st := oneStep(t, "bind", v); v.Failure != FailureBind || !reflect.DeepEqual(st, want) {
		t.Errorf("failure %q step %+v, want %+v", v.Failure, st, want)
	}
}

// The operation bind-root is refused before the grant is read, and is a step
// too.
func TestStepOfBindRoot(t *testing.T) {
	st := oneStep(t, "bind-root", decideCmd("niwa authority bind-root", Floor(), bound(authority.Autonomous, "", allAuthorities...), "default"))
	if st.Operation != RecordBindRoot || st.Verdict != VerdictDeny || st.Needs != nil {
		t.Errorf("step %+v", st)
	}
}

// The reap line that only reads the verdicts passes a reap deny rule, and is
// recorded as passed with niwa's own reason and no authority.
func TestStepOfTheVerdictOnlyReap(t *testing.T) {
	want := gaterecord.Step{Operation: RecordCommandRule, Verdict: VerdictNone, Reason: reasonReapVerdictOnly}
	for _, p := range verdictOnlyPolicies(t) {
		for _, s := range verdictOnlySessions() {
			label := p.name + " " + s.name
			if st := oneStep(t, label, decideCmd(reapVerdictOnlyLine, p.p, s.b, "default")); !reflect.DeepEqual(st, want) {
				t.Errorf("%s: %+v, want %+v", label, st, want)
			}
		}
	}
}

// Command rules, help forms and role lifts are recorded without the rule's,
// the program's or the role's name.
func TestStepsOfCommandRulesNameNothingConfigured(t *testing.T) {
	p, _ := mustPolicy(t, roleAskTable(list("zz-denied"), table("niwa apply", "cut-release")), nil)
	b := withRoles(bound(authority.Autonomous, "default", authority.CutRelease), "zz-role: claude plugin list")
	for _, tc := range []struct{ cmd, verdict, reason string }{
		{"zz-denied now", VerdictDeny, recordRule},
		{"claude mcp add zz", VerdictAsk, recordRule},
		{"claude plugin list", VerdictNone, recordRoleLift},
		{"niwa apply", VerdictNone, "holds cut-release"},
		{"niwa app*", VerdictNone, recordPossibleRule + "; holds cut-release"},
		{"claude --help", VerdictNone, recordHelpForm},
	} {
		st := oneStep(t, tc.cmd, decideCmd(tc.cmd, p, b, "default"))
		if st.Operation != RecordCommandRule || st.Verdict != tc.verdict || st.Reason != tc.reason {
			t.Errorf("%s: %+v, want %s %q", tc.cmd, st, tc.verdict, tc.reason)
		}
	}
	st := oneStep(t, "undispatched", decideCmd("niwa apply", p, notDispatched(false), "default"))
	if st.Verdict != VerdictAsk || st.Reason != recordRule+"; "+recordUndispatched {
		t.Errorf("undispatched: %+v", st)
	}
}

// recorded is v's steps as an entry holds them.
func recorded(t *testing.T, v Verdict) string {
	t.Helper()
	b, err := json.Marshal(v.Steps)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// No step holds text of the command: not its words, its program or its
// quoted text.
func TestStepsHoldNoCommandText(t *testing.T) {
	p := Floor()
	for _, cmd := range []string{
		"zzprog; gh pr merge zzbranch --subject 'zzsubject'",
		"zzdir/gh pr merge 12",
		"bash zzscript-merge.sh; gh release create zztag",
		"$zzvar pr merge 12",
		"gh api -X PUT repos/zzowner/zzrepo/pulls/12/merge",
		"curl https://zzhost/x",
		"claude zzword",
	} {
		for _, b := range []Binding{bound(authority.Autonomous, "", authority.MergePR), bound(authority.Autonomous, ""), notDispatched(false), unusable("zzreason")} {
			v := decideCmd(cmd, p, b, "bypassPermissions")
			if s := recorded(t, v); strings.Contains(s, "zz") {
				t.Errorf("%s: a step holds text of the command: %s", cmd, s)
			}
		}
	}
}

// No step holds an argument, even where the refusal's own reason shows one:
// the word a find names, or a command rule's configured words.
func TestStepsHoldNoArgument(t *testing.T) {
	env, inst := protectFixture(t)
	p, _ := mustPolicy(t, table("commands", table("ask", list("zztool zzsub"))), nil)
	v := decideCmd("zztool zzsub --flag=zzvalue", p, bound(authority.Autonomous, "default"), "default")
	if !strings.Contains(v.Reason, "zztool") {
		t.Fatalf("the refusal %q no longer names the rule; the test needs another", v.Reason)
	}
	if s := recorded(t, v); len(v.Steps) != 1 || strings.Contains(s, "zz") {
		t.Errorf("steps %s", s)
	}
	for _, cmd := range []string{"find . -name 'zz*' -delete", "find $ZZ -newer zzfile -exec rm {} +", "rm -rf $ZZDIR/*"} {
		if s := recorded(t, decideWrite(t, cmd, inst, env, bound(authority.Autonomous, "default"))); strings.Contains(strings.ToLower(s), "zz") {
			t.Errorf("%s: steps %s", cmd, s)
		}
	}
}

// No step holds a path: a refused write whose own message names the path, or
// a role's entry that would lift it, is recorded with a fixed sentence.
func TestStepsHoldNoPath(t *testing.T) {
	env, inst := roleWritesFixture(t)
	other := authority.RoleWrite{Role: "zzrole", Pattern: "public/niwa/.niwa/**", Source: "declared"}
	b := holding("upkeep", []string{"public/dot-niwa/.niwa/hooks/**"}, other)
	named := 0
	for _, cmd := range []string{
		"echo x > .niwa/workspace.toml",
		"echo x > public/niwa/.niwa/hooks/pre.sh",
		"echo x > public/dot-niwa/.niwa/hooks/pre.sh",
		"rm -rf .niwa",
		"echo x > " + inst + "/.niwa/workspace.toml",
	} {
		v := decideWrite(t, cmd, inst, env, b)
		st := oneStep(t, cmd, v)
		if strings.Contains(v.Reason, ".niwa") || strings.Contains(v.Reason, "public") {
			named++
		}
		if st.Operation != "gate-write" || st.Verdict != v.Verdict || st.Reason == "" {
			t.Errorf("%s: step %+v, verdict %s", cmd, st, v.Verdict)
		}
		s := recorded(t, v)
		for _, word := range []string{"public", "workspace.toml", "pre.sh", "zzrole", "upkeep", "/"} {
			if strings.Contains(s, word) {
				t.Errorf("%s: a step holds %q: %s", cmd, word, s)
			}
		}
	}
	if named == 0 {
		t.Error("no refusal named a path, so the test shows nothing")
	}
}

// A git command refused for the ignored files it would remove is recorded with
// a sentence of its own for each cause, and no folder's or file's name.
func TestStepsOfTakes(t *testing.T) {
	env, inst := protectFixture(t)
	for _, f := range []string{"zzheld/.git/HEAD", "zzheld/.claude/zzfile", "zzbig/.git/HEAD", "zzbig/zzsub/zzfile", "zzbig/zzother"} {
		writeFile(t, filepath.Join(inst, f), "{}\n")
	}
	old := maxTakeEntries
	t.Cleanup(func() { maxTakeEntries = old })
	var loop strings.Builder
	for i := range shellops.MaxLoopNames + 1 {
		fmt.Fprintf(&loop, " zz%d", i)
	}
	seen := map[string]bool{}
	for _, tc := range []struct {
		cmd     string
		entries int
		shows   bool
		want    string
	}{
		{"git -C zzheld clean -fdx", old, true, reasonTakes},
		{"git -C zzheld stash --all", old, true, reasonTakes},
		{"git -C zzbig clean -fdx", 1, true, reasonTakesUnread},
		{"for d in" + loop.String() + `; do git clean -fdx "$d"; done`, old, false, reasonTakesMany},
	} {
		maxTakeEntries = tc.entries
		v := decideTakes(tc.cmd, "/bin/bash", inst, env, bound(authority.Autonomous, "default"))
		if strings.Contains(v.Reason, "zz") != tc.shows {
			t.Fatalf("%.40s: the refusal %q; the test needs another command", tc.cmd, v.Reason)
		}
		want := gaterecord.Step{Operation: "gate-write", Verdict: VerdictDeny, Reason: strings.Replace(tc.want, pathMark, "this path", 1)}
		if st := oneStep(t, tc.cmd, v); !reflect.DeepEqual(st, want) {
			t.Errorf("%.40s:\n got %+v\nwant %+v", tc.cmd, st, want)
		}
		if s := recorded(t, v); strings.Contains(s, "zz") || strings.Contains(s, "/") {
			t.Errorf("%.40s: a step holds a name or a path: %s", tc.cmd, s)
		}
		seen[tc.want] = true
	}
	if len(seen) != 3 {
		t.Errorf("%d causes covered, want 3", len(seen))
	}
}
