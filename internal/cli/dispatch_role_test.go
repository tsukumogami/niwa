package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/workspace"
)

func withDispatchRole(value string) func(t *testing.T) {
	return func(t *testing.T) { dispatchRole = value }
}

// TestDispatchRoleContract pins what callers match on: the flag's name, that
// it isn't --role, and the three words its help names.
func TestDispatchRoleContract(t *testing.T) {
	f := dispatchCmd.Flags().Lookup("dispatch-role")
	if f == nil {
		t.Fatal("niwa dispatch has no --dispatch-role flag")
	}
	for _, w := range []string{clidoc.DispatchRoleDirector, clidoc.DispatchRoleManager, clidoc.DispatchRoleWorker, "dispatch_role"} {
		if !strings.Contains(f.Usage, w) {
			t.Errorf("--dispatch-role help doesn't name %q: %s", w, f.Usage)
		}
	}
	if r := dispatchCmd.Flags().Lookup("role"); r == nil || r.Usage == f.Usage {
		t.Error("--role must stay the authority-role flag, apart from --dispatch-role")
	}
}

// TestDispatchRole_IsRecordedInTheMappingAndLaunchRecord: each role reaches
// the session mapping and the launch record as given, and a dispatch with no
// role writes the key into neither, so its records read like ones written
// before the field existed.
func TestDispatchRole_IsRecordedInTheMappingAndLaunchRecord(t *testing.T) {
	for _, role := range []string{clidoc.DispatchRoleDirector, clidoc.DispatchRoleManager, clidoc.DispatchRoleWorker, ""} {
		name := role
		if name == "" {
			name = "no role"
		}
		t.Run(name, func(t *testing.T) {
			got := runProfileFixtureDispatch(t, profileFixtureCase{name: "plain"}, withDispatchRole(role))
			m, err := workspace.ReadSessionMapping(got.root, dispatchTestSessionID)
			if err != nil {
				t.Fatalf("reading the session mapping: %v", err)
			}
			if m.DispatchRole != role {
				t.Errorf("mapping dispatch_role = %q, want %q", m.DispatchRole, role)
			}
			rec, err := workspace.ReadLaunchRecordStrict(got.root, profileFixtureDispatchID)
			if err != nil {
				t.Fatalf("reading the launch record: %v", err)
			}
			if rec.DispatchRole != role {
				t.Errorf("launch record dispatch_role = %q, want %q", rec.DispatchRole, role)
			}
			if role == "" {
				raw, err := os.ReadFile(filepath.Join(workspace.SessionsDir(got.root), dispatchTestSessionID+".json"))
				if err != nil {
					t.Fatal(err)
				}
				if bytes.Contains(raw, []byte(`"dispatch_role"`)) {
					t.Errorf("a dispatch with no role wrote the key into its mapping: %s", raw)
				}
			}
		})
	}
}

// The sessions the role tests seed. Each is a dispatched Claude session.
const (
	roleDirectorID = "a1a1a1a1-0000-4000-8000-000000000021"
	roleManagerID  = "a2a2a2a2-0000-4000-8000-000000000022"
	roleWorkerID   = "a3a3a3a3-0000-4000-8000-000000000023"
	roleNoneID     = "a4a4a4a4-0000-4000-8000-000000000024"
	rolePreFieldID = "a5a5a5a5-0000-4000-8000-000000000025"
	roleUnknownID  = "a6a6a6a6-0000-4000-8000-000000000026"
	roleHookID     = "a7a7a7a7-0000-4000-8000-000000000027"
	roleRenamedID  = "a8a8a8a8-0000-4000-8000-000000000028"
)

// roleSeed writes a workspace holding a session dispatched in each role, one
// dispatched with none, one whose record predates the field, one whose
// stored role isn't a role, a hook-written record carrying a role, and a
// manager named "worker-..." that a person renamed to "director-..." and
// that has dispatched a child. It returns the root.
func roleSeed(t *testing.T) string {
	t.Helper()
	jobs := sessionsHome(t)
	root := probeWorkspace(t)
	probeRegistry(t, probeEntry("ws", root))
	for _, s := range []struct {
		id, role, origin, name, parent string
	}{
		{roleDirectorID, clidoc.DispatchRoleDirector, workspace.MappingOriginDispatch, "lane-a", ""},
		{roleManagerID, clidoc.DispatchRoleManager, workspace.MappingOriginDispatch, "lane-b", roleDirectorID},
		{roleWorkerID, clidoc.DispatchRoleWorker, workspace.MappingOriginDispatch, "unit-c", roleManagerID},
		{roleNoneID, "", workspace.MappingOriginDispatch, "director-d", ""},
		{rolePreFieldID, "", workspace.MappingOriginDispatch, "manager-e", ""},
		{roleUnknownID, "coordinator", workspace.MappingOriginDispatch, "unit-f", ""},
		{roleHookID, clidoc.DispatchRoleManager, "", "hook-g", ""},
		{roleRenamedID, clidoc.DispatchRoleManager, workspace.MappingOriginDispatch, "worker-h", ""},
		// A child of the renamed manager, so its tree looks like a
		// director's.
		{"a9a9a9a9-0000-4000-8000-000000000029", clidoc.DispatchRoleWorker, workspace.MappingOriginDispatch, "unit-i", roleRenamedID},
	} {
		sessionsMapping(t, root, workspace.SessionMapping{
			SessionID:       s.id,
			InstanceName:    "rl+" + s.id[:8],
			InstancePath:    filepath.Join(root, "rl+"+s.id[:8]),
			Agent:           string(agent.AgentClaude),
			Origin:          s.origin,
			SessionName:     s.name,
			ParentSessionID: s.parent,
			DispatchRole:    s.role,
		})
	}
	// The record from before the field: the file holds no dispatch_role key
	// at all, as niwa wrote it then.
	raw, err := os.ReadFile(filepath.Join(workspace.SessionsDir(root), rolePreFieldID+".json"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("dispatch_role")) {
		t.Fatalf("the pre-field record carries the key: %s", raw)
	}
	sessionsJob(t, jobs, roleRenamedID, stopJob(roleRenamedID, stopJobIdle+`,"name":"director-renamed"`))
	return root
}

// A sessions --json row carries dispatch_role on every row: the role
// dispatch recorded, or none for a session dispatched without one, a record
// written before the field, a stored value that isn't a role, and a record
// niwa dispatch didn't write. It is never read from the session's name, its
// current name or its children.
func TestSessionsListsTheDispatchRole(t *testing.T) {
	roleSeed(t)
	doc, raw, _ := sessionsList(t)

	want := map[string]string{
		roleDirectorID: clidoc.DispatchRoleDirector,
		roleManagerID:  clidoc.DispatchRoleManager,
		roleWorkerID:   clidoc.DispatchRoleWorker,
		roleNoneID:     clidoc.DispatchRoleNone,
		rolePreFieldID: clidoc.DispatchRoleNone,
		roleUnknownID:  clidoc.DispatchRoleNone,
		roleHookID:     clidoc.DispatchRoleNone,
		roleRenamedID:  clidoc.DispatchRoleManager,
	}
	for id, w := range want {
		if got := sessionsRow(t, doc, id).DispatchRole; got != w {
			t.Errorf("session %s dispatch_role = %q, want %q", id, got, w)
		}
	}
	if got := sessionsRow(t, doc, roleRenamedID).Session.CurrentName; got != "director-renamed" {
		t.Errorf("the renamed session's current_name = %q; the fixture didn't rename it", got)
	}

	// The key is on every row, holding one of the four words.
	if len(raw) == 0 {
		t.Fatal("no rows")
	}
	words := map[string]bool{}
	for _, w := range clidoc.DispatchRoles() {
		words[w] = true
	}
	for _, r := range raw {
		v, ok := r["dispatch_role"].(string)
		if !ok || !words[v] {
			t.Errorf("row %v has dispatch_role %v (%v), want one of %v", r["session"], r["dispatch_role"], ok, clidoc.DispatchRoles())
		}
	}
}

// The field is additive: the row keeps its session, exists and has_instance
// keys (TestSessionsListsEachSessionOnce checks the full set), and the
// session object gains nothing.
func TestSessionsDispatchRoleIsARowKeyOnly(t *testing.T) {
	roleSeed(t)
	_, raw, _ := sessionsList(t)
	for _, r := range raw {
		s, _ := r["session"].(map[string]any)
		if _, has := s["dispatch_role"]; has {
			t.Errorf("the session object carries dispatch_role: %v", s)
		}
		for _, k := range []string{"session", "exists", "has_instance"} {
			if _, has := r[k]; !has {
				t.Errorf("row lost %q: %v", k, r)
			}
		}
	}
}

// TestResumeKeepsTheDispatchRole: the mapping resume rebuilds carries the
// role from the launch record, and a record with none rebuilds a mapping
// with none.
func TestResumeKeepsTheDispatchRole(t *testing.T) {
	for _, role := range []string{clidoc.DispatchRoleManager, ""} {
		t.Run("role "+role, func(t *testing.T) {
			f := newResumeFixture(t, "")
			rec := f.record()
			rec.DispatchRole = role
			f.writeRecord(t, rec)
			f.writeTranscript(t, resumeTestSessionID)
			f.presentInstance(t)
			if _, stderr, err := runResumeCmd(t, resumeTestInstance); err != nil {
				t.Fatalf("resume: %v\nstderr:\n%s", err, stderr)
			}
			m, err := workspace.ReadSessionMapping(f.root, resumeTestSessionID)
			if err != nil {
				t.Fatalf("no session mapping after the resume: %v", err)
			}
			if m.DispatchRole != role {
				t.Errorf("rebuilt mapping dispatch_role = %q, want %q", m.DispatchRole, role)
			}
		})
	}
}
