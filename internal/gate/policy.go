// Package gate holds the deciding half of the gate's operation catalog and
// the policy the workspace's [gate] table declares: which authority or fixed
// verdict each operation maps to, the plain command rules, the script entry
// points, release workflows, protected branches and tool names, and the
// machine's merge exemption list.
//
// internal/shellops names the operations a command would run and decides
// nothing; this package says what each one maps to. internal/config builds a
// Policy from the three config layers (config imports gate, never the
// reverse).
//
// The shape follows docs/designs/DESIGN-gates-honour-grant.md, Decision 2.
package gate

import (
	"path"
	"path/filepath"
	"strings"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/shellops"
)

// Decision is what an operation maps to: an authority name (merge-pr,
// close-issue, cut-release) or one of the fixed verdicts Deny, Ask and Allow.
type Decision string

// The fixed verdicts.
const (
	Deny  Decision = "deny"
	Ask   Decision = "ask"
	Allow Decision = "allow"
)

// verdicts lists the fixed verdicts, strictest first.
var verdicts = []Decision{Deny, Ask, Allow}

// ParseDecision matches s exactly against the authority names this niwa
// knows and the three fixed verdicts.
func ParseDecision(s string) (Decision, bool) {
	d := Decision(s)
	for _, v := range verdicts {
		if d == v {
			return d, true
		}
	}
	if _, ok := d.Authority(); ok {
		return d, true
	}
	return "", false
}

// DecisionNames lists every value an operation may map to: the authority
// names, then deny, ask and allow.
func DecisionNames() []string {
	out := authority.AuthorityNames()
	for _, v := range verdicts {
		out = append(out, string(v))
	}
	return out
}

// Authority returns the authority the decision names, and whether it names
// one this niwa knows.
func (d Decision) Authority() (authority.Authority, bool) {
	a := authority.Authority(d)
	return a, a.Known()
}

// Narrows reports whether a higher layer may replace lower with upper. The
// permitted changes are allow to anything, ask to deny and an authority to
// deny; an authority and ask aren't ordered against each other, so neither
// may replace the other, and nothing replaces deny. Keeping the same value is
// always permitted.
func Narrows(lower, upper Decision) bool {
	switch {
	case lower == upper:
		return true
	case lower == Allow:
		return true
	case upper == Deny:
		return true
	}
	return false
}

// catalogEntry is the deciding half of one catalog operation.
type catalogEntry struct {
	// def is the operation's undispatched verdict: what a session niwa
	// didn't dispatch gets when the policy maps the operation to an
	// authority. An operation the floor maps to no authority has its
	// floor equal to def, so every session gets it.
	def Decision
	// floor is the floor's mapping: an authority, or def.
	floor Decision
	// denyOnly marks an operation whose only accepted mapping is deny.
	denyOnly bool
}

// catalog covers every shellops.Catalog kind except Script, whose authority
// comes from the [gate.scripts] key that lists the matched file name. The
// defaults are today's gate's verdicts for a session niwa didn't dispatch
// (the design's Verdicts section): it denies every merge outside an exempt
// instance, asks before an issue close or a release, and leaves a pull
// request close and a tag push to the session's own permissions.
var catalog = map[shellops.Kind]catalogEntry{
	shellops.PRMerge:         {def: Deny, floor: Decision(authority.MergePR)},
	shellops.PRClose:         {def: Allow, floor: Decision(authority.CloseIssue)},
	shellops.IssueClose:      {def: Ask, floor: Decision(authority.CloseIssue)},
	shellops.ReleaseCreate:   {def: Ask, floor: Decision(authority.CutRelease)},
	shellops.ReleaseWorkflow: {def: Ask, floor: Decision(authority.CutRelease)},
	shellops.TagPush:         {def: Allow, floor: Decision(authority.CutRelease)},
	shellops.ProtectedPush:   {def: Allow, floor: Allow},
	shellops.ForcePush:       {def: Ask, floor: Ask},
	shellops.RepoDelete:      {def: Deny, floor: Deny, denyOnly: true},
	shellops.ForgeSettings:   {def: Deny, floor: Deny, denyOnly: true},
	shellops.GateWrite:       {def: Deny, floor: Deny, denyOnly: true},
	shellops.SecretRead:      {def: Deny, floor: Deny, denyOnly: true},
}

// ScriptDefault is the verdict a session niwa didn't dispatch gets for a run
// of a listed script entry point.
const ScriptDefault = Allow

// Mappable reports whether [gate.operations] may map the kind: every catalog
// operation except script.
func Mappable(k shellops.Kind) bool {
	_, ok := catalog[k]
	return ok
}

// Default returns the operation's built-in undispatched verdict: what a
// session niwa didn't dispatch gets for an operation mapped to an
// authority, before the merge exemption. Script gives ScriptDefault. A kind
// outside the catalog gives false.
func Default(k shellops.Kind) (Decision, bool) {
	if k == shellops.Script {
		return ScriptDefault, true
	}
	e, ok := catalog[k]
	return e.def, ok
}

// Accepts reports whether the operation may be mapped to d. repo-delete,
// forge-settings, gate-write and secret-read accept only deny.
func Accepts(k shellops.Kind, d Decision) bool {
	e, ok := catalog[k]
	if !ok {
		return false
	}
	if e.denyOnly {
		return d == Deny
	}
	_, valid := ParseDecision(string(d))
	return valid
}

// accepted is the accepted-values text for an operation's mapping.
func accepted(k shellops.Kind) string {
	if catalog[k].denyOnly {
		return string(Deny)
	}
	return strings.Join(DecisionNames(), ", ")
}

// Commands holds the plain command rules: argv prefixes matched against
// resolved commands.
type Commands struct {
	Deny []CommandRule
	Ask  []CommandRule
	// Authority lists the rules a grant decides ([gate.commands.authority]):
	// a command one certainly matches is decided by the rule's authority, as
	// an operation mapped to it is, and is taken out of every ask rule that
	// is the same rule or a shorter prefix of it. Deny rules still apply.
	Authority []AuthorityRule
}

// AuthorityRule is one [gate.commands.authority] entry: a command rule and
// the authority that decides a command matching it.
type AuthorityRule struct {
	Rule      CommandRule
	Authority authority.Authority
}

// Tools is the [gate.tools] table: tool-server tool names by operation.
type Tools struct {
	// ForgeServers names the servers a tool call to which that matches no
	// gated and no read entry is unresolved.
	ForgeServers []string
	// Read lists the read-only tools.
	Read []ToolEntry
	// Operations lists, for each operation, the tool entries a call to
	// which is that operation.
	Operations map[shellops.Kind][]ToolEntry
}

// ToolEntry is one [gate.tools] entry: <tool> or <tool>:<field>=<value>.
// Tool is a path.Match pattern. Field and Value are empty for a plain tool
// entry; Value "@release" means the field names a release workflow.
// <tool>:@release is short for the workflow_id field.
type ToolEntry struct {
	Text  string
	Tool  string
	Field string
	Value string
}

// ReleaseValue is the tool-entry value that matches a field naming a
// [gate.release] workflow.
const ReleaseValue = "@release"

// Policy is the gate policy the three config layers declare, validated.
type Policy struct {
	// Operations maps every mappable catalog operation to its decision.
	Operations map[shellops.Kind]Decision
	// Commands holds the plain command rules.
	Commands Commands
	// RoleLiftable is the base config's [gate.commands] role_liftable list
	// as written: the command lines an overlay role may carry. The
	// authority policy's role filter reads it; the gate never does.
	RoleLiftable []string
	// OverlayRoleLiftable is set when the overlay sets role_liftable, which
	// only the base config may; the overlay's list is never read.
	OverlayRoleLiftable bool
	// Scripts lists script entry-point file names by the authority a run of
	// one needs.
	Scripts map[authority.Authority][]string
	// ReleaseWorkflows lists the workflows gh workflow run and the
	// dispatches endpoint treat as release workflows.
	ReleaseWorkflows []string
	// ProtectedBranches lists the branches a push to which is
	// protected-push.
	ProtectedBranches []string
	// Tools is the tool-server table.
	Tools Tools
	// SourcedKeepsDir is the base config's [gate] sourced_keeps_dir: files
	// that only set the environment when sourced, so the directory stays
	// known after them. An overlay can't set it.
	SourcedKeepsDir []string
	// ExemptInstances lists the instance directory names whose merges the
	// machine config exempts for sessions niwa didn't dispatch.
	ExemptInstances []string
	// FromFloor is true when the workspace declares no [gate] table and the
	// built-in floor stands in for it.
	FromFloor bool
}

// Floor returns the built-in policy that applies with no [gate] table: merge,
// close and release by their authorities, every other operation at its
// built-in default, the merge script names under merge-pr, today's command
// rules, the example tool table and release workflow names, and no protected
// branches. Each call returns a fresh copy.
func Floor() Policy {
	p := Policy{
		Operations: map[shellops.Kind]Decision{},
		Scripts: map[authority.Authority][]string{
			authority.MergePR: {"merge-exec.sh", "land-merge.sh", "coord-merge.sh"},
		},
		ReleaseWorkflows: []string{
			"prepare-release.yml", "prepare-release.yaml",
			"release-prepare.yml", "release-prepare.yaml", "Prepare Release",
		},
		ProtectedBranches: []string{},
		Commands: Commands{
			Deny: mustRules("curl", "wget", "nc", "ncat", "netcat", "gh repo delete", "niwa reap"),
			Ask:  mustRules("gh auth switch", "unset GH_TOKEN"),
		},
		Tools: Tools{
			ForgeServers: []string{"github"},
			Read:         mustTools("get_*", "list_*", "search_*"),
			Operations: map[shellops.Kind][]ToolEntry{
				shellops.PRMerge:         mustTools("merge_pull_request"),
				shellops.PRClose:         mustTools("update_pull_request:state=closed"),
				shellops.IssueClose:      mustTools("close_issue", "update_issue:state=closed", "issue_write:state=closed"),
				shellops.ReleaseWorkflow: mustTools("run_workflow:@release"),
			},
		},
	}
	for k, e := range catalog {
		p.Operations[k] = e.floor
	}
	return p
}

func mustRules(entries ...string) []CommandRule {
	out := make([]CommandRule, len(entries))
	for i, e := range entries {
		r, ok := ParseCommandRule(e)
		if !ok {
			panic("gate: bad built-in command rule " + e)
		}
		out[i] = r
	}
	return out
}

func mustTools(entries ...string) []ToolEntry {
	out := make([]ToolEntry, len(entries))
	for i, e := range entries {
		t, ok := ParseToolEntry(e)
		if !ok {
			panic("gate: bad built-in tool entry " + e)
		}
		out[i] = t
	}
	return out
}

// ParseToolEntry parses a [gate.tools] entry. It fails for an empty tool, a
// tool that isn't a valid path.Match pattern, or a condition with an empty
// field or value.
func ParseToolEntry(s string) (ToolEntry, bool) {
	e := ToolEntry{Text: s}
	tool, cond, hasCond := strings.Cut(s, ":")
	e.Tool = tool
	if tool == "" {
		return ToolEntry{}, false
	}
	if _, err := path.Match(tool, ""); err != nil {
		return ToolEntry{}, false
	}
	if !hasCond {
		return e, true
	}
	if cond == ReleaseValue {
		e.Field, e.Value = "workflow_id", ReleaseValue
		return e, true
	}
	field, value, ok := strings.Cut(cond, "=")
	if !ok || field == "" || value == "" {
		return ToolEntry{}, false
	}
	e.Field, e.Value = field, value
	return e, true
}

// IsRelease reports whether the entry matches a call by a field naming a
// [gate.release] workflow: its value is @release, compared without case as
// every tool-entry value is. Config validation and the narrowing rules read
// release entries through this method, so the tool-call matcher must
// recognise them through it too; a second test could disagree with them.
func (e ToolEntry) IsRelease() bool {
	return e.Field != "" && strings.EqualFold(e.Value, ReleaseValue)
}

// OperationDecision returns what the policy maps a catalog operation to.
// Script and kinds outside the catalog give false; a script's authority comes
// from ScriptAuthorities.
func (p Policy) OperationDecision(k shellops.Kind) (Decision, bool) {
	d, ok := p.Operations[k]
	return d, ok
}

// ScriptAuthorities returns the authorities whose [gate.scripts] list names
// the script's file name, compared with case folded, in authority order. A
// path is reduced to its last component first.
func (p Policy) ScriptAuthorities(name string) []authority.Authority {
	base := strings.ToLower(path.Base(name))
	var out []authority.Authority
	for _, a := range authority.Authorities() {
		for _, s := range p.Scripts[a] {
			if strings.ToLower(s) == base {
				out = append(out, a)
				break
			}
		}
	}
	return out
}

// ShellopsOptions returns the policy data the classifier's recognisers read:
// every script entry point (all authorities, in authority order, without
// duplicates), the release workflows and the protected branches. The caller
// adds Identify, Cwd and Shell.
func (p Policy) ShellopsOptions() shellops.Options {
	var scripts []string
	seen := map[string]bool{}
	for _, a := range authority.Authorities() {
		for _, s := range p.Scripts[a] {
			k := strings.ToLower(s)
			if !seen[k] {
				seen[k] = true
				scripts = append(scripts, s)
			}
		}
	}
	return shellops.Options{
		Scripts:           scripts,
		ReleaseWorkflows:  append([]string(nil), p.ReleaseWorkflows...),
		ProtectedBranches: append([]string(nil), p.ProtectedBranches...),
		SourcedKeepsDir:   append([]string(nil), p.SourcedKeepsDir...),
	}
}

// Exempt reports whether the machine's exemption list lifts op for a session
// in instanceDir. It holds only when every one of these does: the session
// is one niwa didn't dispatch (notDispatched), the operation is a resolved
// pr-merge found as a plain command word (Via empty: never through an
// assignment, shell text, an exec slot, an alias or a non-literal
// directory), and the base name of instanceDir, the resolved instance
// directory, equals a listed name exactly. A close, a release, a command
// rule or any other operation is never exempt.
func (p Policy) Exempt(instanceDir string, op shellops.Operation, notDispatched bool) bool {
	if !notDispatched || op.Kind != shellops.PRMerge || !op.Resolved() || op.Via != "" {
		return false
	}
	if instanceDir == "" {
		return false
	}
	base := filepath.Base(filepath.Clean(instanceDir))
	if base == "." || base == ".." || base == string(filepath.Separator) {
		return false
	}
	for _, name := range p.ExemptInstances {
		if name == base {
			return true
		}
	}
	return false
}
