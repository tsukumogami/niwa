package config

import (
	"reflect"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

// writesHomeBase is a base config whose role tools carries entries naming
// GNU parallel's configuration under the home directory, an entry under a
// repository's .niwa, and entries in the older ~ style for paths no role
// lifts.
const writesHomeBase = `
[authority]
ceiling = []

[authority.roles.tools]
authorities = []
writes = [
  "public/dot-niwa/.niwa/**",
  "~/.parallel/**",
  "~/.parallel/config",
  "~/.parallel",
  "~/.Parallel/profiles/*",
  "~/.config/parallel/**",
  "~/.parallelrc",
  "~/.claude/settings.json",
  "~/.gitconfig",
  "~/.config/niwa",
  "~/.config/niwa/**",
  "~/.niwa/**",
  "~/.zshrc",
  "~/.ssh/config",
  "~/.config/gh/hosts.yml",
  "~/**",
  "~/*/parallel/config",
  "~/.config/*/config",
  "~/.config",
  "~/.parallelrc/x",
  "~/.parallel-notes/x",
  "~",
  "~/",
  "~user/.parallel/x",
  "~/.parallel/../.claude/x",
  "~/.parallel//x",
  "~/.parallel/x*",
  "~/.parallel/**/x",
  "~/.parallel/.git/config",
  "~/.parallel/.claude/settings.json",
  "~/.parallel/d/.niwa/x",
]
`

// writesHomeOverlay gives an overlay role a home entry, which an overlay
// may not give.
const writesHomeOverlay = `
[authority.roles.fleet]
authorities = []
writes = ["~/.parallel/**"]
`

// A base role's ~/ entries naming GNU parallel's configuration stay. Every
// other ~ entry, the older-style ones for paths no role lifts among them, is
// dropped with an error naming the entry and why, while the role's other
// entries stay; an overlay's home entry is dropped with a warning.
func TestRoleWritesHomeLoad(t *testing.T) {
	p, _, err := AuthorityPolicy(parseWorkspace(t, writesHomeBase).Config, parseOverlayBody(t, writesHomeOverlay), nil)
	if err != nil {
		t.Fatalf("AuthorityPolicy: %v", err)
	}
	want := []string{
		"public/dot-niwa/.niwa/**",
		"~/.parallel/**",
		"~/.parallel/config",
		"~/.parallel",
		"~/.Parallel/profiles/*",
		"~/.config/parallel/**",
		"~/.parallelrc",
	}
	if got := p.ResolvedRoles["tools"].Writes; !reflect.DeepEqual(got, want) {
		t.Errorf("tools writes = %q, want %q", got, want)
	}
	const table = "~/.parallel, ~/.config/parallel or ~/.parallelrc"
	refused := map[string]string{
		"~/.claude/settings.json":           table,
		"~/.gitconfig":                      table,
		"~/.config/niwa":                    table,
		"~/.config/niwa/**":                 table,
		"~/.niwa/**":                        table,
		"~/.zshrc":                          table,
		"~/.ssh/config":                     table,
		"~/.config/gh/hosts.yml":            table,
		"~/**":                              table,
		"~/*/parallel/config":               table,
		"~/.config/*/config":                table,
		"~/.config":                         table,
		"~/.parallelrc/x":                   table,
		"~/.parallel-notes/x":               table,
		"~":                                 "~/",
		"~/":                                "~/",
		"~user/.parallel/x":                 "~/",
		"~/.parallel/../.claude/x":          "..",
		"~/.parallel//x":                    "empty component",
		"~/.parallel/x*":                    "whole component",
		"~/.parallel/**/x":                  "last component",
		"~/.parallel/.git/config":           "no role lifts",
		"~/.parallel/.claude/settings.json": "no role lifts",
		"~/.parallel/d/.niwa/x":             "no role lifts",
	}
	seen := map[string]int{}
	for _, d := range p.RoleDiagnostics {
		if d.Reason != authority.ReasonWritePattern {
			continue
		}
		seen[d.Write]++
		why, ok := refused[d.Write]
		if !ok {
			t.Errorf("entry %q refused, want it kept: %s", d.Write, d.String())
			continue
		}
		if d.Severity != authority.SeverityError || d.Role != "tools" {
			t.Errorf("diagnostic %+v, want an error for tools", d)
		}
		if line := d.String(); !strings.Contains(line, "writes entry "+strQuote(d.Write)) || !strings.Contains(line, why) {
			t.Errorf("refusal %q does not name the entry and say %q", line, why)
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
		if d.Reason == authority.ReasonWritesInOverlay && d.Role == "fleet" && d.Severity == authority.SeverityWarning {
			n++
		}
	}
	if n != 1 {
		t.Errorf("overlay warnings for fleet = %d, want 1", n)
	}
}
