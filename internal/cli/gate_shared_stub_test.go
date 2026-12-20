package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
)

// TestGateSharedToolStub: with git on PATH one file with swift and other
// developer tools, as on macOS, the gate lets swift run and still denies a
// force push through a link to git.
func TestGateSharedToolStub(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	dir := t.TempDir()
	git := filepath.Join(dir, "git")
	if err := os.WriteFile(git, []byte("stub\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"swift", "clang", "python3"} {
		if err := os.Link(git, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(git, filepath.Join(dir, "g")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	for _, c := range []string{dir + "/swift wins.swift", "swift wins.swift"} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
	}
	for _, c := range []string{"g push --force origin main", "exec -a git swift push --force origin main"} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictDeny, "force-push")
	}
}
