package cli

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
)

// boundRootDispatch is a workspace declaring roleCapWorkspace's roles with
// an undispatched instance whose root binding names callerSessionID on this
// host, and a machine config giving that instance the roles. The caller is
// the bound session: an agent session at the instance root with no caller
// key and no dispatch marker, its session record naming callerSessionID and
// its project directory the instance root.
func boundRootDispatch(t *testing.T, roles ...string) (string, *dispatchFakes) {
	t.Helper()
	resetParentFrom(t)
	root, f := authorityWorkspace(t, roleCapWorkspace, "")
	inst := installedInstance(t, root, "test-ws-bound", "")
	created, err := authority.ReadInstanceCreated(inst)
	if err != nil {
		t.Fatal(err)
	}
	accountMachineConfig(t, machineEntry(inst, created, machineTestHost, roles...))
	stubMachineIdentity(t, machineTestHost, nil)
	if err := authority.WriteRootSession(inst, authority.RootSession{Schema: authority.RootSessionSchema, SessionID: callerSessionID, BoundAt: time.Now().UTC(), Host: machineTestHost}); err != nil {
		t.Fatal(err)
	}
	agentSessionEnv(t, callerRecordDir(t, callerSessionID, inst))
	t.Setenv("NIWA_CALLER_KEY", "")
	t.Setenv("NIWA_DISPATCH_MODE", "")
	t.Setenv("CLAUDE_PROJECT_DIR", inst)
	chdir(t, inst)
	return inst, f
}

// accountMachineConfig makes a temporary directory the account's home, as
// the user database gives it, with HOME and XDG_CONFIG_HOME naming it and
// its .config, and writes body as its .config/niwa/config.toml. It returns
// the home.
func accountMachineConfig(t *testing.T, body string) string {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	prev := dispatchAccountHome
	dispatchAccountHome = func() (string, error) { return home, nil }
	t.Cleanup(func() { dispatchAccountHome = prev })
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	writeShowFile(t, filepath.Join(home, ".config", "niwa", "config.toml"), body, 0o600)
	return home
}

// TestDispatchMachineRolesOnlyFromTheAccountConfig: dispatch reads
// [[instance_roles]] only from the account home's .config/niwa/config.toml.
// A config the caller writes elsewhere and names through XDG_CONFIG_HOME or
// HOME gives nothing: with the account config giving only upkeep, a fake
// config naming triage doesn't let --role triage through, and with either
// variable pointed away even upkeep isn't held.
func TestDispatchMachineRolesOnlyFromTheAccountConfig(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  string
		role string
	}{
		{"XDG_CONFIG_HOME elsewhere, a role only it names", "XDG_CONFIG_HOME", "triage"},
		{"XDG_CONFIG_HOME elsewhere, the account's role", "XDG_CONFIG_HOME", "upkeep"},
		{"HOME elsewhere, a role only it names", "HOME", "triage"},
		{"HOME elsewhere, the account's role", "HOME", "upkeep"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inst, f := boundRootDispatch(t, "upkeep")
			created, err := authority.ReadInstanceCreated(inst)
			if err != nil {
				t.Fatal(err)
			}
			fake := t.TempDir()
			body := machineEntry(inst, created, machineTestHost, "upkeep", "triage")
			if tc.env == "HOME" {
				writeShowFile(t, filepath.Join(fake, ".config", "niwa", "config.toml"), body, 0o600)
				t.Setenv("HOME", fake)
				t.Setenv("XDG_CONFIG_HOME", "")
			} else {
				writeShowFile(t, filepath.Join(fake, "niwa", "config.toml"), body, 0o600)
				t.Setenv("XDG_CONFIG_HOME", fake)
			}
			dispatchRoles = []string{tc.role}
			_, stderr, err := runDispatchCmd(t, "do a thing")
			if err == nil || !strings.Contains(err.Error(), "role "+tc.role+" is wider than the dispatcher's roles: the dispatcher holds no role") {
				t.Fatalf("err = %v, want %s refused with no role held\n%s", err, tc.role, stderr)
			}
			if f.provisionCalled != 0 {
				t.Errorf("provisioned %d times before refusing", f.provisionCalled)
			}
		})
	}
}

// TestDispatchBoundRootSessionHandsOutItsMachineRoles: a bound root session
// is an agent session, so the role cap applies to it: a machine role it
// holds may be handed to a child, which records it.
func TestDispatchBoundRootSessionHandsOutItsMachineRoles(t *testing.T) {
	_, f := boundRootDispatch(t, "upkeep")
	dispatchRoles = []string{"upkeep"}
	_, stderr, err := runDispatchCmd(t, "do a thing")
	if err != nil {
		t.Fatalf("dispatch: %v\n%s", err, stderr)
	}
	if got := readRecord(t, f).Roles; !reflect.DeepEqual(got, []string{"upkeep"}) {
		t.Errorf("child roles = %v, want [upkeep]", got)
	}
}

// TestDispatchBoundRootSessionRefusesOtherRoles: a declared role the bound
// session doesn't hold is refused with the role cap's wording, naming it
// and the roles the session holds, before anything is provisioned.
func TestDispatchBoundRootSessionRefusesOtherRoles(t *testing.T) {
	_, f := boundRootDispatch(t, "upkeep")
	dispatchRoles = []string{"triage"}
	_, stderr, err := runDispatchCmd(t, "do a thing")
	if err == nil || !strings.Contains(err.Error(), "role triage is wider than the dispatcher's roles") {
		t.Fatalf("err = %v, want the role refusal\n%s", err, stderr)
	}
	if !strings.Contains(err.Error(), "upkeep") {
		t.Errorf("the refusal doesn't name the roles the session holds: %v", err)
	}
	if f.provisionCalled != 0 {
		t.Errorf("provisioned %d times before refusing", f.provisionCalled)
	}
}

// TestDispatchBoundRootSessionGrantsNoMore: a machine role adds no
// authority the bound session may grant: a role whose authorities it
// doesn't hold, and a plain --grant, are refused as they are for an agent
// session nothing identifies.
func TestDispatchBoundRootSessionGrantsNoMore(t *testing.T) {
	for _, tc := range []struct {
		name  string
		roles []string
		grant []string
	}{
		{name: "a machine role that grants merge-pr", roles: []string{"reviewer"}},
		{name: "a grant", grant: []string{"merge-pr"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, f := boundRootDispatch(t, "reviewer", "upkeep")
			dispatchRoles, dispatchGrants = tc.roles, tc.grant
			_, stderr, err := runDispatchCmd(t, "do a thing")
			if err == nil || !strings.Contains(err.Error(), "merge-pr") {
				t.Fatalf("err = %v, want merge-pr refused\n%s", err, stderr)
			}
			if f.provisionCalled != 0 {
				t.Errorf("provisioned %d times before refusing", f.provisionCalled)
			}
		})
	}
}

// TestDispatchUnboundRootSessionHoldsNoRole: an agent session at the same
// root that the binding doesn't name, or the bound session with its
// project directory elsewhere or a dispatch marker, holds no role.
func TestDispatchUnboundRootSessionHoldsNoRole(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  func(t *testing.T, inst string)
	}{
		{"another session's record", func(t *testing.T, inst string) {
			agentSessionEnv(t, callerRecordDir(t, "f2f2f2f2-2222-4222-8222-f2f2f2f2f2f2", inst))
		}},
		{"no project directory", func(t *testing.T, _ string) { t.Setenv("CLAUDE_PROJECT_DIR", "") }},
		{"another project directory", func(t *testing.T, _ string) { t.Setenv("CLAUDE_PROJECT_DIR", t.TempDir()) }},
		{"NIWA_DISPATCH_MODE set", func(t *testing.T, _ string) { t.Setenv("NIWA_DISPATCH_MODE", "auto") }},
		{"no binding", func(t *testing.T, inst string) {
			if err := authority.ClearRootSession(inst); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inst, f := boundRootDispatch(t, "upkeep")
			tc.env(t, inst)
			dispatchRoles = []string{"upkeep"}
			_, stderr, err := runDispatchCmd(t, "do a thing")
			if err == nil || !strings.Contains(err.Error(), "role upkeep is wider than the dispatcher's roles: the dispatcher holds no role") {
				t.Fatalf("err = %v, want the refusal holding no role\n%s", err, stderr)
			}
			if f.provisionCalled != 0 {
				t.Errorf("provisioned %d times before refusing", f.provisionCalled)
			}
		})
	}
}

// TestDispatchPlainTerminalAtABoundRoot: a person at a terminal at the same
// instance root still takes any declared role, one no machine entry names
// included.
func TestDispatchPlainTerminalAtABoundRoot(t *testing.T) {
	_, f := boundRootDispatch(t, "upkeep")
	plainTerminalEnv(t)
	dispatchRoles = []string{"triage", "reviewer"}
	_, stderr, err := runDispatchCmd(t, "do a thing")
	if err != nil {
		t.Fatalf("dispatch: %v\n%s", err, stderr)
	}
	if got := readRecord(t, f).Roles; !reflect.DeepEqual(got, []string{"reviewer", "triage"}) {
		t.Errorf("child roles = %v, want [reviewer triage]", got)
	}
}
