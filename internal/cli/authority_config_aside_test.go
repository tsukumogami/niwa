package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The session-start hook and the block niwa renders at a launch put back a
// config dir a refresh left aside, and answer from it. The hook reads its
// session mapping in that dir first, so there the refresh comes after that read.
func TestAuthorityBlockPutsTheConfigBack(t *testing.T) {
	root, inst, req := hookDispatch(t, r8aExample)
	level := blockLine(launchBlock(t, req), "Level:")
	mapping, err := workspace.ReadSessionMapping(root, dispatchTestSessionID)
	if err != nil || level == "" {
		t.Fatalf("the launch gave the level %q, and its mapping reads with %v", level, err)
	}
	configDir := filepath.Join(root, config.ConfigDir)
	moveAside := func() {
		if err := os.Rename(configDir, configDir+config.PrevSuffix); err != nil {
			t.Fatal(err)
		}
	}
	check := func(what, block string) {
		if _, err := os.Stat(filepath.Join(configDir, config.ConfigFile)); err != nil {
			t.Fatalf("%s left the config dir aside: %v", what, err)
		}
		if got := blockLine(block, "Level:"); got != level {
			t.Errorf("%s gave the level %q, want %q", what, got, level)
		}
	}

	moveAside()
	check("the block at a launch", renderAuthorityBlock(root, inst, mapping.DispatchID, "plan", nil))

	read := removalpass.AuthorityReadSessionMapping
	t.Cleanup(func() { removalpass.AuthorityReadSessionMapping = read })
	removalpass.AuthorityReadSessionMapping = func(root, id string) (workspace.SessionMapping, error) {
		m, err := read(root, id)
		moveAside()
		return m, err
	}
	doc, err := resolveHookAuthority(dispatchTestSessionID, inst)
	if err != nil {
		t.Errorf("the hook's lookup returned %v", err)
	}
	check("the hook", authority.RenderBlock(doc, ""))
}
