package authority

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// machineQuery is the allowed case: the bound session, no marker, its
// project directory the instance root, and one entry naming the root, its
// created time and this host, holding upkeep.
func machineQuery(t *testing.T) (MachineRoleQuery, *readCounts) {
	t.Helper()
	created := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	root := rootSessionFixture(t, created)
	counts := &readCounts{}
	q := MachineRoleQuery{
		SessionID:    rootTestSession,
		ProjectDir:   root,
		InstanceRoot: root,
		Entries:      []InstanceRoleEntry{{Instance: root, InstanceCreated: created, Host: rootTestHost, Roles: []string{"upkeep"}}},
		Reads:        counts.reads(func() (string, error) { return rootTestHost, nil }),
	}
	return q, counts
}

// readCounts counts each read MachineRoles makes.
type readCounts struct{ binding, created, identity int }

func (c *readCounts) reads(identity func() (string, error)) MachineReads {
	return MachineReads{
		Binding: func(root string) (RootSession, error) {
			c.binding++
			return ReadRootSession(root)
		},
		Created: func(root string) (time.Time, error) {
			c.created++
			return ReadInstanceCreated(root)
		},
		Identity: func() (string, error) {
			c.identity++
			return identity()
		},
	}
}

// TestMachineRoles: one session, the one bound at the instance root, gets
// the roles of the entries naming that root, its created time and this
// host, and only with no dispatch marker and its project directory
// resolving to the root. Every other input gives none.
func TestMachineRoles(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(t *testing.T, q *MachineRoleQuery)
		want   []string
	}{
		{"the bound session", func(*testing.T, *MachineRoleQuery) {}, []string{"upkeep"}},
		{"its project directory through a symlink", func(t *testing.T, q *MachineRoleQuery) {
			link := filepath.Join(t.TempDir(), "link")
			if err := os.Symlink(q.InstanceRoot, link); err != nil {
				t.Fatal(err)
			}
			q.ProjectDir = link
		}, []string{"upkeep"}},
		{"two entries for the root", func(_ *testing.T, q *MachineRoleQuery) {
			e := q.Entries[0]
			e.Roles = []string{"triage", "upkeep"}
			q.Entries = append(q.Entries, e)
		}, []string{"triage", "upkeep"}},
		{"a second session at the root", func(_ *testing.T, q *MachineRoleQuery) { q.SessionID = rootTestOther }, nil},
		{"no session id", func(_ *testing.T, q *MachineRoleQuery) { q.SessionID = "" }, nil},
		{"a dispatch marker", func(_ *testing.T, q *MachineRoleQuery) { q.Marker = true }, nil},
		{"no project directory", func(_ *testing.T, q *MachineRoleQuery) { q.ProjectDir = "" }, nil},
		{"a project directory inside the root", func(t *testing.T, q *MachineRoleQuery) {
			sub := filepath.Join(q.InstanceRoot, "repo")
			if err := os.Mkdir(sub, 0o755); err != nil {
				t.Fatal(err)
			}
			q.ProjectDir = sub
		}, nil},
		{"a relative project directory", func(_ *testing.T, q *MachineRoleQuery) { q.ProjectDir = "." }, nil},
		{"another project directory", func(t *testing.T, q *MachineRoleQuery) { q.ProjectDir = t.TempDir() }, nil},
		{"an entry for another instance", func(t *testing.T, q *MachineRoleQuery) { q.Entries[0].Instance = t.TempDir() }, nil},
		{"an entry whose instance_created differs", func(_ *testing.T, q *MachineRoleQuery) {
			q.Entries[0].InstanceCreated = q.Entries[0].InstanceCreated.Add(time.Second)
		}, nil},
		{"an entry whose host differs", func(_ *testing.T, q *MachineRoleQuery) { q.Entries[0].Host = "another-host" }, nil},
		{"a host whose identity can't be read", func(_ *testing.T, q *MachineRoleQuery) {
			q.Reads.Identity = func() (string, error) { return "", errors.New("no identity") }
		}, nil},
		{"a binding written on another host", func(_ *testing.T, q *MachineRoleQuery) {
			q.Reads.Identity = func() (string, error) { return "another-host", nil }
			q.Entries[0].Host = "another-host"
		}, nil},
		{"no binding", func(t *testing.T, q *MachineRoleQuery) {
			if err := os.Remove(RootSessionPath(q.InstanceRoot)); err != nil {
				t.Fatal(err)
			}
		}, nil},
		{"no instance.json", func(t *testing.T, q *MachineRoleQuery) {
			if err := os.Remove(filepath.Join(q.InstanceRoot, ".niwa", "instance.json")); err != nil {
				t.Fatal(err)
			}
		}, nil},
		{"no entries", func(_ *testing.T, q *MachineRoleQuery) { q.Entries = nil }, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q, _ := machineQuery(t)
			tc.change(t, &q)
			got := MachineRoles(q)
			if len(got) == 0 && len(tc.want) == 0 {
				return
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("MachineRoles = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestMachineRolesReadOrder: the binding file, instance.json and the
// machine identity are read only after the marker, project-directory and
// entry checks pass, so a dispatched session, one in another directory and
// one with no entry for its root read none of them.
func TestMachineRolesReadOrder(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(t *testing.T, q *MachineRoleQuery)
	}{
		{"a dispatch marker", func(_ *testing.T, q *MachineRoleQuery) { q.Marker = true }},
		{"no project directory", func(_ *testing.T, q *MachineRoleQuery) { q.ProjectDir = "" }},
		{"another project directory", func(t *testing.T, q *MachineRoleQuery) { q.ProjectDir = t.TempDir() }},
		{"no entry for the root", func(t *testing.T, q *MachineRoleQuery) { q.Entries[0].Instance = t.TempDir() }},
		{"no entries", func(_ *testing.T, q *MachineRoleQuery) { q.Entries = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q, counts := machineQuery(t)
			tc.change(t, &q)
			if got := MachineRoles(q); len(got) != 0 {
				t.Errorf("MachineRoles = %v, want none", got)
			}
			if *counts != (readCounts{}) {
				t.Errorf("reads = %+v, want none", *counts)
			}
		})
	}
	q, counts := machineQuery(t)
	if got := MachineRoles(q); !reflect.DeepEqual(got, []string{"upkeep"}) {
		t.Fatalf("MachineRoles = %v", got)
	}
	if counts.binding != 1 || counts.created != 1 || counts.identity != 1 {
		t.Errorf("the allowed case read %+v, want each once", *counts)
	}
}

// machinePolicy declares upkeep and triage, as the base config would.
func machinePolicy() Policy {
	return Policy{ResolvedRoles: map[string]ResolvedRole{
		"upkeep": {Name: "upkeep", Layer: RoleLayerBase, Commands: [][]string{{"claude", "plugin", "list"}}},
		"triage": {Name: "triage", Layer: RoleLayerBase},
	}}
}

// TestResolveInstanceRoles: each [[instance_roles]] entry is read into the
// policy; a role no layer declares is skipped with an unknown-role warning;
// and a table that isn't a list of well-formed entries gives one
// instance-roles-invalid warning and no entry at all.
func TestResolveInstanceRoles(t *testing.T) {
	created := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	entry := func(over map[string]any) map[string]any {
		e := map[string]any{"instance": "/ws/inst-1", "instance_created": created, "host": rootTestHost, "roles": []any{"upkeep"}}
		for k, v := range over {
			if v == nil {
				delete(e, k)
				continue
			}
			e[k] = v
		}
		return e
	}

	p := machinePolicy()
	ResolveInstanceRoles(&p, nil)
	if len(p.InstanceRoles) != 0 || len(p.RoleDiagnostics) != 0 {
		t.Errorf("no table gave %+v, %+v", p.InstanceRoles, p.RoleDiagnostics)
	}

	p = machinePolicy()
	ResolveInstanceRoles(&p, []map[string]any{
		entry(map[string]any{"roles": []any{"upkeep", "ghost", "triage"}}),
		entry(map[string]any{"instance": "/ws/inst-2", "instance_created": "2026-03-04T05:06:07Z"}),
	})
	want := []InstanceRoleEntry{
		{Instance: "/ws/inst-1", InstanceCreated: created, Host: rootTestHost, Roles: []string{"triage", "upkeep"}},
		{Instance: "/ws/inst-2", InstanceCreated: created, Host: rootTestHost, Roles: []string{"upkeep"}},
	}
	if len(p.InstanceRoles) != len(want) {
		t.Fatalf("entries = %+v, want %+v", p.InstanceRoles, want)
	}
	for i, e := range p.InstanceRoles {
		w := want[i]
		if e.Instance != w.Instance || !e.InstanceCreated.Equal(w.InstanceCreated) || e.Host != w.Host || !reflect.DeepEqual(e.Roles, w.Roles) {
			t.Errorf("entry %d = %+v, want %+v", i, e, w)
		}
	}
	if len(p.RoleDiagnostics) != 1 {
		t.Fatalf("diagnostics = %+v, want one unknown-role", p.RoleDiagnostics)
	}
	d := p.RoleDiagnostics[0]
	if d.Reason != ReasonUnknownRole || d.Severity != SeverityWarning || d.Layer != RoleLayerMachine || d.Role != "ghost" {
		t.Errorf("diagnostic = %+v", d)
	}
	if s := d.String(); !strings.Contains(s, "unknown-role") || !strings.Contains(s, "ghost") || !strings.Contains(s, "[[instance_roles]]") {
		t.Errorf("diagnostic line %q", s)
	}

	for _, tc := range []struct {
		name string
		raw  any
	}{
		{"not a list", "upkeep"},
		{"a list of strings", []any{"upkeep"}},
		{"a table", map[string]any{"instance": "/ws/inst-1"}},
		{"no instance", []map[string]any{entry(map[string]any{"instance": nil})}},
		{"a relative instance", []map[string]any{entry(map[string]any{"instance": "inst-1"})}},
		{"no instance_created", []map[string]any{entry(map[string]any{"instance_created": nil})}},
		{"an instance_created that isn't a time", []map[string]any{entry(map[string]any{"instance_created": "yesterday"})}},
		{"no host", []map[string]any{entry(map[string]any{"host": nil})}},
		{"an empty host", []map[string]any{entry(map[string]any{"host": ""})}},
		{"roles not a list", []map[string]any{entry(map[string]any{"roles": "upkeep"})}},
		{"a role that isn't a string", []map[string]any{entry(map[string]any{"roles": []any{1}})}},
		{"an unknown key", []map[string]any{entry(map[string]any{"authorities": []any{"merge-pr"}})}},
		{"one good and one bad entry", []map[string]any{entry(nil), entry(map[string]any{"host": 7})}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := machinePolicy()
			ResolveInstanceRoles(&p, tc.raw)
			if len(p.InstanceRoles) != 0 {
				t.Errorf("entries = %+v, want none", p.InstanceRoles)
			}
			if len(p.RoleDiagnostics) != 1 || p.RoleDiagnostics[0].Reason != ReasonInstanceRolesInvalid || p.RoleDiagnostics[0].Layer != RoleLayerMachine {
				t.Fatalf("diagnostics = %+v, want one instance-roles-invalid", p.RoleDiagnostics)
			}
			if s := p.RoleDiagnostics[0].String(); !strings.Contains(s, "instance-roles-invalid") || !strings.Contains(s, "[[instance_roles]]") {
				t.Errorf("diagnostic line %q", s)
			}
			if _, ok := p.ResolvedRoles["upkeep"]; !ok {
				t.Error("the declared roles were dropped with the table")
			}
		})
	}
}

// TestMachineRoleCommands: a machine role gives its commands with source
// machine setting, and never its authorities.
func TestMachineRoleCommands(t *testing.T) {
	p := machinePolicy()
	r := p.ResolvedRoles["upkeep"]
	r.Authorities = []Authority{MergePR}
	p.ResolvedRoles["upkeep"] = r
	got := RoleCommandsFor(p, []string{"upkeep"}, SourceMachineSetting)
	if len(got) != 1 || got[0].Source != "machine setting" || got[0].Text() != "claude plugin list" {
		t.Errorf("role commands = %+v", got)
	}
}

// TestDispatcherCapMachineRoles: a bound root session niwa can't identify
// as dispatched holds no authority, but holds its machine roles, the only
// roles it may hand a child; the refusal for any other role names them.
func TestDispatcherCapMachineRoles(t *testing.T) {
	cap := &DispatcherCap{Stripped: "no caller key", MachineRoles: []string{"upkeep"}}
	if got := cap.HeldRoles(); !reflect.DeepEqual(got, []string{"upkeep"}) {
		t.Errorf("HeldRoles = %v", got)
	}
	resolved := Record{Roles: []string{"upkeep"}}
	if _, err := CapByDispatcher(resolved, Request{Roles: []string{"upkeep"}}, cap); err != nil {
		t.Errorf("a held machine role refused: %v", err)
	}
	_, err := CapByDispatcher(Record{Roles: []string{"triage"}}, Request{Roles: []string{"triage"}}, cap)
	if err == nil || !strings.Contains(err.Error(), "role triage is wider than the dispatcher's roles") || !strings.Contains(err.Error(), "upkeep") {
		t.Errorf("err = %v, want the role refusal naming triage and upkeep", err)
	}
	_, err = CapByDispatcher(Record{Grant: []GrantEntry{{Authority: MergePR, Sources: []Source{SourceDispatch}}}}, Request{Grants: []Authority{MergePR}}, cap)
	if err == nil {
		t.Error("a bound root session granted merge-pr")
	}
	missing := &DispatcherCap{Missing: true, MachineRoles: []string{"upkeep"}}
	if got := missing.HeldRoles(); len(got) != 0 {
		t.Errorf("a missing record's cap holds %v", got)
	}
}
