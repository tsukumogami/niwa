package config

import (
	"errors"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
)

// GateRawLayer returns the base layer for gate.ValidateConfig. A nil config
// has no [gate] table.
func (c *WorkspaceConfig) GateRawLayer() gate.RawLayer {
	if c == nil {
		return gate.RawLayer{}
	}
	return gate.RawLayer{Table: c.Gate}
}

// GateRawLayer returns the overlay layer for gate.ValidateConfig. A nil
// overlay is an empty layer.
func (o *WorkspaceOverlay) GateRawLayer() gate.RawLayer {
	if o == nil {
		return gate.RawLayer{}
	}
	return gate.RawLayer{Table: o.Gate}
}

// GateMachineLayer returns the machine layer ([global] gate_exempt_instances
// and gate_policy_failure) for gate.ValidateConfig. A nil config is empty.
func (g *GlobalConfig) GateMachineLayer() gate.MachineLayer {
	if g == nil {
		return gate.MachineLayer{}
	}
	return gate.MachineLayer{ExemptInstances: g.Global.GateExemptInstances, PolicyFailure: g.Global.GatePolicyFailure, UnknownKeys: g.gateUnknownKeys}
}

// GatePolicy builds the gate policy from the three layers: the base workspace
// config, the overlay (nil when there is none) and the machine config (nil
// when there is none). It returns the policy, the warnings to print (no
// [gate] table, so the floor stands; an operation name this niwa doesn't
// know, dropped; an overlay value that would widen, dropped), and an
// *authority.ConfigError when any value is invalid, in which case the policy
// is the zero value and must not be used: a gate that can't load its policy
// treats every command that could be gated as a failure.
func GatePolicy(cfg *WorkspaceConfig, overlay *WorkspaceOverlay, global *GlobalConfig) (gate.Policy, []string, error) {
	return gate.ValidateConfig(cfg.GateRawLayer(), overlay.GateRawLayer(), global.GateMachineLayer())
}

// GateWarnings returns every gate policy problem in the three layers as
// warning lines, for loaders that warn and carry on (niwa apply): each
// invalid value, then the warnings GatePolicy returns. Like
// AuthorityWarnings, it never fails the apply, since apply is how a
// workspace pulls the fix.
//
// The no-table warning (gate.FloorWarning) is left out. It names a choice,
// not a mistake apply could surface for fixing, and most workspaces have no
// gate installed at all, so printing it would add a line to every apply.
// The gate's own loader still gets it from GatePolicy.
func GateWarnings(cfg *WorkspaceConfig, overlay *WorkspaceOverlay, global *GlobalConfig) []string {
	_, warnings, err := GatePolicy(cfg, overlay, global)
	var out []string
	var ce *authority.ConfigError
	if errors.As(err, &ce) {
		for _, p := range ce.Problems {
			out = append(out, p.Error())
		}
	} else if err != nil {
		out = append(out, err.Error())
	}
	for _, w := range warnings {
		if w != gate.FloorWarning {
			out = append(out, w)
		}
	}
	return out
}

// dropTableKeys removes the keys at or under table from keys.
func dropTableKeys(keys []toml.Key, table string) []toml.Key {
	var out []toml.Key
	for _, k := range keys {
		if len(k) > 0 && k[0] == table {
			continue
		}
		out = append(out, k)
	}
	return out
}

// globalGateKeys returns the gate_-prefixed keys under [global] this niwa
// doesn't know. gate_exempt_instances and gate_policy_failure are skipped by
// name: they are decoded untyped, and a decoder may report an untyped value
// as undecoded.
func globalGateKeys(keys []toml.Key) []string {
	seen := map[string]bool{}
	var out []string
	for _, k := range keys {
		if len(k) >= 2 && k[0] == "global" && strings.HasPrefix(k[1], "gate_") && k[1] != "gate_exempt_instances" && k[1] != "gate_policy_failure" && !seen[k[1]] {
			seen[k[1]] = true
			out = append(out, k[1])
		}
	}
	sort.Strings(out)
	return out
}
