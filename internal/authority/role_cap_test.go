package authority

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

// roleCapPolicy declares two roles that grant nothing, so a role request
// is decided by the role check alone, and one that grants merge-pr.
func roleCapPolicy() Policy {
	ceiling := []Authority{MergePR, CloseIssue, CutRelease}
	return Policy{
		BaseCeiling: &ceiling,
		Roles: map[string][]Authority{
			"upkeep":   {},
			"triage":   {},
			"reviewer": {MergePR},
		},
	}
}

// resolveRoles resolves a request for roles under roleCapPolicy.
func resolveRoles(t *testing.T, roles ...string) (Record, Request) {
	t.Helper()
	req := Request{Roles: roles}
	rec, err := Resolve(roleCapPolicy(), req)
	if err != nil {
		t.Fatal(err)
	}
	return rec, req
}

// TestCapByDispatcherRefusesARoleItDoesNotHold: a dispatcher may hand a
// child only roles it holds itself. Each role it doesn't hold is named, with
// what the dispatcher holds and its dispatch, and a role it holds passes.
func TestCapByDispatcherRefusesARoleItDoesNotHold(t *testing.T) {
	for _, tc := range []struct {
		name   string
		held   []string
		asked  []string
		want   string // "" when the dispatch passes
		absent string // a role the refusal must not name
	}{
		{"no role held", nil, []string{"upkeep"},
			"role upkeep is wider than the dispatcher's roles: the dispatcher holds no role (dispatch " + capTestDispatch + ")", ""},
		{"another role held", []string{"triage"}, []string{"upkeep"},
			"role upkeep is wider than the dispatcher's roles: the dispatcher holds roles triage (dispatch " + capTestDispatch + ")", ""},
		{"the role held", []string{"upkeep"}, []string{"upkeep"}, "", ""},
		{"one of two held", []string{"upkeep"}, []string{"triage", "upkeep"},
			"role triage is wider than the dispatcher's roles: the dispatcher holds roles upkeep (dispatch " + capTestDispatch + ")", "role upkeep"},
		{"both held", []string{"triage", "upkeep"}, []string{"triage", "upkeep"}, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec, req := resolveRoles(t, tc.asked...)
			cap := &DispatcherCap{DispatchID: capTestDispatch, Roles: tc.held}
			out, err := CapByDispatcher(rec, req, cap)
			if tc.want == "" {
				if err != nil {
					t.Fatalf("refused a held role: %v", err)
				}
				if !reflect.DeepEqual(out.Roles, rec.Roles) {
					t.Errorf("roles = %v, want %v", out.Roles, rec.Roles)
				}
				return
			}
			var wider *WiderThanDispatcherError
			if !errors.As(err, &wider) {
				t.Fatalf("err = %v, want *WiderThanDispatcherError", err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("message =\n%s\nwant it to contain\n%s", err, tc.want)
			}
			if tc.absent != "" && strings.Contains(err.Error(), tc.absent) {
				t.Errorf("message names %q, which the dispatcher holds:\n%s", tc.absent, err)
			}
		})
	}
}

// TestCapByDispatcherRoleFailsClosed: a dispatcher whose record is missing
// or can't be used, and a caller niwa can't identify, hold no role, even
// when the cap was built with some.
func TestCapByDispatcherRoleFailsClosed(t *testing.T) {
	for _, tc := range []struct {
		name string
		cap  DispatcherCap
		want string
	}{
		{"a missing record", DispatcherCap{DispatchID: capTestDispatch, Missing: true, Roles: []string{"upkeep"}},
			"role upkeep is wider than the dispatcher's roles: the dispatcher's record is missing or can't be used, so it holds no role (dispatch " + capTestDispatch + ")"},
		{"a stripped caller", DispatcherCap{Stripped: "no calling session resolves", Roles: []string{"upkeep"}},
			"role upkeep is wider than the dispatcher's roles: the dispatcher holds no role: no calling session resolves"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec, req := resolveRoles(t, "upkeep")
			_, err := CapByDispatcher(rec, req, &tc.cap)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v\nwant it to contain %s", err, tc.want)
			}
		})
	}
}

// TestCapByDispatcherNilCapTakesAnyRole: with no dispatcher, any declared
// role passes the cap.
func TestCapByDispatcherNilCapTakesAnyRole(t *testing.T) {
	rec, req := resolveRoles(t, "reviewer", "triage", "upkeep")
	if _, err := CapByDispatcher(rec, req, nil); err != nil {
		t.Errorf("a nil cap refused a role: %v", err)
	}
}

// TestCapByDispatcherRoleRefusalBesideAnAuthority: a role the dispatcher
// doesn't hold is named beside the authorities it brings.
func TestCapByDispatcherRoleRefusalBesideAnAuthority(t *testing.T) {
	rec, req := resolveRoles(t, "reviewer")
	_, err := CapByDispatcher(rec, req, &DispatcherCap{DispatchID: capTestDispatch})
	if err == nil {
		t.Fatal("a dispatcher holding nothing handed out reviewer")
	}
	for _, want := range []string{"authority merge-pr (requested by role reviewer)", "role reviewer is wider than the dispatcher's roles"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("message =\n%s\nwant it to contain %q", err, want)
		}
	}
}

// TestRecordRoles: a cap takes the roles its record holds, a changed
// record's from its change member, and none once anything is withheld, as
// the gate gives such a session no role commands.
func TestRecordRoles(t *testing.T) {
	plain := Record{Roles: []string{"triage", "upkeep"}}
	changed := Record{Change: &Change{Roles: []string{"upkeep"}}}
	withheld := Record{Change: &Change{Roles: []string{"upkeep"}, Withheld: []Authority{MergePR}}}
	for _, tc := range []struct {
		name string
		rec  Record
		want []string
	}{
		{"plain", plain, []string{"triage", "upkeep"}},
		{"changed", changed, []string{"upkeep"}},
		{"withheld", withheld, []string{}},
		{"none", Record{}, []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var c DispatcherCap
			c.RecordRoles(tc.rec)
			if got := c.HeldRoles(); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("held roles = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestApplyAddsNoRole: niwa authority change --add leaves the record's
// roles as dispatched.
func TestApplyAddsNoRole(t *testing.T) {
	rec := heldByTwoRoles()
	rec.Grant = rec.Grant[:2]
	if _, err := Apply(&rec, ChangeRequest{Add: []Authority{CutRelease}}, changeAt, personAtTerminal); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(rec.Roles, []string{"closer", "reviewer"}) {
		t.Errorf("top-level roles = %v, want the two dispatched", rec.Roles)
	}
	if rec.Change == nil || !reflect.DeepEqual(rec.Change.Roles, []string{"closer", "reviewer"}) {
		t.Errorf("change roles = %+v, want the two dispatched", rec.Change)
	}
}
