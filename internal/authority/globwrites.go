package authority

import (
	"fmt"
	"strings"
)

// CheckGlobWritePattern returns why a glob_writes entry is refused, or ""
// when it may be used. An entry names directories relative to the instance
// root, its components split on /: a component is a literal name, * (any one
// component) or, as the last component only, ** (one or more components).
// It needs at least one literal component, since an entry of wildcards
// alone covers the whole instance root, and it may not name ., .. or any
// component on the never-list or a .niwa, compared without case: past the
// bounds the gate can't see what lies under a directory, so no entry may
// name one whose contents the gate protects.
func CheckGlobWritePattern(pattern string) string {
	if pattern == "" {
		return "the entry is empty"
	}
	if strings.HasPrefix(pattern, "/") || strings.HasPrefix(pattern, "~") {
		return "an entry is relative to the instance root, not absolute or under ~"
	}
	cs := strings.Split(pattern, "/")
	literal := false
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
		default:
			literal = true
		}
	}
	for _, c := range cs {
		for _, n := range append([]string{".niwa"}, neverWriteNames...) {
			if strings.EqualFold(c, n) {
				return fmt.Sprintf("the entry names %s, which no role lifts", n)
			}
		}
	}
	if !literal {
		return "an entry of wildcards alone names the whole instance root; name a directory such as public/*/node_modules"
	}
	return ""
}

// MatchGlobWrite reports whether the glob_writes entry pattern names the
// directory rel, given as its components relative to the instance root, or
// one above it. Components are compared without case; * matches any one
// component and a trailing ** one or more.
func MatchGlobWrite(pattern string, rel []string) bool {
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
	return true
}

// RoleGlobWritesFor returns the glob_writes entries of the named roles as p
// declares them now, in role-name order and each role's entries in declared
// order, with source as their source. A role p doesn't declare gives
// nothing.
func RoleGlobWritesFor(p Policy, roles []string, source string) []RoleWrite {
	var out []RoleWrite
	for _, name := range dedupSorted(roles) {
		r, ok := p.ResolvedRoles[name]
		if !ok {
			continue
		}
		for _, w := range r.GlobWrites {
			out = append(out, RoleWrite{Role: name, Pattern: w, Source: source})
		}
	}
	return out
}

// DeclaredRoleGlobWrites returns every declared role's glob_writes entries,
// with source SourceDeclared.
func DeclaredRoleGlobWrites(p Policy) []RoleWrite {
	return RoleGlobWritesFor(p, sortedRoleNames(p.ResolvedRoles), SourceDeclared)
}

// filterRoleGlobWrites drops every refused glob_writes entry of a base role,
// with an error naming the entry and why, and every glob_writes entry of an
// overlay role, with one warning per role: only the base config gives a
// role glob_writes.
func filterRoleGlobWrites(p *Policy) {
	for _, name := range sortedRoleNames(p.ResolvedRoles) {
		r := p.ResolvedRoles[name]
		if len(r.GlobWrites) == 0 {
			continue
		}
		if r.Layer == RoleLayerOverlay {
			p.RoleDiagnostics = append(p.RoleDiagnostics, RoleDiagnostic{
				Severity: SeverityWarning, Layer: RoleLayerOverlay, Role: name, Reason: ReasonGlobWritesInOverlay,
			})
			r.GlobWrites = nil
			p.ResolvedRoles[name] = r
			continue
		}
		var kept []string
		for _, w := range r.GlobWrites {
			if why := CheckGlobWritePattern(w); why != "" {
				p.RoleDiagnostics = append(p.RoleDiagnostics, RoleDiagnostic{
					Severity: SeverityError, Layer: r.Layer, Role: name, Reason: ReasonGlobWritePattern, Write: w, Problem: why,
				})
				continue
			}
			kept = append(kept, w)
		}
		r.GlobWrites = kept
		p.ResolvedRoles[name] = r
	}
}
