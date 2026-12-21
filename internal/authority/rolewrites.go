package authority

import (
	"fmt"
	"strings"
)

// neverWriteNames are the path components no writes entry may name, compared
// without case: what Claude Code loads (.claude, .mcp.json), git's
// configuration and hooks (.git), and niwa's launch and lineage stores. The
// gate refuses a write through any of them whatever an entry says; refusing
// them at load says so where the entry is written.
var neverWriteNames = []string{".claude", ".mcp.json", ".git", ".niwa-launch", ".niwa-lineage", ".niwa-lineage-authority"}

// neverUnderNiwa are the names directly under a .niwa directory that hold
// niwa's own state in a worktree or a repository: the wake pass's tree, the
// session records, the attach state and the attach lock.
var neverUnderNiwa = []string{"wake", "sessions", "attach.state", "attach.lock"}

// CheckWritePattern returns why a writes entry is refused, or "" when it may
// be used. An entry starting with ~ names a tool's own configuration under
// the home directory (checkHomeWritePattern). Any other is a path relative to
// the instance root, its components split on /. A component is a literal name, * (any one component) or, as
// the last component only, ** (one or more components). The entry must name
// a .niwa directory below the instance root with at least one component
// after it, and every component before the first .niwa must be literal, so
// the entry names one repository's checkout. It may not name anything on
// the never-list, the instance's own .niwa directory, whose contents
// nothing lifts, or a second .niwa component: a .niwa nested inside the
// lifted one, which the gate never lifts.
func CheckWritePattern(pattern string) string {
	if pattern == "" {
		return "the entry is empty"
	}
	if strings.HasPrefix(pattern, "/") {
		return "an entry is relative to the instance root, not absolute"
	}
	if strings.HasPrefix(pattern, "~") {
		return checkHomeWritePattern(pattern)
	}
	cs := strings.Split(pattern, "/")
	niwa := -1
	for i, c := range cs {
		switch {
		case c == "":
			return "an entry has no empty component (no // and no trailing /)"
		case c == "." || c == "..":
			return "an entry can't name . or .."
		case c == "**":
			if i != len(cs)-1 {
				return "** stands only as the last component"
			}
		case c == "*":
		case strings.ContainsAny(c, "*?[]\\"):
			return fmt.Sprintf("the component %q is a pattern: * and ** stand only as a whole component", c)
		}
		if niwa < 0 && strings.EqualFold(c, ".niwa") {
			niwa = i
		}
	}
	if niwa < 0 {
		return "a role lifts only a write under a repository's .niwa directory, and the entry names no .niwa component"
	}
	if niwa == 0 {
		return "the instance's own .niwa directory is niwa's, and no role lifts a write there"
	}
	if niwa == len(cs)-1 {
		return "the entry names a .niwa directory itself; name a path under .niwa"
	}
	for _, c := range cs[:niwa] {
		if c == "*" || c == "**" {
			return "every component before .niwa must be literal, so the entry names one repository's checkout; " + c + " is a wildcard"
		}
	}
	for _, c := range cs[niwa+1:] {
		if strings.EqualFold(c, ".niwa") {
			return "the entry names a nested .niwa directory, inside the first, and no role lifts a write there"
		}
	}
	for i, c := range cs {
		for _, n := range neverWriteNames {
			if strings.EqualFold(c, n) {
				return fmt.Sprintf("the entry names %s, which no role lifts", n)
			}
		}
		if i > 0 && strings.EqualFold(cs[i-1], ".niwa") {
			for _, n := range neverUnderNiwa {
				if strings.EqualFold(c, n) {
					return fmt.Sprintf("the entry names .niwa/%s, niwa's own state, which no role lifts", n)
				}
			}
		}
	}
	return ""
}

// MatchWrite reports whether the writes entry pattern names the path rel,
// given as its components relative to the instance root. Components are
// compared without case; * matches any one component and a trailing **
// one or more.
func MatchWrite(pattern string, rel []string) bool {
	ps := strings.Split(pattern, "/")
	for i, p := range ps {
		if p == "**" && i == len(ps)-1 {
			return len(rel) > i
		}
		if i >= len(rel) {
			return false
		}
		if p != "*" && !strings.EqualFold(p, rel[i]) {
			return false
		}
	}
	return len(rel) == len(ps)
}

// RoleWritesFor returns the writes entries of the named roles as p declares
// them now, in role-name order and each role's entries in declared order,
// with source as their source. A role p doesn't declare gives nothing.
func RoleWritesFor(p Policy, roles []string, source string) []RoleWrite {
	var out []RoleWrite
	for _, name := range dedupSorted(roles) {
		r, ok := p.ResolvedRoles[name]
		if !ok {
			continue
		}
		for _, w := range r.Writes {
			out = append(out, RoleWrite{Role: name, Pattern: w, Source: source})
		}
	}
	return out
}

// DeclaredRoleWrites returns every declared role's writes entries, with
// source SourceDeclared.
func DeclaredRoleWrites(p Policy) []RoleWrite {
	return RoleWritesFor(p, sortedRoleNames(p.ResolvedRoles), SourceDeclared)
}

// SourceDeclared is the source of a writes entry listed because the policy
// declares it, not because the session holds its role.
const SourceDeclared = "declared"

// roleWrites validates a role's optional writes key: a list of path
// patterns. An absent key gives none; a value that isn't a list of strings
// is an invalid value naming the key. The entries are checked later, by
// filterRoleWrites, so a bad one is dropped rather than failing the load.
func (v *validator) roleWrites(raw any, roleKey string) []string {
	return v.rolePaths(raw, roleKey+" writes", "a list of paths relative to the instance root, or ~/ paths naming a tool's own configuration")
}

// roleGlobWrites validates a role's optional glob_writes key as roleWrites
// does writes; filterRoleGlobWrites checks the entries.
func (v *validator) roleGlobWrites(raw any, roleKey string) []string {
	return v.rolePaths(raw, roleKey+" glob_writes", "a list of directories relative to the instance root")
}

// rolePaths reads a role key holding a list of strings: an absent key gives
// none, and a value that isn't such a list is an invalid value naming key.
func (v *validator) rolePaths(raw any, key, accepted string) []string {
	if raw == nil {
		return nil
	}
	items, ok := asList(raw)
	if !ok {
		v.invalid(key, render(raw), accepted)
		return nil
	}
	var out []string
	for _, item := range items {
		s, ok := item.(string)
		if !ok {
			v.invalid(key, render(item), accepted)
			continue
		}
		out = append(out, s)
	}
	return out
}

// filterRoleWrites drops every refused writes entry of a base role, with an
// error naming the entry and why, and every writes entry of an overlay role,
// with one warning per role: only the base config gives a role writes.
func filterRoleWrites(p *Policy) {
	for _, name := range sortedRoleNames(p.ResolvedRoles) {
		r := p.ResolvedRoles[name]
		if len(r.Writes) == 0 {
			continue
		}
		if r.Layer == RoleLayerOverlay {
			p.RoleDiagnostics = append(p.RoleDiagnostics, RoleDiagnostic{
				Severity: SeverityWarning, Layer: RoleLayerOverlay, Role: name, Reason: ReasonWritesInOverlay,
			})
			r.Writes = nil
			p.ResolvedRoles[name] = r
			continue
		}
		var kept []string
		for _, w := range r.Writes {
			if why := CheckWritePattern(w); why != "" {
				p.RoleDiagnostics = append(p.RoleDiagnostics, RoleDiagnostic{
					Severity: SeverityError, Layer: r.Layer, Role: name, Reason: ReasonWritePattern, Write: w, Problem: why,
				})
				continue
			}
			kept = append(kept, w)
		}
		r.Writes = kept
		p.ResolvedRoles[name] = r
	}
}
