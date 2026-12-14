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
	// UnknownKeys are the gate_-prefixed keys under [global] this niwa
	// doesn't know.
	UnknownKeys []string
}

// The keys each part of a [gate] table accepts.
var (
	gateKeys     = []string{"operations", "commands", "scripts", "release", "branches", "tools"}
	commandKeys  = []string{"deny", "ask"}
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
// from allow to anything, from ask to deny or from an authority to deny, and
// lists only gain entries, except the tools read list, which is dropped with
// a warning since a read entry lets a call through. An overlay value that would widen is dropped with
// a warning and the lower layer's value stands. The machine layer carries
// only gate_exempt_instances, the one widening key.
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
	scripts   map[authority.Authority][]string
	workflows *[]string
	protected *[]string
	forge     *[]string
	read      *[]ToolEntry
	tools     map[shellops.Kind][]ToolEntry
	prefix    string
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
	if raw, ok := t["operations"]; ok {
		d.ops = v.operations(raw, prefix+".operations]", narrowing)
	}
	if raw, ok := t["commands"]; ok {
		if m := v.table(raw, prefix+".commands]", commandKeys); m != nil {
			d.deny = v.rules(m, "deny", prefix+".commands] deny")
			d.ask = v.rules(m, "ask", prefix+".commands] ask")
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
// value only when Narrows permits it, and every list that only gates more
// gains the overlay's entries. The tools read list is the exception: it is
// dropped with a warning, since a read entry lets a call through.
func (d *layerDecl) applyOverlay(p *Policy, v *validator) {
	for _, k := range shellops.Catalog {
		dec, ok := d.ops[k]
		if !ok {
			continue
		}
		lower := p.Operations[k]
		if !Narrows(lower, dec) {
			v.warnings = append(v.warnings, fmt.Sprintf(
				"%s.operations] %s = %q would widen %q and is dropped; the overlay can only narrow, so the lower layer's value stands",
				d.prefix, k, dec, lower))
			continue
		}
		p.Operations[k] = dec
	}
	if d.deny != nil {
		p.Commands.Deny = appendRules(p.Commands.Deny, *d.deny)
	}
	if d.ask != nil {
		p.Commands.Ask = appendRules(p.Commands.Ask, *d.ask)
	}
	for _, a := range authority.Authorities() {
		for _, s := range d.scripts[a] {
			p.Scripts[a] = appendUnique(p.Scripts[a], s)
		}
	}
	if d.workflows != nil {
		p.ReleaseWorkflows = appendUnique(p.ReleaseWorkflows, *d.workflows...)
	}
	if d.protected != nil {
		p.ProtectedBranches = appendUnique(p.ProtectedBranches, *d.protected...)
	}
	if d.forge != nil {
		p.Tools.ForgeServers = appendUnique(p.Tools.ForgeServers, *d.forge...)
	}
	// A read entry resolves a forge tool call as read-only, which lets
	// through a call the gate would otherwise treat as unresolved. That
	// widens, so an overlay's read list is dropped, never merged.
	if d.read != nil && len(*d.read) > 0 {
		v.warnings = append(v.warnings, fmt.Sprintf(
			"%s.tools] read would widen (a read entry lets an unresolved tool call through) and is dropped; the overlay can only narrow, so the lower layer's list stands",
			d.prefix))
	}
	for _, k := range shellops.Catalog {
		if l, ok := d.tools[k]; ok {
			p.Tools.Operations[k] = appendTools(p.Tools.Operations[k], l)
		}
	}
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

func appendTools(list, items []ToolEntry) []ToolEntry {
	for _, e := range items {
		list = appendTool(list, e)
	}
	return list
}
