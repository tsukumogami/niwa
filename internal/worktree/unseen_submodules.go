package worktree

import (
	"context"
	"fmt"
	"strings"

	"github.com/tsukumogami/niwa/internal/submodulefolder"
)

// maxUnseenNamed is how many of them unseenSubmoduleFiles names.
const maxUnseenNamed = 5

// unseenSubmoduleFiles says what submodulefolder.UnseenInSubmodules finds in the
// worktree at path, or "" when that is nothing. A worktree with no submodule costs
// the one read of its index.
func unseenSubmoduleFiles(ctx context.Context, path string, gitInvoker GitInvoker) (string, error) {
	idx, err := gitInvoker.CommandContext(ctx, "-C", path, "ls-files", "-s", "-z").Output()
	if err != nil {
		return "", fmt.Errorf("reading the index of %s: %w", path, err)
	}
	unseen, err := submodulefolder.UnseenInSubmodules(path, submodulefolder.SubmodulePaths(string(idx)))
	if err != nil {
		return "", fmt.Errorf("reading the submodule folders of %s: %w", path, err)
	}
	if len(unseen) == 0 {
		return "", nil
	}
	more := ""
	if n := len(unseen) - maxUnseenNamed; n > 0 {
		unseen, more = unseen[:maxUnseenNamed], fmt.Sprintf(" and %d more", n)
	}
	for i, p := range unseen {
		unseen[i] = submodulefolder.ShownName(p)
	}
	return submodulefolder.UnseenLead + ": " + strings.Join(unseen, ", ") + more, nil
}
