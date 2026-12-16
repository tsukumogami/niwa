package gate

import (
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/shellops"
)

// toolKinds lists every operation's kind, unresolved included.
func toolKinds(ops []shellops.Operation) []shellops.Kind {
	var out []shellops.Kind
	for _, o := range ops {
		out = append(out, o.Kind)
	}
	return out
}

func hasKind(ks []shellops.Kind, k shellops.Kind) bool {
	for _, x := range ks {
		if x == k {
			return true
		}
	}
	return false
}

// TestClassifyToolMergeByGrant: AC 9. A merge_pull_request tool call is
// pr-merge whatever the server is named; a session bound at autonomous
// holding merge-pr is allowed it under bypassPermissions, one lacking it is
// denied naming what it holds and needs, and the merge exemption never lifts
// a tool call for a session niwa didn't dispatch.
func TestClassifyToolMergeByGrant(t *testing.T) {
	p := Floor()
	p.ExemptInstances = []string{"inst"}
	for _, name := range []string{"mcp__github__merge_pull_request", "mcp__gh2__merge_pull_request", "mcp__GitHub__Merge_Pull_Request"} {
		ops := ClassifyTool(name, map[string]any{"pullNumber": 12.0}, p)
		if len(ops) != 1 || ops[0].Kind != shellops.PRMerge || ops[0].Via != ViaToolPrefix+"merge_pull_request" {
			t.Fatalf("%s: operations %+v, want one pr-merge via the merge_pull_request entry", name, ops)
		}
		in := Input{Operations: ops, Instance: testInstance}
		holder := bound(authority.Autonomous, "bypassPermissions", authority.MergePR)
		v := Decide(in, p, binder(holder), "bypassPermissions")
		wantVerdict(t, "holder "+name, v, VerdictNone)

		lacking := bound(authority.Autonomous, "bypassPermissions", authority.CloseIssue, authority.CutRelease)
		v = Decide(in, p, binder(lacking), "bypassPermissions")
		wantVerdict(t, "lacking "+name, v, VerdictDeny, "holds close-issue,cut-release", "needs merge-pr", "(pr-merge)")
		if v.Rule != RuleToolPrefix+"merge_pull_request" {
			t.Errorf("lacking %s: rule %q, want the tool entry", name, v.Rule)
		}

		v = Decide(in, p, binder(notDispatched(false)), "default")
		wantVerdict(t, "exempt not-dispatched "+name, v, VerdictDeny, "pr-merge is deny")
	}
	if ops := ClassifyTool("Bash", map[string]any{"command": "gh pr merge 1"}, p); ops != nil {
		t.Errorf("a non-tool-server name gave %+v", ops)
	}
}

// TestClassifyToolFieldValue: a <tool>:<field>=<value> entry matches a field
// of that name at any depth with case folded on both name and value, and
// @release matches a listed release workflow. A non-scalar value never
// matches, and a field nested past the depth bound reads as a match for a
// gated entry.
func TestClassifyToolFieldValue(t *testing.T) {
	p := Floor()
	deep := map[string]any{"state": "closed"}
	for i := 0; i < maxToolDepth+5; i++ {
		deep = map[string]any{"wrap": deep}
	}
	cases := []struct {
		label string
		tool  string
		input map[string]any
		want  shellops.Kind
	}{
		{"top level", "update_issue", map[string]any{"state": "closed"}, shellops.IssueClose},
		{"folded name and value", "update_issue", map[string]any{"State": "CLOSED"}, shellops.IssueClose},
		{"nested", "update_issue", map[string]any{"params": map[string]any{"fields": []any{map[string]any{"state": "closed"}}}}, shellops.IssueClose},
		{"past the depth bound", "update_issue", deep, shellops.IssueClose},
		{"pull request", "update_pull_request", map[string]any{"state": "closed"}, shellops.PRClose},
		{"plain entry", "close_issue", nil, shellops.IssueClose},
		{"issue_write", "issue_write", map[string]any{"state": "closed"}, shellops.IssueClose},
		{"release workflow", "run_workflow", map[string]any{"workflow_id": "prepare-release.yml"}, shellops.ReleaseWorkflow},
		{"release workflow folded", "run_workflow", map[string]any{"WORKFLOW_ID": "PREPARE-RELEASE.YML"}, shellops.ReleaseWorkflow},
	}
	for _, tc := range cases {
		ops := ClassifyTool("mcp__github__"+tc.tool, tc.input, p)
		if len(ops) != 1 || ops[0].Kind != tc.want {
			t.Errorf("%s: operations %+v, want one %s", tc.label, ops, tc.want)
		}
	}
	// A value that doesn't match, or isn't a scalar, leaves the tool
	// unmatched: unresolved on a forge server, nothing elsewhere.
	for _, in := range []map[string]any{
		{"state": "open"},
		{"state": []any{"closed"}},
		{"title": "closed"},
		nil,
	} {
		ops := ClassifyTool("mcp__github__update_issue", in, p)
		if len(ops) != 1 || ops[0].Kind != shellops.Unresolved {
			t.Errorf("update_issue %v on a forge server: %+v, want unresolved", in, ops)
		}
		if ops := ClassifyTool("mcp__notes__update_issue", in, p); len(ops) != 0 {
			t.Errorf("update_issue %v on another server: %+v, want none", in, ops)
		}
	}
	ops := ClassifyTool("mcp__github__run_workflow", map[string]any{"workflow_id": "ci.yml"}, p)
	if len(ops) != 1 || ops[0].Kind != shellops.Unresolved {
		t.Errorf("unlisted workflow: %+v, want unresolved", ops)
	}
}

// TestClassifyToolForgeServers: on a server forge_servers lists, a tool that
// matches no gated and no read entry is unresolved, could be every operation
// [gate.tools] keys plus release-create, tag-push and forge-settings; a read
// tool and any tool on another server give nothing. A dispatched session is
// denied the unresolved call naming a rewrite; a not-dispatched one is asked.
func TestClassifyToolForgeServers(t *testing.T) {
	p := Floor()
	for _, name := range []string{"mcp__github__get_issue", "mcp__github__list_pull_requests", "mcp__GITHUB__Search_Code", "mcp__notes__delete_everything"} {
		if ops := ClassifyTool(name, nil, p); len(ops) != 0 {
			t.Errorf("%s: %+v, want none", name, ops)
		}
	}
	for _, name := range []string{"mcp__github__create_branch", "mcp__GitHub__delete_file"} {
		ops := ClassifyTool(name, nil, p)
		if len(ops) != 1 || ops[0].Kind != shellops.Unresolved || ops[0].Reason != ReasonForgeTool {
			t.Fatalf("%s: %+v, want one forge-tool unresolved", name, ops)
		}
		cb := ops[0].CouldBe
		for _, k := range []shellops.Kind{
			shellops.PRMerge, shellops.PRClose, shellops.IssueClose, shellops.ReleaseWorkflow,
			shellops.ReleaseCreate, shellops.TagPush, shellops.ForgeSettings,
		} {
			if !hasKind(cb, k) {
				t.Errorf("%s: could be %v, lacks %s", name, cb, k)
			}
		}
		in := Input{Operations: ops, Instance: testInstance}
		holder := bound(authority.Autonomous, "", allAuthorities...)
		v := Decide(in, p, binder(holder), "default")
		wantVerdict(t, "holder "+name, v, VerdictDeny, "unresolved (forge-tool)", "use a tool the gate lists")
		if v.Rule != RuleUnresolved {
			t.Errorf("holder %s: rule %q, want unresolved", name, v.Rule)
		}
		wantVerdict(t, "not-dispatched "+name, Decide(in, p, binder(notDispatched(false)), "default"), VerdictAsk)
	}

	// A server named with no forge_servers entry has no unresolved rule;
	// listing it brings one, case folded.
	p.Tools.ForgeServers = append(p.Tools.ForgeServers, "Forge2")
	if ops := ClassifyTool("mcp__forge2__create_branch", nil, p); len(ops) != 1 || ops[0].Kind != shellops.Unresolved {
		t.Errorf("listed second forge server: %+v, want unresolved", ops)
	}
}

// TestClassifyToolSplitsKeepTheStrictest: a server name may hold "__", so
// every split after the prefix is tried and their operations are joined.
// TestClassifyToolReleaseEntryAnyCase: a release entry is recognised through
// ToolEntry.IsRelease, so @RELEASE in the field form reads the release
// workflow list as @release does, the same way validation and the overlay
// check recognise it.
func TestClassifyToolReleaseEntryAnyCase(t *testing.T) {
	p := Floor()
	e, ok := ParseToolEntry("run_workflow:workflow_id=@RELEASE")
	if !ok || !e.IsRelease() {
		t.Fatalf("ParseToolEntry: %+v %v, want a release entry", e, ok)
	}
	p.Tools.Operations = map[shellops.Kind][]ToolEntry{shellops.ReleaseWorkflow: {e}}
	ops := ClassifyTool("mcp__github__run_workflow", map[string]any{"workflow_id": "prepare-release.yml"}, p)
	if ks := toolKinds(ops); len(ks) != 1 || ks[0] != shellops.ReleaseWorkflow {
		t.Errorf("@RELEASE entry, listed workflow: kinds %v, want release-workflow", ks)
	}
}

// TestClassifyToolGatedBeatsRead: a tool a read entry and a gated entry both
// match is the gated operation, never a read, in whichever layer each entry
// was declared.
func TestClassifyToolGatedBeatsRead(t *testing.T) {
	p := Floor()
	p.Tools.Read = append(append([]ToolEntry{}, p.Tools.Read...), mustTools("merge_*")...)
	ops := ClassifyTool("mcp__github__merge_pull_request", nil, p)
	if ks := toolKinds(ops); len(ks) != 1 || ks[0] != shellops.PRMerge {
		t.Errorf("read merge_* over gated merge_pull_request: kinds %v, want pr-merge", ks)
	}
}

// TestClassifyToolReadFieldNeedsEveryOccurrence: a read entry with a field
// condition reads a call as read-only only when every field of that name, at
// any depth and with case folded, equals the value. A decoy copy elsewhere in
// the input can't turn an unresolved forge call into a read while the server
// acts on another copy. Gated entries still match on any copy.
func TestClassifyToolReadFieldNeedsEveryOccurrence(t *testing.T) {
	p := Floor()
	p.Tools.Read = append(append([]ToolEntry{}, p.Tools.Read...), mustTools("run_workflow:workflow_id=ci.yml")...)
	deep := map[string]any{"workflow_id": "ci.yml"}
	for i := 0; i < maxToolDepth+5; i++ {
		deep = map[string]any{"wrap": deep}
	}
	for label, in := range map[string]map[string]any{
		"nested decoy":      {"workflow_id": "deploy.yml", "inputs": map[string]any{"workflow_id": "ci.yml"}},
		"case-folded decoy": {"workflow_id": "deploy.yml", "Workflow_ID": "ci.yml"},
		"decoy in a list":   {"workflow_id": "deploy.yml", "steps": []any{map[string]any{"workflow_id": "ci.yml"}}},
		"no field":          {"ref": "main"},
		"past the bound":    deep,
	} {
		// Unresolved, or for the input past the bound the release entry's
		// overflow match; never none.
		if ops := ClassifyTool("mcp__github__run_workflow", in, p); len(ops) == 0 {
			t.Errorf("%s: read as read-only, want a gated or unresolved operation", label)
		}
	}
	for label, in := range map[string]map[string]any{
		"top level":        {"workflow_id": "ci.yml", "ref": "main"},
		"every copy reads": {"workflow_id": "CI.YML", "inputs": map[string]any{"workflow_id": "ci.yml"}},
	} {
		if ops := ClassifyTool("mcp__github__run_workflow", in, p); len(ops) != 0 {
			t.Errorf("%s: %+v, want none", label, ops)
		}
	}
	// A gated entry still matches on any copy.
	ops := ClassifyTool("mcp__github__run_workflow", map[string]any{"workflow_id": "ci.yml", "inputs": map[string]any{"workflow_id": "prepare-release.yml"}}, p)
	if ks := toolKinds(ops); len(ks) != 1 || ks[0] != shellops.ReleaseWorkflow {
		t.Errorf("release copy beside a read copy: kinds %v, want release-workflow", ks)
	}
}

func TestClassifyToolSplitsKeepTheStrictest(t *testing.T) {
	p := Floor()
	ops := ClassifyTool("mcp__my__srv__merge_pull_request", nil, p)
	if ks := toolKinds(ops); len(ks) != 1 || ks[0] != shellops.PRMerge {
		t.Errorf("server with __: kinds %v, want pr-merge", ks)
	}
	// github + x__get_issue is an unlisted forge tool; github__x + get_issue
	// is a read on another server. The union keeps the unresolved reading.
	ops = ClassifyTool("mcp__github__x__get_issue", nil, p)
	if ks := toolKinds(ops); !hasKind(ks, shellops.Unresolved) {
		t.Errorf("ambiguous split: kinds %v, want the unresolved reading kept", ks)
	}
	// No tool part at all: the whole rest is the server.
	if ops := ClassifyTool("mcp__github", nil, p); len(ops) != 1 || ops[0].Kind != shellops.Unresolved {
		t.Errorf("no tool part on a forge server: %+v, want unresolved", ops)
	}
}
