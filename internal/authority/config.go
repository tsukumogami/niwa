package authority

import (
	"fmt"
	"sort"
	"strings"
)

// RawLayer is one config layer's [authority] values as decoded, still
// untyped. The config loaders decode these keys loosely so that a wrong type
// (ceiling = "merge-pr", level = 3) reaches ValidateConfig as a bad value
// instead of failing the whole config decode, which would stop niwa apply
// from pulling the fix.
type RawLayer struct {
	Level   any // nil when the key is absent
	Ceiling any // nil when the key is absent; a list when set
	// Roles is the layer's [authority.roles] table: role name to a table
	// holding `authorities`, an optional `commands` list and an optional
	// `reason`. ValidateConfig reads it from the base layer and the
	// overlay, where only names the base doesn't declare are added; the
	// machine layer has none.
	Roles any
	// Root is the base layer's [authority.root] table: the root share, with
	// an optional level and grant list. ValidateConfig reads it from the
	// base layer only.
	Root any
	// UnknownKeys are the undecoded keys under the layer's table, relative
	// to it: "ceilng" under [authority], "authority_levle" under [global].
	UnknownKeys []string
}

// Policy is what the three config layers declare, validated and typed.
type Policy struct {
	BaseLevel, OverlayLevel, MachineLevel *Level
	// BaseCeiling is nil when [authority] ceiling is absent and a non-nil
	// (possibly empty) list when it is declared. A list that Decision 6's
	// drop of unknown names emptied stays non-nil: it is still declared.
	BaseCeiling *[]Authority
	// OverlayCeiling and MachineCeiling are nil when not declared, and then
	// narrow nothing. Declared, they narrow, even when empty.
	OverlayCeiling, MachineCeiling *[]Authority
	// Roles maps each declared role to its known authorities, in R3 order.
	Roles map[string][]Authority
	// RoleReasons maps a role to the reason it gives for each authority it
	// grants, read live by CurrentGrant so a role's reason reaches every
	// session dispatched under it the way the role's grant does. It is
	// filled from the role's optional `reason` key; a role without one has
	// no entry and gives none (see ReasonSource).
	RoleReasons map[string]map[Authority]string
	// ResolvedRoles holds every declared role with its authorities and
	// its command entries, by role name. Roles keeps the authority map for
	// existing callers; the gate reads a held role's commands from here.
	ResolvedRoles map[string]ResolvedRole
	// RoleDiagnostics reports every role entry, role or role_liftable list
	// the load dropped, and why. None of them fails the load.
	RoleDiagnostics []RoleDiagnostic
	// RootDeclared is true when the base config has an [authority.root]
	// table. RootLevel and RootGrant are its keys, each nil when absent; a
	// declared grant list is non-nil even when empty.
	RootDeclared bool
	RootLevel    *Level
	RootGrant    *[]Authority
	// MCPServers are the tool server names the workspace declares under
	// [mcp.servers], the base config's and the overlay's. A dispatch with no
	// dispatcher holds them all unless --mcp-server narrows it.
	MCPServers []string
	// InstanceRoles are the machine config's [[instance_roles]] entries, each
	// naming only roles some layer declares (ResolveInstanceRoles). They give
	// role commands to the one session bound at an instance root
	// (MachineRoles), never authorities.
	InstanceRoles []InstanceRoleEntry
}

// InvalidValueError is one invalid config value: the key, the value as
// written, and what the key accepts.
type InvalidValueError struct {
	Key      string
	Value    string
	Accepted string
}

func (e *InvalidValueError) Error() string {
	return fmt.Sprintf("invalid %s %s; accepted values are %s", e.Key, quote(e.Value), e.Accepted)
}

// ConfigError is every invalid value ValidateConfig found. Dispatch and the
// authority commands refuse on it; niwa apply prints each problem as a
// warning and carries on.
type ConfigError struct {
	Problems []*InvalidValueError
}

func (e *ConfigError) Error() string {
	lines := make([]string, len(e.Problems))
	for i, p := range e.Problems {
		lines[i] = p.Error()
	}
	return strings.Join(lines, "\n")
}

// layerNames is how messages name one layer's keys.
type layerNames struct {
	table    string // the table unknown keys are reported under
	level    string
	ceiling  string
	accepted string // the keys the table accepts
}

var (
	baseNames = layerNames{
		table: "[authority]", level: "[authority] level", ceiling: "[authority] ceiling",
		accepted: "level, ceiling, roles, root",
	}
	overlayNames = layerNames{
		table: "overlay [authority]", level: "overlay [authority] level", ceiling: "overlay [authority] ceiling",
		accepted: "level, ceiling, roles",
	}
	machineNames = layerNames{
		table: "[global]", level: "[global] authority_level", ceiling: "[global] authority_ceiling",
		accepted: "authority_level, authority_ceiling",
	}
)

// BaseCeilingKey, OverlayCeilingKey and MachineCeilingKey name each layer's
// ceiling key the way warnings and messages print it.
const (
	BaseCeilingKey    = "[authority] ceiling"
	OverlayCeilingKey = "overlay [authority] ceiling"
	MachineCeilingKey = "[global] authority_ceiling"
)

// ValidateConfig checks the three raw layers and returns the typed Policy.
//
// It reports every invalid value it finds (a wrong type, a level outside the
// three, a ceiling or role entry failing the name pattern, a bad role name, a
// misspelt key inside a role table, an unknown key under [authority] or an
// unknown authority_ key under [global]) in one *ConfigError naming the key,
// the quoted value and the accepted values. An authority name that matches
// the name pattern but isn't one this niwa knows is not an error (design
// Decision 6): it is dropped from the list that names it, with a warning, so
// a config written for a newer niwa keeps working here. The Policy is filled
// in from the valid values even when an error is returned, so a caller that
// only warns (niwa apply) can still report on the rest.
func ValidateConfig(base, overlay, machine RawLayer) (Policy, []string, error) {
	v := &validator{}
	var p Policy
	p.BaseLevel = v.level(base.Level, baseNames)
	p.OverlayLevel = v.level(overlay.Level, overlayNames)
	p.MachineLevel = v.level(machine.Level, machineNames)
	p.BaseCeiling = v.list(base.Ceiling, baseNames.ceiling)
	p.OverlayCeiling = v.list(overlay.Ceiling, overlayNames.ceiling)
	p.MachineCeiling = v.list(machine.Ceiling, machineNames.ceiling)
	p.Roles, p.RoleReasons, p.ResolvedRoles = v.roles(base.Roles, RoleLayerBase)
	p.RoleDiagnostics = mergeOverlayRoles(&p, v, overlay.Roles)
	p.RootDeclared, p.RootLevel, p.RootGrant = v.root(base.Root)
	v.unknownKeys(base.UnknownKeys, baseNames)
	v.unknownKeys(overlay.UnknownKeys, overlayNames)
	v.unknownKeys(machine.UnknownKeys, machineNames)
	if len(v.problems) > 0 {
		return p, v.warnings, &ConfigError{Problems: v.problems}
	}
	return p, v.warnings, nil
}

type validator struct {
	problems []*InvalidValueError
	warnings []string
}

func (v *validator) invalid(key, value, accepted string) {
	v.problems = append(v.problems, &InvalidValueError{Key: key, Value: value, Accepted: accepted})
}

// render prints a decoded value of the wrong type for a message.
func render(x any) string {
	switch t := x.(type) {
	case string:
		return t
	default:
		return fmt.Sprintf("%v", t)
	}
}

func (v *validator) level(raw any, names layerNames) *Level {
	if raw == nil {
		return nil
	}
	s, ok := raw.(string)
	if !ok {
		v.invalid(names.level, render(raw), strings.Join(levelNames, ", "))
		return nil
	}
	l, err := ParseLevel(s)
	if err != nil {
		v.invalid(names.level, strings.TrimSpace(s), strings.Join(levelNames, ", "))
		return nil
	}
	return l
}

// asList accepts the shapes a decoded list arrives in: []any from TOML and
// []string from a typed caller.
func asList(raw any) ([]any, bool) {
	switch t := raw.(type) {
	case []any:
		return t, true
	case []string:
		out := make([]any, len(t))
		for i, s := range t {
			out[i] = s
		}
		return out, true
	}
	return nil, false
}

// list validates a list of authority names. It returns nil only for an
// absent key; a declared list comes back non-nil, de-duplicated and in R3
// order, with unknown well-formed names dropped and warned about.
func (v *validator) list(raw any, key string) *[]Authority {
	if raw == nil {
		return nil
	}
	accepted := "a list of " + strings.Join(AuthorityNames(), ", ")
	items, ok := asList(raw)
	if !ok {
		v.invalid(key, render(raw), accepted)
		return nil
	}
	out := []Authority{}
	seen := map[Authority]bool{}
	for _, item := range items {
		s, ok := item.(string)
		if !ok {
			v.invalid(key, render(item), accepted)
			continue
		}
		a, err := ParseAuthority(s)
		if err != nil {
			uv := err.(*UnknownValueError)
			if uv.WellFormed {
				v.warnings = append(v.warnings, fmt.Sprintf(
					"%s names %s, an authority this niwa doesn't know; it is ignored and grants nothing",
					key, quote(uv.Value)))
				continue
			}
			v.invalid(key, uv.Value, accepted)
			continue
		}
		if !seen[a] {
			seen[a] = true
			out = append(out, a)
		}
	}
	sortAuthorities(out)
	return &out
}

// mergeOverlayRoles validates the overlay's [authority.roles] table and adds
// each role whose name the base config doesn't declare to p, with layer
// overlay. A role the base declares is ignored whole, with a
// base-role-redefined warning. An overlay role with a value of the wrong
// type (or a roles value that isn't a table) is dropped with a wrong-type
// warning instead of failing the policy, so a broken overlay never takes
// the base roles down with it. It returns p's role diagnostics so far.
func mergeOverlayRoles(p *Policy, v *validator, raw any) []RoleDiagnostic {
	var diags []RoleDiagnostic
	if raw == nil {
		return nil
	}
	table, ok := raw.(map[string]any)
	if !ok {
		return []RoleDiagnostic{{Severity: SeverityWarning, Layer: RoleLayerOverlay, Reason: ReasonWrongType,
			Problem: fmt.Sprintf("the value %s isn't a table of roles", quote(render(raw)))}}
	}
	names := make([]string, 0, len(table))
	for name := range table {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		// Each role is judged on its own, so one role's problem drops that
		// role only.
		one := &validator{}
		roles, reasons, resolved := one.roles(map[string]any{name: table[name]}, RoleLayerOverlay)
		if len(one.problems) > 0 {
			problems := make([]string, len(one.problems))
			for i, e := range one.problems {
				problems[i] = e.Error()
			}
			diags = append(diags, RoleDiagnostic{Severity: SeverityWarning, Layer: RoleLayerOverlay, Role: name, Reason: ReasonWrongType,
				Problem: strings.Join(problems, "; ")})
			continue
		}
		v.warnings = append(v.warnings, one.warnings...)
		if _, ok := p.ResolvedRoles[name]; ok {
			diags = append(diags, RoleDiagnostic{Severity: SeverityWarning, Layer: RoleLayerOverlay, Role: name, Reason: ReasonBaseRoleRedefined})
			continue
		}
		p.Roles[name] = roles[name]
		p.ResolvedRoles[name] = resolved[name]
		if r, ok := reasons[name]; ok {
			if p.RoleReasons == nil {
				p.RoleReasons = map[string]map[Authority]string{}
			}
			p.RoleReasons[name] = r
		}
	}
	return diags
}

func (v *validator) roles(raw any, layer string) (map[string][]Authority, map[string]map[Authority]string, map[string]ResolvedRole) {
	out := map[string][]Authority{}
	reasons := map[string]map[Authority]string{}
	resolved := map[string]ResolvedRole{}
	if raw == nil {
		return out, reasons, resolved
	}
	tableKey := "[authority.roles"
	if layer == RoleLayerOverlay {
		tableKey = "overlay [authority.roles"
	}
	table, ok := raw.(map[string]any)
	if !ok {
		v.invalid(tableKey+"]", render(raw), "a table of roles, each with an authorities list")
		return out, reasons, resolved
	}
	names := make([]string, 0, len(table))
	for name := range table {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if !ValidName(name) {
			v.invalid(tableKey+"] role name", name, "names matching "+NamePatternText)
			continue
		}
		roleKey := tableKey + "." + name + "]"
		body, ok := table[name].(map[string]any)
		if !ok {
			v.invalid(roleKey, render(table[name]), "a table with an authorities list")
			continue
		}
		keys := make([]string, 0, len(body))
		for k := range body {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if k != "authorities" && k != "commands" && k != "reason" && k != "writes" && k != "glob_writes" {
				v.invalid(roleKey+" key", k, "authorities, commands, reason, writes, glob_writes")
			}
		}
		commands := v.roleCommands(body["commands"], roleKey)
		writes := v.roleWrites(body["writes"], roleKey)
		globWrites := v.roleGlobWrites(body["glob_writes"], roleKey)
		list := v.list(body["authorities"], roleKey+" authorities")
		if list == nil {
			out[name] = []Authority{}
			resolved[name] = ResolvedRole{Name: name, Layer: layer, Authorities: []Authority{}, Commands: commands, Writes: writes, GlobWrites: globWrites}
			continue
		}
		out[name] = *list
		resolved[name] = ResolvedRole{Name: name, Layer: layer, Authorities: append([]Authority{}, *list...), Commands: commands, Writes: writes, GlobWrites: globWrites}
		if text := v.roleReason(body["reason"], roleKey); text != "" && len(*list) > 0 {
			reasons[name] = make(map[Authority]string, len(*list))
			for _, a := range *list {
				reasons[name][a] = text
			}
		}
	}
	if len(reasons) == 0 {
		reasons = nil
	}
	return out, reasons, resolved
}

// roleReason reads a role's optional reason key: the reason the role gives
// for every authority it grants. It is optional, so an absent key and an
// empty string both give no reason, with no warning. A value that isn't a
// string is an invalid value naming the key, and gives none. The text is
// kept as written; the reason is cleaned where it is resolved
// (ReasonInputs.For), the way every reason is.
func (v *validator) roleReason(raw any, roleKey string) string {
	if raw == nil {
		return ""
	}
	s, ok := raw.(string)
	if !ok {
		v.invalid(roleKey+" reason", render(raw), "a string")
		return ""
	}
	return s
}

// rootNames is how messages name the [authority.root] keys.
var rootNames = layerNames{
	table: "[authority.root]", level: "[authority.root] level", ceiling: "[authority.root] grant",
	accepted: "level, grant",
}

// root validates the [authority.root] table: an optional level and an
// optional grant list, nothing else. declared is true whenever the table is
// present, even empty or invalid, so a broken table never reads as the
// default root share.
func (v *validator) root(raw any) (declared bool, level *Level, grant *[]Authority) {
	if raw == nil {
		return false, nil, nil
	}
	table, ok := raw.(map[string]any)
	if !ok {
		v.invalid(rootNames.table, render(raw), "a table with an optional level and grant")
		return true, nil, nil
	}
	keys := make([]string, 0, len(table))
	for k := range table {
		if k != "level" && k != "grant" {
			keys = append(keys, k)
		}
	}
	v.unknownKeys(keys, rootNames)
	return true, v.level(table["level"], rootNames), v.list(table["grant"], rootNames.ceiling)
}

func (v *validator) unknownKeys(keys []string, names layerNames) {
	sorted := append([]string(nil), keys...)
	sort.Strings(sorted)
	for _, k := range sorted {
		v.invalid(names.table+" key", k, names.accepted)
	}
}

// CeilingWarnings returns one warning for each authority an overlay or
// machine ceiling names that the base ceiling lacks. The intersection drops
// such an authority, so it stays ungrantable; the warning says so. Names this
// niwa doesn't know never reach here (ValidateConfig dropped them with their
// own warning), so a name gets one warning, not two.
func CeilingWarnings(p Policy) []string {
	base := map[Authority]bool{}
	if p.BaseCeiling != nil {
		for _, a := range *p.BaseCeiling {
			base[a] = true
		}
	}
	var out []string
	check := func(list *[]Authority, key string) {
		if list == nil {
			return
		}
		for _, a := range *list {
			if !base[a] {
				out = append(out, fmt.Sprintf(
					"%s names %s, which the workspace %s lacks; it stays ungrantable",
					key, a, BaseCeilingKey))
			}
		}
	}
	check(p.OverlayCeiling, OverlayCeilingKey)
	check(p.MachineCeiling, MachineCeilingKey)
	return out
}
