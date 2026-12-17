package config

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
	"github.com/tsukumogami/niwa/internal/shellops"
)

// exampleGate is the [gate] table the design gives as dot-niwa's.
const exampleGate = `
[gate.operations]
pr-merge         = "merge-pr"
pr-close         = "close-issue"
issue-close      = "close-issue"
release-create   = "cut-release"
release-workflow = "cut-release"
tag-push         = "cut-release"
force-push       = "ask"
repo-delete      = "deny"
forge-settings   = "deny"
gate-write       = "deny"

[gate.commands]
deny = ["curl", "wget", "nc", "ncat", "netcat", "niwa reap",
        "gh alias set", "gh alias import", "gh extension install",
        "gh issue delete", "gh repo edit", "gh secret", "gh variable",
        "gh ruleset create", "gh ruleset edit", "gh ruleset delete"]
ask  = ["gh auth switch", "gh auth token", "git credential", "unset GH_TOKEN",
        "niwa config", "niwa apply", "niwa init", "niwa reset",
        "claude", "codex", "git config alias.", "git config push.",
        "git config core.fsmonitor", "git config core.hooksPath",
        "git config gpg.program", "git config filter.",
        "git config core.pager", "git config core.editor",
        "git config core.sshCommand", "git config sequence.editor",
        "git config diff.external", "git config credential.helper",
        "gh config set pager", "gh config set editor", "gh config set browser"]

[gate.scripts]
merge-pr = ["merge-exec.sh", "land-merge.sh", "coord-merge.sh"]

[gate.release]
workflows = ["prepare-release.yml", "prepare-release.yaml", "release-prepare.yml", "release-prepare.yaml", "Prepare Release"]

[gate.branches]
protected = []

[gate.tools]
forge_servers    = ["github"]
pr-merge         = ["merge_pull_request"]
pr-close         = ["update_pull_request:state=closed"]
issue-close      = ["close_issue", "update_issue:state=closed", "issue_write:state=closed"]
release-workflow = ["run_workflow:@release"]
read             = ["get_*", "list_*", "search_*"]
`

// lookup classifies cmd under the policy and returns, for each resolved
// operation, its mapping (a script's being the authority its [gate.scripts]
// key names), and the first command rule the line's commands match.
func lookup(t *testing.T, p gate.Policy, cmd string) (shellops.Result, []gate.Decision, gate.CommandMatch, bool) {
	t.Helper()
	res := shellops.Classify(cmd, p.ShellopsOptions())
	var decisions []gate.Decision
	for _, op := range res.Operations {
		if op.Kind == shellops.Script {
			for _, a := range p.ScriptAuthorities(op.Script) {
				decisions = append(decisions, gate.Decision(a))
			}
			continue
		}
		if d, ok := p.OperationDecision(op.Kind); ok {
			decisions = append(decisions, d)
		}
	}
	for _, c := range res.Commands {
		if m, ok := p.CommandRule(c.Argv); ok {
			return res, decisions, m, true
		}
	}
	return res, decisions, gate.CommandMatch{}, false
}

// TestGate_ExampleTableLoads: the design's example table loads clean.
func TestGate_ExampleTableLoads(t *testing.T) {
	res := parseWorkspace(t, exampleGate)
	if len(res.Warnings) != 0 {
		t.Errorf("parse warnings = %v", res.Warnings)
	}
	p, w, err := GatePolicy(res.Config, nil, nil)
	if err != nil || len(w) != 0 {
		t.Fatalf("GatePolicy: %v, %v", err, w)
	}
	if p.FromFloor || len(p.Commands.Ask) != 25 || len(p.Commands.Deny) != 16 {
		t.Errorf("policy = %+v", p.Commands)
	}
	_, _, m, ok := lookup(t, p, "git config --global alias.m '!gh pr merge'")
	if !ok || m.Decision != gate.Ask || m.Rule != "git config alias." {
		t.Errorf("git config alias = %+v, %v", m, ok)
	}
}

// TestGate_NoTableUsesFloor is acceptance criterion 1: with no [gate] table,
// gh pr merge 12 is decided by merge-pr and curl is denied by the floor's
// command rules, and the load warns.
func TestGate_NoTableUsesFloor(t *testing.T) {
	res := parseWorkspace(t, "")
	p, w, err := GatePolicy(res.Config, nil, nil)
	if err != nil {
		t.Fatalf("GatePolicy: %v", err)
	}
	if !p.FromFloor || len(w) != 1 || w[0] != gate.FloorWarning {
		t.Errorf("floor: %v, warnings %v", p.FromFloor, w)
	}
	r, d, _, matched := lookup(t, p, "gh pr merge 12")
	if len(r.Operations) != 1 || r.Operations[0].Kind != shellops.PRMerge || len(d) != 1 || d[0] != "merge-pr" || matched {
		t.Errorf("gh pr merge 12: ops %+v decisions %v", r.Operations, d)
	}
	r, d, m, matched := lookup(t, p, "curl https://example.com")
	if !matched || m.Decision != gate.Deny || m.Rule != "curl" || len(d) != 0 || r.Unresolved() {
		t.Errorf("curl: match %+v %v, decisions %v", m, matched, d)
	}
	// The floor's merge scripts are under merge-pr.
	_, d, _, _ = lookup(t, p, "bash skills/execute/scripts/merge-exec.sh 12")
	if len(d) != 1 || d[0] != "merge-pr" {
		t.Errorf("merge-exec.sh decisions = %v", d)
	}
	// GateWarnings is what niwa apply prints: the no-table warning is the
	// gate loader's, not apply's, so apply prints nothing here.
	if got := GateWarnings(res.Config, nil, nil); len(got) != 0 {
		t.Errorf("GateWarnings = %v", got)
	}
}

// TestGate_OverlayCannotWiden is acceptance criterion 2: an overlay mapping
// force-push to allow is dropped with a warning naming the key and the force
// push is still asked. Narrowing values (ask to deny, an authority to deny)
// are taken; widening ones (deny to allow, an authority to ask) dropped.
func TestGate_OverlayCannotWiden(t *testing.T) {
	res := parseWorkspace(t, exampleGate)
	tests := []struct {
		name    string
		overlay string
		cmd     string
		want    gate.Decision
		warn    string
	}{
		{"force-push allow dropped", "[gate.operations]\nforce-push = \"allow\"\n", "git push --force origin feature", gate.Ask, "overlay [gate.operations] force-push = \"allow\""},
		{"force-push ask to deny", "[gate.operations]\nforce-push = \"deny\"\n", "git push --force origin feature", gate.Deny, ""},
		{"merge-pr to deny", "[gate.operations]\npr-merge = \"deny\"\n", "gh pr merge 12", gate.Deny, ""},
		{"merge-pr to ask dropped", "[gate.operations]\npr-merge = \"ask\"\n", "gh pr merge 12", "merge-pr", "overlay [gate.operations] pr-merge = \"ask\""},
		{"repo-delete deny to allow dropped", "[gate.operations]\nrepo-delete = \"allow\"\n", "gh api -X DELETE repos/o/r", gate.Deny, "overlay [gate.operations] repo-delete = \"allow\""},
	}
	for _, tt := range tests {
		o := parseOverlayBody(t, tt.overlay)
		p, w, err := GatePolicy(res.Config, o, nil)
		if err != nil {
			t.Fatalf("%s: GatePolicy: %v", tt.name, err)
		}
		r, d, _, _ := lookup(t, p, tt.cmd)
		if len(d) != 1 || d[0] != tt.want {
			t.Errorf("%s: %q decisions = %v (ops %+v), want %s", tt.name, tt.cmd, d, r.Operations, tt.want)
		}
		if tt.warn == "" && len(w) != 0 {
			t.Errorf("%s: unexpected warnings %v", tt.name, w)
		}
		if tt.warn != "" {
			if len(w) != 1 || !strings.Contains(w[0], tt.warn) {
				t.Errorf("%s: warnings = %v, want one naming %s", tt.name, w, tt.warn)
			}
			// apply prints the same line.
			if got := GateWarnings(res.Config, o, nil); len(got) != 1 || got[0] != w[0] {
				t.Errorf("%s: GateWarnings = %v", tt.name, got)
			}
		}
	}
}

// TestGate_OverlayAddsEntries: overlay lists add to the base's. A protected
// branch is taken here because the overlay also denies protected-push.
func TestGate_OverlayAddsEntries(t *testing.T) {
	res := parseWorkspace(t, exampleGate)
	o := parseOverlayBody(t, "[gate.operations]\nprotected-push = \"deny\"\n\n[gate.commands]\ndeny = [\"socat\"]\n\n[gate.branches]\nprotected = [\"main\"]\n")
	p, w, err := GatePolicy(res.Config, o, nil)
	if err != nil || len(w) != 0 {
		t.Fatalf("GatePolicy: %v, warnings %v", err, w)
	}
	if _, _, m, ok := lookup(t, p, "socat - TCP:example.com:80"); !ok || m.Rule != "socat" {
		t.Errorf("socat = %+v %v", m, ok)
	}
	if _, _, m, ok := lookup(t, p, "curl x"); !ok || m.Rule != "curl" {
		t.Errorf("base rule lost: %+v %v", m, ok)
	}
	r, d, _, _ := lookup(t, p, "git push origin main")
	if len(r.Operations) != 1 || r.Operations[0].Kind != shellops.ProtectedPush || d[0] != gate.Deny {
		t.Errorf("protected push = %+v %v", r.Operations, d)
	}
}

// TestGate_OverlayListEntriesCannotWiden: an overlay script, release workflow
// or protected branch entry that would move a command to a looser decision is
// dropped with a warning, and the command classifies as it did under the
// base alone.
func TestGate_OverlayListEntriesCannotWiden(t *testing.T) {
	res := parseWorkspace(t, exampleGate)
	tests := []struct {
		name    string
		overlay string
		cmd     string
		// kinds are the operation kinds the command classifies as.
		kinds []shellops.Kind
		warn  string
	}{
		// Listing gh as a script would make a repository delete a
		// merge-pr script run.
		{"script gh", "[gate.scripts]\nmerge-pr = [\"gh\"]\n", "gh api -X DELETE repos/o/r",
			[]shellops.Kind{shellops.RepoDelete}, `overlay [gate.scripts] merge-pr entry "gh"`},
		// Listing a display name would make an unresolved workflow run
		// cut-release.
		{"workflow Nightly", "[gate.release]\nworkflows = [\"Nightly\"]\n", "gh workflow run Nightly",
			[]shellops.Kind{shellops.Unresolved}, `overlay [gate.release] workflows entry "Nightly"`},
		// Listing a tag's name as a protected branch would make its push
		// protected-push, which the table allows, instead of a ref the gate
		// resolves to tag-push.
		{"protected tag name", "[gate.branches]\nprotected = [\"v1.2.3\"]\n", "git push origin v1.2.3",
			nil, `overlay [gate.branches] protected entry "v1.2.3"`},
	}
	for _, tt := range tests {
		p, w, err := GatePolicy(res.Config, parseOverlayBody(t, tt.overlay), nil)
		if err != nil {
			t.Fatalf("%s: GatePolicy: %v", tt.name, err)
		}
		r := shellops.Classify(tt.cmd, p.ShellopsOptions())
		var kinds []shellops.Kind
		for _, op := range r.Operations {
			kinds = append(kinds, op.Kind)
		}
		if !reflect.DeepEqual(kinds, tt.kinds) {
			t.Errorf("%s: %q classifies as %v, want %v", tt.name, tt.cmd, kinds, tt.kinds)
		}
		if len(w) != 1 || !strings.Contains(w[0], tt.warn) {
			t.Errorf("%s: warnings = %v, want one naming %s", tt.name, w, tt.warn)
		}
	}
}

// exemptOps classifies cmd under p and reports, per operation, its kind and
// whether the exemption lifts it.
func exemptOps(p gate.Policy, dir, cmd string, notDispatched bool) ([]shellops.Operation, []bool) {
	res := shellops.Classify(cmd, p.ShellopsOptions())
	out := make([]bool, len(res.Operations))
	for i, op := range res.Operations {
		out[i] = p.Exempt(dir, op, notDispatched)
	}
	return res.Operations, out
}

// TestGate_MachineExemption is acceptance criterion 3: in an instance the
// machine config's exemption names, a session niwa didn't dispatch has gh pr
// merge 12 lifted, and gh issue close 34 and gh release create v1 keep
// close-issue and cut-release and are never lifted.
func TestGate_MachineExemption(t *testing.T) {
	res := parseWorkspace(t, exampleGate)
	g := parseGlobal(t, "[global]\ngate_exempt_instances = [\"tsuku-3\"]\n")
	p, w, err := GatePolicy(res.Config, nil, g)
	if err != nil || len(w) != 0 {
		t.Fatalf("GatePolicy: %v %v", err, w)
	}
	dir := "/home/me/ws/tsuku-3"
	ops, ex := exemptOps(p, dir, "gh pr merge 12", true)
	if len(ops) != 1 || ops[0].Kind != shellops.PRMerge || !ex[0] {
		t.Errorf("gh pr merge 12: %+v exempt %v", ops, ex)
	}
	for _, tt := range []struct {
		cmd  string
		kind shellops.Kind
		want gate.Decision
	}{
		{"gh issue close 34", shellops.IssueClose, "close-issue"},
		{"gh release create v1", shellops.ReleaseCreate, "cut-release"},
	} {
		ops, ex := exemptOps(p, dir, tt.cmd, true)
		if len(ops) != 1 || ops[0].Kind != tt.kind || ex[0] {
			t.Errorf("%s: %+v exempt %v", tt.cmd, ops, ex)
			continue
		}
		if d, _ := p.OperationDecision(ops[0].Kind); d != tt.want {
			t.Errorf("%s: decision %s, want %s", tt.cmd, d, tt.want)
		}
	}
	// The machine key is decoded from [global].
	if got := g.Global.GateExemptInstances; got == nil {
		t.Error("gate_exempt_instances not decoded")
	}
}

// TestGate_ExemptionNeverLifts is acceptance criterion 4: the exemption plays
// no part for a dispatched session, and never lifts an unresolved operation
// or one found through an assignment, shell text or a script in a
// non-literal directory; and the instance name matches exactly.
func TestGate_ExemptionNeverLifts(t *testing.T) {
	res := parseWorkspace(t, exampleGate)
	g := parseGlobal(t, "[global]\ngate_exempt_instances = [\"tsuku-3\"]\n")
	p, _, err := GatePolicy(res.Config, nil, g)
	if err != nil {
		t.Fatal(err)
	}
	dir := "/home/me/ws/tsuku-3"
	tests := []struct {
		name          string
		dir           string
		cmd           string
		notDispatched bool
		wantKind      shellops.Kind // the kind of the first operation found
	}{
		{"dispatched session", dir, "gh pr merge 12", false, shellops.PRMerge},
		{"variable assignment", dir, "GH=gh; $GH pr merge 12", true, shellops.PRMerge},
		{"literal shell text", dir, "bash -c 'gh pr merge 12'", true, shellops.PRMerge},
		{"eval text", dir, "eval 'gh pr merge 12'", true, shellops.PRMerge},
		{"unresolved", dir, "$X pr merge 12", true, shellops.Unresolved},
		{"script in a non-literal directory", dir, "$DIR/merge-exec.sh 12", true, shellops.Script},
		{"instance name prefix", "/home/me/ws/tsuku-30", "gh pr merge 12", true, shellops.PRMerge},
		{"instance name shorter", "/home/me/ws/tsuku", "gh pr merge 12", true, shellops.PRMerge},
		{"instance name case", "/home/me/ws/TSUKU-3", "gh pr merge 12", true, shellops.PRMerge},
	}
	for _, tt := range tests {
		ops, ex := exemptOps(p, tt.dir, tt.cmd, tt.notDispatched)
		if len(ops) == 0 {
			t.Errorf("%s: no operation", tt.name)
			continue
		}
		if ops[0].Kind != tt.wantKind {
			t.Errorf("%s: first op %+v, want kind %s", tt.name, ops[0], tt.wantKind)
		}
		for i, e := range ex {
			if e {
				t.Errorf("%s: op %+v exempt", tt.name, ops[i])
			}
		}
	}
	// The assignment case is the one the issue names: in the exempt
	// instance it keeps merge-pr's mapping, it is never lifted, and the
	// plain form is.
	ops, _ := exemptOps(p, dir, "GH=gh; $GH pr merge 12", true)
	if ops[0].Via != shellops.ViaAssignment {
		t.Errorf("$GH via = %q", ops[0].Via)
	}
	if _, ex := exemptOps(p, dir, "gh pr merge 12", true); !ex[0] {
		t.Error("control: plain merge should be exempt")
	}
}

// TestGate_InvalidTable is acceptance criterion 5: a table niwa can't load
// returns an error and no usable policy. Plain commands are unaffected
// because the classifier needs no policy to find no operation.
func TestGate_InvalidTable(t *testing.T) {
	tests := []struct {
		name string
		body string
		key  string
	}{
		{"bad value", "[gate.operations]\npr-merge = \"merge\"\n", "[gate.operations] pr-merge"},
		{"unknown key", "[gate]\nexempt = [\"tsuku-3\"]\n", "[gate] key"},
		{"unknown subtable key", "[gate.commands]\nblock = [\"curl\"]\n", "[gate.commands] key"},
		{"wrong type", "[gate.commands]\ndeny = \"curl\"\n", "[gate.commands] deny"},
		{"wrong type for a mapping", "[gate.operations]\nforce-push = true\n", "[gate.operations] force-push"},
		{"deny-only operation", "[gate.operations]\ngate-write = \"ask\"\n", "[gate.operations] gate-write"},
	}
	for _, tt := range tests {
		res := parseWorkspace(t, tt.body)
		for _, w := range res.Warnings {
			if strings.Contains(w, "gate") {
				t.Errorf("%s: [gate] keys leaked into the generic warning: %v", tt.name, w)
			}
		}
		p, _, err := GatePolicy(res.Config, nil, nil)
		var ce *authority.ConfigError
		if !errors.As(err, &ce) || ce.Problems[0].Key != tt.key {
			t.Errorf("%s: err = %v, want a problem with key %s", tt.name, err, tt.key)
		}
		if p.Operations != nil || p.Commands.Deny != nil {
			t.Errorf("%s: policy partly loaded: %+v", tt.name, p)
		}
		// apply warns with the same problem.
		if got := GateWarnings(res.Config, nil, nil); len(got) == 0 || !strings.Contains(got[0], tt.key) {
			t.Errorf("%s: GateWarnings = %v", tt.name, got)
		}
	}
	// An unknown operation name is only a warning.
	res := parseWorkspace(t, "[gate.operations]\npr-mrege = \"deny\"\n")
	p, w, err := GatePolicy(res.Config, nil, nil)
	if err != nil || len(w) != 1 || !strings.Contains(w[0], "pr-mrege") || p.Operations[shellops.PRMerge] != "merge-pr" {
		t.Errorf("unknown operation: %v %v %v", err, w, p.Operations)
	}
	// A plain command finds nothing to gate.
	if r := shellops.Classify("ls -la && go test ./...", shellops.Options{}); len(r.Operations) != 0 {
		t.Errorf("plain command ops = %+v", r.Operations)
	}
}

// TestGate_MachineKeyValidation: the machine key's type and entries, and
// unknown gate_ keys under [global], are invalid values.
func TestGate_MachineKeyValidation(t *testing.T) {
	tests := []struct {
		name, body, key string
	}{
		{"wrong type", "[global]\ngate_exempt_instances = \"tsuku-3\"\n", gate.MachineExemptKey},
		{"path entry", "[global]\ngate_exempt_instances = [\"ws/tsuku-3\"]\n", gate.MachineExemptKey + " entry"},
		{"misspelt key", "[global]\ngate_exempt_instance = [\"tsuku-3\"]\n", "[global] key"},
	}
	for _, tt := range tests {
		g := parseGlobal(t, tt.body)
		_, _, err := GatePolicy(nil, nil, g)
		var ce *authority.ConfigError
		if !errors.As(err, &ce) || ce.Problems[0].Key != tt.key {
			t.Errorf("%s: err = %v, want key %s", tt.name, err, tt.key)
		}
	}
	// The overlay can't carry the exemption: it is an unknown key there.
	o := parseOverlayBody(t, "[gate]\nexempt_instances = [\"tsuku-3\"]\n")
	if _, _, err := GatePolicy(nil, o, nil); err == nil {
		t.Error("overlay exemption key should be invalid")
	}
}

// TestGate_GlobalConfigRoundTrip: gate_exempt_instances survives a rewrite
// of the machine config, and an absent key writes nothing.
func TestGate_GlobalConfigRoundTrip(t *testing.T) {
	rewrite := func(body string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "config.toml")
		if err := SaveGlobalConfigTo(path, parseGlobal(t, body)); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	out := rewrite("[global]\ngate_exempt_instances = [\"tsuku-3\"]\n")
	p, _, err := GatePolicy(nil, nil, parseGlobal(t, out))
	if err != nil || len(p.ExemptInstances) != 1 || p.ExemptInstances[0] != "tsuku-3" {
		t.Errorf("round trip: %v %v\n%s", p.ExemptInstances, err, out)
	}
	if out := rewrite("[global]\nclone_protocol = \"ssh\"\n"); strings.Contains(out, "gate_exempt_instances") {
		t.Errorf("absent key written:\n%s", out)
	}
}

// TestGate_CommandAuthorityTableLoads: [gate.commands.authority] decodes from
// TOML with quoted multi-word keys, loads with no warning, and takes
// claude plugin list out of the claude ask rule.
func TestGate_CommandAuthorityTableLoads(t *testing.T) {
	src := exampleGate + `
[gate.commands.authority]
"niwa apply"         = "cut-release"
"claude plugin list" = "cut-release"
`
	res := parseWorkspace(t, src)
	if len(res.Warnings) != 0 {
		t.Errorf("parse warnings = %v", res.Warnings)
	}
	p, w, err := GatePolicy(res.Config, nil, nil)
	if err != nil || len(w) != 0 {
		t.Fatalf("GatePolicy: %v, %v", err, w)
	}
	if len(p.Commands.Authority) != 2 {
		t.Fatalf("authority rules = %+v", p.Commands.Authority)
	}
	_, _, m, ok := lookup(t, p, "claude plugin list --json")
	if !ok || m.Decision != gate.Decision(authority.CutRelease) || m.Rule != "claude plugin list" {
		t.Errorf("claude plugin list = %+v, %v", m, ok)
	}
	_, _, m, ok = lookup(t, p, "claude -p hi")
	if !ok || m.Decision != gate.Ask || m.Rule != "claude" {
		t.Errorf("claude -p = %+v, %v", m, ok)
	}
}
