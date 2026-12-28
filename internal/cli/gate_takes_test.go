package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
)

// The hook judges git clean -x and git stash --all by what the folder holds.
func TestGateTakesIgnoredFiles(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, d := range []string{"held/.git", "held/.claude", "held/build", "plain/.git"} {
		if err := os.MkdirAll(filepath.Join(inst, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []string{"cd held && git clean -fdx", "git -C held stash --all"} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictDeny, gate.RuleGateWrite, "name only files or folders without it")
	}
	for _, c := range []string{"cd held && git clean -fdx build", "git -C plain clean -fdx", "git -C plain stash --all"} {
		if doc := bash(t, inst, showSessionA, c, "bypassPermissions"); doc.Verdict == gate.VerdictDeny {
			t.Errorf("%s: %+v", c, doc)
		}
	}
}
