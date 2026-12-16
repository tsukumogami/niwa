package cli

import (
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// TestCallerCap_AncestryAtTheRoot: with no agent variable set, the walk
// decides. An agent ancestor or an unreadable tree holds the caller to none;
// a caller key still identifies its session either way.
func TestCallerCap_AncestryAtTheRoot(t *testing.T) {
	resetParentFrom(t)
	w := newShowWorkspace(t, "")
	inst := w.instance(t, "ws-1")
	writeShowRecord(t, inst, showRecord(showDispatchA, authority.Autonomous, authority.LayerWorkspace, authority.MergePR))
	key := strings.Repeat("e", 64)
	if err := workspace.WriteSessionMapping(w.root, workspace.SessionMapping{SessionID: showSessionA, InstancePath: inst, Origin: workspace.MappingOriginDispatch, DispatchID: showDispatchA, Ephemeral: true, CallerKeySHA256: callerKeyHash(key)}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		verdict callerplace.Verdict
		caller  callerSession
		want    string // "none", "nil" or the dispatch the cap names
		reason  string
	}{
		{"terminal, nothing set", callerplace.AncestryNone, callerSession{}, "nil", ""},
		{"agent ancestor, variables unset", callerplace.AncestryAgent, callerSession{}, "none", "this runs in an agent session"},
		{"unreadable ancestors", callerplace.AncestryUnknown, callerSession{}, "none", "can't read this process's ancestors"},
		{"agent ancestor with the session's key", callerplace.AncestryAgent, callerSession{Key: key}, showDispatchA, ""},
		{"unreadable ancestors with the session's key", callerplace.AncestryUnknown, callerSession{Key: key}, showDispatchA, ""},
		{"agent ancestor, a variable naming the session", callerplace.AncestryAgent, callerSession{Var: showSessionA}, "none", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Cleanup(callerplace.StubAncestry(func() callerplace.AncestryVerdict {
				return callerplace.AncestryVerdict{Verdict: tc.verdict, Detail: "test"}
			}))
			got := callerCapFor(t, w.root, w.root, tc.caller)
			switch {
			case tc.want == "nil":
				if got != nil {
					t.Errorf("cap = %+v, want none", got)
				}
			case tc.want == "none":
				if got == nil || got.Stripped == "" || !strings.Contains(got.Stripped, tc.reason) {
					t.Errorf("cap = %+v, want held to none saying %q", got, tc.reason)
				}
			default:
				if got == nil || got.Stripped != "" || got.DispatchID != tc.want {
					t.Errorf("cap = %+v, want the cap of dispatch %s", got, tc.want)
				}
			}
		})
	}
}
