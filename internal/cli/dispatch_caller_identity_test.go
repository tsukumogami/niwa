package cli

import (
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// Everything dispatch reads to identify a caller in an agent session is set
// by the caller. These tests pin the routes by which a caller could choose
// its own cap, and that each one holds the child to none, while an
// operator's plain-terminal dispatch and a session dispatch really started
// keep their caps.

const (
	// victimSessionID is a session niwa dispatched holding merge-pr, whose
	// identity a caller tries to take.
	victimSessionID  = "c4c4c4c4-4444-4444-8444-c4c4c4c4c4c4"
	victimDispatchID = "d5d5d5d5-5555-4555-8555-d5d5d5d5d5d5"
	// madeUpSessionID is a well-formed session id no mapping names.
	madeUpSessionID = "f6f6f6f6-6666-4666-8666-f6f6f6f6f6f6"
)

// grantedVictimInstance installs the instance the victim session runs in:
// its dispatch's record holds merge-pr, and the dispatch-written mapping
// names the victim session. It returns the instance's path.
func grantedVictimInstance(t *testing.T, root string) string {
	t.Helper()
	inst := installedInstance(t, root, "test-ws-victim", "")
	writeShowRecord(t, inst, showRecord(victimDispatchID, authority.Supervised, authority.LayerWorkspace, authority.MergePR))
	checkMapping(t, root, victimSessionID, inst, workspace.MappingOriginDispatch, victimDispatchID)
	return inst
}

// requireHoldsNone checks a dispatch asking for merge-pr was refused because
// the dispatcher holds none, saying why in want and naming the way out.
func requireHoldsNone(t *testing.T, f *dispatchFakes, stderr string, err error, want string) {
	t.Helper()
	if err == nil {
		t.Fatalf("the dispatch launched with --grant merge-pr: the caller isn't stripped and chose its own cap; want it held to none\n%s", stderr)
	}
	for _, s := range []string{"the dispatcher holds none", want, "interactive chat at the workspace root", "from a terminal outside any agent session"} {
		if !strings.Contains(err.Error(), s) {
			t.Errorf("refusal %q does not say %q", err, s)
		}
	}
	if strings.Contains(err.Error(), victimDispatchID) {
		t.Errorf("refusal %q names the victim's dispatch: the caller was capped by it", err)
	}
	if f.provisionCalled != 0 || f.launchCalled != 0 {
		t.Errorf("provisioned %d, launched %d times", f.provisionCalled, f.launchCalled)
	}
}

// A well-formed session id with no dispatch-written mapping, in the session
// variable at the workspace root inside an agent session, holds none.
func TestDispatchCallerIdentity_MadeUpIDHoldsNone(t *testing.T) {
	resetParentFrom(t)
	_, f := authorityWorkspace(t, r8aExample, "")
	agentSessionEnv(t, "")
	t.Setenv("CLAUDE_CODE_SESSION_ID", madeUpSessionID)
	dispatchGrants = []string{"merge-pr"}
	_, stderr, err := runDispatchCmd(t, "do a thing")
	requireHoldsNone(t, f, stderr, err, "no session record under the agent's record root names the calling session")
}

// Setting the session variable to another mapped session's id, with no
// record, holds the caller to none rather than that session's cap.
func TestDispatchCallerIdentity_AnotherSessionsIDHoldsNone(t *testing.T) {
	resetParentFrom(t)
	root, f := authorityWorkspace(t, r8aExample, "")
	grantedVictimInstance(t, root)
	agentSessionEnv(t, "")
	t.Setenv("CLAUDE_CODE_SESSION_ID", victimSessionID)
	dispatchGrants = []string{"merge-pr"}
	_, stderr, err := runDispatchCmd(t, "do a thing")
	requireHoldsNone(t, f, stderr, err, "no session record under the agent's record root names the calling session")
}
