package config

import (
	"errors"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/BurntSushi/toml"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
	"github.com/tsukumogami/niwa/internal/shellops"
)

// AuthorityConfig is the base workspace config's [authority] table: the
// workspace level, its grant ceiling and its roles.
//
// Every value is decoded untyped so a wrong type (ceiling = "merge-pr",
// level = 3) reaches authority.ValidateConfig as an invalid value instead of
// failing the whole decode. Validation is kept out of Parse on purpose: Parse
// failing would stop niwa apply too, and apply is how a workspace pulls the
// fix for a bad value. Dispatch and the authority commands refuse on the
// validation error; apply and every other loader only warn.
type AuthorityConfig struct {
	Level   any `toml:"level"`
	Ceiling any `toml:"ceiling"`
	// Roles is [authority.roles]: each role a table with an authorities list
	// and an optional reason.
	Roles any `toml:"roles"`
	// Root is [authority.root]: the root share a session with no parent
	// session starts with, an optional level and grant list.
	Root any `toml:"root"`
	// UnknownKeys are the keys under [authority] Parse didn't recognize,
	// relative to the table. They are invalid values, not the generic
	// "unknown config field" warning, because a misspelt narrowing key would
	// otherwise leave policy silently wider.
	UnknownKeys []string `toml:"-"`
}

// RawLayer returns the base layer for authority.ValidateConfig.
func (a AuthorityConfig) RawLayer() authority.RawLayer {
	return authority.RawLayer{Level: a.Level, Ceiling: a.Ceiling, Roles: a.Roles, Root: a.Root, UnknownKeys: a.UnknownKeys}
}

// OverlayAuthorityConfig is an overlay's [authority] table. An overlay can
// only narrow: its level and ceiling are resolved beside the base config's,
// never merged into it, so the record can name the layer that narrowed.
type OverlayAuthorityConfig struct {
	Level   any `toml:"level"`
	Ceiling any `toml:"ceiling"`
	// Roles is [authority.roles]: roles the overlay adds. A name the base
	// config declares is ignored whole, and each command entry must equal a
	// base role_liftable line (authority.FilterRoles).
	Roles       any      `toml:"roles"`
	UnknownKeys []string `toml:"-"`
}

// AuthorityRawLayer returns the overlay layer for authority.ValidateConfig.
// A nil overlay is an empty layer.
func (o *WorkspaceOverlay) AuthorityRawLayer() authority.RawLayer {
	if o == nil {
		return authority.RawLayer{}
	}
	return authority.RawLayer{Level: o.Authority.Level, Ceiling: o.Authority.Ceiling, Roles: o.Authority.Roles, UnknownKeys: o.Authority.UnknownKeys}
}

// AuthorityRawLayer returns the machine layer ([global] authority_level and
// authority_ceiling) for authority.ValidateConfig. A nil config is empty.
func (g *GlobalConfig) AuthorityRawLayer() authority.RawLayer {
	if g == nil {
		return authority.RawLayer{}
	}
	return authority.RawLayer{Level: g.Global.AuthorityLevel, Ceiling: g.Global.AuthorityCeiling, UnknownKeys: g.authorityUnknownKeys}
}

// AuthorityLevel returns the validated machine-wide authority level cap, or
// nil when the key is absent or blank. An invalid value is an error, so
// callers can fail closed, mirroring DispatchPermissionMode.
func (g *GlobalConfig) AuthorityLevel() (*authority.Level, error) {
	if g == nil {
		return nil, nil
	}
	p, _, err := authority.ValidateConfig(authority.RawLayer{}, authority.RawLayer{}, authority.RawLayer{Level: g.Global.AuthorityLevel})
	if err != nil {
		return nil, err
	}
	return p.MachineLevel, nil
}

// AuthorityCeiling returns the validated machine-wide grant ceiling, nil when
// the key is absent and a non-nil (possibly empty) list when it is set. An
// invalid value is an error. A name this niwa doesn't know is dropped, as in
// every ceiling.
func (g *GlobalConfig) AuthorityCeiling() (*[]authority.Authority, error) {
	if g == nil {
		return nil, nil
	}
	p, _, err := authority.ValidateConfig(authority.RawLayer{}, authority.RawLayer{}, authority.RawLayer{Ceiling: g.Global.AuthorityCeiling})
	if err != nil {
		return nil, err
	}
	return p.MachineCeiling, nil
}

// defaultApplyPipeline names the niwa commands known to reach the apply
// pipeline. The commands carrying the cli's pipeline annotation are added to
// it (SetApplyPipelineCommands), so a loader outside the cli still refuses
// these. The cli asserts this list names every annotated command.
var defaultApplyPipeline = []string{"apply", "create", "init", "reset", "dispatch", "watch", "from-hook", "resume", "make", "retry"}

// DefaultApplyPipelineCommands returns a copy of the built-in list.
func DefaultApplyPipelineCommands() []string {
	return append([]string{}, defaultApplyPipeline...)
}

var (
	applyPipelineMu     sync.Mutex
	applyPipelineSource func() []string
)

// SetApplyPipelineCommands registers the function that names the niwa
// commands whose run reaches the apply pipeline: the cli walks its command
// tree for the pipeline annotation. It is called when roles are filtered,
// not when it is registered, so the tree is complete by then.
func SetApplyPipelineCommands(f func() []string) {
	applyPipelineMu.Lock()
	defer applyPipelineMu.Unlock()
	applyPipelineSource = f
}

// applyPipelineCommands is the default list and the registered commands.
func applyPipelineCommands() []string {
	applyPipelineMu.Lock()
	f := applyPipelineSource
	applyPipelineMu.Unlock()
	out := append([]string{}, defaultApplyPipeline...)
	if f != nil {
		for _, name := range f() {
			if !slices.Contains(out, name) {
				out = append(out, name)
			}
		}
	}
	return out
}

// AuthorityPolicy builds the authority policy from the three layers: the base
// workspace config, the overlay (nil when there is none) and the machine
// config (nil when there is none). It returns the policy, the warnings to
// print (names this niwa doesn't know, dropped; an overlay or machine ceiling
// naming an authority the base ceiling lacks; each role diagnostic), and an
// *authority.ConfigError when any value is invalid.
//
// Role entries are filtered against the gate policy the same layers declare
// (authority.FilterRoles), so every consumer of the policy sees only the
// entries that survive. When the gate policy itself is invalid, no role
// entry is kept: the gate refuses every call on that error anyway.
func AuthorityPolicy(cfg *WorkspaceConfig, overlay *WorkspaceOverlay, global *GlobalConfig) (authority.Policy, []string, error) {
	var base authority.RawLayer
	if cfg != nil {
		base = cfg.Authority.RawLayer()
	}
	p, warnings, err := authority.ValidateConfig(base, overlay.AuthorityRawLayer(), global.AuthorityRawLayer())
	warnings = append(warnings, authority.CeilingWarnings(p)...)
	filterRoleCommands(&p, cfg, overlay, global)
	if global != nil {
		// The machine's [[instance_roles]] entries, read against the roles
		// the workspace layers declare. They give the session bound at an
		// instance root role commands only, never authorities.
		authority.ResolveInstanceRoles(&p, global.InstanceRoles)
	}
	for _, d := range p.RoleDiagnostics {
		warnings = append(warnings, d.String())
	}
	p.MCPServers = declaredMCPServerNames(cfg, overlay)
	return p, warnings, err
}

// filterRoleCommands runs authority.FilterRoles with the gate policy the
// layers declare.
func filterRoleCommands(p *authority.Policy, cfg *WorkspaceConfig, overlay *WorkspaceOverlay, global *GlobalConfig) {
	gp, _, gerr := GatePolicy(cfg, overlay, global)
	if gerr != nil {
		for name, r := range p.ResolvedRoles {
			r.Commands, r.Writes, r.GlobWrites = nil, nil, nil
			p.ResolvedRoles[name] = r
		}
		return
	}
	var liftable [][]string
	for _, line := range gp.RoleLiftable {
		if words := strings.Fields(line); len(words) > 0 {
			liftable = append(liftable, words)
		}
	}
	authority.FilterRoles(p, authority.RoleFilter{
		Cover:           func(words []string) authority.RoleCoverage { return roleCoverage(gp, words) },
		ApplyPipeline:   applyPipelineCommands(),
		Liftable:        liftable,
		OverlayLiftable: gp.OverlayRoleLiftable,
	})
}

// roleCoverage runs the gate's command rules on a role entry as a literal
// command.
func roleCoverage(gp gate.Policy, words []string) authority.RoleCoverage {
	var c authority.RoleCoverage
	for _, m := range gp.MatchCommand(shellops.Command{Argv: words}) {
		switch m.Decision {
		case gate.Deny:
			if c.Deny == "" {
				c.Deny = m.Rule
			}
		case gate.Ask:
			c.Ask = true
		default:
			if c.Authority == "" {
				c.Authority = m.Rule
			}
		}
	}
	return c
}

// declaredMCPServerNames lists the tool servers the base config and the
// overlay declare under [mcp.servers], in name order: the servers a dispatch
// with no dispatcher holds. A name outside the launch approval's pattern is
// left out: no launch can approve it, and a record must not carry it.
func declaredMCPServerNames(cfg *WorkspaceConfig, overlay *WorkspaceOverlay) []string {
	seen := map[string]bool{}
	var names []string
	add := func(servers map[string]MCPServerConfig) {
		for name := range servers {
			if authority.ValidMCPServerName(name) && !seen[name] {
				seen[name] = true
				names = append(names, name)
			}
		}
	}
	if cfg != nil {
		add(cfg.MCP.Servers)
	}
	if overlay != nil {
		add(overlay.MCP.Servers)
	}
	sort.Strings(names)
	return names
}

// AuthorityWarnings returns every authority problem in the three layers as
// warning lines, for loaders that warn and carry on (niwa apply): each
// invalid value, then the warnings AuthorityPolicy returns, the role
// diagnostics among them.
//
// The apply pipeline calls it, so every loader that provisions through that
// pipeline (apply, create, and the provisioning a dispatch runs) prints these
// lines. Dispatch's own resolution step calls AuthorityPolicy instead, before
// provisioning, and refuses on the invalid values rather than warning.
func AuthorityWarnings(cfg *WorkspaceConfig, overlay *WorkspaceOverlay, global *GlobalConfig) []string {
	_, warnings, err := AuthorityPolicy(cfg, overlay, global)
	var out []string
	var ce *authority.ConfigError
	if errors.As(err, &ce) {
		for _, p := range ce.Problems {
			out = append(out, p.Error())
		}
	} else if err != nil {
		out = append(out, err.Error())
	}
	return append(out, warnings...)
}

// splitAuthorityKeys separates the undecoded keys under table (a one-element
// prefix such as "authority") from the rest. Keys under table.roles, and
// under each of the untyped subtables named, are dropped from both: those
// tables are decoded untyped, so their inner keys always look undecoded, and
// authority.ValidateConfig checks them itself. Only the base config names
// "root"; an overlay's [authority.root] stays an unknown key.
func splitAuthorityKeys(keys []toml.Key, table string, untyped ...string) (unknown []string, rest []toml.Key) {
	seen := map[string]bool{}
	for _, k := range keys {
		if len(k) == 0 || k[0] != table {
			rest = append(rest, k)
			continue
		}
		if len(k) < 2 || k[1] == "roles" || slices.Contains(untyped, k[1]) {
			continue
		}
		name := strings.Join(k[1:], ".")
		if !seen[name] {
			seen[name] = true
			unknown = append(unknown, name)
		}
	}
	sort.Strings(unknown)
	return unknown, rest
}

// globalAuthorityKeys returns the undecoded authority_-prefixed keys under
// [global].
func globalAuthorityKeys(keys []toml.Key) []string {
	seen := map[string]bool{}
	var out []string
	for _, k := range keys {
		if len(k) >= 2 && k[0] == "global" && strings.HasPrefix(k[1], "authority_") && !seen[k[1]] {
			seen[k[1]] = true
			out = append(out, k[1])
		}
	}
	sort.Strings(out)
	return out
}
