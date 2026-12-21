package authority

import (
	"fmt"
	"regexp"
	"strings"
)

// RoleLayerOverlay names the workspace overlay as the layer a role was
// declared in.
const RoleLayerOverlay = "overlay"

// The severities of a role diagnostic. Neither fails the load: an error
// names an entry that was unsafe, a warning one that was pointless or not
// allowed from its layer.
const (
	SeverityError   = "error"
	SeverityWarning = "warning"
)

// The reasons a role entry, a role or a role_liftable list is refused.
const (
	ReasonDenyCovered           = "deny-covered"
	ReasonAuthorityCovered      = "authority-covered"
	ReasonApplyPipeline         = "apply-pipeline"
	ReasonShellSyntax           = "shell-syntax"
	ReasonUncovered             = "uncovered"
	ReasonNotLiftable           = "not-liftable"
	ReasonBaseRoleRedefined     = "base-role-redefined"
	ReasonRoleLiftableInOverlay = "role-liftable-in-overlay"
	ReasonWrongType             = "wrong-type"
	// ReasonWritePattern is a writes entry refused at load; Problem says
	// why.
	ReasonWritePattern = "write-pattern"
	// ReasonWritesInOverlay is an overlay role's writes, which are dropped:
	// only the base config gives a role writes.
	ReasonWritesInOverlay = "writes-in-overlay"
	// ReasonGlobWritePattern is a glob_writes entry refused at load;
	// Problem says why.
	ReasonGlobWritePattern = "glob-write-pattern"
	// ReasonGlobWritesInOverlay is an overlay role's glob_writes, which are
	// dropped: only the base config gives a role glob_writes.
	ReasonGlobWritesInOverlay = "glob-writes-in-overlay"
)

// RoleDiagnostic is one load-time report line about a role entry: an
// entry dropped from a role or from role_liftable, an overlay role ignored
// whole, or an overlay role_liftable list ignored. Role is empty for a
// role_liftable entry or list; Command is empty for a whole role or list.
// Rule is the command rule that covered the entry, when one did.
type RoleDiagnostic struct {
	Severity string
	Layer    string
	Role     string
	Command  string
	Reason   string
	Rule     string
	// Problem says what was wrong with an overlay role dropped as
	// wrong-type, or why a writes entry was refused.
	Problem string
	// Write is the writes entry a write-pattern diagnostic drops.
	Write string
}

// String is the diagnostic as niwa prints it.
func (d RoleDiagnostic) String() string {
	detail := d.Severity + ": " + d.Reason
	if d.Rule != "" {
		detail += ", rule " + quote(d.Rule)
	}
	switch {
	case d.Reason == ReasonInstanceRolesInvalid:
		return fmt.Sprintf("%s [[instance_roles]] ignored (%s): %s, so no session gets a machine role", d.Layer, detail, d.Problem)
	case d.Reason == ReasonUnknownRole:
		return fmt.Sprintf("%s [[instance_roles]] role %s skipped (%s): no layer declares it, in %s", d.Layer, d.Role, detail, d.Problem)
	case d.Reason == ReasonWrongType && d.Role == "":
		return fmt.Sprintf("%s [authority.roles] ignored (%s): %s", d.Layer, detail, d.Problem)
	case d.Reason == ReasonWrongType:
		return fmt.Sprintf("%s role %s ignored (%s): %s", d.Layer, d.Role, detail, d.Problem)
	case d.Reason == ReasonBaseRoleRedefined:
		return fmt.Sprintf("%s role %s ignored (%s): the base config declares it, and an overlay can't change a base role", d.Layer, d.Role, detail)
	case d.Reason == ReasonWritePattern:
		return fmt.Sprintf("%s role %s writes entry %s dropped (%s): %s", d.Layer, d.Role, quote(d.Write), detail, d.Problem)
	case d.Reason == ReasonWritesInOverlay:
		return fmt.Sprintf("%s role %s writes ignored (%s): only the base config gives a role writes", d.Layer, d.Role, detail)
	case d.Reason == ReasonGlobWritePattern:
		return fmt.Sprintf("%s role %s glob_writes entry %s dropped (%s): %s", d.Layer, d.Role, quote(d.Write), detail, d.Problem)
	case d.Reason == ReasonGlobWritesInOverlay:
		return fmt.Sprintf("%s role %s glob_writes ignored (%s): only the base config gives a role glob_writes", d.Layer, d.Role, detail)
	case d.Reason == ReasonRoleLiftableInOverlay:
		return fmt.Sprintf("%s [gate.commands] role_liftable ignored (%s): only the base config may set it", d.Layer, detail)
	case d.Role == "":
		return fmt.Sprintf("%s [gate.commands] role_liftable entry %s dropped (%s)", d.Layer, quote(d.Command), detail)
	default:
		return fmt.Sprintf("%s role %s entry %s dropped (%s)", d.Layer, d.Role, quote(d.Command), detail)
	}
}

// RoleCoverage is what the gate's command rules say about one role entry,
// run as a literal command: the first deny rule (declared or built in)
// that matches it, the first authority rule, and whether an ask rule does.
type RoleCoverage struct {
	Deny      string
	Authority string
	Ask       bool
}

// RoleFilter carries what filtering role entries needs from outside the
// authority policy.
type RoleFilter struct {
	// Cover runs the gate's command rules on an entry's words.
	Cover func(words []string) RoleCoverage
	// ApplyPipeline names the niwa commands whose run reaches the apply
	// pipeline: an entry whose command word is niwa and that names one of
	// them, both compared without case, is refused.
	ApplyPipeline []string
	// Liftable is the base config's role_liftable list, each line split
	// into words.
	Liftable [][]string
	// OverlayLiftable is set when the overlay sets role_liftable, which it
	// may not.
	OverlayLiftable bool
}

// entryWord is the allowlist a role entry's words must match. A word
// starting with ~ (a tilde expansion) or # (a comment) is refused too.
var entryWord = regexp.MustCompile(`^[A-Za-z0-9._,:=@/+-]+$`)

// shellSyntax reports whether any word of an entry is outside the word
// allowlist.
func shellSyntax(words []string) bool {
	for _, w := range words {
		if !entryWord.MatchString(w) || strings.HasPrefix(w, "~") || strings.HasPrefix(w, "#") {
			return true
		}
	}
	return false
}

// applyPipeline reports whether an entry runs niwa and names a command that
// reaches the apply pipeline, in any position and case.
func applyPipeline(words []string, pipeline []string) bool {
	if len(words) == 0 || !strings.EqualFold(words[0], "niwa") {
		return false
	}
	for _, w := range words[1:] {
		for _, name := range pipeline {
			if strings.EqualFold(w, name) {
				return true
			}
		}
	}
	return false
}

// FilterRoles drops every unsafe or pointless entry from p's resolved roles
// and appends one diagnostic per dropped entry to p.RoleDiagnostics. An
// entry is checked, in order, for shell syntax, an apply-pipeline command,
// deny coverage and authority coverage (each an error); an overlay entry
// must then equal a role_liftable line word for word (a warning when it
// doesn't); and an entry no ask rule covers is dropped with a warning.
// The role_liftable list is checked first, for the errors, so a line
// dropped from it lifts nothing. Each role's writes and glob_writes entries
// are checked too (filterRoleWrites, filterRoleGlobWrites). Nothing here
// fails the load.
func FilterRoles(p *Policy, f RoleFilter) {
	filterRoleWrites(p)
	filterRoleGlobWrites(p)
	if f.OverlayLiftable {
		p.RoleDiagnostics = append(p.RoleDiagnostics, RoleDiagnostic{
			Severity: SeverityWarning, Layer: RoleLayerOverlay, Reason: ReasonRoleLiftableInOverlay,
		})
	}
	var liftable [][]string
	for _, words := range f.Liftable {
		if d, ok := refuseEntry(words, f); ok {
			d.Layer = RoleLayerBase
			p.RoleDiagnostics = append(p.RoleDiagnostics, d)
			continue
		}
		liftable = append(liftable, words)
	}
	for _, layer := range []string{RoleLayerBase, RoleLayerOverlay} {
		for _, name := range sortedRoleNames(p.ResolvedRoles) {
			r := p.ResolvedRoles[name]
			if r.Layer != layer {
				continue
			}
			var kept [][]string
			for _, words := range r.Commands {
				d, ok := refuseEntry(words, f)
				if !ok && layer == RoleLayerOverlay && !containsWords(liftable, words) {
					d, ok = RoleDiagnostic{Severity: SeverityWarning, Reason: ReasonNotLiftable}, true
				}
				if !ok && f.Cover != nil && !f.Cover(words).Ask {
					d, ok = RoleDiagnostic{Severity: SeverityWarning, Reason: ReasonUncovered}, true
				}
				if ok {
					d.Layer, d.Role, d.Command = layer, name, strings.Join(words, " ")
					p.RoleDiagnostics = append(p.RoleDiagnostics, d)
					continue
				}
				kept = append(kept, words)
			}
			r.Commands = kept
			p.ResolvedRoles[name] = r
		}
	}
}

// refuseEntry runs the error checks on one entry and returns the
// diagnostic for the first that fails, its Command filled in.
func refuseEntry(words []string, f RoleFilter) (RoleDiagnostic, bool) {
	d := RoleDiagnostic{Severity: SeverityError, Command: strings.Join(words, " ")}
	switch {
	case shellSyntax(words):
		d.Reason = ReasonShellSyntax
	case applyPipeline(words, f.ApplyPipeline):
		d.Reason = ReasonApplyPipeline
	default:
		if f.Cover == nil {
			return RoleDiagnostic{}, false
		}
		c := f.Cover(words)
		switch {
		case c.Deny != "":
			d.Reason, d.Rule = ReasonDenyCovered, c.Deny
		case c.Authority != "":
			d.Reason, d.Rule = ReasonAuthorityCovered, c.Authority
		default:
			return RoleDiagnostic{}, false
		}
	}
	return d, true
}

func sortedRoleNames(roles map[string]ResolvedRole) []string {
	names := make([]string, 0, len(roles))
	for name := range roles {
		names = append(names, name)
	}
	return dedupSorted(names)
}

func containsWords(list [][]string, words []string) bool {
	for _, l := range list {
		if len(l) != len(words) {
			continue
		}
		same := true
		for i := range l {
			if l[i] != words[i] {
				same = false
				break
			}
		}
		if same {
			return true
		}
	}
	return false
}
