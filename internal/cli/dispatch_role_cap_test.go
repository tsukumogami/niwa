package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authcheck"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/workspace"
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

// keyedWorker sets up the calling session as a dispatched worker whose own
// instance's record holds roles, identified by its caller key, and returns
// that instance.
func keyedWorker(t *testing.T, root string, roles ...string) string {
	t.Helper()
	own := installedInstance(t, root, "test-ws-caller", roleParentRecord(t, false, roles...))
	keyedMapping(t, root, callerSessionID, own, callerTestKey)
	agentSessionEnv(t, callerRecordDir(t, callerSessionID, own))
	t.Setenv("NIWA_CALLER_KEY", callerTestKey)
	return own
}

// TestDispatchRoleCap_WorkerInAnotherInstance: the directory a worker
// dispatches from doesn't choose its cap. A worker its caller key
// identifies is capped by its own dispatch wherever it runs: inside an
// instance no dispatch made, and inside a sibling's instance, where the
// narrower of the two applies.
func TestDispatchRoleCap_WorkerInAnotherInstance(t *testing.T) {
	for _, tc := range []struct {
		name    string
		own     []string
		sibling *[]string // nil: an instance no dispatch made
		asked   []string
		grant   []string
		ok      bool
		want    string
	}{
		{name: "a loose instance, holding no role", asked: []string{"upkeep"},
			want: "role upkeep is wider than the dispatcher's roles: the dispatcher holds no role"},
		{name: "a loose instance, holding another role", own: []string{"triage"}, asked: []string{"upkeep"},
			want: "role upkeep is wider than the dispatcher's roles: the dispatcher holds roles triage"},
		{name: "a loose instance, holding the role", own: []string{"upkeep"}, asked: []string{"upkeep"}, ok: true},
		{name: "a loose instance, a grant the worker doesn't hold", grant: []string{"merge-pr"},
			want: "authority merge-pr (requested by --grant) is wider than the dispatcher's grant"},
		{name: "a sibling holding the role", sibling: &[]string{"upkeep"}, asked: []string{"upkeep"},
			want: "role upkeep is wider than the dispatcher's roles: the dispatcher holds no role"},
		{name: "both holding the role", own: []string{"upkeep", "triage"}, sibling: &[]string{"upkeep"}, asked: []string{"upkeep"}, ok: true},
		{name: "only the worker holding the role", own: []string{"triage"}, sibling: &[]string{"upkeep"}, asked: []string{"triage"},
			want: "role triage is wider than the dispatcher's roles"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resetParentFrom(t)
			root, f := authorityWorkspace(t, roleCapWorkspace, "")
			keyedWorker(t, root, tc.own...)
			body := ""
			if tc.sibling != nil {
				body = strings.ReplaceAll(roleParentRecord(t, false, (*tc.sibling)...), parentDispatchID, showDispatchB)
			}
			chdir(t, installedInstance(t, root, "test-ws-other", body))
			dispatchRoles, dispatchGrants = tc.asked, tc.grant
			_, stderr, err := runDispatchCmd(t, "do a thing")
			if tc.ok {
				if err != nil {
					t.Fatalf("dispatch: %v\n%s", err, stderr)
				}
				if got := readRecord(t, f).Roles; !reflect.DeepEqual(got, tc.asked) {
					t.Errorf("child roles = %v, want %v", got, tc.asked)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to contain %q\n%s", err, tc.want, stderr)
			}
			if f.provisionCalled != 0 {
				t.Errorf("provisioned %d times before refusing", f.provisionCalled)
			}
		})
	}
}

// TestDispatchRoleCap_UnmatchedAgentInALooseInstance: an agent session no
// caller key identifies, inside an instance no dispatch made, holds no role
// and no grant, as it would at the workspace root; the instance doesn't
// stand in for the root share. A plain terminal there is still a person
// with no dispatcher.
func TestDispatchRoleCap_UnmatchedAgentInALooseInstance(t *testing.T) {
	for _, tc := range []struct {
		name  string
		env   func(t *testing.T, loose string)
		roles []string
		grant []string
	}{
		{name: "a key that matches no mapping, asking a role", roles: []string{"upkeep"}, env: func(t *testing.T, loose string) {
			agentSessionEnv(t, callerRecordDir(t, callerSessionID, loose))
			t.Setenv("NIWA_CALLER_KEY", "2222222222222222222222222222222222222222222222222222222222222222")
		}},
		{name: "a key that matches no mapping, asking a grant", grant: []string{"merge-pr"}, env: func(t *testing.T, loose string) {
			agentSessionEnv(t, callerRecordDir(t, callerSessionID, loose))
			t.Setenv("NIWA_CALLER_KEY", "2222222222222222222222222222222222222222222222222222222222222222")
		}},
		{name: "an agent ancestor and no variables", roles: []string{"upkeep"}, env: func(t *testing.T, _ string) {
			plainTerminalEnv(t)
			t.Setenv("NIWA_CALLER_KEY", "")
			t.Cleanup(callerplace.StubAncestry(func() callerplace.AncestryVerdict {
				return callerplace.AncestryVerdict{Verdict: callerplace.AncestryAgent, Detail: "claude (pid 1)"}
			}))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resetParentFrom(t)
			root, f := authorityWorkspace(t, roleCapWorkspace, "")
			loose := installedInstance(t, root, "test-ws-loose", "")
			tc.env(t, loose)
			chdir(t, loose)
			dispatchRoles, dispatchGrants = tc.roles, tc.grant
			_, stderr, err := runDispatchCmd(t, "do a thing")
			if err == nil || !strings.Contains(err.Error(), "the dispatcher holds no") {
				t.Fatalf("err = %v, want a refusal holding nothing\n%s", err, stderr)
			}
			if f.provisionCalled != 0 {
				t.Errorf("provisioned %d times before refusing", f.provisionCalled)
			}
		})
	}
}

// TestDispatchRoleCap_PreKeyWorkerInItsOwnInstance: a worker dispatched
// before caller keys carries none, so even inside its own instance it holds
// none: every value that would vouch for it is one another worker can set.
// The refusal says to restart it under this niwa.
func TestDispatchRoleCap_PreKeyWorkerInItsOwnInstance(t *testing.T) {
	resetParentFrom(t)
	root, f := authorityWorkspace(t, roleCapWorkspace, "")
	own := installedInstance(t, root, "test-ws-old", roleParentRecord(t, false, "upkeep"))
	keyedMapping(t, root, callerSessionID, own, "")
	agentSessionEnv(t, callerRecordDir(t, callerSessionID, own))
	t.Setenv("NIWA_CALLER_KEY", "")
	chdir(t, own)
	dispatchRoles = []string{"upkeep"}
	_, stderr, err := runDispatchCmd(t, "do a thing")
	if err == nil || !strings.Contains(err.Error(), "the dispatcher holds no role") {
		t.Fatalf("err = %v, want a refusal holding no role\n%s", err, stderr)
	}
	if !strings.Contains(err.Error(), "dispatched before the binding existed") || !strings.Contains(err.Error(), "dispatching it again") {
		t.Errorf("the refusal doesn't give the restart advice: %v", err)
	}
	if strings.Contains(err.Error(), "from inside its instance") {
		t.Errorf("the refusal still points at the instance route: %v", err)
	}
	if f.provisionCalled != 0 {
		t.Errorf("provisioned %d times before refusing", f.provisionCalled)
	}
}

// TestDispatchRoleCap_UnidentifiedWorkerInASibling: a worker that drops or
// changes its caller key, or sheds every agent variable under an agent
// ancestor, can't be identified, so a sibling's instance it runs in gives
// it nothing: no role, no grant. The instance's record counts only for a
// session dispatched before caller keys, verified as dispatched into that
// same instance.
func TestDispatchRoleCap_UnidentifiedWorkerInASibling(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, root string)
		grant []string
	}{
		{name: "a keyed worker with its key unset", setup: func(t *testing.T, root string) {
			keyedWorker(t, root)
			t.Setenv("NIWA_CALLER_KEY", "")
		}},
		{name: "a keyed worker with its key unset, asking a grant", grant: []string{"merge-pr"}, setup: func(t *testing.T, root string) {
			keyedWorker(t, root)
			t.Setenv("NIWA_CALLER_KEY", "")
		}},
		{name: "a keyed worker with a wrong key", setup: func(t *testing.T, root string) {
			keyedWorker(t, root)
			t.Setenv("NIWA_CALLER_KEY", "2222222222222222222222222222222222222222222222222222222222222222")
		}},
		{name: "a keyed worker with no variables under an agent ancestor", setup: func(t *testing.T, root string) {
			keyedWorker(t, root)
			plainTerminalEnv(t)
			t.Setenv("NIWA_CALLER_KEY", "")
			t.Cleanup(callerplace.StubAncestry(func() callerplace.AncestryVerdict {
				return callerplace.AncestryVerdict{Verdict: callerplace.AncestryAgent, Detail: "claude (pid 1)"}
			}))
		}},
		{name: "a pre-key worker from its own instance", setup: func(t *testing.T, root string) {
			own := installedInstance(t, root, "test-ws-old", roleParentRecord(t, false))
			keyedMapping(t, root, callerSessionID, own, "")
			agentSessionEnv(t, callerRecordDir(t, callerSessionID, own))
			t.Setenv("NIWA_CALLER_KEY", "")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resetParentFrom(t)
			root, f := authorityWorkspace(t, roleCapWorkspace, "")
			tc.setup(t, root)
			chdir(t, installedInstance(t, root, "test-ws-sibling", strings.ReplaceAll(roleParentRecord(t, false, "reviewer", "upkeep"), parentDispatchID, showDispatchB)))
			dispatchGrants = tc.grant
			if tc.grant == nil {
				dispatchRoles = []string{"upkeep"}
			}
			_, stderr, err := runDispatchCmd(t, "do a thing")
			if err == nil || !strings.Contains(err.Error(), "the dispatcher holds no") {
				t.Fatalf("err = %v, want a refusal holding nothing\n%s", err, stderr)
			}
			if f.provisionCalled != 0 {
				t.Errorf("provisioned %d times before refusing", f.provisionCalled)
			}
		})
	}
}

// TestDispatchRoleCap_KeyedWorkerBorrowsAPreKeyRecord: a keyed worker that
// points its record directory at a pre-key sibling's, unsets its key and
// moves into that sibling's instance looks, by every value it can set, like
// the pre-key sibling. It takes nothing: no session without a caller key
// counts as the instance's dispatcher.
func TestDispatchRoleCap_KeyedWorkerBorrowsAPreKeyRecord(t *testing.T) {
	const siblingSession = "f2f2f2f2-2222-4222-8222-f2f2f2f2f2f2"
	resetParentFrom(t)
	root, f := authorityWorkspace(t, roleCapWorkspace, "")
	keyedWorker(t, root)
	sibling := installedInstance(t, root, "test-ws-sibling", strings.ReplaceAll(roleParentRecord(t, false, "reviewer", "upkeep"), parentDispatchID, showDispatchB))
	checkMapping(t, root, siblingSession, sibling, workspace.MappingOriginDispatch, showDispatchB)
	agentSessionEnv(t, callerRecordDir(t, siblingSession, sibling))
	t.Setenv("CLAUDE_CODE_SESSION_ID", siblingSession)
	t.Setenv("NIWA_CALLER_KEY", "")
	chdir(t, sibling)
	dispatchRoles = []string{"upkeep"}
	_, stderr, err := runDispatchCmd(t, "do a thing")
	if err == nil || !strings.Contains(err.Error(), "the dispatcher holds no") {
		t.Fatalf("err = %v, want a refusal holding nothing\n%s", err, stderr)
	}
	if f.provisionCalled != 0 {
		t.Errorf("provisioned %d times before refusing", f.provisionCalled)
	}
}

// TestInstanceCapUnlistableStore: when the session store can't be listed,
// niwa can't tell whether a dispatch made the instance. An agent session's
// dispatch ends there with an error that names the store, and a person's goes
// on with one warning that does.
func TestInstanceCapUnlistableStore(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a directory whatever its mode")
	}
	root := t.TempDir()
	inst := filepath.Join(root, "inst")
	sessions := filepath.Join(root, ".niwa", "sessions")
	if err := os.MkdirAll(sessions, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(sessions, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(sessions, 0o700) })
	resetParentFrom(t)
	grants, found := authcheck.GrantResolver{Root: root}, workspace.FoundInstance{Instance: inst}

	var warn bytes.Buffer
	cap, err := instanceCap(grants, &dispatchRecords{root: root, warn: &warn}, nil, found, true)
	if err == nil || !strings.Contains(err.Error(), sessions) {
		t.Errorf("an agent session: cap %+v, err %v; want an error naming %s", cap, err, sessions)
	}
	if warn.Len() != 0 {
		t.Errorf("an agent session is warned too: %s", warn.String())
	}

	person := &dispatchRecords{root: root, person: true, warn: &warn}
	for range 2 {
		if cap, err := instanceCap(grants, person, nil, found, true); cap != nil || err != nil {
			t.Errorf("a person: cap %+v, err %v; want the dispatch to go on", cap, err)
		}
	}
	if got := warn.String(); strings.Count(got, "warning:") != 1 || !strings.Contains(got, sessions) {
		t.Errorf("a person's warnings = %q, want one naming %s", got, sessions)
	}
}
