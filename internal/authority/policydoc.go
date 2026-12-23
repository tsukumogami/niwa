package authority

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// PolicySchemaV1 is the schema string of `niwa authority policy --json`. The
// document grows additively under the same rule as the record.
const PolicySchemaV1 = "niwa.authority.policy/v1"

// RoleView is one declared role as the policy report shows it.
type RoleView struct {
	Name           string
	Layer          string      // base or overlay
	Authorities    []Authority // the role's known authorities, R3 order
	OutsideCeiling []Authority // those outside the effective grant ceiling
	Commands       [][]string  // the command entries load kept
	Writes         []string    // the writes entries load kept
	GlobWrites     []string    // the glob_writes entries load kept
}

// PolicyReport is what `niwa authority policy` prints: each layer's declared
// values, the effective ceilings with their sources, the roles, and what a
// dispatch with no authority flags would resolve to, and the root shares a
// session with no parent starts from: RootShare for a parentless dispatch and
// WatchRootShare for a review niwa watch launches.
type PolicyReport struct {
	Policy            Policy
	Effective         Effective
	Roles             []RoleView
	NoFlagLevel       Level
	NoFlagLevelSource Layer
	RootShare         RootShare
	WatchRootShare    RootShare
	Warnings          []string
}

// BuildPolicyReport assembles the report for a validated policy.
func BuildPolicyReport(p Policy, warnings []string) PolicyReport {
	e := EffectivePolicy(p)
	in := map[Authority]bool{}
	for _, a := range e.GrantCeiling {
		in[a] = true
	}
	names := make([]string, 0, len(p.Roles))
	for name := range p.Roles {
		names = append(names, name)
	}
	sort.Strings(names)
	roles := make([]RoleView, 0, len(names))
	for _, name := range names {
		v := RoleView{Name: name, Layer: RoleLayerBase, Authorities: append([]Authority{}, p.Roles[name]...), OutsideCeiling: []Authority{}}
		if r, ok := p.ResolvedRoles[name]; ok {
			if r.Layer != "" {
				v.Layer = r.Layer
			}
			v.Commands = r.Commands
			v.Writes = r.Writes
			v.GlobWrites = r.GlobWrites
		}
		for _, a := range v.Authorities {
			if !in[a] {
				v.OutsideCeiling = append(v.OutsideCeiling, a)
			}
		}
		roles = append(roles, v)
	}
	if warnings == nil {
		warnings = []string{}
	}
	// A request with no flags can't be refused: it asks for no level and no
	// authority, so it resolves to the level ceiling and an empty grant.
	return PolicyReport{
		Policy:            p,
		Effective:         e,
		Roles:             roles,
		NoFlagLevel:       e.LevelCeiling,
		NoFlagLevelSource: e.LevelCeilingSource,
		RootShare:         EffectiveRootShare(p),
		WatchRootShare:    WatchRootShare(p),
		Warnings:          warnings,
	}
}

type policyLayerDoc struct {
	Level   *string   `json:"level"`
	Ceiling *[]string `json:"ceiling"`
}

type policyRoleDoc struct {
	Name           string     `json:"name"`
	Layer          string     `json:"layer"`
	Authorities    []string   `json:"authorities"`
	OutsideCeiling []string   `json:"outside_ceiling"`
	Commands       [][]string `json:"commands"`
	Writes         []string   `json:"writes,omitempty"`
	GlobWrites     []string   `json:"glob_writes,omitempty"`
}

// policyRoleDiagDoc is one role diagnostic in the policy document. rule is
// the empty string when no command rule covered the entry. problem is set
// only for a wrong-type overlay role and says what was wrong with it.
type policyRoleDiagDoc struct {
	Severity string `json:"severity"`
	Layer    string `json:"layer"`
	Role     string `json:"role"`
	Command  string `json:"command"`
	Reason   string `json:"reason"`
	Rule     string `json:"rule"`
	Problem  string `json:"problem,omitempty"`
	Write    string `json:"write,omitempty"`
}

type policyNoFlagDoc struct {
	Level       string     `json:"level"`
	LevelSource string     `json:"level_source"`
	Grant       []grantDoc `json:"grant"`
}

// policyRootShareDoc is a root share in the policy document: its level, its
// grant and where it came from (workspace, default or watch-default).
type policyRootShareDoc struct {
	Level  string   `json:"level"`
	Grant  []string `json:"grant"`
	Source string   `json:"source"`
}

func rootShareDoc(s RootShare) policyRootShareDoc {
	return policyRootShareDoc{Level: s.Level.String(), Grant: names(s.Grant), Source: s.Source}
}

// policyDoc fixes the document's top-level key order.
type policyDoc struct {
	Schema             string              `json:"schema"`
	Workspace          policyLayerDoc      `json:"workspace"`
	Overlay            policyLayerDoc      `json:"overlay"`
	Machine            policyLayerDoc      `json:"machine"`
	LevelCeiling       string              `json:"level_ceiling"`
	LevelCeilingSource string              `json:"level_ceiling_source"`
	GrantCeiling       []string            `json:"grant_ceiling"`
	GrantCeilingSource string              `json:"grant_ceiling_source"`
	Roles              []policyRoleDoc     `json:"roles"`
	RoleDiagnostics    []policyRoleDiagDoc `json:"role_diagnostics"`
	NoFlagDispatch     policyNoFlagDoc     `json:"no_flag_dispatch"`
	RootShare          policyRootShareDoc  `json:"root_share"`
	WatchRootShare     policyRootShareDoc  `json:"watch_root_share"`
	Warnings           []string            `json:"warnings"`
}

func names(list []Authority) []string {
	out := make([]string, len(list))
	for i, a := range list {
		out[i] = string(a)
	}
	return out
}

func layerDoc(level *Level, ceiling *[]Authority) policyLayerDoc {
	var d policyLayerDoc
	if level != nil {
		s := level.String()
		d.Level = &s
	}
	if ceiling != nil {
		c := names(*ceiling)
		d.Ceiling = &c
	}
	return d
}

// MarshalJSON writes the niwa.authority.policy/v1 document, indented. A layer
// value that isn't set is null.
func (r PolicyReport) MarshalJSON() ([]byte, error) {
	doc := policyDoc{
		Schema:             PolicySchemaV1,
		Workspace:          layerDoc(r.Policy.BaseLevel, r.Policy.BaseCeiling),
		Overlay:            layerDoc(r.Policy.OverlayLevel, r.Policy.OverlayCeiling),
		Machine:            layerDoc(r.Policy.MachineLevel, r.Policy.MachineCeiling),
		LevelCeiling:       r.Effective.LevelCeiling.String(),
		LevelCeilingSource: string(r.Effective.LevelCeilingSource),
		GrantCeiling:       names(r.Effective.GrantCeiling),
		GrantCeilingSource: string(r.Effective.GrantCeilingSource),
		Roles:              []policyRoleDoc{},
		RoleDiagnostics:    []policyRoleDiagDoc{},
		NoFlagDispatch: policyNoFlagDoc{
			Level:       r.NoFlagLevel.String(),
			LevelSource: string(r.NoFlagLevelSource),
			Grant:       []grantDoc{},
		},
		RootShare:      rootShareDoc(r.RootShare),
		WatchRootShare: rootShareDoc(r.WatchRootShare),
		Warnings:       append([]string{}, r.Warnings...),
	}
	for _, role := range r.Roles {
		cmds := [][]string{}
		for _, words := range role.Commands {
			cmds = append(cmds, append([]string{}, words...))
		}
		doc.Roles = append(doc.Roles, policyRoleDoc{
			Name:           role.Name,
			Layer:          role.Layer,
			Authorities:    names(role.Authorities),
			OutsideCeiling: names(role.OutsideCeiling),
			Commands:       cmds,
			Writes:         append([]string(nil), role.Writes...),
			GlobWrites:     append([]string(nil), role.GlobWrites...),
		})
	}
	for _, d := range r.Policy.RoleDiagnostics {
		doc.RoleDiagnostics = append(doc.RoleDiagnostics, policyRoleDiagDoc{
			Severity: d.Severity, Layer: d.Layer, Role: d.Role, Command: d.Command, Reason: d.Reason, Rule: d.Rule, Problem: d.Problem, Write: d.Write,
		})
	}
	return json.MarshalIndent(doc, "", "  ")
}

func levelText(l *Level) string {
	if l == nil {
		return "not set"
	}
	return l.String()
}

func ceilingText(c *[]Authority) string {
	if c == nil {
		return "not set"
	}
	return listText(*c)
}

func listText(list []Authority) string {
	if len(list) == 0 {
		return "(empty)"
	}
	return strings.Join(names(list), ", ")
}

// Text renders the report for a terminal. Warnings are not part of it; the
// caller prints them to stderr.
func (r PolicyReport) Text() string {
	var b strings.Builder
	layer := func(name string, level *Level, ceiling *[]Authority) {
		fmt.Fprintf(&b, "%-10s level %s; ceiling %s\n", name+":", levelText(level), ceilingText(ceiling))
	}
	layer("workspace", r.Policy.BaseLevel, r.Policy.BaseCeiling)
	layer("overlay", r.Policy.OverlayLevel, r.Policy.OverlayCeiling)
	layer("machine", r.Policy.MachineLevel, r.Policy.MachineCeiling)
	fmt.Fprintf(&b, "level ceiling: %s from %s\n", r.Effective.LevelCeiling, r.Effective.LevelCeilingSource)
	fmt.Fprintf(&b, "grant ceiling: %s from %s\n", listText(r.Effective.GrantCeiling), r.Effective.GrantCeilingSource)
	if len(r.Roles) == 0 {
		b.WriteString("roles: none\n")
	} else {
		b.WriteString("roles:\n")
		for _, role := range r.Roles {
			outside := map[Authority]bool{}
			for _, a := range role.OutsideCeiling {
				outside[a] = true
			}
			parts := make([]string, len(role.Authorities))
			for i, a := range role.Authorities {
				parts[i] = string(a)
				if outside[a] {
					parts[i] += " (outside ceiling)"
				}
			}
			list := "(empty)"
			if len(parts) > 0 {
				list = strings.Join(parts, ", ")
			}
			name := role.Name
			if role.Layer == RoleLayerOverlay {
				name += " (overlay)"
			}
			if len(role.Commands) > 0 {
				cmds := make([]string, len(role.Commands))
				for i, words := range role.Commands {
					cmds[i] = strings.Join(words, " ")
				}
				list += "; commands: " + strings.Join(cmds, ", ")
			}
			if len(role.Writes) > 0 {
				list += "; writes: " + strings.Join(role.Writes, ", ")
			}
			if len(role.GlobWrites) > 0 {
				list += "; glob_writes: " + strings.Join(role.GlobWrites, ", ")
			}
			fmt.Fprintf(&b, "  %s: %s\n", name, list)
		}
	}
	if len(r.Policy.RoleDiagnostics) > 0 {
		b.WriteString("role diagnostics:\n")
		for _, d := range r.Policy.RoleDiagnostics {
			fmt.Fprintf(&b, "  %s\n", d.String())
		}
	}
	fmt.Fprintf(&b, "no-flag dispatch: level %s from %s; grant none\n", r.NoFlagLevel, r.NoFlagLevelSource)
	fmt.Fprintf(&b, "root share: level %s; grant %s; %s\n", r.RootShare.Level, grantNone(r.RootShare.Grant), rootShareOrigin(r.RootShare.Source))
	fmt.Fprintf(&b, "watch root share: level %s; grant %s; %s\n", r.WatchRootShare.Level, grantNone(r.WatchRootShare.Grant), rootShareOrigin(r.WatchRootShare.Source))
	return b.String()
}

func grantNone(list []Authority) string {
	if len(list) == 0 {
		return "none"
	}
	return strings.Join(names(list), ", ")
}

// rootShareOrigin says where a root share in the policy text came from.
func rootShareOrigin(source string) string {
	switch source {
	case RootShareWorkspace:
		return "declared in [authority.root]"
	case RootShareWatchDefault:
		return "the watch default (no [authority.root])"
	default:
		return "the ceilings default (no [authority.root])"
	}
}
