package authority

import (
	"fmt"
	"path/filepath"
	"time"
)

// SourceMachineSetting is the source of a role a session holds because the
// machine config's [[instance_roles]] gives it to the session bound at its
// instance root.
const SourceMachineSetting = "machine setting"

// RoleLayerMachine names the machine config as the layer a role diagnostic
// is about.
const RoleLayerMachine = "machine"

// The reasons an [[instance_roles]] entry or the whole table is dropped.
const (
	// ReasonUnknownRole: an entry names a role no layer declares. The role
	// is skipped; the entry's other roles stand.
	ReasonUnknownRole = "unknown-role"
	// ReasonInstanceRolesInvalid: the table isn't a list of well-formed
	// entries, so no machine role applies at all.
	ReasonInstanceRolesInvalid = "instance-roles-invalid"
)

// InstanceRoleEntry is one [[instance_roles]] entry: the instance root it
// names, the created time that root's instance.json must record (so a later
// instance made at the same path doesn't inherit it), this host's identity,
// and the roles it gives the session bound there.
type InstanceRoleEntry struct {
	Instance        string
	InstanceCreated time.Time
	Host            string
	Roles           []string
}

// instanceRoleKeys are the keys an entry may hold.
var instanceRoleKeys = map[string]bool{"instance": true, "instance_created": true, "host": true, "roles": true}

// ResolveInstanceRoles reads the machine config's [[instance_roles]] value
// (raw, as decoded) into p.InstanceRoles, against the roles p declares. A
// role no layer declares is dropped with an unknown-role warning. Anything
// else wrong, in any entry, drops the whole table with one
// instance-roles-invalid warning, so a half-read table never gives a role.
// Nothing here fails the load.
func ResolveInstanceRoles(p *Policy, raw any) {
	p.InstanceRoles = nil
	if raw == nil {
		return
	}
	entries, diags, problem := parseInstanceRoles(raw, p)
	if problem != "" {
		p.RoleDiagnostics = append(p.RoleDiagnostics, RoleDiagnostic{
			Severity: SeverityWarning, Layer: RoleLayerMachine, Reason: ReasonInstanceRolesInvalid, Problem: problem,
		})
		return
	}
	p.InstanceRoles = entries
	p.RoleDiagnostics = append(p.RoleDiagnostics, diags...)
}

func parseInstanceRoles(raw any, p *Policy) ([]InstanceRoleEntry, []RoleDiagnostic, string) {
	var tables []map[string]any
	switch v := raw.(type) {
	case []map[string]any:
		tables = v
	case []any:
		for i, item := range v {
			m, ok := item.(map[string]any)
			if !ok {
				return nil, nil, fmt.Sprintf("entry %d is %s, not a table", i+1, render(item))
			}
			tables = append(tables, m)
		}
	default:
		return nil, nil, fmt.Sprintf("the value is %s, not a list of [[instance_roles]] tables", render(raw))
	}
	var entries []InstanceRoleEntry
	var diags []RoleDiagnostic
	for i, m := range tables {
		n := i + 1
		for k := range m {
			if !instanceRoleKeys[k] {
				return nil, nil, fmt.Sprintf("entry %d has key %q; an entry holds instance, instance_created, host and roles", n, k)
			}
		}
		inst, ok := m["instance"].(string)
		if !ok || !filepath.IsAbs(inst) {
			return nil, nil, fmt.Sprintf("entry %d needs instance, an absolute instance root path", n)
		}
		created, ok := entryTime(m["instance_created"])
		if !ok {
			return nil, nil, fmt.Sprintf("entry %d needs instance_created, the created time in the instance's instance.json", n)
		}
		host, ok := m["host"].(string)
		if !ok || host == "" {
			return nil, nil, fmt.Sprintf("entry %d needs host, this host's machine identity", n)
		}
		items, ok := asList(m["roles"])
		if !ok {
			return nil, nil, fmt.Sprintf("entry %d needs roles, a list of role names", n)
		}
		e := InstanceRoleEntry{Instance: filepath.Clean(inst), InstanceCreated: created, Host: host}
		for _, item := range items {
			name, ok := item.(string)
			if !ok {
				return nil, nil, fmt.Sprintf("entry %d has role %s, not a name", n, render(item))
			}
			if _, declared := p.ResolvedRoles[name]; !declared {
				diags = append(diags, RoleDiagnostic{
					Severity: SeverityWarning, Layer: RoleLayerMachine, Role: name, Reason: ReasonUnknownRole,
					Problem: "the entry for " + e.Instance,
				})
				continue
			}
			e.Roles = append(e.Roles, name)
		}
		e.Roles = dedupSorted(e.Roles)
		entries = append(entries, e)
	}
	return entries, diags, ""
}

// entryTime reads instance_created: a TOML date-time, or a string in RFC
// 3339 form.
func entryTime(v any) (time.Time, bool) {
	switch t := v.(type) {
	case time.Time:
		return t, !t.IsZero()
	case string:
		parsed, err := time.Parse(time.RFC3339Nano, t)
		return parsed, err == nil && !parsed.IsZero()
	}
	return time.Time{}, false
}

// MachineReads are the three reads a machine-role match makes, each only
// once the checks before it pass. A field is a function so a test can count
// or fail it.
type MachineReads struct {
	Binding  func(instanceRoot string) (RootSession, error)
	Created  func(instanceRoot string) (time.Time, error)
	Identity func() (string, error)
}

// DefaultMachineReads reads the binding, instance.json and this host's
// identity from where they are.
func DefaultMachineReads() MachineReads {
	return MachineReads{Binding: ReadRootSession, Created: ReadInstanceCreated, Identity: MachineID}
}

// MachineRoleQuery is what a machine-role match is decided on: the calling
// session's id (the hook payload's, or the dispatching session's), its
// project directory as CLAUDE_PROJECT_DIR gives it, the instance root the
// call runs in, whether the session carries a dispatch marker, and the
// machine config's entries.
type MachineRoleQuery struct {
	SessionID    string
	ProjectDir   string
	InstanceRoot string
	Marker       bool
	Entries      []InstanceRoleEntry
	Reads        MachineReads
}

// MachineRoles returns the roles the machine config gives the session, in
// name order, or none. A session gets them only when it carries no dispatch
// marker, its project directory resolves to the instance root (no fallback
// to the working directory), an entry names that root, the root's binding
// names this session on this host, and the entry's created time and host
// match the root's instance.json and this host's identity.
//
// The binding, instance.json and the identity are read only after the
// marker, project-directory and entry checks pass, so a dispatched session,
// or one at a root no entry names, reads none of them. Every failed read
// gives no role.
func MachineRoles(q MachineRoleQuery) []string {
	if q.Marker || q.SessionID == "" || q.ProjectDir == "" || !filepath.IsAbs(q.ProjectDir) || q.InstanceRoot == "" {
		return nil
	}
	root, err := filepath.EvalSymlinks(q.InstanceRoot)
	if err != nil {
		return nil
	}
	project, err := filepath.EvalSymlinks(q.ProjectDir)
	if err != nil || project != root {
		return nil
	}
	var named []InstanceRoleEntry
	for _, e := range q.Entries {
		if p, err := filepath.EvalSymlinks(e.Instance); err == nil && p == root {
			named = append(named, e)
		}
	}
	if len(named) == 0 || q.Reads.Binding == nil || q.Reads.Created == nil || q.Reads.Identity == nil {
		return nil
	}
	binding, err := q.Reads.Binding(root)
	if err != nil || binding.SessionID != q.SessionID {
		return nil
	}
	created, err := q.Reads.Created(root)
	if err != nil {
		return nil
	}
	host, err := q.Reads.Identity()
	if err != nil || host == "" || binding.Host != host {
		return nil
	}
	var roles []string
	for _, e := range named {
		if e.Host == host && e.InstanceCreated.Equal(created) {
			roles = append(roles, e.Roles...)
		}
	}
	if len(roles) == 0 {
		return nil
	}
	return dedupSorted(roles)
}
