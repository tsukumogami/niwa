package config

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

// writesBase is a base config whose role upkeep carries good writes entries
// beside one bad entry per refusal.
const writesBase = `
[authority]
ceiling = []

[authority.roles.upkeep]
authorities = []
writes = [
  "public/dot-niwa/.niwa/**",
  "public/dot-niwa/.niwa/hooks/*",
  "Public/Dot-Niwa/.NIWA/hooks/**",
  "*/*/.niwa/**",
  "public/*/.niwa/**",
  "**/.niwa/hooks/x",
  ".niwa/**",
  "/abs/.niwa/x",
  "~/.niwa/**",
  "~user/x/.niwa/**",
  "public/x/foo/**",
  "public/x/.niwa",
  "public/x/.niwa/h*",
  "public/x/.niwa/**/y",
  "public/../x/.niwa/y",
  "public//x/.niwa/y",
  "",
  "public/.claude/.niwa/x",
  "public/x/.niwa/.git/hooks/y",
  "public/x/.niwa/.mcp.json",
  "public/x/.niwa/.niwa-launch/y",
  "public/x/.niwa/.niwa-lineage/y",
  "public/x/.niwa/WAKE/on",
  "public/x/.niwa/sessions/y",
  "public/x/.niwa/attach.state",
  "public/x/.niwa/attach.lock",
  "public/x/.niwa/hooks/d/.niwa/y",
  "public/x/.niwa/.NIWA/y",
]
`

// writesOverlay declares a role of its own with writes, which an overlay
// may not give.
const writesOverlay = `
[authority.roles.fleet]
authorities = []
writes = ["public/dot-niwa/.niwa/**"]
`

// Each bad writes entry is dropped with an error naming the entry and why,
// the good entries stay as written, an overlay role's writes are dropped
// with one warning, and the load doesn't fail.
func TestRoleWritesLoad(t *testing.T) {
	p, warnings, err := AuthorityPolicy(parseWorkspace(t, writesBase).Config, parseOverlayBody(t, writesOverlay), nil)
	if err != nil {
		t.Fatalf("AuthorityPolicy: %v", err)
	}
	want := []string{"public/dot-niwa/.niwa/**", "public/dot-niwa/.niwa/hooks/*", "Public/Dot-Niwa/.NIWA/hooks/**"}
	if got := p.ResolvedRoles["upkeep"].Writes; !reflect.DeepEqual(got, want) {
		t.Errorf("upkeep writes = %q, want %q", got, want)
	}
	refused := map[string]string{
		"*/*/.niwa/**":                   "literal",
		"public/*/.niwa/**":              "literal",
		"**/.niwa/hooks/x":               "last component",
		".niwa/**":                       "instance's own .niwa",
		"/abs/.niwa/x":                   "relative to the instance root",
		"~/.niwa/**":                     "relative to the instance root",
		"~user/x/.niwa/**":               "relative to the instance root",
		"public/x/foo/**":                "no .niwa",
		"public/x/.niwa":                 "under .niwa",
		"public/x/.niwa/h*":              "whole component",
		"public/x/.niwa/**/y":            "last component",
		"public/../x/.niwa/y":            "..",
		"public//x/.niwa/y":              "empty component",
		"":                               "empty",
		"public/.claude/.niwa/x":         "no role lifts",
		"public/x/.niwa/.git/hooks/y":    "no role lifts",
		"public/x/.niwa/.mcp.json":       "no role lifts",
		"public/x/.niwa/.niwa-launch/y":  "no role lifts",
		"public/x/.niwa/.niwa-lineage/y": "no role lifts",
		"public/x/.niwa/WAKE/on":         "no role lifts",
		"public/x/.niwa/sessions/y":      "no role lifts",
		"public/x/.niwa/attach.state":    "no role lifts",
		"public/x/.niwa/attach.lock":     "no role lifts",
		"public/x/.niwa/hooks/d/.niwa/y": "nested .niwa",
		"public/x/.niwa/.NIWA/y":         "nested .niwa",
	}
	seen := map[string]int{}
	for _, d := range p.RoleDiagnostics {
		if d.Reason != authority.ReasonWritePattern {
			continue
		}
		seen[d.Write]++
		if d.Severity != authority.SeverityError || d.Layer != authority.RoleLayerBase || d.Role != "upkeep" {
			t.Errorf("diagnostic %+v, want a base error for upkeep", d)
		}
		why, ok := refused[d.Write]
		if !ok {
			t.Errorf("entry %q refused, want it kept: %s", d.Write, d.String())
			continue
		}
		line := d.String()
		if !strings.Contains(line, "writes entry "+strQuote(d.Write)) || !strings.Contains(line, why) {
			t.Errorf("refusal %q does not name the entry and say %q", line, why)
		}
		if !slices.Contains(warnings, line) {
			t.Errorf("refusal %q is not among the warnings", line)
		}
	}
	for entry := range refused {
		if seen[entry] != 1 {
			t.Errorf("entry %q refused %d times, want once", entry, seen[entry])
		}
	}

	if got := p.ResolvedRoles["fleet"].Writes; len(got) != 0 {
		t.Errorf("overlay role fleet writes = %q, want none", got)
	}
	n := 0
	for _, d := range p.RoleDiagnostics {
		if d.Reason == authority.ReasonWritesInOverlay {
			n++
			if d.Severity != authority.SeverityWarning || d.Layer != authority.RoleLayerOverlay || d.Role != "fleet" {
				t.Errorf("overlay diagnostic %+v, want a warning for fleet", d)
			}
			if !strings.Contains(d.String(), "only the base config") {
				t.Errorf("overlay line %q does not say only the base config gives writes", d.String())
			}
		}
	}
	if n != 1 {
		t.Errorf("writes-in-overlay diagnostics = %d, want 1", n)
	}
}

// A writes value that isn't a list of strings fails the base policy, naming
// the key.
func TestRoleWritesWrongType(t *testing.T) {
	body := "[authority]\nceiling = []\n\n[authority.roles.upkeep]\nauthorities = []\nwrites = \"public/x/.niwa/y\"\n"
	_, _, err := AuthorityPolicy(parseWorkspace(t, body).Config, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "writes") {
		t.Fatalf("err = %v, want an invalid value naming writes", err)
	}
}

func strQuote(s string) string { return `"` + s + `"` }
