package cli

import (
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
)

// A grant decides a possible match only when could_be lists every kind the
// command could be. A GraphQL query the gate can't read could hold any
// mutation the recogniser knows, a deny-only one among them, so it stays
// refused with every authority held.
func TestGateHookGrantUnreadableGraphQLStaysDenied(t *testing.T) {
	gateTestEnv(t)
	all := []authority.Authority{authority.MergePR, authority.CloseIssue, authority.CutRelease}
	_, inst := gateWorkspace(t, authority.Autonomous, all...)
	for _, c := range []string{
		"gh api graphql -f query=@q.graphql",
		"gh api graphql -F query=@q.graphql",
		"gh api graphql --input q.json",
		`gh api graphql -f query="$Q"`,
	} {
		for _, mode := range []string{"default", "bypassPermissions"} {
			wantVerdict(t, c+" holding every authority under "+mode, bash(t, inst, showSessionA, c, mode),
				gate.VerdictDeny, "unresolved (graphql-input)", "forge-settings")
		}
	}
}

// A variable push word could expand to an option, --force, --delete or
// --mirror among them, so it stays refused with every grant held. A bare
// git push with one is refused to a session holding nothing.
func TestGateHookVariablePushWord(t *testing.T) {
	gateTestEnv(t)
	all := []authority.Authority{authority.MergePR, authority.CloseIssue, authority.CutRelease}
	_, holder := gateWorkspace(t, authority.Autonomous, all...)
	for _, c := range []string{
		"git push $OPT origin feat",
		`git push "$OPT" origin feat`,
		"git push origin $OPT feat",
	} {
		for _, mode := range []string{"default", "bypassPermissions"} {
			wantVerdict(t, c+" holding every authority under "+mode, bash(t, holder, showSessionA, c, mode),
				gate.VerdictDeny, "unresolved", "force-push")
		}
	}
	_, lacking := gateWorkspace(t, authority.Autonomous)
	for _, c := range []string{"git push $OPT", `git push "$OPT"`} {
		wantVerdict(t, c+" holding nothing", bash(t, lacking, showSessionA, c, "bypassPermissions"),
			gate.VerdictDeny, "unresolved", "force-push")
	}
}

// A ref a POST to git/refs creates could be a branch as well as a tag: in a
// workspace mapping protected-push to deny, a body the gate can't read stays
// refused for a cut-release holder.
func TestGateHookGrantUnreadableRefCreateStaysDenied(t *testing.T) {
	gateTestEnv(t)
	w := newShowWorkspace(t, checkPolicy+"\n[gate.operations]\nprotected-push = \"deny\"\n")
	inst := w.instance(t, "ws-1")
	writeShowRecord(t, inst, showRecord(showDispatchA, authority.Autonomous, authority.LayerWorkspace,
		authority.MergePR, authority.CloseIssue, authority.CutRelease))
	checkMapping(t, w.root, showSessionA, inst, "dispatch", showDispatchA)
	for _, c := range []string{
		"gh api -X POST repos/o/r/git/refs --input body.json",
		`gh api graphql -f query='mutation($n:String!){createRef(input:{repositoryId:"R",name:$n,oid:"O"}){clientMutationId}}' -f n=refs/heads/x`,
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"),
			gate.VerdictDeny, "unresolved", "protected-push")
	}
}
