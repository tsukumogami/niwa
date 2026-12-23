package cli

import (
	"errors"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/clidoc"
)

// passOnRefusalReason is the reason word a dispatch refusal carries into --json.
func passOnRefusalReason(t *testing.T, err error) string {
	t.Helper()
	var dr *dispatchRefusal
	if !errors.As(err, &dr) {
		t.Fatalf("err = %v, want a dispatch refusal", err)
	}
	return dr.RefusalReason()
}

// Only a person at a terminal passes: a session its caller key identifies is
// refused with person-only, any other caller with caller-unplaced.
func TestPassOnCaller(t *testing.T) {
	if err := passOnCaller(attribution.Attribution{Kind: attribution.Person}); err != nil {
		t.Errorf("person: %v", err)
	}
	for _, tc := range []struct {
		name string
		a    attribution.Attribution
		word string
	}{
		{"a dispatched session", attribution.Attribution{Kind: attribution.Agent, Session: changeParentSession}, clidoc.ReasonPersonOnly},
		{"an agent niwa can't identify", attribution.Attribution{Kind: attribution.Agent}, clidoc.ReasonCallerUnplaced},
		{"an unknown caller", attribution.Attribution{Kind: attribution.Unknown}, clidoc.ReasonCallerUnplaced},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := passOnCaller(tc.a)
			if got := passOnRefusalReason(t, err); got != tc.word {
				t.Errorf("reason = %q, want %q", got, tc.word)
			}
			if !strings.HasPrefix(err.Error(), "niwa: error: "+tc.word+": ") {
				t.Errorf("message = %q", err.Error())
			}
		})
	}
}

// A right outside the ceiling gets the outside-the-grant-ceiling refusal,
// naming --pass-on and the ceiling's source.
func TestPassOnCeiling(t *testing.T) {
	narrow := []authority.Authority{authority.MergePR}
	policy := authority.Policy{BaseCeiling: &narrow}
	if err := passOnCeiling(policy, []authority.Authority{authority.MergePR}); err != nil {
		t.Errorf("inside: %v", err)
	}
	err := passOnCeiling(policy, []authority.Authority{authority.MergePR, authority.CutRelease})
	var oc *authority.OutsideCeilingError
	if !errors.As(err, &oc) {
		t.Fatalf("err = %v, want OutsideCeilingError", err)
	}
	if len(oc.Offenders) != 1 || oc.Offenders[0].Authority != authority.CutRelease || len(oc.Offenders[0].Routes) != 1 || oc.Offenders[0].Routes[0] != "--pass-on" {
		t.Errorf("offenders = %+v", oc.Offenders)
	}
	if oc.CeilingSource != authority.LayerWorkspace {
		t.Errorf("ceiling source = %s", oc.CeilingSource)
	}
}

// The right is bounded by what the dispatcher holds itself, never what it
// only passes on, and by the root share for a dispatch with no dispatcher.
func TestPassOnDispatcher(t *testing.T) {
	all := []authority.Authority{authority.MergePR, authority.CloseIssue, authority.CutRelease}
	policy := authority.Policy{BaseCeiling: &all}
	root := t.TempDir()

	if err := passOnDispatcher(root, policy, nil, nil); err != nil {
		t.Errorf("no right asked: %v", err)
	}
	if err := passOnDispatcher(root, policy, nil, []authority.Authority{authority.MergePR}); err != nil {
		t.Errorf("root share holds the ceiling: %v", err)
	}

	cap := &authority.DispatcherCap{DispatchID: changeParentDispatch, Held: []authority.Authority{authority.CloseIssue}, PassOn: []authority.Authority{authority.MergePR}}
	if err := passOnDispatcher(root, policy, cap, []authority.Authority{authority.CloseIssue}); err != nil {
		t.Errorf("held by the dispatcher: %v", err)
	}
	err := passOnDispatcher(root, policy, cap, []authority.Authority{authority.MergePR})
	if got := passOnRefusalReason(t, err); got != clidoc.ReasonPastDispatcher {
		t.Errorf("reason = %q, want past-dispatcher", got)
	}
	if !strings.Contains(err.Error(), "the right to pass on merge-pr is past what the dispatcher (dispatch "+changeParentDispatch+") holds (close-issue)") {
		t.Errorf("message = %q", err.Error())
	}

	none := []authority.Authority{}
	rootless := authority.Policy{BaseCeiling: &all, RootDeclared: true, RootGrant: &none}
	err = passOnDispatcher(root, rootless, nil, []authority.Authority{authority.MergePR})
	if got := passOnRefusalReason(t, err); got != clidoc.ReasonPastDispatcher {
		t.Errorf("root share: reason = %q", got)
	}
	if !strings.Contains(err.Error(), "the root share") {
		t.Errorf("root share message = %q", err.Error())
	}
}
