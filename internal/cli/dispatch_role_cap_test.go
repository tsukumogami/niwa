package cli

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
)

// roleCapWorkspace declares reviewer, which grants merge-pr, and upkeep and
// triage, which grant nothing, so a request for either of those two is
// decided by the role check alone.
const roleCapWorkspace = `[authority]
level = "supervised"
ceiling = ["merge-pr", "close-issue", "cut-release"]

[authority.roles.reviewer]
authorities = ["merge-pr"]

[authority.roles.upkeep]
authorities = []

[authority.roles.triage]
authorities = []
`

// roleCapOverlay declares helper, a role only the overlay knows.
const roleCapOverlay = `[authority.roles.helper]
authorities = []
`

// roleParentRecord is a dispatcher's launch record holding roles, resolved
// under a policy that declares every role these tests use. withhold applies
// a niwa authority change that withholds merge-pr, which the record must
// then hold (through reviewer).
func roleParentRecord(t *testing.T, withhold bool, roles ...string) string {
	t.Helper()
	all := authority.Authorities()
	p := authority.Policy{BaseCeiling: &all, Roles: map[string][]authority.Authority{
		"reviewer": {authority.MergePR}, "upkeep": {}, "triage": {}, "helper": {},
	}}
	rec, err := authority.Resolve(p, authority.Request{Roles: roles})
	if err != nil {
		t.Fatal(err)
	}
	rec.DispatchID = parentDispatchID
	if withhold {
		by := authority.Actor{Kind: authority.ActorPerson, Via: authority.ViaTerminal}
		if _, err := authority.Apply(&rec, authority.ChangeRequest{Remove: []authority.Authority{authority.MergePR}}, time.Now(), by); err != nil {
			t.Fatal(err)
		}
	}
	b, err := rec.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestDispatchRoleCap_FromInsideADispatchedInstance: a dispatch from inside
// an instance is capped by that instance's launch record, so it hands out
// only roles the record holds. A refusal names each role it doesn't hold and
// what the dispatcher holds, and comes before anything is provisioned.
func TestDispatchRoleCap_FromInsideADispatchedInstance(t *testing.T) {
	for _, tc := range []struct {
		name     string
		held     []string
		withhold bool
		overlay  bool
		asked    []string
		want     []string // refusal lines; nil when it dispatches
		absent   string
	}{
		{name: "no role held", asked: []string{"upkeep"},
			want: []string{"role upkeep is wider than the dispatcher's roles: the dispatcher holds no role (dispatch " + parentDispatchID + ")"}},
		{name: "another role held", held: []string{"triage"}, asked: []string{"upkeep"},
			want: []string{"role upkeep is wider than the dispatcher's roles: the dispatcher holds roles triage (dispatch " + parentDispatchID + ")"}},
		{name: "the role held", held: []string{"upkeep"}, asked: []string{"upkeep"}},
		{name: "one of two held", held: []string{"upkeep"}, asked: []string{"upkeep", "triage"},
			want: []string{"role triage is wider than the dispatcher's roles"}, absent: "role upkeep is wider"},
		{name: "a withheld record holds no role to hand on", held: []string{"reviewer", "upkeep"}, withhold: true, asked: []string{"upkeep"},
			want: []string{"role upkeep is wider than the dispatcher's roles: the dispatcher holds no role"}},
		{name: "an overlay role not held", overlay: true, held: []string{"upkeep"}, asked: []string{"helper"},
			want: []string{"role helper is wider than the dispatcher's roles: the dispatcher holds roles upkeep"}},
		{name: "an overlay role held", overlay: true, held: []string{"helper"}, asked: []string{"helper"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resetParentFrom(t)
			root, f := authorityWorkspace(t, roleCapWorkspace, "")
			plainTerminalEnv(t)
			if tc.overlay {
				conventionOverlay(t, "test-ws", roleCapOverlay, "")
			}
			parent := installedInstance(t, root, "test-ws-parent", roleParentRecord(t, tc.withhold, tc.held...))
			chdir(t, parent)
			before := rootEntries(t, root)
			dispatchRoles = tc.asked
			_, stderr, err := runDispatchCmd(t, "do a thing")
			if tc.want == nil {
				if err != nil {
					t.Fatalf("dispatch: %v\n%s", err, stderr)
				}
				if got := readRecord(t, f).Roles; !reflect.DeepEqual(got, tc.asked) {
					t.Errorf("child roles = %v, want %v", got, tc.asked)
				}
				return
			}
			if err == nil {
				t.Fatalf("dispatched --role %v from a dispatcher holding %v\n%s", tc.asked, tc.held, stderr)
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("refusal =\n%v\nwant it to contain %q", err, w)
				}
			}
			if tc.absent != "" && strings.Contains(err.Error(), tc.absent) {
				t.Errorf("refusal names %q, which the dispatcher holds:\n%v", tc.absent, err)
			}
			if f.provisionCalled != 0 || strings.Contains(stderr, authorityLinePrefix) {
				t.Errorf("provisioned %d times / printed the authority line before refusing", f.provisionCalled)
			}
			if after := rootEntries(t, root); !reflect.DeepEqual(after, before) {
				t.Errorf("the refused dispatch left %v at the root, had %v", after, before)
			}
		})
	}
}

// TestDispatchRoleCap_NoDispatcherTakesAnyDeclaredRole: a person at a plain
// terminal, at the workspace root or inside an instance no dispatch made,
// has no dispatcher, so any declared role passes, an overlay's included,
// and an undeclared one is still refused as undeclared.
func TestDispatchRoleCap_NoDispatcherTakesAnyDeclaredRole(t *testing.T) {
	for _, tc := range []struct {
		name   string
		inside bool
		roles  []string
		want   string // refusal; "" when it dispatches
	}{
		{name: "root, base roles", roles: []string{"reviewer", "triage", "upkeep"}},
		{name: "root, an overlay role", roles: []string{"helper"}},
		{name: "an undispatched instance", inside: true, roles: []string{"upkeep", "helper"}},
		{name: "root, an undeclared role", roles: []string{"nobody"}, want: "nobody"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resetParentFrom(t)
			root, f := authorityWorkspace(t, roleCapWorkspace, "")
			plainTerminalEnv(t)
			conventionOverlay(t, "test-ws", roleCapOverlay, "")
			if tc.inside {
				chdir(t, installedInstance(t, root, "test-ws-loose", ""))
			}
			dispatchRoles = tc.roles
			_, stderr, err := runDispatchCmd(t, "do a thing")
			if tc.want != "" {
				if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "wider than the dispatcher's roles") {
					t.Fatalf("err = %v, want the undeclared-role refusal naming %q", err, tc.want)
				}
				return
			}
			if err != nil {
				t.Fatalf("dispatch: %v\n%s", err, stderr)
			}
			want := slices.Sorted(slices.Values(tc.roles))
			if got := readRecord(t, f).Roles; !reflect.DeepEqual(got, want) {
				t.Errorf("child roles = %v, want %v", got, want)
			}
		})
	}
}

// TestDispatchRoleCap_CallerSessionAtTheRoot: at the workspace root, the
// calling session's own dispatch caps the child, so it hands out only the
// roles that dispatch's record holds.
func TestDispatchRoleCap_CallerSessionAtTheRoot(t *testing.T) {
	for _, tc := range []struct {
		name string
		held []string
		ok   bool
	}{
		{"holding the role", []string{"upkeep"}, true},
		{"holding another role", []string{"triage"}, false},
		{"holding none", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resetParentFrom(t)
			root, f := authorityWorkspace(t, roleCapWorkspace, "")
			inst := installedInstance(t, root, "test-ws-caller", roleParentRecord(t, false, tc.held...))
			keyedMapping(t, root, callerSessionID, inst, callerTestKey)
			agentSessionEnv(t, callerRecordDir(t, callerSessionID, inst))
			t.Setenv("NIWA_CALLER_KEY", callerTestKey)
			dispatchRoles = []string{"upkeep"}
			_, stderr, err := runDispatchCmd(t, "do a thing")
			if tc.ok {
				if err != nil {
					t.Fatalf("dispatch: %v\n%s", err, stderr)
				}
				if got := readRecord(t, f).Roles; !reflect.DeepEqual(got, []string{"upkeep"}) {
					t.Errorf("child roles = %v", got)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "role upkeep is wider than the dispatcher's roles") {
				t.Fatalf("err = %v, want the role refusal\n%s", err, stderr)
			}
			if f.provisionCalled != 0 {
				t.Errorf("provisioned %d times before refusing", f.provisionCalled)
			}
		})
	}
}

// TestDispatchRoleCap_StrippedCallerHoldsNoRole: a calling session niwa
// can't identify holds no role, so even a role that grants nothing is
// refused.
func TestDispatchRoleCap_StrippedCallerHoldsNoRole(t *testing.T) {
	resetParentFrom(t)
	_, f := authorityWorkspace(t, roleCapWorkspace, "")
	agentSessionEnv(t, "")
	dispatchRoles = []string{"upkeep"}
	_, stderr, err := runDispatchCmd(t, "do a thing")
	if err == nil || !strings.Contains(err.Error(), "role upkeep is wider than the dispatcher's roles: the dispatcher holds no role") {
		t.Fatalf("err = %v, want the role refusal for a stripped caller\n%s", err, stderr)
	}
	if f.provisionCalled != 0 {
		t.Errorf("provisioned %d times before refusing", f.provisionCalled)
	}
}

// TestNarrowerCapKeepsRolesBothHold: with both the instance's record and
// the calling session's dispatch capping a dispatch, the child may take
// only roles both hold.
func TestNarrowerCapKeepsRolesBothHold(t *testing.T) {
	anchored := &authority.DispatcherCap{DispatchID: parentDispatchID, Roles: []string{"triage", "upkeep"}}
	session := &authority.DispatcherCap{DispatchID: parentDispatchID, Roles: []string{"reviewer", "upkeep"}}
	if got := narrowerCap(anchored, session).HeldRoles(); !reflect.DeepEqual(got, []string{"upkeep"}) {
		t.Errorf("held roles = %v, want [upkeep]", got)
	}
	if got := narrowerCap(nil, session).HeldRoles(); !reflect.DeepEqual(got, []string{"reviewer", "upkeep"}) {
		t.Errorf("session alone: held roles = %v", got)
	}
}

// TestNoLaterCommandTakesARole: niwa retask, niwa resume and niwa authority
// change can't add or change a role: none of them takes --role.
func TestNoLaterCommandTakesARole(t *testing.T) {
	for _, c := range []struct {
		name string
		has  func(string) bool
	}{
		{"retask", func(f string) bool { return retaskCmd.Flags().Lookup(f) != nil }},
		{"resume", func(f string) bool { return resumeCmd.Flags().Lookup(f) != nil }},
		{"authority change", func(f string) bool { return newAuthorityChangeCmd().Flags().Lookup(f) != nil }},
	} {
		if c.has("role") {
			t.Errorf("niwa %s takes --role", c.name)
		}
	}
}
