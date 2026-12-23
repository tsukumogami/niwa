package cli

import (
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
)

// TestGateHookBranchKeptLiftsNeedNoGrant measures the two ways a person (or
// a session) lets go of a session branch the proof kept, the forced destroy
// and the `git branch -D` the kept warning prints: the gate gives neither a
// verdict, for a session bound with no grant at the strictest level and at
// the widest, and for one niwa didn't dispatch, under the default
// permission mode and under bypass. No gate operation classifies a branch
// delete, so neither needs a grant.
func TestGateHookBranchKeptLiftsNeedNoGrant(t *testing.T) {
	gateTestEnv(t)
	const sid = "0f1e2d3c-4b5a-6978-8796-a5b4c3d2e1f0"
	for _, level := range []authority.Level{authority.Autonomous, authority.Strict} {
		_, inst := gateWorkspace(t, level)
		repo := filepath.Join(inst, "public", "myrepo")
		for _, c := range []string{
			"niwa worktree destroy " + sid + " --force",
			"niwa worktree destroy --force " + sid,
			"git -C " + repo + " branch -D -- session/" + sid,
		} {
			for _, session := range []string{showSessionA, showSessionB} {
				for _, mode := range []string{"default", "bypassPermissions"} {
					what := level.String() + " " + session + " " + mode + ": " + c
					doc := bash(t, inst, session, c, mode)
					wantVerdict(t, what, doc, gate.VerdictNone)
					if len(doc.Operations) != 0 {
						t.Errorf("%s: operations %v, want none", what, doc.Operations)
					}
				}
			}
		}
	}
}
