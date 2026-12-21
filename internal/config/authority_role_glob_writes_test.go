package config

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

// globWritesBase is a base config whose role deps carries good glob_writes
// entries beside one bad entry per refusal.
const globWritesBase = `
[authority]
ceiling = []

[authority.roles.deps]
authorities = []
glob_writes = [
  "public/*/node_modules",
  "public/niwa/build/**",
  "Public/Niwa/Target",
  "",
  "/abs/node_modules",
  "~/node_modules",
  "public/../node_modules",
  "./node_modules",
  "public//node_modules",
  "**/node_modules",
  "public/x/node_*",
  "*",
  "**",
  "*/**",
  "public/x/.git",
  "public/x/.claude/cache",
  "public/x/.mcp.json",
  "public/x/.NIWA/cache",
  ".niwa/worktrees/x/node_modules",
  "public/x/.niwa-launch",
  "public/x/.niwa-lineage/y",
  "public/x/.niwa-lineage-authority",
]
`

// globWritesOverlay declares a role of its own with glob_writes, which an
// overlay may not give.
const globWritesOverlay = `
[authority.roles.fleet]
authorities = []
glob_writes = ["public/*/node_modules"]
`

// Each bad glob_writes entry is dropped with an error naming the entry and
// why, the good entries stay as written, an overlay role's glob_writes are
// dropped with one warning, and the load doesn't fail.
func TestRoleGlobWritesLoad(t *testing.T) {
	p, warnings, err := AuthorityPolicy(parseWorkspace(t, globWritesBase).Config, parseOverlayBody(t, globWritesOverlay), nil)
	if err != nil {
		t.Fatalf("AuthorityPolicy: %v", err)
	}
	want := []string{"public/*/node_modules", "public/niwa/build/**", "Public/Niwa/Target"}
	if got := p.ResolvedRoles["deps"].GlobWrites; !reflect.DeepEqual(got, want) {
		t.Errorf("deps glob_writes = %q, want %q", got, want)
	}
	if got := p.ResolvedRoles["deps"].Writes; len(got) != 0 {
		t.Errorf("deps writes = %q, want none: glob_writes isn't writes", got)
	}
	refused := map[string]string{
		"":                                 "empty",
		"/abs/node_modules":                "relative to the instance root",
		"~/node_modules":                   "relative to the instance root",
		"public/../node_modules":           "..",
		"./node_modules":                   ". or ..",
		"public//node_modules":             "empty component",
		"**/node_modules":                  "last component",
		"public/x/node_*":                  "whole component",
		"*":                                "instance root",
		"**":                               "instance root",
		"*/**":                             "instance root",
		"public/x/.git":                    "no role lifts",
		"public/x/.claude/cache":           "no role lifts",
		"public/x/.mcp.json":               "no role lifts",
		"public/x/.NIWA/cache":             "no role lifts",
		".niwa/worktrees/x/node_modules":   "no role lifts",
		"public/x/.niwa-launch":            "no role lifts",
		"public/x/.niwa-lineage/y":         "no role lifts",
		"public/x/.niwa-lineage-authority": "no role lifts",
	}
	seen := map[string]int{}
	for _, d := range p.RoleDiagnostics {
		if d.Reason != authority.ReasonGlobWritePattern {
			continue
		}
		seen[d.Write]++
		if d.Severity != authority.SeverityError || d.Layer != authority.RoleLayerBase || d.Role != "deps" {
			t.Errorf("diagnostic %+v, want a base error for deps", d)
		}
		why, ok := refused[d.Write]
		if !ok {
			t.Errorf("entry %q refused, want it kept: %s", d.Write, d.String())
			continue
		}
		line := d.String()
		if !strings.Contains(line, "glob_writes entry "+strQuote(d.Write)) || !strings.Contains(line, why) {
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

	if got := p.ResolvedRoles["fleet"].GlobWrites; len(got) != 0 {
		t.Errorf("overlay role fleet glob_writes = %q, want none", got)
	}
	n := 0
	for _, d := range p.RoleDiagnostics {
		if d.Reason == authority.ReasonGlobWritesInOverlay {
			n++
			if d.Severity != authority.SeverityWarning || d.Layer != authority.RoleLayerOverlay || d.Role != "fleet" {
				t.Errorf("overlay diagnostic %+v, want a warning for fleet", d)
			}
			if !strings.Contains(d.String(), "glob_writes ignored") || !strings.Contains(d.String(), "only the base config") {
				t.Errorf("overlay line %q does not say only the base config gives glob_writes", d.String())
			}
		}
	}
	if n != 1 {
		t.Errorf("glob-writes-in-overlay diagnostics = %d, want 1", n)
	}
}

// A glob_writes value that isn't a list of strings fails the base policy,
// naming the key.
func TestRoleGlobWritesWrongType(t *testing.T) {
	body := "[authority]\nceiling = []\n\n[authority.roles.deps]\nauthorities = []\nglob_writes = \"public/x/node_modules\"\n"
	_, _, err := AuthorityPolicy(parseWorkspace(t, body).Config, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "glob_writes") {
		t.Fatalf("err = %v, want an invalid value naming glob_writes", err)
	}
}
