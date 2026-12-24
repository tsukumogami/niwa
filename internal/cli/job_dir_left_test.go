package cli

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/removalpass"
)

// A session's removal isn't over while its job directory is still on disk:
// neither when Claude Code's removal says it worked, nor when the agent's
// entry was gone before the removal started.

// leftJobDir takes the agent's entry of the seeded session away and leaves
// its job directory with a file in it, as a removal that broke off does. It
// returns the directory.
func leftJobDir(t *testing.T, f *cleanupFixture, sessionID string) string {
	t.Helper()
	f.rows = nil
	dir := filepath.Join(f.jobs, sessionID[:8])
	if err := os.Remove(filepath.Join(dir, "state.json")); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(dir, "tmp", "scratch", "out.log"), "output\n")
	return dir
}

// assertNothingAt fails when anything is still at path.
func assertNothingAt(t *testing.T, path, what string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%s: %s is still there (%v)", what, path, err)
	}
}

func TestCleanupRemovesTheJobDirectoryOfAnEntryThatIsGone(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	dir := leftJobDir(t, f, tgtAlpha.sessionID)

	if _, _, err := f.run(t, "--json", tgtAlpha.sessionID); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	assertNothingAt(t, dir, "cleanup reports success, but leaves the session's job directory on disk")
}

func TestRealRemoveClaudeSessionLooksForTheJobDirectoryAfterwards(t *testing.T) {
	_, _, jobDir := vetHome(t, "abcdef12")
	listedForRemoval(t, nil, removalpass.ClaudeSessionRow{ID: "abcdef12", SessionID: abcdefSID})
	loggingClaude(t, "removed", 0)
	cc := newClaudeCalls(canonicalTempDir(t))
	defer cc.Close()

	_, err := removalpass.RealRemoveClaudeSession(removalpass.WithRemovalSession(removalpass.WithClaudeCalls(context.Background(), cc), abcdefSID), "abcdef12")
	if err == nil || !strings.Contains(err.Error(), jobDir) {
		t.Fatalf("claude rm said removed, but leaves the session's job directory on disk: %v; want an error naming %s", err, jobDir)
	}
}
