package gate

import (
	"fmt"
	"sort"
	"strings"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/shellops"
)

// RawLayer is one config layer's [gate] table as decoded, still untyped. The
// config loaders decode it loosely so that a wrong type reaches
// ValidateConfig as an invalid value instead of failing the whole config
// decode, which would stop niwa apply from pulling the fix.
type RawLayer struct {
	// Table is the layer's [gate] table, nil when the layer has none.
	Table any
}

// MachineLayer is the machine config's gate keys under [global].
type MachineLayer struct {
	// ExemptInstances is [global] gate_exempt_instances, nil when absent.
	ExemptInstances any
	// PolicyFailure is [global] on_gate_policy_failure, nil when absent.
	PolicyFailure any
	// UnknownKeys are the gate_-prefixed keys under [global] this niwa
	// doesn't know.
	UnknownKeys []string
}

// The keys each part of a [gate] table accepts.
var (
	gateKeys     = []string{"operations", "commands", "scripts", "release", "branches", "tools", "sourced_keeps_dir"}
	commandKeys  = []string{"deny", "ask", "authority", "role_liftable"}
	releaseKeys  = []string{"workflows"}
	branchKeys   = []string{"protected"}
	toolMetaKeys = []string{"forge_servers", "read"}
)

// MachineExemptKey names the machine exemption key the way messages print it.
const MachineExemptKey = "[global] gate_exempt_instances"

// FloorWarning is the warning for a workspace with no [gate] table.
const FloorWarning = "workspace config declares no [gate] table; the gate uses niwa's built-in floor " +
	"(merge, close and release by their authorities, the merge scripts under merge-pr, and the default command rules)"

// ValidateConfig checks the base and overlay [gate] tables and the machine
// keys and returns the Policy they declare.
//
// The base table declares. An operation it omits, or whose key isn't a
// catalog operation (dropped with a warning), takes its floor mapping; a list
// key it omits takes the floor's list. With no base table the floor stands
// and a warning says so. The overlay may only narrow: an operation may go
// from allow to anything, from ask to deny or from an authority to deny.
// Lists never lose entries. The command rule lists and forge_servers gain
// the overlay's entries; a tool entry, a release workflow or a protected
// branch is added only when every operation it files a command under (for a
// workflow, also each operation with an @release tool entry) is decided deny
// in the merged policy and none is pr-merge, which the machine exemption
// lifts; script entries and the tools read list are never added. An overlay
// value that would widen is dropped with a
// warning and the lower layer's value stands. The machine layer carries only
// gate_exempt_instances, the one widening key.
//
// Every invalid value (a wrong type, a mapping that names neither an
// authority nor deny, ask or allow, a mapping the operation doesn't accept,
// an unknown key other than an operation name, a malformed entry) is
// reported in one *authority.ConfigError. On error the returned Policy is
// the zero value, so a caller can't use a partly loaded one.
func ValidateConfig(base, overlay RawLayer, machine MachineLayer) (Policy, []string, error) {
	v := &validator{}
	p := Floor()
	if base.Table == nil {
		p.FromFloor = true
		v.warnings = append(v.warnings, FloorWarning)
	} else if d := v.layer(base.Table, "[gate", false); d != nil {
		d.applyBase(&p)
	}
	if overlay.Table != nil {
		if d := v.layer(overlay.Table, "overlay [gate", true); d != nil {
			d.applyOverlay(&p, v)
		}
	}
	p.ExemptInstances = v.exemptInstances(machine.ExemptInstances)
	if _, ok := policyFailureMode(machine.PolicyFailure); !ok {
		v.invalid(MachinePolicyFailureKey, render(machine.PolicyFailure), PolicyFailureReads+", "+PolicyFailureClosed)
	}
	for _, k := range machine.UnknownKeys {
		v.invalid("[global] key", k, "gate_exempt_instances")
	}
	if len(v.problems) > 0 {
		return Policy{}, v.warnings, &authority.ConfigError{Problems: v.problems}
	}
	return p, v.warnings, nil
}

type validator struct {
	problems []*authority.InvalidValueError
	warnings []string
}

func (v *validator) invalid(key, value, accepted string) {
	v.problems = append(v.problems, &authority.InvalidValueError{Key: key, Value: value, Accepted: accepted})
}

// render prints a decoded value for a message.
func render(x any) string {
	if s, ok := x.(string); ok {
		return s
	}
	return fmt.Sprintf("%v", x)
}

// layerDecl is what one layer's [gate] table declares. A nil list means the
// key is absent.
type layerDecl struct {
	ops       map[shellops.Kind]Decision
	deny      *[]CommandRule
	ask       *[]CommandRule
	liftable  *[]string
	grants    *[]AuthorityRule
	scripts   map[authority.Authority][]string
	workflows *[]string
	protected *[]string
	forge     *[]string
	read      *[]ToolEntry
	tools     map[shellops.Kind][]ToolEntry
	keepsDir  *[]string
	prefix    string
}

// keepsDirPaths reads [gate] sourced_keeps_dir: each entry a literal
// absolute path, a ~/ path under the gate's home, or a path relative to the
// repository holding the command's start directory (.env, scripts/env.sh),
// with no glob, no variable, no surrounding space and no empty, . or ..
// component, since the walker compares it with the sourced file's name.
func (v *validator) keepsDirPaths(m map[string]any, key string) *[]string {
	items, ok := v.list(m, "sourced_keeps_dir", key)
	if !ok {
		return nil
	}
	out := []string{}
	for _, s := range items {
		rest, underHome := strings.CutPrefix(s, "~/")
		if !underHome {
			rest = strings.TrimPrefix(s, "/")
		}
		ok := rest != "" && s == strings.TrimSpace(s) && !strings.ContainsAny(rest, "*?[]{}$`\\\"'~")
		for _, part := range strings.Split(rest, "/") {
			if part == "" || part == "." || part == ".." {
				ok = false
			}
		}
		if !ok {
			v.invalid(key+" entry", s, "an absolute path, a ~/ path or a path in the repository, written out with no . or .. part")
			continue
		}
		out = appendUnique(out, s)
	}
	return &out
}

// table checks that raw is a table and reports each key outside accepted as
// an invalid value. It returns the table, or nil when raw isn't one.
func (v *validator) table(raw any, key string, accepted []string) map[string]any {
	m, ok := raw.(map[string]any)
	if !ok {
		v.invalid(key, render(raw), "a table")
		return nil
	}
	for _, k := range sortedKeys(m) {
		if !contains(accepted, k) {
			v.invalid(key+" key", k, strings.Join(accepted, ", "))
		}
	}
	return m
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// layer reads one [gate] table. prefix is how messages open its keys,
// "[gate" or "overlay [gate"; narrowing is set for a layer that may only
// narrow.
func (v *validator) layer(raw any, prefix string, narrowing bool) *layerDecl {
	t := v.table(raw, prefix+"]", gateKeys)
	if t == nil {
		return nil
	}
	d := &layerDecl{prefix: prefix}
	if _, ok := t["sourced_keeps_dir"]; ok {
		d.keepsDir = v.keepsDirPaths(t, prefix+"] sourced_keeps_dir")
	}
	if raw, ok := t["operations"]; ok {
		d.ops = v.operations(raw, prefix+".operations]", narrowing)
	}
	if raw, ok := t["commands"]; ok {
		if m := v.table(raw, prefix+".commands]", commandKeys); m != nil {
			d.deny = v.rules(m, "deny", prefix+".commands] deny")
			d.ask = v.rules(m, "ask", prefix+".commands] ask")
			d.liftable = v.names(m, "role_liftable", prefix+".commands] role_liftable", false)
			if raw, ok := m["authority"]; ok {
				d.grants = v.authorityRules(raw, prefix+".commands.authority]")
			}
		}
	}
	if raw, ok := t["scripts"]; ok {
		d.scripts = v.scripts(raw, prefix+".scripts]")
	}
	if raw, ok := t["release"]; ok {
		if m := v.table(raw, prefix+".release]", releaseKeys); m != nil {
			d.workflows = v.names(m, "workflows", prefix+".release] workflows", false)
		}
	}
	if raw, ok := t["branches"]; ok {
		if m := v.table(raw, prefix+".branches]", branchKeys); m != nil {
			d.protected = v.names(m, "protected", prefix+".branches] protected", false)
		}
	}
	if raw, ok := t["tools"]; ok {
		v.tools(raw, prefix+".tools]", d)
	}
	return d
}

// operations reads [gate.operations]. A key that isn't a catalog operation
// is dropped with a warning; script is invalid, since a script's authority
// is its [gate.scripts] key. In a narrowing layer a known value the
// operation doesn't accept (repo-delete = "ask") is kept here, so the
// narrowing check drops it with a warning as the widening it is.
func (v *validator) operations(raw any, key string, narrowing bool) map[shellops.Kind]Decision {
	m, ok := raw.(map[string]any)
	if !ok {
		v.invalid(key, render(raw), "a table")
		return nil
	}
	out := map[shellops.Kind]Decision{}
	for _, name := range sortedKeys(m) {
		k := shellops.Kind(name)
		if k == shellops.Script {
			v.invalid(key+" key", name, "a catalog operation other than script; a script's authority is the [gate.scripts] key that lists it")
			continue
		}
		if !Mappable(k) {
			v.warnings = append(v.warnings, fmt.Sprintf("%s %s is not an operation this niwa knows; it is dropped", key, name))
			continue
		}
		s, ok := m[name].(string)
		if !ok {
			v.invalid(key+" "+name, render(m[name]), accepted(k))
			continue
		}
		d, ok := ParseDecision(s)
		if !ok || (!narrowing && !Accepts(k, d)) {
			v.invalid(key+" "+name, s, accepted(k))
			continue
		}
		out[k] = d
	}
	return out
}

// list reads a list of strings at m[name]. It returns nil when the key is
// absent or the value isn't a list of strings.
func (v *validator) list(m map[string]any, name, key string) ([]string, bool) {
	raw, ok := m[name]
	if !ok {
		return nil, false
	}
	var items []any
	switch t := raw.(type) {
	case []any:
		items = t
	default:
		v.invalid(key, render(raw), "a list of strings")
		return nil, false
	}
	out := make([]string, 0, len(items))
	bad := false
	for _, it := range items {
		s, ok := it.(string)
		if !ok || strings.TrimSpace(s) == "" {
			v.invalid(key+" entry", render(it), "a non-empty string")
			bad = true
			continue
		}
		out = append(out, s)
	}
	return out, !bad
}

// names reads a list of names; with fileName set an entry must be a bare
// file name.
func (v *validator) names(m map[string]any, name, key string, fileName bool) *[]string {
	items, ok := v.list(m, name, key)
	if !ok {
		return nil
	}
	out := []string{}
	for _, s := range items {
		if fileName && (strings.ContainsAny(s, "/\\") || s == "." || s == "..") {
			v.invalid(key+" entry", s, "a file name with no directory part")
			continue
		}
		out = appendUnique(out, s)
	}
	return &out
}

func (v *validator) rules(m map[string]any, name, key string) *[]CommandRule {
	items, ok := v.list(m, name, key)
	if !ok {
		return nil
	}
	out := []CommandRule{}
	for _, s := range items {
		// list has already refused a blank entry, the one string
		// ParseCommandRule rejects, so its ok is always true here.
		r, _ := ParseCommandRule(s)
		out = appendRule(out, r)
	}
	return &out
}

// authorityRules reads [gate.commands.authority]: each key a command rule,
// each value the authority that decides a command matching it.
func (v *validator) authorityRules(raw any, key string) *[]AuthorityRule {
	m, ok := raw.(map[string]any)
	if !ok {
		v.invalid(key, render(raw), "a table")
		return nil
	}
	out := []AuthorityRule{}
	for _, name := range sortedKeys(m) {
		r, ok := ParseCommandRule(name)
		if !ok {
			v.invalid(key+" key", name, "a non-empty command rule")
			continue
		}
		s, ok := m[name].(string)
		a := authority.Authority(s)
		if !ok || !a.Known() {
			v.invalid(key+" "+r.Text, render(m[name]), strings.Join(authority.AuthorityNames(), ", "))
			continue
		}
		dup := false
		for _, e := range out {
			if e.Rule.Text == r.Text {
				dup = true
			}
		}
		if !dup {
			out = append(out, AuthorityRule{Rule: r, Authority: a})
		}
	}
	return &out
}

func (v *validator) scripts(raw any, key string) map[authority.Authority][]string {
	m, ok := raw.(map[string]any)
	if !ok {
		v.invalid(key, render(raw), "a table")
		return nil
	}
	out := map[authority.Authority][]string{}
	for _, name := range sortedKeys(m) {
		a := authority.Authority(name)
		if !a.Known() {
			v.invalid(key+" key", name, strings.Join(authority.AuthorityNames(), ", "))
			continue
		}
		if l := v.names(m, name, key+" "+name, true); l != nil {
			out[a] = *l
		}
	}
	return out
}

func (v *validator) toolEntries(m map[string]any, name, key string) *[]ToolEntry {
	items, ok := v.list(m, name, key)
	if !ok {
		return nil
	}
	out := []ToolEntry{}
	for _, s := range items {
		e, ok := ParseToolEntry(s)
		if !ok {
			v.invalid(key+" entry", s, "<tool> or <tool>:<field>=<value>, the tool a path.Match pattern")
			continue
		}
		out = appendTool(out, e)
	}
	return &out
}

// tools reads [gate.tools]. forge_servers and read are its own keys; every
// other key is an operation. A key that isn't a catalog operation is dropped
// with a warning, as in [gate.operations].
func (v *validator) tools(raw any, key string, d *layerDecl) {
	m, ok := raw.(map[string]any)
	if !ok {
		v.invalid(key, render(raw), "a table")
		return
	}
	d.tools = map[shellops.Kind][]ToolEntry{}
	for _, name := range sortedKeys(m) {
		switch {
		case name == "forge_servers":
			if l := v.names(m, name, key+" forge_servers", false); l != nil {
				for _, s := range *l {
					if !authority.ValidMCPServerName(s) {
						v.invalid(key+" forge_servers entry", s, "a tool server name")
					}
				}
				d.forge = l
			}
		case name == "read":
			d.read = v.toolEntries(m, name, key+" read")
			// A read entry matching a release workflow would let a run of
			// any workflow a later layer lists through as read, so it is
			// invalid in either layer.
			if d.read != nil {
				kept := []ToolEntry{}
				for _, e := range *d.read {
					if e.IsRelease() {
						v.invalid(key+" read entry", e.Text, "a read entry with no @release condition; file a release workflow tool under release-workflow")
						continue
					}
					kept = append(kept, e)
				}
				*d.read = kept
			}
		case shellops.Kind(name) == shellops.Script:
			v.invalid(key+" key", name, "forge_servers, read or a catalog operation other than script")
		case !Mappable(shellops.Kind(name)):
			v.warnings = append(v.warnings, fmt.Sprintf("%s %s is not an operation this niwa knows; it is dropped", key, name))
		default:
			if l := v.toolEntries(m, name, key+" "+name); l != nil {
				d.tools[shellops.Kind(name)] = *l
			}
		}
	}
}

// exemptInstances reads the machine exemption list: instance directory
// names, each a single path component.
func (v *validator) exemptInstances(raw any) []string {
	if raw == nil {
		return nil
	}
	// list reads a key from a table; the machine value is wrapped in a
	// one-key table so it gets the same type check and message.
	items, ok := v.list(map[string]any{"x": raw}, "x", MachineExemptKey)
	if !ok {
		return nil
	}
	var out []string
	for _, s := range items {
		if strings.ContainsAny(s, "/\\") || s == "." || s == ".." || s != strings.TrimSpace(s) {
			v.invalid(MachineExemptKey+" entry", s, "an instance directory name")
			continue
		}
		out = appendUnique(out, s)
	}
	return out
}

// applyBase lays the base table over the floor: each declared operation and
// list replaces the floor's.
func (d *layerDecl) applyBase(p *Policy) {
	for k, dec := range d.ops {
		p.Operations[k] = dec
	}
	if d.deny != nil {
		p.Commands.Deny = *d.deny
	}
	if d.ask != nil {
		p.Commands.Ask = *d.ask
	}
	if d.grants != nil {
		p.Commands.Authority = *d.grants
	}
	if d.liftable != nil {
		p.RoleLiftable = *d.liftable
	}
	if d.keepsDir != nil {
		p.SourcedKeepsDir = *d.keepsDir
	}
	for a, l := range d.scripts {
		p.Scripts[a] = l
	}
	if d.workflows != nil {
		p.ReleaseWorkflows = *d.workflows
	}
	if d.protected != nil {
		p.ProtectedBranches = *d.protected
	}
	if d.forge != nil {
		p.Tools.ForgeServers = *d.forge
	}
	if d.read != nil {
		p.Tools.Read = *d.read
	}
	for k, l := range d.tools {
		p.Tools.Operations[k] = l
	}
}

// applyOverlay narrows p by an overlay table: an operation takes the overlay
// value only when Narrows permits it, and a list gains an overlay entry only
// when the entry can't move a command to a looser decision. The command
// rules and forge_servers always only gate more. A tool entry, a release
// workflow or a protected branch files a command under one or more
// operations (a workflow also under every operation with an @release tool
// entry), so it is taken only when each is decided deny once the overlay's
// operations are applied, and never under pr-merge, which the machine
// exemption lifts. Script entries and read entries are always dropped. Each
// dropped entry gives a warning naming the key and the entry; an entry the
// lower layer already lists, compared as the gate matches it, changes
// nothing and gives none.
func (d *layerDecl) applyOverlay(p *Policy, v *validator) {
	for _, k := range shellops.Catalog {
		dec, ok := d.ops[k]
		if !ok {
			continue
		}
		lower := p.Operations[k]
		if !Narrows(lower, dec) {
			v.warnings = append(v.warnings, fmt.Sprintf(
				"%s.operations] %s = %q isn't narrower than %q and is dropped; the overlay can only narrow, so the lower layer's value stands",
				d.prefix, k, dec, lower))
			continue
		}
		p.Operations[k] = dec
	}
	// A command rule is deny or ask, never an authority or allow, and a
	// command's verdict is the strictest of its rules' and operations', so
	// an added rule only gates more.
	if d.deny != nil {
		p.Commands.Deny = appendRules(p.Commands.Deny, *d.deny)
	}
	if d.ask != nil {
		p.Commands.Ask = appendRules(p.Commands.Ask, *d.ask)
	}
	// role_liftable is the base config's alone: an overlay list is never
	// read, and the authority policy's role diagnostics report it.
	if d.liftable != nil {
		p.OverlayRoleLiftable = true
	}
	// sourced_keeps_dir keeps a relative write target resolved after a
	// source, which only widens, so it is the base config's alone.
	if d.keepsDir != nil {
		v.warnings = append(v.warnings, d.prefix+"] sourced_keeps_dir is ignored: only the base config may set it")
	}
	// An authority rule takes a command out of the ask rules and lets a
	// grant decide it, which widens for a dispatched session, so every
	// overlay entry the lower layer doesn't already map the same way is
	// dropped.
	if d.grants != nil {
		for _, g := range *d.grants {
			same := false
			for _, e := range p.Commands.Authority {
				if e.Rule.Text == g.Rule.Text && e.Authority == g.Authority {
					same = true
				}
			}
			if !same {
				v.warnings = append(v.warnings, fmt.Sprintf(
					"%s.commands.authority] %q = %q would widen (a grant would decide a command an ask rule holds) and is dropped; the overlay can only narrow",
					d.prefix, g.Rule.Text, g.Authority))
			}
		}
	}
	// A listed script is a script operation needing its key's authority,
	// and the classifier stops there: listing "gh" would make
	// "gh api -X DELETE repos/o/r" a merge-pr script run. A script's key is
	// always an authority, never deny, so every new overlay entry is
	// dropped. Names compare with case folded, as the gate matches them.
	for _, a := range authority.Authorities() {
		for _, s := range d.scripts[a] {
			if containsFold(p.Scripts[a], s) {
				continue
			}
			v.warnings = append(v.warnings, fmt.Sprintf(
				"%s.scripts] %s entry %q would widen (a run of a listed script needs %s in place of whatever its command would be) and is dropped; the overlay can only narrow, so the lower layer's list stands",
				d.prefix, a, s, a))
		}
	}
	// A tool entry files a matching call under its operation, taking it
	// from unresolved, read or another operation. That narrows only when
	// the operation is decided deny: protected-push = ["*"] would allow
	// every tool, and pr-merge = ["delete_*"] would let a merge-pr holder
	// delete. Ask widens too, since an unresolved call is denied to a
	// dispatched session in a prompting mode, not asked. pr-merge takes no
	// entry even at deny, since the machine exemption lifts a pr-merge
	// whatever it is mapped to.
	for _, k := range shellops.Catalog {
		for _, e := range d.tools[k] {
			if containsTool(p.Tools.Operations[k], e) {
				continue
			}
			if why := overlayBlocks(p, k); why != "" {
				v.warnings = append(v.warnings, fmt.Sprintf(
					"%s.tools] %s entry %q would widen (a matching call would be %s, %s) and is dropped; the overlay may add tool entries only under an operation decided \"deny\" other than pr-merge, so the lower layer's list stands",
					d.prefix, k, e.Text, k, why))
				continue
			}
			p.Tools.Operations[k] = appendTool(p.Tools.Operations[k], e)
		}
	}
	// A read entry resolves a forge tool call as read-only, which lets
	// through a call the gate would otherwise treat as unresolved. That
	// widens, so no overlay read entry is taken; one the lower list
	// already has changes nothing.
	if d.read != nil {
		for _, e := range *d.read {
			if containsTool(p.Tools.Read, e) {
				continue
			}
			v.warnings = append(v.warnings, fmt.Sprintf(
				"%s.tools] read entry %q would widen (a read entry lets an unresolved tool call through) and is dropped; the overlay can only narrow, so the lower layer's list stands",
				d.prefix, e.Text))
		}
	}
	// A listed workflow's run is release-workflow where an unlisted one is
	// unresolved, and so is every tool call an @release entry matches,
	// under whichever operation that entry is filed. A listed protected
	// branch's push is protected-push where an unlisted bare name is a ref
	// the gate resolves (a tag's name being tag-push). Each moves a command
	// to the operations' decisions, which narrows only when every one of
	// them is deny and none is pr-merge, which the machine exemption lifts.
	// Read entries never hold @release: validation refuses one in either
	// layer. Workflow names compare with case folded, as the gate matches
	// them.
	if d.workflows != nil {
		kinds := []shellops.Kind{shellops.ReleaseWorkflow}
		for _, k := range shellops.Catalog {
			if k == shellops.ReleaseWorkflow {
				continue
			}
			for _, e := range p.Tools.Operations[k] {
				if e.IsRelease() {
					kinds = append(kinds, k)
					break
				}
			}
		}
		p.ReleaseWorkflows = d.appendIfDenied(p, v, kinds, "release] workflows", p.ReleaseWorkflows, *d.workflows, containsFold)
	}
	if d.protected != nil {
		p.ProtectedBranches = d.appendIfDenied(p, v, []shellops.Kind{shellops.ProtectedPush}, "branches] protected", p.ProtectedBranches, *d.protected, contains)
	}
	if d.forge != nil {
		p.Tools.ForgeServers = appendUnique(p.Tools.ForgeServers, *d.forge...)
	}
}

// overlayBlocks says why an overlay entry filing a command under k would
// widen: k decided anything but deny, or k being pr-merge, which the machine
// exemption lifts whatever its decision. It is empty when the entry may be
// taken.
func overlayBlocks(p *Policy, k shellops.Kind) string {
	if dec := p.Operations[k]; dec != Deny {
		return fmt.Sprintf("decided %q", dec)
	}
	if k == shellops.PRMerge {
		return "which the machine exemption lifts even at deny"
	}
	return ""
}

// appendIfDenied adds the overlay's entries to list when every operation in
// kinds may take them (overlayBlocks). Otherwise each entry the list doesn't
// already hold, by has, is dropped with a warning naming key (the part after
// "[gate.") and the entry.
func (d *layerDecl) appendIfDenied(p *Policy, v *validator, kinds []shellops.Kind, key string, list, entries []string, has func([]string, string) bool) []string {
	why := ""
	for _, k := range kinds {
		if w := overlayBlocks(p, k); w != "" {
			why = fmt.Sprintf("a command naming it would be %s, %s", k, w)
			break
		}
	}
	// pr-merge is among kinds only through an @release tool entry filed
	// under it, and the exemption lifts it at any decision, so no
	// decision lets the entry in.
	tail := fmt.Sprintf("the overlay may add it only while %s is decided \"deny\"", kindList(kinds))
	for _, k := range kinds {
		if k == shellops.PRMerge {
			tail = "it can't be added while an @release entry sits under pr-merge"
		}
	}
	for _, s := range entries {
		if has(list, s) {
			continue
		}
		if why != "" {
			v.warnings = append(v.warnings, fmt.Sprintf(
				"%s.%s entry %q would widen (%s) and is dropped; %s, so the lower layer's list stands",
				d.prefix, key, s, why, tail))
			continue
		}
		list = append(list, s)
	}
	return list
}

// kindList joins operation names for a message.
func kindList(kinds []shellops.Kind) string {
	names := make([]string, len(kinds))
	for i, k := range kinds {
		names[i] = string(k)
	}
	if len(names) == 1 {
		return names[0]
	}
	return "each of " + strings.Join(names, ", ")
}

// containsFold reports whether list holds s, compared with case folded.
func containsFold(list []string, s string) bool {
	for _, x := range list {
		if strings.EqualFold(x, s) {
			return true
		}
	}
	return false
}

func appendUnique(list []string, items ...string) []string {
	for _, s := range items {
		if !contains(list, s) {
			list = append(list, s)
		}
	}
	return list
}

func appendRule(list []CommandRule, r CommandRule) []CommandRule {
	for _, x := range list {
		if x.Text == r.Text {
			return list
		}
	}
	return append(list, r)
}

func appendRules(list, items []CommandRule) []CommandRule {
	for _, r := range items {
		list = appendRule(list, r)
	}
	return list
}

func appendTool(list []ToolEntry, e ToolEntry) []ToolEntry {
	for _, x := range list {
		if x.Text == e.Text {
			return list
		}
	}
	return append(list, e)
}

// containsTool reports whether list holds an entry equivalent to e: the
// same parsed tool, field and value, compared with case folded, so
// "run_workflow:@release" and "run_workflow:workflow_id=@release" are one
// entry. An entry with no parsed tool falls back to its text.
func containsTool(list []ToolEntry, e ToolEntry) bool {
	for _, x := range list {
		if x.Tool == "" || e.Tool == "" {
			if x.Text == e.Text {
				return true
			}
			continue
		}
		if strings.EqualFold(x.Tool, e.Tool) && strings.EqualFold(x.Field, e.Field) && strings.EqualFold(x.Value, e.Value) {
			return true
		}
	}
	return false
}
