package cli

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
)

// checkJSONMembers runs check --json for session with -C dir and returns
// the document's top-level members.
func checkJSONMembers(t *testing.T, dir, session string) map[string]json.RawMessage {
	t.Helper()
	r := runAuthorityCmd(t, dir, "check", "--json", "--session", session, "-C", dir).mustSucceed(t)
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(r.stdout), &m); err != nil {
		t.Fatalf("%v\n%s", err, r.stdout)
	}
	return m
}

// checkMember decodes one member, nil when it is absent.
func checkMember(t *testing.T, m map[string]json.RawMessage, key string) any {
	t.Helper()
	raw, ok := m[key]
	if !ok {
		return nil
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// checkText runs plain check for session with -C dir.
func checkText(t *testing.T, dir, session string) string {
	t.Helper()
	return runAuthorityCmd(t, dir, "check", "--session", session, "-C", dir).mustSucceed(t).stdout
}

// TestCheckRolesDispatchedWorker: a worker dispatched with role upkeep
// reads its role back from check, with source "launch record" and the
// command entry the gate lets it run, in --json and in the plain answer,
// and its answer carries no root_session, though it runs at the instance
// root with a session record naming it.
func TestCheckRolesDispatchedWorker(t *testing.T) {
	gateTestEnv(t)
	_, inst := roleWorkspace(t, roleCommandsPolicy(`"claude plugin list"`), "upkeep")
	t.Setenv("CLAUDE_PROJECT_DIR", inst)
	t.Setenv("NIWA_DISPATCH_MODE", "")
	stubBoundSessionRecord(t, lineageClaudePID, showSessionA)
	stubMachineIdentity(t, machineTestHost, nil)

	m := checkJSONMembers(t, inst, showSessionA)
	want := []any{map[string]any{"name": "upkeep", "source": "launch record", "commands": []any{"claude plugin list"}}}
	if got := checkMember(t, m, "roles"); !reflect.DeepEqual(got, want) {
		t.Errorf("roles = %v\nwant    %v", got, want)
	}
	if _, ok := m["root_session"]; ok {
		t.Errorf("a dispatched answer carries root_session: %s", m["root_session"])
	}
	if _, ok := m["machine"]; ok {
		t.Errorf("a dispatched answer carries machine: %s", m["machine"])
	}
	if state := checkMember(t, m, "state"); state != "bound" {
		t.Fatalf("state = %v, want bound", state)
	}
	text := checkText(t, inst, showSessionA)
	if line := `Roles: upkeep from launch record: "claude plugin list"`; !hasLine(text, line) {
		t.Errorf("no line %q in\n%s", line, text)
	}
	if strings.Contains(text, "Root session:") {
		t.Errorf("a dispatched answer prints a Root session line:\n%s", text)
	}
	if strings.Contains(text, "Machine:") {
		t.Errorf("a dispatched answer prints a Machine line:\n%s", text)
	}
}

// TestCheckRolesOtherSessionInDispatchedInstance: asked about another
// session id in a dispatched instance, check answers not-dispatched, and
// that answer carries no machine object either: the instance holds the
// gate's dispatch marker, so the answer is read from a worker's context.
func TestCheckRolesOtherSessionInDispatchedInstance(t *testing.T) {
	gateTestEnv(t)
	_, inst := roleWorkspace(t, roleCommandsPolicy(`"claude plugin list"`), "upkeep")
	t.Setenv("CLAUDE_PROJECT_DIR", inst)
	t.Setenv("NIWA_DISPATCH_MODE", "")
	stubMachineIdentity(t, machineTestHost, nil)
	const other = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"

	m := checkJSONMembers(t, inst, other)
	if state := checkMember(t, m, "state"); state != "not-dispatched" {
		t.Fatalf("state = %v, want not-dispatched", state)
	}
	if _, ok := m["machine"]; ok {
		t.Errorf("an answer in a dispatched instance carries machine: %s", m["machine"])
	}
	if text := checkText(t, inst, other); strings.Contains(text, "Machine:") || strings.Contains(text, machineTestHost) {
		t.Errorf("an answer in a dispatched instance prints the machine:\n%s", text)
	}
}

// TestCheckRolesNoRoleNoMember: a worker dispatched with no role has no
// roles member and no Roles line.
func TestCheckRolesNoRoleNoMember(t *testing.T) {
	gateTestEnv(t)
	_, inst := roleWorkspace(t, roleCommandsPolicy(`"claude plugin list"`))
	if _, ok := checkJSONMembers(t, inst, showSessionA)["roles"]; ok {
		t.Errorf("a roles member for a worker holding none")
	}
	if text := checkText(t, inst, showSessionA); strings.Contains(text, "Roles:") {
		t.Errorf("a Roles line for a worker holding none:\n%s", text)
	}
}

// TestCheckRolesWithheldWorker: once niwa authority change withholds an
// authority from the worker, it still lists upkeep, with no commands and
// the withheld mark, which is what the gate gives it.
func TestCheckRolesWithheldWorker(t *testing.T) {
	gateTestEnv(t)
	w := newShowWorkspace(t, roleCommandsPolicy(`"claude plugin list"`))
	inst := w.instance(t, "ws-1")
	rec := showRecord(showDispatchA, authority.Autonomous, authority.LayerWorkspace, authority.MergePR)
	rec.Roles = []string{"upkeep"}
	by := authority.Actor{Kind: authority.ActorPerson, Via: authority.ViaTerminal}
	if _, err := authority.Apply(&rec, authority.ChangeRequest{Remove: []authority.Authority{authority.MergePR}}, time.Now(), by); err != nil {
		t.Fatal(err)
	}
	writeShowRecord(t, inst, rec)
	checkMapping(t, w.root, showSessionA, inst, "dispatch", showDispatchA)

	m := checkJSONMembers(t, inst, showSessionA)
	want := []any{map[string]any{"name": "upkeep", "source": "launch record", "commands": []any{}, "withheld": true}}
	if got := checkMember(t, m, "roles"); !reflect.DeepEqual(got, want) {
		t.Errorf("roles = %v\nwant    %v", got, want)
	}
	if line := "Roles: upkeep from launch record: commands withheld"; !hasLine(checkText(t, inst, showSessionA), line) {
		t.Errorf("no line %q", line)
	}
}

// TestCheckRolesBoundRootSession: the session a person bound at the
// instance root, its session record naming it, holds upkeep from the
// machine setting, reads this host's identity and the instance's created
// time, and reads root_session bound with its own id.
func TestCheckRolesBoundRootSession(t *testing.T) {
	_, inst := boundRootWorkspace(t)
	stubBoundSessionRecord(t, lineageClaudePID, machineTestSession)

	m := checkJSONMembers(t, inst, machineTestSession)
	if state := checkMember(t, m, "state"); state != "not-dispatched" {
		t.Fatalf("state = %v, want not-dispatched", state)
	}
	wantRoles := []any{map[string]any{"name": "upkeep", "source": "machine setting", "commands": []any{"claude plugin list"}}}
	if got := checkMember(t, m, "roles"); !reflect.DeepEqual(got, wantRoles) {
		t.Errorf("roles = %v\nwant    %v", got, wantRoles)
	}
	wantMachine := map[string]any{"identity": machineTestHost, "instance_created": machineTestCreated.Format(time.RFC3339)}
	if got := checkMember(t, m, "machine"); !reflect.DeepEqual(got, wantMachine) {
		t.Errorf("machine = %v\nwant      %v", got, wantMachine)
	}
	wantRoot := map[string]any{"session_id": machineTestSession, "bound": true}
	if got := checkMember(t, m, "root_session"); !reflect.DeepEqual(got, wantRoot) {
		t.Errorf("root_session = %v\nwant           %v", got, wantRoot)
	}

	text := checkText(t, inst, machineTestSession)
	for _, line := range []string{
		`Roles: upkeep from machine setting: "claude plugin list"`,
		"Machine: identity " + machineTestHost + ", instance created " + machineTestCreated.Format(time.RFC3339),
		"Root session: " + machineTestSession + ", bound",
	} {
		if !hasLine(text, line) {
			t.Errorf("no line %q in\n%s", line, text)
		}
	}
}

// TestCheckRolesUnboundRootSession: another session at the same root, its
// session record naming it, holds no machine role and reads root_session
// not bound, with its own id.
func TestCheckRolesUnboundRootSession(t *testing.T) {
	_, inst := boundRootWorkspace(t)
	stubBoundSessionRecord(t, lineageClaudePID, showSessionB)

	m := checkJSONMembers(t, inst, showSessionB)
	if _, ok := m["roles"]; ok {
		t.Errorf("an unbound session holds roles: %s", m["roles"])
	}
	wantRoot := map[string]any{"session_id": showSessionB, "bound": false}
	if got := checkMember(t, m, "root_session"); !reflect.DeepEqual(got, wantRoot) {
		t.Errorf("root_session = %v\nwant           %v", got, wantRoot)
	}
	text := checkText(t, inst, showSessionB)
	if line := "Root session: " + showSessionB + ", not bound"; !hasLine(text, line) {
		t.Errorf("no line %q in\n%s", line, text)
	}
	if strings.Contains(text, "Roles:") {
		t.Errorf("an unbound session prints a Roles line:\n%s", text)
	}
}

// TestCheckRolesRootWithNoBinding: with no root binding at all, the session
// at the root holds no machine role and reads root_session not bound; with
// a binding from another host, the same.
func TestCheckRolesRootWithNoBinding(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, inst string)
	}{
		{"no binding", func(t *testing.T, inst string) {
			if err := authority.ClearRootSession(inst); err != nil {
				t.Fatal(err)
			}
		}},
		{"a binding written on another host", func(t *testing.T, inst string) {
			if err := authority.WriteRootSession(inst, authority.RootSession{Schema: authority.RootSessionSchema, SessionID: machineTestSession, BoundAt: machineTestCreated, Host: "another-host"}); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, inst := boundRootWorkspace(t)
			tc.setup(t, inst)
			stubBoundSessionRecord(t, lineageClaudePID, machineTestSession)
			m := checkJSONMembers(t, inst, machineTestSession)
			if _, ok := m["roles"]; ok {
				t.Errorf("roles with no binding for this host: %s", m["roles"])
			}
			wantRoot := map[string]any{"session_id": machineTestSession, "bound": false}
			if got := checkMember(t, m, "root_session"); !reflect.DeepEqual(got, wantRoot) {
				t.Errorf("root_session = %v\nwant           %v", got, wantRoot)
			}
			if line := "Root session: " + machineTestSession + ", not bound"; !hasLine(checkText(t, inst, machineTestSession), line) {
				t.Errorf("no line %q", line)
			}
		})
	}
}

// TestCheckRolesRootSessionNeedsTheProjectDir: root_session is for a
// session at the instance root, as Claude Code's project directory places
// it, and needs a session record naming the caller: with the project
// directory unset or a repo inside the instance, or no claude process
// found, there is none.
func TestCheckRolesRootSessionNeedsTheProjectDir(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, inst string)
	}{
		{"no project directory", func(t *testing.T, _ string) { t.Setenv("CLAUDE_PROJECT_DIR", "") }},
		{"a repo inside the instance", func(t *testing.T, inst string) { t.Setenv("CLAUDE_PROJECT_DIR", filepath.Join(inst, "tools", "app")) }},
		{"no claude process found", func(t *testing.T, _ string) { stubBoundSessionRecord(t, 0, "") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, inst := boundRootWorkspace(t)
			stubBoundSessionRecord(t, lineageClaudePID, machineTestSession)
			tc.setup(t, inst)
			m := checkJSONMembers(t, inst, machineTestSession)
			if _, ok := m["root_session"]; ok {
				t.Errorf("root_session: %s", m["root_session"])
			}
		})
	}
}

// TestCheckRolesMachineWithNoIdentity: a host whose identity can't be read
// has a machine object with the created time alone, and no machine role.
func TestCheckRolesMachineWithNoIdentity(t *testing.T) {
	_, inst := boundRootWorkspace(t)
	stubBoundSessionRecord(t, lineageClaudePID, machineTestSession)
	stubMachineIdentity(t, "", errors.New("no identity"))
	m := checkJSONMembers(t, inst, machineTestSession)
	want := map[string]any{"instance_created": machineTestCreated.Format(time.RFC3339)}
	if got := checkMember(t, m, "machine"); !reflect.DeepEqual(got, want) {
		t.Errorf("machine = %v, want %v", got, want)
	}
	if _, ok := m["roles"]; ok {
		t.Errorf("roles with no identity: %s", m["roles"])
	}
	if got := checkMember(t, m, "root_session"); !reflect.DeepEqual(got, map[string]any{"session_id": machineTestSession, "bound": false}) {
		t.Errorf("root_session = %v, want not bound", got)
	}
}

// TestDispatchBlockNamesTheWorkersRoles: the block dispatch renders for a
// worker holding upkeep carries a Roles line naming it and no machine
// identity.
func TestDispatchBlockNamesTheWorkersRoles(t *testing.T) {
	gateTestEnv(t)
	w, inst := roleWorkspace(t, roleCommandsPolicy(`"claude plugin list"`), "upkeep")
	stubMachineIdentity(t, machineTestHost, nil)
	block := renderAuthorityBlock(w.root, inst, showDispatchA, "", nil)
	if !hasLine(block, "Roles: upkeep") {
		t.Errorf("no Roles line in\n%s", block)
	}
	if strings.Contains(block, machineTestHost) {
		t.Errorf("the block carries the machine identity:\n%s", block)
	}
}
