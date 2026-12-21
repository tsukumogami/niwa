package authority

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// A glob_writes entry names a directory relative to the instance root, by
// literal components and *, with ** only last; it may not name a protected
// component, ., .., or the whole instance root.
func TestCheckGlobWritePattern(t *testing.T) {
	for _, ok := range []string{
		"public/niwa/node_modules",
		"public/*/node_modules",
		"public/niwa/build/**",
		"Public/Niwa/Target",
		"node_modules",
	} {
		if why := CheckGlobWritePattern(ok); why != "" {
			t.Errorf("CheckGlobWritePattern(%q) = %q, want it kept", ok, why)
		}
	}
	for entry, want := range map[string]string{
		"":                                    "empty",
		"/abs/node_modules":                   "relative to the instance root",
		"~/node_modules":                      "relative to the instance root",
		"public/../node_modules":              "..",
		"./node_modules":                      ". or ..",
		".":                                   ". or ..",
		"public//node_modules":                "empty component",
		"public/node_modules/":                "empty component",
		"**/node_modules":                     "last component",
		"public/x/node_*":                     "whole component",
		"public/x/n?de":                       "whole component",
		"*":                                   "instance root",
		"**":                                  "instance root",
		"*/**":                                "instance root",
		"public/x/.git":                       ".git, which no role lifts",
		"public/x/.GIT/objects":               ".git, which no role lifts",
		"public/x/.claude/cache":              ".claude, which no role lifts",
		"public/x/.mcp.json":                  ".mcp.json, which no role lifts",
		"public/x/.niwa/cache":                ".niwa, which no role lifts",
		".niwa/worktrees/x/node_modules":      ".niwa, which no role lifts",
		"public/x/.niwa-launch":               ".niwa-launch, which no role lifts",
		"public/x/.niwa-lineage/y":            ".niwa-lineage, which no role lifts",
		"public/x/.niwa-lineage-authority/yy": ".niwa-lineage-authority, which no role lifts",
	} {
		got := CheckGlobWritePattern(entry)
		if got == "" || !strings.Contains(got, want) {
			t.Errorf("CheckGlobWritePattern(%q) = %q, want a refusal saying %q", entry, got, want)
		}
	}
}

// MatchGlobWrite holds when the directory rel is at or under the entry:
// components compared without case, * as one component and a trailing ** as
// one or more below.
func TestMatchGlobWrite(t *testing.T) {
	for _, c := range []struct {
		pattern string
		rel     []string
		want    bool
	}{
		{"public/*/node_modules", []string{"public", "niwa", "node_modules"}, true},
		{"public/*/node_modules", []string{"PUBLIC", "Niwa", "Node_Modules", "a", "b"}, true},
		{"public/*/node_modules", []string{"public", "niwa"}, false},
		{"public/*/node_modules", []string{"public", "niwa", "build"}, false},
		{"public/niwa/build/**", []string{"public", "niwa", "build"}, false},
		{"public/niwa/build/**", []string{"public", "niwa", "build", "x"}, true},
		{"node_modules", []string{"node_modules", "x"}, true},
		{"node_modules", []string{"public", "node_modules"}, false},
	} {
		if got := MatchGlobWrite(c.pattern, c.rel); got != c.want {
			t.Errorf("MatchGlobWrite(%q, %q) = %v, want %v", c.pattern, c.rel, got, c.want)
		}
	}
}

// A role's glob_writes entries reach the check document's roles, beside its
// writes, and a withheld session's roles carry none.
func TestCheckRolesGlobWrites(t *testing.T) {
	p := Policy{ResolvedRoles: map[string]ResolvedRole{
		"deps":  {GlobWrites: []string{"public/*/node_modules"}},
		"plain": {},
	}}
	got := checkRoles(p, []string{"plain", "deps"}, SourceLaunchRecord, false)
	if len(got) != 2 || !slices.Equal(got[0].GlobWrites, []string{"public/*/node_modules"}) || got[1].GlobWrites != nil {
		t.Errorf("checkRoles = %+v, want deps's glob_writes and none for plain", got)
	}
	doc, err := json.Marshal(got[0])
	if err != nil || !strings.Contains(string(doc), `"glob_writes":["public/*/node_modules"]`) {
		t.Errorf("check role JSON = %s (%v), want a glob_writes list", doc, err)
	}
	for _, r := range checkRoles(p, []string{"deps"}, SourceLaunchRecord, true) {
		if r.GlobWrites != nil || !r.Withheld {
			t.Errorf("withheld role = %+v, want no glob_writes", r)
		}
	}
	for _, w := range RoleGlobWritesFor(p, []string{"deps", "plain"}, SourceLaunchRecord) {
		if w.Role != "deps" || w.Pattern != "public/*/node_modules" || w.Source != SourceLaunchRecord {
			t.Errorf("RoleGlobWritesFor = %+v, want deps's entry from the launch record", w)
		}
	}
	if got := DeclaredRoleGlobWrites(p); len(got) != 1 || got[0].Source != SourceDeclared {
		t.Errorf("DeclaredRoleGlobWrites = %+v, want deps's one entry, declared", got)
	}
}

// The policy report shows a role's glob_writes in its text and its JSON, the
// way it shows writes.
func TestPolicyReportGlobWrites(t *testing.T) {
	p := Policy{
		Roles:         map[string][]Authority{"deps": {}},
		ResolvedRoles: map[string]ResolvedRole{"deps": {Name: "deps", Layer: RoleLayerBase, GlobWrites: []string{"public/*/node_modules", "public/niwa/build"}}},
	}
	r := BuildPolicyReport(p, nil)
	if !strings.Contains(r.Text(), "deps: (empty); glob_writes: public/*/node_modules, public/niwa/build\n") {
		t.Errorf("policy text does not list deps's glob_writes:\n%s", r.Text())
	}
	doc, err := json.Marshal(r)
	if err != nil || !strings.Contains(string(doc), `"glob_writes":["public/*/node_modules","public/niwa/build"]`) {
		t.Errorf("policy JSON = %s (%v), want deps's glob_writes", doc, err)
	}
}
