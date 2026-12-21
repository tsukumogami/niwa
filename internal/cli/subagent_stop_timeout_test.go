package cli

import (
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/workspace"
	"github.com/tsukumogami/niwa/internal/worktree"
)

// TestSubagentStopHookOutlastsTheTeardown checks the SubagentStop hook's
// timeout leaves the teardown it runs room to finish: the worktree verdict
// and the branch proof each have their own deadline, and the git calls, the
// token read and the process start around them need time of their own. A
// hook cut off part way leaves the worktree half removed.
func TestSubagentStopHookOutlastsTheTeardown(t *testing.T) {
	const around = 30 * time.Second
	hook := time.Duration(workspace.SubagentStopTimeoutSeconds) * time.Second
	if need := worktreeVerdictDeadline + worktree.BranchProofDeadline + around; hook < need {
		t.Errorf("SubagentStop timeout = %v, want at least %v (verdict %v + branch proof %v + %v around them)",
			hook, need, worktreeVerdictDeadline, worktree.BranchProofDeadline, around)
	}
}
