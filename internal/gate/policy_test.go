package gate

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/shellops"
)

// TestNarrows covers every pair of the narrowing rule: allow to anything,
// ask to deny, an authority to deny, and nothing else.
func TestNarrows(t *testing.T) {
	merge, closeIssue := Decision(authority.MergePR), Decision(authority.CloseIssue)
	tests := []struct {
		lower, upper Decision
		want         bool
	}{
		{Allow, Allow, true},
		{Allow, Ask, true},
		{Allow, Deny, true},
		{Allow, merge, true},
		{Ask, Ask, true},
		{Ask, Deny, true},
		{Ask, Allow, false},
		{Ask, merge, false},
		{merge, merge, true},
		{merge, Deny, true},
		{merge, Ask, false},
		{merge, Allow, false},
		{merge, closeIssue, false},
		{Deny, Deny, true},
		{Deny, Ask, false},
		{Deny, Allow, false},
		{Deny, merge, false},
	}
	for _, tt := range tests {
		if got := Narrows(tt.lower, tt.upper); got != tt.want {
			t.Errorf("Narrows(%s, %s) = %v, want %v", tt.lower, tt.upper, got, tt.want)
		}
	}
}

// TestParseDecision: the authorities internal/authority knows and the three
// verdicts are accepted, matched exactly; nothing else is.
func TestParseDecision(t *testing.T) {
	for _, s := range append(authority.AuthorityNames(), "deny", "ask", "allow") {
		if _, ok := ParseDecision(s); !ok {
			t.Errorf("ParseDecision(%q) rejected", s)
		}
	}
	for _, s := range []string{"", "Deny", "merge", "merge-pr ", "approve-pr", "block"} {
		if _, ok := ParseDecision(s); ok {
			t.Errorf("ParseDecision(%q) accepted", s)
		}
	}
}

// TestCatalogDefaults: each operation's built-in undispatched verdict and the
// values it accepts.
func TestCatalogDefaults(t *testing.T) {
	want := map[shellops.Kind]Decision{
		shellops.PRMerge: Deny, shellops.PRClose: Allow, shellops.IssueClose: Ask,
		shellops.ReleaseCreate: Ask, shellops.ReleaseWorkflow: Ask, shellops.TagPush: Allow,
		shellops.ProtectedPush: Allow, shellops.ForcePush: Ask,
		shellops.RepoDelete: Deny, shellops.ForgeSettings: Deny, shellops.GateWrite: Deny, shellops.SecretRead: Deny,
		shellops.Script: Allow,
	}
	for _, k := range shellops.Catalog {
		got, ok := Default(k)
		if !ok || got != want[k] {
			t.Errorf("Default(%s) = %q, %v; want %q", k, got, ok, want[k])
		}
	}
	if _, ok := Default(shellops.Posting); ok {
		t.Error("Default(posting) should be outside the catalog")
	}
	for _, k := range []shellops.Kind{shellops.RepoDelete, shellops.ForgeSettings, shellops.GateWrite, shellops.SecretRead} {
		for _, d := range []Decision{Ask, Allow, Decision(authority.MergePR)} {
			if Accepts(k, d) {
				t.Errorf("Accepts(%s, %s) = true, want deny only", k, d)
			}
		}
		if !Accepts(k, Deny) {
			t.Errorf("Accepts(%s, deny) = false", k)
		}
	}
	if !Accepts(shellops.ForcePush, Allow) || !Accepts(shellops.ProtectedPush, Decision(authority.MergePR)) {
		t.Error("an ordinary operation should accept every decision")
	}
	if Mappable(shellops.Script) || Accepts(shellops.Script, Allow) {
		t.Error("script is not mappable in [gate.operations]")
	}
}

// TestFloor: the floor's mappings and data match the design.
func TestFloor(t *testing.T) {
	p := Floor()
	wantOps := map[shellops.Kind]Decision{
		shellops.PRMerge: "merge-pr", shellops.PRClose: "close-issue", shellops.IssueClose: "close-issue",
		shellops.ReleaseCreate: "cut-release", shellops.ReleaseWorkflow: "cut-release", shellops.TagPush: "cut-release",
		shellops.ProtectedPush: Allow, shellops.ForcePush: Ask,
		shellops.RepoDelete: Deny, shellops.ForgeSettings: Deny, shellops.GateWrite: Deny, shellops.SecretRead: Deny,
	}
	if !reflect.DeepEqual(p.Operations, wantOps) {
		t.Errorf("floor operations = %v", p.Operations)
	}
	if got := p.Scripts[authority.MergePR]; !reflect.DeepEqual(got, []string{"merge-exec.sh", "land-merge.sh", "coord-merge.sh"}) {
		t.Errorf("floor merge-pr scripts = %v", got)
	}
	if got := ruleTexts(p.Commands.Deny); !reflect.DeepEqual(got, []string{"curl", "wget", "nc", "ncat", "netcat", "gh repo delete", "niwa reap"}) {
		t.Errorf("floor deny rules = %v", got)
	}
	if got := ruleTexts(p.Commands.Ask); !reflect.DeepEqual(got, []string{"gh auth switch", "unset GH_TOKEN"}) {
		t.Errorf("floor ask rules = %v", got)
	}
	if len(p.ProtectedBranches) != 0 || len(p.ReleaseWorkflows) != 5 {
		t.Errorf("floor branches %v, workflows %v", p.ProtectedBranches, p.ReleaseWorkflows)
	}
	if !reflect.DeepEqual(p.Tools.ForgeServers, []string{"github"}) || len(p.Tools.Read) != 3 ||
		len(p.Tools.Operations[shellops.IssueClose]) != 3 {
		t.Errorf("floor tools = %+v", p.Tools)
	}
	rw := p.Tools.Operations[shellops.ReleaseWorkflow]
	if len(rw) != 1 || rw[0].Tool != "run_workflow" || rw[0].Field != "workflow_id" || rw[0].Value != ReleaseValue {
		t.Errorf("run_workflow:@release = %+v", rw)
	}
	// Each call is a fresh copy.
	p.Operations[shellops.PRMerge] = Deny
	if Floor().Operations[shellops.PRMerge] != "merge-pr" {
		t.Error("Floor shares state between calls")
	}
}

func ruleTexts(rules []CommandRule) []string {
	out := make([]string, len(rules))
	for i, r := range rules {
		out[i] = r.Text
	}
	return out
}

// TestCommandRuleMatch covers the matching rules: whole words with case
// folded, gh and git subcommand words exact, the trailing "." prefix, the
// command word by file name, git's and git config's options skipped, and
// "git config set <key>".
func TestCommandRuleMatch(t *testing.T) {
	tests := []struct {
		rule string
		argv []string
		want bool
	}{
		{"curl", []string{"curl", "https://example.com"}, true},
		{"curl", []string{"/usr/bin/curl", "-s", "x"}, true},
		{"curl", []string{"CURL", "x"}, true},
		{"curl", []string{"curlie", "x"}, false},
		{"curl", []string{"echo", "curl"}, false},
		{"nc", []string{"nc", "-l", "8080"}, true},
		{"gh repo delete", []string{"gh", "repo", "delete", "o/r", "--yes"}, true},
		{"gh repo delete", []string{"gh", "repo", "view"}, false},
		{"gh repo delete", []string{"gh", "Repo", "delete"}, false},
		{"gh repo delete", []string{"gh", "repo"}, false},
		{"gh config set pager", []string{"gh", "config", "set", "PAGER", "less"}, true},
		{"niwa reap", []string{"niwa", "reap"}, true},
		{"niwa reap", []string{"NIWA", "REAP"}, true},
		{"unset GH_TOKEN", []string{"unset", "GH_TOKEN"}, true},
		{"unset GH_TOKEN", []string{"unset", "GH_TOKEN_X"}, false},
		{"git config alias.", []string{"git", "config", "alias.m", "!gh pr merge"}, true},
		{"git config alias.", []string{"git", "config", "--global", "alias.m", "x"}, true},
		{"git config alias.", []string{"git", "config", "--file", "f", "alias.m", "x"}, true},
		{"git config alias.", []string{"git", "config", "ALIAS.m", "x"}, true},
		{"git config alias.", []string{"git", "config", "set", "alias.m", "x"}, true},
		{"git config alias.", []string{"git", "config", "set", "--global", "alias.m", "x"}, true},
		{"git config alias.", []string{"git", "-C", "/tmp", "-c", "a=b", "config", "alias.m", "x"}, true},
		{"git config alias.", []string{"git", "config", "user.name", "x"}, false},
		{"git config alias.", []string{"git", "Config", "alias.m", "x"}, false},
		{"git config core.pager", []string{"git", "config", "core.pager", "less"}, true},
		{"git config core.pager", []string{"git", "config", "set", "core.pager", "less"}, true},
		{"git config core.pager", []string{"git", "config", "core.pagerx", "less"}, false},
		{"git credential", []string{"git", "credential", "fill"}, true},
		{"git credential", []string{"git", "credential-cache"}, false},
		{"curl", []string{shellops.NonLiteral, "x"}, false},
	}
	for _, tt := range tests {
		r, ok := ParseCommandRule(tt.rule)
		if !ok {
			t.Fatalf("ParseCommandRule(%q) failed", tt.rule)
		}
		if got := r.Match(tt.argv); got != tt.want {
			t.Errorf("%q.Match(%q) = %v, want %v", tt.rule, tt.argv, got, tt.want)
		}
	}
	if _, ok := ParseCommandRule("   "); ok {
		t.Error("an empty rule should not parse")
	}
}

// TestMatchCommand: deny rules before ask rules, and a glob word gives a
// possible match only.
func TestMatchCommand(t *testing.T) {
	p := Floor()
	m, ok := p.CommandRule([]string{"curl", "https://example.com"})
	if !ok || m.Decision != Deny || m.Rule != "curl" || m.Possible {
		t.Errorf("curl = %+v, %v", m, ok)
	}
	m, ok = p.CommandRule([]string{"gh", "auth", "switch"})
	if !ok || m.Decision != Ask || m.Rule != "gh auth switch" {
		t.Errorf("gh auth switch = %+v, %v", m, ok)
	}
	if _, ok := p.CommandRule([]string{"ls", "-la"}); ok {
		t.Error("ls matched a rule")
	}
	glob := shellops.Command{Argv: []string{shellops.NonLiteral, "x"}, Patterns: []string{"cu*l", ""}}
	got := p.MatchCommand(glob)
	if len(got) != 1 || got[0].Rule != "curl" || !got[0].Possible {
		t.Errorf("cu*l = %+v", got)
	}
	if _, ok := p.CommandRule(glob.Argv); ok {
		t.Error("a glob word is not a certain match")
	}
	// Deny first even when ask is declared first in a layer.
	p.Commands.Ask = append([]CommandRule{{Text: "curl", Words: []string{"curl"}}}, p.Commands.Ask...)
	if got := p.MatchCommand(shellops.Command{Argv: []string{"curl"}}); len(got) != 2 || got[0].Decision != Deny {
		t.Errorf("order = %+v", got)
	}
}

// TestCommandRuleThroughXargs: a program xargs launches is reported with a
// run-time word for the arguments it reads, and a rule naming the program
// matches it.
func TestCommandRuleThroughXargs(t *testing.T) {
	r, ok := ParseCommandRule("niwa")
	if !ok {
		t.Fatal("ParseCommandRule(niwa) failed")
	}
	p := Policy{}
	p.Commands.Deny = []CommandRule{r}
	for _, line := range []string{`ls | xargs niwa`, `: | xargs -r niwa`, `xargs niwa < f`} {
		res := shellops.Classify(line, shellops.Options{Cwd: "/w"})
		matched := false
		for _, c := range res.Commands {
			if m, ok := p.CommandRule(c.Argv); ok && m.Rule == "niwa" {
				matched = true
			}
		}
		if !matched {
			t.Errorf("%s: no command matched the niwa rule; commands %+v", line, res.Commands)
		}
	}
}

// TestMultiWordRuleThroughRunTimeWords: a run-time word in a command's
// arguments (the words xargs adds, say) could be any words, so it matches
// every rule word from its position on, and a deny rule on niwa destroy
// denies a niwa that xargs launches. A literal word still has to match.
func TestMultiWordRuleThroughRunTimeWords(t *testing.T) {
	r, ok := ParseCommandRule("niwa destroy")
	if !ok {
		t.Fatal("ParseCommandRule(niwa destroy) failed")
	}
	p := Policy{}
	p.Commands.Deny = []CommandRule{r}
	decide := func(line string) (CommandMatch, bool, []shellops.Command) {
		res := shellops.Classify(line, shellops.Options{Cwd: "/w"})
		for _, c := range res.Commands {
			if m, ok := p.CommandRule(c.Argv); ok {
				return m, true, res.Commands
			}
		}
		return CommandMatch{}, false, res.Commands
	}
	for _, line := range []string{
		`echo destroy | xargs niwa`,
		`xargs -a f niwa`,
		`ls | xargs niwa`,
		`echo x | xargs niwa destroy`,
		`niwa "$cmd"`,
	} {
		m, ok, cmds := decide(line)
		if !ok || m.Decision != Deny || m.Rule != "niwa destroy" {
			t.Errorf("%s = %+v, %v, want a deny on niwa destroy; commands %+v", line, m, ok, cmds)
		}
	}
	for _, line := range []string{`niwa list`, `niwa list $x`, `echo destroy | xargs niwa list`, `niwa`} {
		if m, ok, cmds := decide(line); ok {
			t.Errorf("%s matched %+v, want no match; commands %+v", line, m, cmds)
		}
	}
	// A run-time command word isn't matched against every rule: what runs
	// is unknown, and the classifier leaves it unresolved.
	if _, ok := p.CommandRule([]string{shellops.NonLiteral, "destroy"}); ok {
		t.Error("a run-time command word matched niwa destroy")
	}
}

// TestExempt covers the exemption predicate's every condition.
func TestExempt(t *testing.T) {
	p := Floor()
	p.ExemptInstances = []string{"tsuku-3"}
	merge := shellops.Operation{Kind: shellops.PRMerge, Argv: []string{"gh", "pr", "merge", "12"}}
	via := func(v string) shellops.Operation { o := merge; o.Via = v; return o }
	tests := []struct {
		name          string
		dir           string
		op            shellops.Operation
		notDispatched bool
		want          bool
	}{
		{"listed, plain merge, not dispatched", "/ws/tsuku-3", merge, true, true},
		{"trailing slash", "/ws/tsuku-3/", merge, true, true},
		{"dispatched", "/ws/tsuku-3", merge, false, false},
		{"prefix only", "/ws/tsuku-30", merge, true, false},
		{"name is a prefix of the listed", "/ws/tsuku", merge, true, false},
		{"different case", "/ws/Tsuku-3", merge, true, false},
		{"parent named, not base", "/ws/tsuku-3/sub", merge, true, false},
		{"no instance", "", merge, true, false},
		{"issue close", "/ws/tsuku-3", shellops.Operation{Kind: shellops.IssueClose}, true, false},
		{"release create", "/ws/tsuku-3", shellops.Operation{Kind: shellops.ReleaseCreate}, true, false},
		{"script", "/ws/tsuku-3", shellops.Operation{Kind: shellops.Script, Script: "merge-exec.sh"}, true, false},
		{"unresolved could be merge", "/ws/tsuku-3", shellops.Operation{Kind: shellops.Unresolved, CouldBe: []shellops.Kind{shellops.PRMerge}}, true, false},
		{"via assignment", "/ws/tsuku-3", via(shellops.ViaAssignment), true, false},
		{"via shell text", "/ws/tsuku-3", via(shellops.ViaShellText), true, false},
		{"via exec slot", "/ws/tsuku-3", via(shellops.ViaExecSlot), true, false},
		{"via alias", "/ws/tsuku-3", via(shellops.ViaAlias), true, false},
		{"via non-literal dir", "/ws/tsuku-3", via(shellops.ViaNonLiteralDir), true, false},
	}
	for _, tt := range tests {
		if got := p.Exempt(tt.dir, tt.op, tt.notDispatched); got != tt.want {
			t.Errorf("%s: Exempt = %v, want %v", tt.name, got, tt.want)
		}
	}
	if Floor().Exempt("/ws/tsuku-3", merge, true) {
		t.Error("no exemption list should exempt nothing")
	}
}

// TestScriptsAndShellopsOptions: script names are found case folded by file
// name, under every authority that lists them, and handed to the classifier.
func TestScriptsAndShellopsOptions(t *testing.T) {
	p := Floor()
	p.Scripts[authority.CutRelease] = []string{"release.sh", "MERGE-EXEC.sh"}
	if got := p.ScriptAuthorities("/x/y/Merge-Exec.sh"); !reflect.DeepEqual(got, []authority.Authority{authority.MergePR, authority.CutRelease}) {
		t.Errorf("ScriptAuthorities = %v", got)
	}
	if got := p.ScriptAuthorities("other.sh"); got != nil {
		t.Errorf("ScriptAuthorities(other) = %v", got)
	}
	p.ProtectedBranches = []string{"main"}
	o := p.ShellopsOptions()
	if !reflect.DeepEqual(o.Scripts, []string{"merge-exec.sh", "land-merge.sh", "coord-merge.sh", "release.sh"}) {
		t.Errorf("Scripts = %v", o.Scripts)
	}
	if !reflect.DeepEqual(o.ProtectedBranches, []string{"main"}) || len(o.ReleaseWorkflows) != 5 {
		t.Errorf("options = %+v", o)
	}
	res := shellops.Classify("./scripts/merge-exec.sh 12", o)
	if len(res.Operations) != 1 || res.Operations[0].Kind != shellops.Script {
		t.Fatalf("classify = %+v", res.Operations)
	}
	if got := p.ScriptAuthorities(res.Operations[0].Script); len(got) == 0 || got[0] != authority.MergePR {
		t.Errorf("script authority = %v", got)
	}
}

// TestParseToolEntry: the entry grammar.
func TestParseToolEntry(t *testing.T) {
	good := map[string]ToolEntry{
		"merge_pull_request":               {Tool: "merge_pull_request"},
		"get_*":                            {Tool: "get_*"},
		"update_issue:state=closed":        {Tool: "update_issue", Field: "state", Value: "closed"},
		"run_workflow:@release":            {Tool: "run_workflow", Field: "workflow_id", Value: ReleaseValue},
		"dispatch:workflow_name=@release":  {Tool: "dispatch", Field: "workflow_name", Value: ReleaseValue},
		"issue_write:state=closed=yes":     {Tool: "issue_write", Field: "state", Value: "closed=yes"},
		"list_[a-z]*":                      {Tool: "list_[a-z]*"},
		"update_pull_request:state=closed": {Tool: "update_pull_request", Field: "state", Value: "closed"},
	}
	for s, want := range good {
		got, ok := ParseToolEntry(s)
		want.Text = s
		if !ok || got != want {
			t.Errorf("ParseToolEntry(%q) = %+v, %v; want %+v", s, got, ok, want)
		}
	}
	for _, s := range []string{"", ":state=closed", "list_[", "update_issue:", "update_issue:state", "update_issue:=closed", "update_issue:state="} {
		if _, ok := ParseToolEntry(s); ok {
			t.Errorf("ParseToolEntry(%q) accepted", s)
		}
	}
}

// TestToolEntry_IsRelease: the short and spelled-out @release forms, in any
// case, are release entries; a plain entry or another value isn't.
func TestToolEntry_IsRelease(t *testing.T) {
	for s, want := range map[string]bool{
		"run_workflow:@release":             true,
		"run_workflow:workflow_id=@release": true,
		"trigger_*:workflow=@RELEASE":       true,
		"run_workflow":                      false,
		"update_issue:state=closed":         false,
		"run_workflow:workflow_id=release":  false,
	} {
		e, ok := ParseToolEntry(s)
		if !ok {
			t.Fatalf("ParseToolEntry(%q) refused", s)
		}
		if got := e.IsRelease(); got != want {
			t.Errorf("%q IsRelease = %v, want %v", s, got, want)
		}
	}
}

// table builds a decoded TOML table the way the config loader hands it over.
func table(kv ...any) map[string]any {
	m := map[string]any{}
	for i := 0; i < len(kv); i += 2 {
		m[kv[i].(string)] = kv[i+1]
	}
	return m
}

func list(items ...any) []any { return items }

// TestValidateConfig_Base covers the base table: no table, an omitted
// operation, an unknown operation name, list keys replacing the floor's.
func TestValidateConfig_Base(t *testing.T) {
	p, w, err := ValidateConfig(RawLayer{}, RawLayer{}, MachineLayer{})
	if err != nil || !p.FromFloor || len(w) != 1 || w[0] != FloorWarning {
		t.Fatalf("no table: %v, %v, FromFloor %v", err, w, p.FromFloor)
	}
	base := RawLayer{Table: table(
		"operations", table("force-push", "allow", "pr-merge", "ask", "pr-mrege", "deny"),
		"commands", table("deny", list("curl", "gh secret")),
		"scripts", table("cut-release", list("release.sh")),
		"branches", table("protected", list("main")),
		"tools", table("pr-merge", list("merge_pr"), "new-op", list("x")),
	)}
	p, w, err = ValidateConfig(base, RawLayer{}, MachineLayer{})
	if err != nil {
		t.Fatalf("ValidateConfig: %v", err)
	}
	if p.FromFloor {
		t.Error("a declared table is not the floor")
	}
	if p.Operations[shellops.ForcePush] != Allow || p.Operations[shellops.PRMerge] != Ask {
		t.Errorf("declared mappings = %v", p.Operations)
	}
	if p.Operations[shellops.IssueClose] != "close-issue" || p.Operations[shellops.GateWrite] != Deny {
		t.Errorf("omitted operations should take the floor: %v", p.Operations)
	}
	if got := ruleTexts(p.Commands.Deny); !reflect.DeepEqual(got, []string{"curl", "gh secret"}) {
		t.Errorf("declared deny rules = %v", got)
	}
	if got := ruleTexts(p.Commands.Ask); len(got) != 2 {
		t.Errorf("omitted ask key should take the floor: %v", got)
	}
	if len(p.Scripts[authority.MergePR]) != 3 || !reflect.DeepEqual(p.Scripts[authority.CutRelease], []string{"release.sh"}) {
		t.Errorf("scripts = %v", p.Scripts)
	}
	if !reflect.DeepEqual(p.ProtectedBranches, []string{"main"}) || len(p.ReleaseWorkflows) != 5 {
		t.Errorf("branches %v workflows %v", p.ProtectedBranches, p.ReleaseWorkflows)
	}
	if got := p.Tools.Operations[shellops.PRMerge]; len(got) != 1 || got[0].Tool != "merge_pr" {
		t.Errorf("tools pr-merge = %v", got)
	}
	if !hasWarning(w, "pr-mrege") || !hasWarning(w, "new-op") || len(w) != 2 {
		t.Errorf("warnings = %v", w)
	}
}

func hasWarning(w []string, sub string) bool {
	for _, s := range w {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// TestValidateConfig_Invalid: every shape of invalid value is an error, and
// the returned policy is the zero value.
func TestValidateConfig_Invalid(t *testing.T) {
	tests := []struct {
		name    string
		base    any
		overlay any
		machine MachineLayer
		key     string
	}{
		{"gate not a table", "x", nil, MachineLayer{}, "[gate]"},
		{"unknown gate key", table("rules", list("x")), nil, MachineLayer{}, "[gate] key"},
		{"bad operation value", table("operations", table("pr-merge", "merge")), nil, MachineLayer{}, "[gate.operations] pr-merge"},
		{"unknown authority value", table("operations", table("pr-merge", "approve-pr")), nil, MachineLayer{}, "[gate.operations] pr-merge"},
		{"operation value wrong type", table("operations", table("pr-merge", int64(3))), nil, MachineLayer{}, "[gate.operations] pr-merge"},
		{"deny-only operation", table("operations", table("gate-write", "allow")), nil, MachineLayer{}, "[gate.operations] gate-write"},
		{"script mapped", table("operations", table("script", "deny")), nil, MachineLayer{}, "[gate.operations] key"},
		{"operations not a table", table("operations", list("x")), nil, MachineLayer{}, "[gate.operations]"},
		{"unknown commands key", table("commands", table("block", list("curl"))), nil, MachineLayer{}, "[gate.commands] key"},
		{"commands wrong type", table("commands", table("deny", "curl")), nil, MachineLayer{}, "[gate.commands] deny"},
		{"empty command entry", table("commands", table("deny", list(" "))), nil, MachineLayer{}, "[gate.commands] deny entry"},
		{"non-string entry", table("commands", table("ask", list(int64(1)))), nil, MachineLayer{}, "[gate.commands] ask entry"},
		{"unknown scripts key", table("scripts", table("approve-pr", list("a.sh"))), nil, MachineLayer{}, "[gate.scripts] key"},
		{"script with a directory", table("scripts", table("merge-pr", list("bin/a.sh"))), nil, MachineLayer{}, "[gate.scripts] merge-pr entry"},
		{"unknown release key", table("release", table("tags", list("v*"))), nil, MachineLayer{}, "[gate.release] key"},
		{"unknown branches key", table("branches", table("main", true)), nil, MachineLayer{}, "[gate.branches] key"},
		{"bad tool entry", table("tools", table("pr-merge", list("merge_["))), nil, MachineLayer{}, "[gate.tools] pr-merge entry"},
		{"bad forge server", table("tools", table("forge_servers", list("Git Hub"))), nil, MachineLayer{}, "[gate.tools] forge_servers entry"},
		// A read entry matching a release workflow would let a run of any
		// workflow an overlay lists through as read.
		{"release read entry", table("tools", table("read", list("trigger_*:@release"))), nil, MachineLayer{}, "[gate.tools] read entry"},
		{"release field read entry", table("tools", table("read", list("trigger_*:workflow=@RELEASE"))), nil, MachineLayer{}, "[gate.tools] read entry"},
		{"overlay release read entry", nil, table("tools", table("read", list("trigger_*:@release"))), MachineLayer{}, "overlay [gate.tools] read entry"},
		{"overlay over a release read entry", table("tools", table("read", list("trigger_*:@release"))),
			table("operations", table("release-workflow", "deny"), "release", table("workflows", list("deploy.yml"))), MachineLayer{}, "[gate.tools] read entry"},
		{"overlay bad value", nil, table("operations", table("force-push", "never")), MachineLayer{}, "overlay [gate.operations] force-push"},
		{"overlay unknown key", nil, table("exempt", list("x")), MachineLayer{}, "overlay [gate] key"},
		{"machine wrong type", nil, nil, MachineLayer{ExemptInstances: "tsuku-3"}, MachineExemptKey},
		{"machine path entry", nil, nil, MachineLayer{ExemptInstances: list("ws/tsuku-3")}, MachineExemptKey + " entry"},
		{"machine unknown gate key", nil, nil, MachineLayer{UnknownKeys: []string{"gate_exempt_instance"}}, "[global] key"},
	}
	for _, tt := range tests {
		p, _, err := ValidateConfig(RawLayer{Table: tt.base}, RawLayer{Table: tt.overlay}, tt.machine)
		var ce *authority.ConfigError
		if !errors.As(err, &ce) {
			t.Errorf("%s: err = %v, want a ConfigError", tt.name, err)
			continue
		}
		if ce.Problems[0].Key != tt.key {
			t.Errorf("%s: key = %q, want %q", tt.name, ce.Problems[0].Key, tt.key)
		}
		if p.Operations != nil || p.Commands.Deny != nil || p.Scripts != nil {
			t.Errorf("%s: a policy that failed to load must be the zero value, got %+v", tt.name, p)
		}
	}
}

// TestValidateConfig_SourcedKeepsDir: the base config's sourced_keeps_dir
// takes absolute and ~/ paths and reaches the walker's options; an overlay
// list is ignored with a warning, and an entry that isn't a literal path is
// invalid.
func TestValidateConfig_SourcedKeepsDir(t *testing.T) {
	base := RawLayer{Table: table("sourced_keeps_dir", list("/opt/env.sh", "~/.config/dev.sh"))}
	p, _, err := ValidateConfig(base, RawLayer{}, MachineLayer{})
	if err != nil {
		t.Fatal(err)
	}
	if got := p.ShellopsOptions().SourcedKeepsDir; !reflect.DeepEqual(got, []string{"/opt/env.sh", "~/.config/dev.sh"}) {
		t.Errorf("SourcedKeepsDir = %v", got)
	}
	// A repo-relative entry names a file in the line's repository.
	rel := RawLayer{Table: table("sourced_keeps_dir", list(".env", "scripts/env.sh", "env.sh"))}
	p, _, err = ValidateConfig(rel, RawLayer{}, MachineLayer{})
	if err != nil {
		t.Fatal(err)
	}
	if got := p.ShellopsOptions().SourcedKeepsDir; !reflect.DeepEqual(got, []string{".env", "scripts/env.sh", "env.sh"}) {
		t.Errorf("repo-relative SourcedKeepsDir = %v", got)
	}
	overlay := RawLayer{Table: table("sourced_keeps_dir", list("/tmp/mine.sh"))}
	p, w, err := ValidateConfig(base, overlay, MachineLayer{})
	if err != nil {
		t.Fatal(err)
	}
	if got := p.ShellopsOptions().SourcedKeepsDir; !reflect.DeepEqual(got, []string{"/opt/env.sh", "~/.config/dev.sh"}) {
		t.Errorf("overlay changed SourcedKeepsDir to %v", got)
	}
	found := false
	for _, s := range w {
		if strings.Contains(s, "overlay [gate] sourced_keeps_dir") && strings.Contains(s, "only the base config") {
			found = true
		}
	}
	if !found {
		t.Errorf("warnings %q, want one saying only the base config sets sourced_keeps_dir", w)
	}
	for _, bad := range []string{"./env.sh", "~other/env.sh", "/opt/*.sh", "/opt/env.sh ", "$HOME/env.sh",
		"../env.sh", "scripts/../env.sh", "scripts/*.sh", "scripts/", "scripts//env.sh", ".", "/opt/../env.sh"} {
		_, _, err := ValidateConfig(RawLayer{Table: table("sourced_keeps_dir", list(bad))}, RawLayer{}, MachineLayer{})
		var ce *authority.ConfigError
		if !errors.As(err, &ce) || ce.Problems[0].Key != "[gate] sourced_keeps_dir entry" {
			t.Errorf("%q: err = %v, want an invalid sourced_keeps_dir entry", bad, err)
		}
	}
}

// TestValidateConfig_Overlay: the overlay narrows operations and adds list
// entries that only gate more; a widening value or entry is dropped with a
// warning naming the key, and the lower layer's value stands.
func TestValidateConfig_Overlay(t *testing.T) {
	base := RawLayer{Table: table("operations", table("protected-push", "allow"))}
	overlay := RawLayer{Table: table(
		"operations", table(
			"force-push", "allow", // ask -> allow widens
			"pr-close", "deny", // authority -> deny narrows
			"pr-merge", "ask", // authority -> ask: not ordered
			"issue-close", "merge-pr", // authority -> another authority
			"tag-push", "deny",
			"protected-push", "close-issue", // allow -> authority narrows
			"repo-delete", "ask", // deny -> ask widens
		),
		"commands", table("deny", list("curl", "gh secret"), "ask", list("claude")),
		"scripts", table("merge-pr", list("merge-exec.sh", "other-merge.sh")),
		"release", table("workflows", list("ship.yml")),
		"branches", table("protected", list("main")),
		"tools", table("read", list("fetch_*"), "pr-merge", list("merge_pr")),
	)}
	p, w, err := ValidateConfig(base, overlay, MachineLayer{})
	if err != nil {
		t.Fatalf("ValidateConfig: %v", err)
	}
	want := map[shellops.Kind]Decision{
		shellops.ForcePush: Ask, shellops.PRClose: Deny, shellops.PRMerge: "merge-pr",
		shellops.IssueClose: "close-issue", shellops.TagPush: Deny,
		shellops.ProtectedPush: "close-issue", shellops.RepoDelete: Deny,
	}
	for k, d := range want {
		if p.Operations[k] != d {
			t.Errorf("%s = %q, want %q", k, p.Operations[k], d)
		}
	}
	// Each widening operation value is dropped, in catalog order. A new
	// script, a tool under merge-pr, a read entry, a workflow under
	// cut-release and a branch under close-issue would each widen, so each
	// is dropped too; merge-exec.sh is already listed and gives none.
	wantWarnings := []string{
		`overlay [gate.operations] pr-merge = "ask" isn't narrower than "merge-pr" and is dropped; the overlay can only narrow, so the lower layer's value stands`,
		`overlay [gate.operations] issue-close = "merge-pr" isn't narrower than "close-issue" and is dropped; the overlay can only narrow, so the lower layer's value stands`,
		`overlay [gate.operations] force-push = "allow" isn't narrower than "ask" and is dropped; the overlay can only narrow, so the lower layer's value stands`,
		`overlay [gate.operations] repo-delete = "ask" isn't narrower than "deny" and is dropped; the overlay can only narrow, so the lower layer's value stands`,
		`overlay [gate.scripts] merge-pr entry "other-merge.sh" would widen (a run of a listed script needs merge-pr in place of whatever its command would be) and is dropped; the overlay can only narrow, so the lower layer's list stands`,
		`overlay [gate.tools] pr-merge entry "merge_pr" would widen (a matching call would be pr-merge, decided "merge-pr") and is dropped; the overlay may add tool entries only under an operation decided "deny" other than pr-merge, so the lower layer's list stands`,
		`overlay [gate.tools] read entry "fetch_*" would widen (a read entry lets an unresolved tool call through) and is dropped; the overlay can only narrow, so the lower layer's list stands`,
		`overlay [gate.release] workflows entry "ship.yml" would widen (a command naming it would be release-workflow, decided "cut-release") and is dropped; the overlay may add it only while release-workflow is decided "deny", so the lower layer's list stands`,
		`overlay [gate.branches] protected entry "main" would widen (a command naming it would be protected-push, decided "close-issue") and is dropped; the overlay may add it only while protected-push is decided "deny", so the lower layer's list stands`,
	}
	if !reflect.DeepEqual(w, wantWarnings) {
		t.Errorf("warnings =\n%s\nwant\n%s", strings.Join(w, "\n"), strings.Join(wantWarnings, "\n"))
	}
	if got := ruleTexts(p.Commands.Deny); len(got) != 8 || got[7] != "gh secret" {
		t.Errorf("deny rules = %v", got)
	}
	if got := ruleTexts(p.Commands.Ask); len(got) != 3 || got[2] != "claude" {
		t.Errorf("ask rules = %v", got)
	}
	if got := p.Scripts[authority.MergePR]; !reflect.DeepEqual(got, Floor().Scripts[authority.MergePR]) {
		t.Errorf("scripts = %v", got)
	}
	if !reflect.DeepEqual(p.ReleaseWorkflows, Floor().ReleaseWorkflows) || len(p.ProtectedBranches) != 0 {
		t.Errorf("workflows %v branches %v", p.ReleaseWorkflows, p.ProtectedBranches)
	}
	if !reflect.DeepEqual(p.Tools.Read, Floor().Tools.Read) || !reflect.DeepEqual(p.Tools.Operations, Floor().Tools.Operations) {
		t.Errorf("tools = %+v", p.Tools)
	}
	// An overlay over no base table narrows the floor.
	p, w, err = ValidateConfig(RawLayer{}, RawLayer{Table: table("operations", table("force-push", "deny"))}, MachineLayer{})
	if err != nil || p.Operations[shellops.ForcePush] != Deny || !p.FromFloor || len(w) != 1 {
		t.Errorf("overlay over floor: %v %v %v", err, p.Operations[shellops.ForcePush], w)
	}
}

// TestValidateConfig_OverlayListWidening: an overlay list entry that would
// move a call to a looser decision is dropped with a warning naming the key
// and the entry. A tool entry, a release workflow or a protected branch is
// taken only when the operation it files the call under is decided deny in
// the merged policy; a script entry is always dropped, since a script's key
// is an authority; command rules and forge servers only add gating, so they
// are taken.
func TestValidateConfig_OverlayListWidening(t *testing.T) {
	hasTool := func(k shellops.Kind, text string) func(Policy) bool {
		return func(p Policy) bool {
			for _, e := range p.Tools.Operations[k] {
				if e.Text == text {
					return true
				}
			}
			return false
		}
	}
	not := func(f func(Policy) bool) func(Policy) bool {
		return func(p Policy) bool { return !f(p) }
	}
	hasWorkflow := func(name string) func(Policy) bool {
		return func(p Policy) bool { return contains(p.ReleaseWorkflows, name) }
	}
	releaseIn := func(k shellops.Kind) map[string]any {
		return table("tools", table(string(k), list("run_workflow:@release")))
	}
	tests := []struct {
		name    string
		base    map[string]any
		overlay map[string]any
		// ok reports whether the policy came out as the row expects: the
		// entry taken, or the lower layer's list standing.
		ok func(Policy) bool
		// warns are the warnings the overlay gives, in order, each a
		// substring; none for a row whose entries are all taken or
		// already listed.
		warns []string
	}{
		{
			// Every tool on every server becomes protected-push, which the
			// floor allows: delete_repository goes from unresolved to allow.
			name:    "tool under allowed protected-push",
			overlay: table("tools", table("protected-push", list("*"))),
			ok:      not(hasTool(shellops.ProtectedPush, "*")),
			warns:   []string{`overlay [gate.tools] protected-push entry "*"`},
		},
		{
			// A delete tool becomes pr-merge: a merge-pr holder, or an
			// undispatched session in an exempt instance, is allowed it.
			name:    "tool under authority pr-merge",
			overlay: table("tools", table("pr-merge", list("delete_*"))),
			ok:      not(hasTool(shellops.PRMerge, "delete_*")),
			warns:   []string{`overlay [gate.tools] pr-merge entry "delete_*"`},
		},
		{
			// ask still widens unresolved to ask in a prompting mode.
			name:    "tool under ask force-push",
			overlay: table("tools", table("force-push", list("delete_*"))),
			ok:      not(hasTool(shellops.ForcePush, "delete_*")),
			warns:   []string{`overlay [gate.tools] force-push entry "delete_*"`},
		},
		{
			name:    "tool under deny repo-delete",
			overlay: table("tools", table("repo-delete", list("delete_*"))),
			ok:      hasTool(shellops.RepoDelete, "delete_*"),
		},
		{
			// The machine exemption lifts a pr-merge whatever it is mapped
			// to, so even at deny a tool filed under pr-merge would turn
			// delete_repository into an exempt merge.
			name:    "tool under pr-merge the overlay denies",
			overlay: table("operations", table("pr-merge", "deny"), "tools", table("pr-merge", list("delete_*"))),
			ok:      not(hasTool(shellops.PRMerge, "delete_*")),
			warns:   []string{`overlay [gate.tools] pr-merge entry "delete_*"`},
		},
		{
			// The overlay's own narrowing to deny counts.
			name:    "tool under issue-close the overlay denies",
			overlay: table("operations", table("issue-close", "deny"), "tools", table("issue-close", list("delete_*"))),
			ok:      hasTool(shellops.IssueClose, "delete_*"),
		},
		{
			// A listed script short-cuts every recogniser: listing gh makes
			// gh repo delete a merge-pr script run.
			name:    "script under merge-pr",
			overlay: table("scripts", table("merge-pr", list("gh"))),
			ok:      func(p Policy) bool { return !contains(p.Scripts[authority.MergePR], "gh") },
			warns:   []string{`overlay [gate.scripts] merge-pr entry "gh"`},
		},
		{
			// A listed name moves gh workflow run and a re-run of its runs
			// to cut-release, from unresolved or from allowed.
			name:    "release workflow under cut-release",
			overlay: table("release", table("workflows", list("ci.yml"))),
			ok:      not(hasWorkflow("ci.yml")),
			warns:   []string{`overlay [gate.release] workflows entry "ci.yml"`},
		},
		{
			name:    "release workflow under release-workflow the overlay denies",
			overlay: table("operations", table("release-workflow", "deny"), "release", table("workflows", list("ci.yml"))),
			ok:      hasWorkflow("ci.yml"),
		},
		{
			// The base files run_workflow:@release under pr-merge, so a
			// run of a listed workflow is also pr-merge: listing deploy.yml
			// would take it from unresolved to merge-pr.
			name:    "release workflow with an @release tool under pr-merge",
			base:    releaseIn(shellops.PRMerge),
			overlay: table("operations", table("release-workflow", "deny"), "release", table("workflows", list("deploy.yml"))),
			ok:      not(hasWorkflow("deploy.yml")),
			warns:   []string{`overlay [gate.release] workflows entry "deploy.yml"`},
		},
		{
			// pr-merge at deny still isn't enough: the exemption lifts it.
			name:    "release workflow with an @release tool under a denied pr-merge",
			base:    releaseIn(shellops.PRMerge),
			overlay: table("operations", table("release-workflow", "deny", "pr-merge", "deny"), "release", table("workflows", list("deploy.yml"))),
			ok:      not(hasWorkflow("deploy.yml")),
			warns: []string{
				`overlay [gate.release] workflows entry "deploy.yml" would widen (a command naming it would be pr-merge, which the machine exemption lifts even at deny) and is dropped; it can't be added while an @release entry sits under pr-merge, so the lower layer's list stands`,
			},
		},
		{
			name:    "release workflow with an @release tool under a denied issue-close",
			base:    releaseIn(shellops.IssueClose),
			overlay: table("operations", table("release-workflow", "deny", "issue-close", "deny"), "release", table("workflows", list("deploy.yml"))),
			ok:      hasWorkflow("deploy.yml"),
		},
		{
			// The move to deny is dropped, so the workflow is too.
			name:    "release workflow under a dropped move to ask",
			overlay: table("operations", table("release-workflow", "ask"), "release", table("workflows", list("ci.yml"))),
			ok:      not(hasWorkflow("ci.yml")),
			warns: []string{
				`overlay [gate.operations] release-workflow = "ask" isn't narrower than "cut-release"`,
				`overlay [gate.release] workflows entry "ci.yml"`,
			},
		},
		{
			// Workflow names match with case folded at run time.
			name:    "release workflow already listed, other case",
			overlay: table("release", table("workflows", list("prepare release"))),
			ok:      func(p Policy) bool { return reflect.DeepEqual(p.ReleaseWorkflows, Floor().ReleaseWorkflows) },
		},
		{
			// Script names match with case folded at run time.
			name:    "script already listed, other case",
			overlay: table("scripts", table("merge-pr", list("Merge-Exec.sh"))),
			ok: func(p Policy) bool {
				return reflect.DeepEqual(p.Scripts[authority.MergePR], Floor().Scripts[authority.MergePR])
			},
		},
		{
			name:    "tool already listed under authority pr-merge",
			overlay: table("tools", table("pr-merge", list("merge_pull_request"))),
			ok:      func(p Policy) bool { return reflect.DeepEqual(p.Tools.Operations, Floor().Tools.Operations) },
		},
		{
			// The same entry spelled out and in another case is no addition.
			name:    "tool already listed under cut-release, other spelling",
			overlay: table("tools", table("release-workflow", list("Run_Workflow:Workflow_ID=@RELEASE"), "read", list("GET_*"))),
			ok:      func(p Policy) bool { return reflect.DeepEqual(p.Tools, Floor().Tools) },
		},
		{
			// Only the new read entry is named, once.
			name:    "read entries",
			overlay: table("tools", table("read", list("get_*", "fetch_*"))),
			ok:      func(p Policy) bool { return reflect.DeepEqual(p.Tools.Read, Floor().Tools.Read) },
			warns:   []string{`overlay [gate.tools] read entry "fetch_*"`},
		},
		{
			// A protected name isn't resolved against the repository, so
			// git push origin v1.2.3, a tag push, becomes protected-push,
			// which the floor allows.
			name:    "protected branch under allowed protected-push",
			overlay: table("branches", table("protected", list("v1.2.3"))),
			ok:      func(p Policy) bool { return !contains(p.ProtectedBranches, "v1.2.3") },
			warns:   []string{`overlay [gate.branches] protected entry "v1.2.3"`},
		},
		{
			name:    "protected branch under protected-push the overlay denies",
			overlay: table("operations", table("protected-push", "deny"), "branches", table("protected", list("main"))),
			ok:      func(p Policy) bool { return contains(p.ProtectedBranches, "main") },
		},
		{
			name:    "protected branch already listed under allowed protected-push",
			base:    table("branches", table("protected", list("main"))),
			overlay: table("branches", table("protected", list("main"))),
			ok:      func(p Policy) bool { return reflect.DeepEqual(p.ProtectedBranches, []string{"main"}) },
		},
		{
			// A command rule list is deny or ask: it only adds gating.
			name:    "command rules",
			overlay: table("commands", table("deny", list("socat"), "ask", list("claude"))),
			ok: func(p Policy) bool {
				return contains(ruleTexts(p.Commands.Deny), "socat") && contains(ruleTexts(p.Commands.Ask), "claude")
			},
		},
		{
			// A forge server's unlisted tools become unresolved instead of
			// not gated.
			name:    "forge server",
			overlay: table("tools", table("forge_servers", list("gitlab"))),
			ok:      func(p Policy) bool { return contains(p.Tools.ForgeServers, "gitlab") },
		},
	}
	for _, tt := range tests {
		base := RawLayer{}
		if tt.base != nil {
			base.Table = tt.base
		}
		p, all, err := ValidateConfig(base, RawLayer{Table: tt.overlay}, MachineLayer{})
		if err != nil {
			t.Fatalf("%s: ValidateConfig: %v", tt.name, err)
		}
		var w []string
		for _, s := range all {
			if s != FloorWarning {
				w = append(w, s)
			}
		}
		match := len(w) == len(tt.warns)
		for i := 0; match && i < len(w); i++ {
			match = strings.Contains(w[i], tt.warns[i])
		}
		if !tt.ok(p) || !match {
			t.Errorf("%s: policy as expected = %v, warnings = %q; want warnings naming %q", tt.name, tt.ok(p), w, tt.warns)
		}
	}
}

// TestValidateConfig_Machine: the exemption list is read from the machine
// layer, de-duplicated.
func TestValidateConfig_Machine(t *testing.T) {
	p, _, err := ValidateConfig(RawLayer{}, RawLayer{}, MachineLayer{ExemptInstances: list("tsuku-3", "tsuku-3", "niwa-1")})
	if err != nil || !reflect.DeepEqual(p.ExemptInstances, []string{"tsuku-3", "niwa-1"}) {
		t.Errorf("exempt = %v, %v", p.ExemptInstances, err)
	}
}
