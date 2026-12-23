package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/workspace"
)

// secondStartWorkspace is an ephemeral-mode workspace whose hook provisions
// for real, with a job entry for testSessionID. Its one declared key has no
// value, so a create succeeds until setStrict makes it fail.
func secondStartWorkspace(t *testing.T) (root, jobsDir string) {
	t.Helper()
	isolateProvisioning(t)
	t.Setenv("CLAUDE_ENV_FILE", "")
	root = fallbackWorkspace(t, true)
	if err := workspace.SaveState(root, &workspace.InstanceState{
		SchemaVersion:        workspace.SchemaVersion,
		InstanceName:         "fb-cli",
		Root:                 root,
		EphemeralSessionMode: true,
		Repos:                map[string]workspace.RepoState{},
	}); err != nil {
		t.Fatal(err)
	}
	jobsDir = t.TempDir()
	writeJobState(t, jobsDir, testSessionID[:8], testSessionID, "bg")
	return root, jobsDir
}

func startAtRoot(t *testing.T, root, jobsDir string) (stdout, stderr string, err error) {
	t.Helper()
	return runStart(t, instanceHookPayload{
		HookEventName: hookEventSessionStart,
		SessionID:     testSessionID,
		Cwd:           root,
	}, jobsDir)
}

// A session the hook gave an instance starts again at the workspace root
// while a create would fail. The instance and the uncommitted file in it stay
// as they were, and the session is told where the instance is (issue #1715).
func TestSessionStart_SecondStartKeepsTheInstance(t *testing.T) {
	root, jobsDir := secondStartWorkspace(t)
	if _, stderr, err := startAtRoot(t, root, jobsDir); err != nil {
		t.Fatalf("first start: %v\n%s", err, stderr)
	}
	m, err := workspace.ReadSessionMapping(root, testSessionID)
	if err != nil {
		t.Fatalf("the first start wrote no mapping: %v", err)
	}
	work := filepath.Join(m.InstancePath, "uncommitted.txt")
	if err := os.WriteFile(work, []byte("work"), 0o644); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(m.InstancePath, workspace.StateDir, workspace.StateFile)
	before, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}

	setStrict(t, root)
	out, stderr, err := startAtRoot(t, root, jobsDir)
	if err != nil {
		t.Fatalf("second start: %v\n%s", err, stderr)
	}
	if got, err := os.ReadFile(work); err != nil || string(got) != "work" {
		t.Fatalf("the uncommitted file after the second start = %q, %v", got, err)
	}
	if after, err := os.ReadFile(marker); err != nil || string(after) != string(before) {
		t.Errorf("the second start changed the instance's marker (%v)", err)
	}
	if ctx := decodeContext(t, out); !strings.Contains(ctx, "cd "+m.InstancePath) {
		t.Errorf("the session isn't told where its instance is:\n%s", ctx)
	}
}
